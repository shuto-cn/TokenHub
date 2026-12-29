package persistence

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

const (
	billingCurrencyField          = "billing_currency"
	billingUSDExchangeRateField   = "usd_exchange_rate"
	defaultBillingCurrency        = "CNY"
	defaultBillingUSDExchangeRate = "7.2"
)

type settingsResourceRow struct {
	Fields string
}

func (settingsResourceRow) TableName() string { return "admin_resources" }

// billingToUSDFactor returns the multiplier that converts a stored accounting
// base amount to its USD equivalent. Reconciliation rules keep the historical
// "1 USD = N rule currency" exchange-rate meaning, so provider costs leave this
// adapter already expressed in USD.
func billingToUSDFactor(db *gorm.DB) (float64, error) {
	if !db.Migrator().HasTable("admin_resources") {
		return 1, nil
	}
	var row settingsResourceRow
	err := db.Select("fields").Where("kind = ? AND id = ?", "settings", "cfg_gateway").Take(&row).Error
	base, rate := defaultBillingCurrency, defaultBillingUSDExchangeRate
	if err == nil {
		fields := map[string]any{}
		if raw := strings.TrimSpace(row.Fields); raw != "" {
			if jsonErr := json.Unmarshal([]byte(raw), &fields); jsonErr != nil {
				return 0, fmt.Errorf("read billing settings: %w", jsonErr)
			}
		}
		if value := strings.ToUpper(strings.TrimSpace(fieldString(fields, billingCurrencyField))); value != "" {
			base = value
		}
		if value := strings.TrimSpace(fieldString(fields, billingUSDExchangeRateField)); value != "" {
			rate = value
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, fmt.Errorf("read billing settings: %w", err)
	}
	if base == "USD" {
		return 1, nil
	}
	parsed, err := strconv.ParseFloat(rate, 64)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("invalid usd_exchange_rate %q", rate)
	}
	return 1 / parsed, nil
}

func fieldString(fields map[string]any, key string) string {
	value, ok := fields[key]
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}
