package server

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"tokenhub/backend/internal/metering"
)

const (
	billingCurrencyField          = "billing_currency"
	billingUSDExchangeRateField   = "usd_exchange_rate"
	defaultBillingCurrency        = "CNY"
	defaultBillingUSDExchangeRate = "7.2"
)

var billingCurrencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// billingSettings holds the platform-wide accounting base currency and the
// USD exchange rate quoted as 1 USD = N base units. Stored amount columns keep
// their historical names, but their values are denominated in this base.
type billingSettings struct {
	Currency        string
	USDExchangeRate string
}

func (s billingSettings) base() string {
	if s.Currency == "" {
		return defaultBillingCurrency
	}
	return s.Currency
}

// usdRate returns how many base units equal one US dollar.
func (s billingSettings) usdRate() string {
	if s.Currency == "USD" {
		return "1"
	}
	if s.USDExchangeRate == "" {
		return defaultBillingUSDExchangeRate
	}
	return s.USDExchangeRate
}

// fromUSDPrice converts a catalog USD price into the accounting base.
func (s billingSettings) fromUSDPrice(value float64) float64 {
	if value == 0 || s.base() == "USD" {
		return value
	}
	rate, err := strconv.ParseFloat(s.usdRate(), 64)
	if err != nil || rate <= 0 {
		return value
	}
	return value * rate
}

func defaultBillingSettings() billingSettings {
	return billingSettings{Currency: defaultBillingCurrency, USDExchangeRate: defaultBillingUSDExchangeRate}
}

func billingSettingsFromFields(fields map[string]any) (billingSettings, error) {
	settings := defaultBillingSettings()
	currency := strings.ToUpper(strings.TrimSpace(stringField(fields, billingCurrencyField)))
	if currency != "" {
		if !billingCurrencyPattern.MatchString(currency) {
			return billingSettings{}, NewHTTPError(400, "invalid_billing_currency", "billing_currency must be a three-letter uppercase currency code")
		}
		settings.Currency = currency
	}
	rate := strings.TrimSpace(stringField(fields, billingUSDExchangeRateField))
	if settings.Currency == "USD" {
		if rate == "" {
			rate = "1"
		}
		parsed, err := metering.Decimal(rate)
		if err != nil || parsed.Sign() <= 0 {
			return billingSettings{}, NewHTTPError(400, "invalid_usd_exchange_rate", "usd_exchange_rate must be a positive decimal")
		}
		settings.USDExchangeRate = "1"
		return settings, nil
	}
	if rate == "" {
		return settings, nil
	}
	parsed, err := metering.Decimal(rate)
	if err != nil || parsed.Sign() <= 0 {
		return billingSettings{}, NewHTTPError(400, "invalid_usd_exchange_rate", "usd_exchange_rate must be a positive decimal")
	}
	settings.USDExchangeRate = parsed.FloatString(12)
	return settings, nil
}

func (s billingSettings) applyTo(fields map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	fields[billingCurrencyField] = s.base()
	fields[billingUSDExchangeRateField] = s.usdRate()
	return fields
}

// currentBillingSettings reads the global settings inside an existing
// transaction so pricing and capture share one snapshot.
func currentBillingSettings(tx *gorm.DB) (billingSettings, error) {
	var setting AdminResource
	err := tx.Where("kind = ? AND id = ?", "settings", gatewaySettingsID).Take(&setting).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return defaultBillingSettings(), nil
		}
		return billingSettings{}, fmt.Errorf("read billing settings: %w", err)
	}
	return billingSettingsFromFields(setting.Fields)
}

func (s *GormStore) billingSettings() (billingSettings, error) {
	return loadBillingSettings(s)
}

func (s *Server) billingSettings() (billingSettings, error) {
	return loadBillingSettings(s.store)
}

type billingSettingsReader interface {
	ListResourcesChecked(kind string) ([]AdminResource, error)
}

func loadBillingSettings(store billingSettingsReader) (billingSettings, error) {
	items, err := store.ListResourcesChecked("settings")
	if err != nil {
		return billingSettings{}, fmt.Errorf("read billing settings: %w", err)
	}
	for _, item := range items {
		if item.ID != gatewaySettingsID {
			continue
		}
		return billingSettingsFromFields(item.Fields)
	}
	return defaultBillingSettings(), nil
}

func validateBillingSettings(resource AdminResource) error {
	if resource.ID != "" && resource.ID != gatewaySettingsID {
		return nil
	}
	_, err := billingSettingsFromFields(resource.Fields)
	return err
}

func ensureBillingSettings(store Store) error {
	settings, err := store.ListResourcesChecked("settings")
	if err != nil {
		return fmt.Errorf("read billing settings for backfill: %w", err)
	}
	for _, setting := range settings {
		if setting.ID != gatewaySettingsID {
			continue
		}
		fields := map[string]any{}
		for key, value := range setting.Fields {
			fields[key] = value
		}
		changed := false
		if strings.TrimSpace(stringField(fields, billingCurrencyField)) == "" {
			fields[billingCurrencyField] = defaultBillingCurrency
			changed = true
		}
		if strings.TrimSpace(stringField(fields, billingUSDExchangeRateField)) == "" {
			if strings.ToUpper(stringField(fields, billingCurrencyField)) == "USD" {
				fields[billingUSDExchangeRateField] = "1"
			} else {
				fields[billingUSDExchangeRateField] = defaultBillingUSDExchangeRate
			}
			changed = true
		}
		if changed {
			setting.Fields = fields
			if _, err := store.UpdateResource("settings", setting.ID, setting); err != nil {
				return fmt.Errorf("backfill billing settings: %w", err)
			}
		}
		return nil
	}
	return nil
}

// statementUSDEquivalent converts an amount denominated in the snapshot's
// accounting base to a USD-equivalent value. Display conversion multiplies
// that value by a "1 USD = target currency" rate.
func statementUSDEquivalent(amount, snapshotBase, currentBase, usdRate string) (string, error) {
	if amount == "" {
		return "", nil
	}
	if snapshotBase == "" {
		snapshotBase = "USD"
	}
	value, ok := new(big.Rat).SetString(amount)
	if !ok {
		return "", fmt.Errorf("invalid statement amount %q", amount)
	}
	if snapshotBase == currentBase {
		if currentBase == "USD" {
			return amount, nil
		}
		rate, ok := new(big.Rat).SetString(usdRate)
		if !ok || rate.Sign() <= 0 {
			return "", fmt.Errorf("invalid usd exchange rate %q", usdRate)
		}
		return new(big.Rat).Quo(value, rate).FloatString(12), nil
	}
	if snapshotBase == "USD" {
		return amount, nil
	}
	return "", fmt.Errorf("unsupported statement base currency %s", snapshotBase)
}

// BillingDataExists reports whether recorded billing data would make a change
// of the accounting base currency ambiguous.
func (s *GormStore) BillingDataExists() (bool, error) {
	var count int64
	if err := s.db.Model(&UsageRecord{}).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if err := s.db.Model(&meteringEntry{}).Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return true, nil
	}
	if s.db.Migrator().HasTable("billing_records") {
		if err := s.db.Table("billing_records").Count(&count).Error; err != nil {
			return false, err
		}
		return count > 0, nil
	}
	return false, nil
}

func (s *Server) validateBillingCurrencyChange(existing billingSettings, requested AdminResource) error {
	next, err := billingSettingsFromFields(requested.Fields)
	if err != nil {
		return err
	}
	if next.base() == existing.base() {
		return nil
	}
	store, ok := s.store.(interface{ BillingDataExists() (bool, error) })
	if !ok {
		return nil
	}
	exists, err := store.BillingDataExists()
	if err != nil {
		return NewHTTPError(500, "billing_currency_check_failed", "Could not verify existing billing data")
	}
	if exists {
		return NewHTTPError(400, "billing_currency_locked", "billing_currency cannot change after billing data is recorded")
	}
	return nil
}
