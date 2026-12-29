package server

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
)

func TestSQLiteBillingBaseCurrencyMigration(t *testing.T) {
	databaseURL := "sqlite://" + filepath.Join(t.TempDir(), "billing-base-upgrade.db")
	store, err := NewStoreWithDialect(databaseURL, Config{})
	if err != nil {
		t.Fatal(err)
	}
	settingsFields, _ := json.Marshal(map[string]any{
		"billing_currency":  "CNY",
		"usd_exchange_rate": "7.2",
	})
	statements := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO admin_resources (id, kind, name, description, status, fields) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"cfg_gateway", "settings", "Gateway", "", StatusActive, string(settingsFields)}},
		{`INSERT INTO admin_resources (id, kind, name, description, status, fields) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"bud_1", "budgets", "Budget", "", StatusActive, `{"amount_usd":100,"threshold_usd":"50","name":"Keep","nested":{"amount_usd":100}}`}},
		{`INSERT INTO api_keys (id, limit_daily_cost_usd, limit_monthly_cost_usd) VALUES (?, ?, ?)`,
			[]any{"key_1", 10.0, 100.0}},
		{`INSERT INTO models (id, name, input_price_usd_per1_m, output_price_usd_per1_m, pricing_periods, metadata) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"m_1", "m_1", 0.4, 1.6, `[{"name":"peak","input_price_usd_per_1m":0.5,"output_price_usd_per_1m":2,"cache_write_5m_price_usd_per_1m":0.1}]`, `{"audio_price_usd_per_second":"0.01","text_price_usd":"1.25","note":"keep"}`}},
		{`INSERT INTO provider_models (id, provider_id, upstream_model, input_price_usd_per1_m, output_price_usd_per1_m, pricing_periods, metadata) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			[]any{"pm_1", "p_1", "up", 0.4, 1.6, `[{"name":"peak","input_price_usd_per_1m":0.5}]`, `{"text_price_usd":"1.25","note":"keep"}`}},
		{`INSERT INTO quota_buckets (key_id, scope, bucket, attributed_user_id, requests, cost_usd) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"key_1", "key", "2026-12-26", "__tokenhub_unattributed__", 1, 1.5}},
		{`INSERT INTO route_attempt_logs (id, cost_usd) VALUES (?, ?)`,
			[]any{"attempt_1", 0.25}},
		{`INSERT INTO usage_records (id, request_id, project_id, api_key_id, model_name, provider_id, input_cost_usd, cache_read_cost_usd, cache_write_cost_usd, output_cost_usd, cost_usd, provider_cost_usd, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"usage_1", "req_1", "prj_1", "key_1", "m_1", "p_1", 1.0, 2.0, 3.0, 4.0, 5.0, 6.0}},
		{`INSERT INTO metering_entries (id, kind, scope, payload, created_at) VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"card_tenant", "rate_card", "tenant:m_1", `{"revision":1,"id":"card_tenant","kind":"tenant","target":"m_1","currency":"USD","source":"manual","rates":{"input":"0.4","output":"1.6","cache_read":""},"periods":[{"name":"peak","rates":{"input":"0.5"},"input_price_usd_per_1m":0.2,"output_price_usd_per_1m":0.8}]}`}},
		{`INSERT INTO metering_entries (id, kind, scope, payload, created_at) VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"card_provider", "rate_card", "provider:m_1", `{"revision":1,"id":"card_provider","kind":"provider","target":"m_1","currency":"USD","source":"manual","rates":{"input":"0.4"}}`}},
		{`INSERT INTO metering_entries (id, kind, scope, payload, created_at) VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"fx_eur", "exchange_rate", "currency:EUR", `{"id":"fx_eur","currency":"EUR","rate":"1.1","source":"manual","effective_from":"2026-01-01T00:00:00Z"}`}},
		{`INSERT INTO metering_entries (id, kind, scope, payload, created_at) VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"legacy_snapshot", "admission", "req_legacy", `{"price":{"currency":"USD","source":"legacy_float_configuration","rates":{"input":"0.4"}}}`}},
	}
	for _, item := range statements {
		if err := store.db.Exec(item.sql, item.args...).Error; err != nil {
			t.Fatalf("seed migration fixture: %v\n%s", err, item.sql)
		}
	}
	if err := store.db.Exec(`DELETE FROM schema_migrations WHERE version = 22`).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := NewStoreWithDialect(databaseURL, Config{})
	if err != nil {
		t.Fatalf("upgrade billing base database: %v", err)
	}
	checkBillingMigrationScaledRows(t, upgraded, 7.2)
	if err := upgraded.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := NewStoreWithDialect(databaseURL, Config{})
	if err != nil {
		t.Fatalf("restart upgraded database: %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	checkBillingMigrationScaledRows(t, restarted, 7.2)
}

func TestSQLiteBillingBaseMigrationSkipsUSDBase(t *testing.T) {
	databaseURL := "sqlite://" + filepath.Join(t.TempDir(), "billing-base-usd.db")
	store, err := NewStoreWithDialect(databaseURL, Config{})
	if err != nil {
		t.Fatal(err)
	}
	settingsFields, _ := json.Marshal(map[string]any{
		"billing_currency":  "USD",
		"usd_exchange_rate": "1",
	})
	for _, item := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO admin_resources (id, kind, name, description, status, fields) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"cfg_gateway", "settings", "Gateway", "", StatusActive, string(settingsFields)}},
		{`INSERT INTO usage_records (id, cost_usd, provider_cost_usd, created_at) VALUES (?, ?, ?, CURRENT_TIMESTAMP)`,
			[]any{"usage_usd", 5.0, 6.0}},
		{`DELETE FROM schema_migrations WHERE version = 22`, nil},
	} {
		if err := store.db.Exec(item.sql, item.args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := NewStoreWithDialect(databaseURL, Config{})
	if err != nil {
		t.Fatalf("upgrade USD billing base database: %v", err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	var values struct {
		Cost         float64
		ProviderCost float64
	}
	if err := upgraded.db.Raw(`SELECT cost_usd AS cost, provider_cost_usd AS provider_cost FROM usage_records WHERE id = 'usage_usd'`).Scan(&values).Error; err != nil {
		t.Fatal(err)
	}
	if values.Cost != 5 || values.ProviderCost != 6 {
		t.Fatalf("USD base migration changed amounts: %+v", values)
	}
}

func checkBillingMigrationScaledRows(t *testing.T, store *GormStore, rate float64) {
	t.Helper()
	assertSQLiteMoney := func(query string, args []any, want float64, label string) {
		t.Helper()
		var got float64
		if err := store.db.Raw(query, args...).Scan(&got).Error; err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		if !equalFloatWithin(got, want) {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
	scaled := func(value float64) float64 { return value * rate }
	for _, column := range []string{"limit_daily_cost_usd", "limit_monthly_cost_usd"} {
		want := scaled(10)
		if column == "limit_monthly_cost_usd" {
			want = scaled(100)
		}
		assertSQLiteMoney(`SELECT `+column+` FROM api_keys WHERE id = 'key_1'`, nil, want, "api_keys."+column)
	}
	assertSQLiteMoney(`SELECT input_price_usd_per1_m FROM models WHERE id = 'm_1'`, nil, scaled(0.4), "models.input")
	assertSQLiteMoney(`SELECT output_price_usd_per1_m FROM models WHERE id = 'm_1'`, nil, scaled(1.6), "models.output")
	assertSQLiteMoney(`SELECT output_price_usd_per1_m FROM provider_models WHERE id = 'pm_1'`, nil, scaled(1.6), "provider_models.output")
	assertSQLiteMoney(`SELECT cost_usd FROM quota_buckets WHERE key_id = 'key_1'`, nil, scaled(1.5), "quota_buckets.cost")
	assertSQLiteMoney(`SELECT cost_usd FROM route_attempt_logs WHERE id = 'attempt_1'`, nil, scaled(0.25), "route_attempt_logs.cost")
	for _, item := range []struct {
		column string
		value  float64
	}{
		{"input_cost_usd", 1}, {"cache_read_cost_usd", 2}, {"cache_write_cost_usd", 3},
		{"output_cost_usd", 4}, {"cost_usd", 5}, {"provider_cost_usd", 6},
	} {
		assertSQLiteMoney(`SELECT `+item.column+` FROM usage_records WHERE id = 'usage_1'`, nil, scaled(item.value), "usage_records."+item.column)
	}
	assertSQLiteMoney(`SELECT estimated_cost_usd FROM overview_totals WHERE source = 'usage_records'`, nil, scaled(5), "overview_totals.estimated_cost")

	var model struct {
		PricingPeriods string
		Metadata       string
	}
	if err := store.db.Raw(`SELECT pricing_periods, metadata FROM models WHERE id = 'm_1'`).Scan(&model).Error; err != nil {
		t.Fatal(err)
	}
	var periods []map[string]any
	if err := json.Unmarshal([]byte(model.PricingPeriods), &periods); err != nil {
		t.Fatal(err)
	}
	if got := jsonNumber(t, periods[0]["input_price_usd_per_1m"]); !equalFloatWithin(got, scaled(0.5)) {
		t.Fatalf("models pricing period input = %v, want %v", got, scaled(0.5))
	}
	if got := jsonNumber(t, periods[0]["output_price_usd_per_1m"]); !equalFloatWithin(got, scaled(2)) {
		t.Fatalf("models pricing period output = %v, want %v", got, scaled(2))
	}
	if got := jsonNumber(t, periods[0]["cache_write_5m_price_usd_per_1m"]); !equalFloatWithin(got, scaled(0.1)) {
		t.Fatalf("models pricing period cache write = %v, want %v", got, scaled(0.1))
	}
	var metadata map[string]any
	if err := json.Unmarshal([]byte(model.Metadata), &metadata); err != nil {
		t.Fatal(err)
	}
	if got := jsonNumberString(t, metadata["audio_price_usd_per_second"]); !equalFloatWithin(got, scaled(0.01)) {
		t.Fatalf("models metadata audio price = %v, want %v", got, scaled(0.01))
	}
	if metadata["note"] != "keep" {
		t.Fatalf("models metadata note changed: %v", metadata["note"])
	}
	var providerModel struct {
		PricingPeriods string
		Metadata       string
	}
	if err := store.db.Raw(`SELECT pricing_periods, metadata FROM provider_models WHERE id = 'pm_1'`).Scan(&providerModel).Error; err != nil {
		t.Fatal(err)
	}
	var providerPeriodList []map[string]any
	if err := json.Unmarshal([]byte(providerModel.PricingPeriods), &providerPeriodList); err != nil {
		t.Fatal(err)
	}
	if got := jsonNumber(t, providerPeriodList[0]["input_price_usd_per_1m"]); !equalFloatWithin(got, scaled(0.5)) {
		t.Fatalf("provider_models pricing period input = %v, want %v", got, scaled(0.5))
	}
	var providerMetadataMap map[string]any
	if err := json.Unmarshal([]byte(providerModel.Metadata), &providerMetadataMap); err != nil {
		t.Fatal(err)
	}
	if got := jsonNumberString(t, providerMetadataMap["text_price_usd"]); !equalFloatWithin(got, scaled(1.25)) {
		t.Fatalf("provider_models metadata text price = %v, want %v", got, scaled(1.25))
	}

	var budgetFields string
	if err := store.db.Raw(`SELECT fields FROM admin_resources WHERE id = 'bud_1'`).Scan(&budgetFields).Error; err != nil {
		t.Fatal(err)
	}
	var budget map[string]any
	if err := json.Unmarshal([]byte(budgetFields), &budget); err != nil {
		t.Fatal(err)
	}
	if got := jsonNumber(t, budget["amount_usd"]); !equalFloatWithin(got, scaled(100)) {
		t.Fatalf("budget amount = %v, want %v", got, scaled(100))
	}
	if got := jsonNumberString(t, budget["threshold_usd"]); !equalFloatWithin(got, scaled(50)) {
		t.Fatalf("budget threshold = %v, want %v", got, scaled(50))
	}
	if budget["name"] != "Keep" {
		t.Fatalf("budget name changed: %v", budget["name"])
	}
	if nested, ok := budget["nested"].(map[string]any); !ok || !equalFloatWithin(jsonNumber(t, nested["amount_usd"]), 100) {
		t.Fatalf("nested budget field changed unexpectedly: %v", budget["nested"])
	}

	checkMeteringPayload := func(id string, verify func(payload map[string]any)) {
		t.Helper()
		var payload string
		if err := store.db.Raw(`SELECT payload FROM metering_entries WHERE id = ?`, id).Scan(&payload).Error; err != nil {
			t.Fatal(err)
		}
		decoded := map[string]any{}
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			t.Fatal(err)
		}
		verify(decoded)
	}
	checkMeteringPayload("card_tenant", func(payload map[string]any) {
		if payload["currency"] != "CNY" {
			t.Fatalf("tenant card currency = %v, want CNY", payload["currency"])
		}
		rates := payload["rates"].(map[string]any)
		if got := jsonNumberString(t, rates["input"]); !equalFloatWithin(got, scaled(0.4)) {
			t.Fatalf("tenant card input rate = %v, want %v", got, scaled(0.4))
		}
		if got := jsonNumberString(t, rates["output"]); !equalFloatWithin(got, scaled(1.6)) {
			t.Fatalf("tenant card output rate = %v, want %v", got, scaled(1.6))
		}
		if rates["cache_read"] != "" {
			t.Fatalf("tenant card empty rate changed: %v", rates["cache_read"])
		}
		period := payload["periods"].([]any)[0].(map[string]any)
		if got := jsonNumberString(t, period["rates"].(map[string]any)["input"]); !equalFloatWithin(got, scaled(0.5)) {
			t.Fatalf("tenant card period rate = %v, want %v", got, scaled(0.5))
		}
		if got := jsonNumber(t, period["input_price_usd_per_1m"]); !equalFloatWithin(got, scaled(0.2)) {
			t.Fatalf("tenant card period input price = %v, want %v", got, scaled(0.2))
		}
	})
	checkMeteringPayload("card_provider", func(payload map[string]any) {
		if payload["currency"] != "USD" {
			t.Fatalf("provider card currency changed: %v", payload["currency"])
		}
		if got := jsonNumberString(t, payload["rates"].(map[string]any)["input"]); !equalFloatWithin(got, 0.4) {
			t.Fatalf("provider card rate changed: %v", got)
		}
	})
	checkMeteringPayload("fx_eur", func(payload map[string]any) {
		if got := jsonNumberString(t, payload["rate"]); !equalFloatWithin(got, scaled(1.1)) {
			t.Fatalf("EUR exchange rate = %v, want %v", got, scaled(1.1))
		}
	})
	checkMeteringPayload("legacy_snapshot", func(payload map[string]any) {
		price := payload["price"].(map[string]any)
		if price["currency"] != "USD" {
			t.Fatalf("legacy snapshot currency changed: %v", price["currency"])
		}
		if got := jsonNumberString(t, price["rates"].(map[string]any)["input"]); !equalFloatWithin(got, 0.4) {
			t.Fatalf("legacy snapshot rate changed: %v", got)
		}
	})
}

func jsonNumber(t *testing.T, value any) float64 {
	t.Helper()
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case string:
		parsed, err := strconv.ParseFloat(typed, 64)
		if err != nil {
			t.Fatalf("parse JSON number %q: %v", typed, err)
		}
		return parsed
	default:
		t.Fatalf("unexpected JSON value %v (%T)", value, value)
		return 0
	}
}

func jsonNumberString(t *testing.T, value any) float64 {
	t.Helper()
	text, ok := value.(string)
	if !ok {
		t.Fatalf("unexpected JSON string %v (%T)", value, value)
	}
	parsed, err := strconv.ParseFloat(text, 64)
	if err != nil {
		t.Fatalf("parse JSON number string %q: %v", text, err)
	}
	return parsed
}

func equalFloatWithin(got, want float64) bool {
	difference := got - want
	if difference < 0 {
		difference = -difference
	}
	return difference < 1e-9
}
