package server

import (
	"testing"

	"gorm.io/gorm"
)

// setTestBillingSettings overrides the global accounting base for tests whose
// fixtures were authored against a USD ledger.
func setTestBillingSettings(t *testing.T, store *GormStore, currency, usdRate string) {
	t.Helper()
	var setting AdminResource
	err := store.db.Where("kind = ? AND id = ?", "settings", gatewaySettingsID).Take(&setting).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		t.Fatal(err)
	}
	if setting.Fields == nil {
		setting.Fields = map[string]any{}
	}
	setting.Fields[billingCurrencyField] = currency
	setting.Fields[billingUSDExchangeRateField] = usdRate
	if err == gorm.ErrRecordNotFound {
		setting.ID = gatewaySettingsID
		setting.Kind = "settings"
		setting.Name = "Gateway Settings"
		setting.Status = StatusActive
		if err := store.db.Create(&setting).Error; err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := store.db.Save(&setting).Error; err != nil {
		t.Fatal(err)
	}
}

func TestBillingSettingsFromFieldsDefaultsAndValidation(t *testing.T) {
	settings, err := billingSettingsFromFields(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if settings.base() != "CNY" || settings.usdRate() != "7.2" {
		t.Fatalf("unexpected defaults: %+v", settings)
	}

	settings, err = billingSettingsFromFields(map[string]any{
		billingCurrencyField:        "usd",
		billingUSDExchangeRateField: 7.2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.base() != "USD" || settings.usdRate() != "1" {
		t.Fatalf("USD base must normalize the rate to 1: %+v", settings)
	}

	settings, err = billingSettingsFromFields(map[string]any{
		billingCurrencyField:        "cny",
		billingUSDExchangeRateField: "7.25",
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.base() != "CNY" || settings.usdRate() != "7.250000000000" {
		t.Fatalf("unexpected CNY settings: %+v", settings)
	}

	for _, fields := range []map[string]any{
		{billingCurrencyField: "C1Y"},
		{billingUSDExchangeRateField: "0"},
		{billingUSDExchangeRateField: "not-a-number"},
	} {
		if _, err := billingSettingsFromFields(fields); err == nil {
			t.Fatalf("expected validation error for %v", fields)
		}
	}
}

func TestStatementUSDEquivalentConvertsBaseAmounts(t *testing.T) {
	usd, err := statementUSDEquivalent("72", "CNY", "CNY", "7.2")
	if err != nil {
		t.Fatal(err)
	}
	if usd != "10.000000000000" {
		t.Fatalf("unexpected USD equivalent %q", usd)
	}
	historical, err := statementUSDEquivalent("10", "USD", "CNY", "7.2")
	if err != nil {
		t.Fatal(err)
	}
	if historical != "10" {
		t.Fatalf("historical USD amount must stay unchanged, got %q", historical)
	}
	if _, err := statementUSDEquivalent("10", "CNY", "USD", "7.2"); err == nil {
		t.Fatal("expected unsupported base combination error")
	}
}
