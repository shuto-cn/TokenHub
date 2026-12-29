package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"tokenhub/backend/internal/dbschema"
)

// billingBaseCurrencyMigration converts every amount that was stored in USD
// into the accounting base currency configured in the global settings. The
// column names keep their historical _usd suffixes, so the conversion is the
// only record of the change for existing rows.
func billingBaseCurrencyMigration() dbschema.Migration {
	return dbschema.Migration{
		Version:          22,
		Name:             "convert-billing-base-currency",
		Go:               convertBillingBaseCurrency,
		ChecksumOverride: "tokenhub-schema-billing-base-currency-v1",
		StatementBudget:  80,
	}
}

var (
	billingBaseMoneyColumns = map[string][]string{
		"api_keys": {
			"limit_daily_cost_usd",
			"limit_monthly_cost_usd",
		},
		"models": {
			"input_price_usd_per1_m",
			"cache_read_price_usd_per1_m",
			"cache_write_price_usd_per1_m",
			"cache_write5m_price_usd_per1_m",
			"cache_write1h_price_usd_per1_m",
			"output_price_usd_per1_m",
			"embedding_price_usd_per1_m",
		},
		"provider_models": {
			"input_price_usd_per1_m",
			"cache_read_price_usd_per1_m",
			"cache_write_price_usd_per1_m",
			"cache_write5m_price_usd_per1_m",
			"cache_write1h_price_usd_per1_m",
			"output_price_usd_per1_m",
		},
		"quota_buckets": {
			"cost_usd",
		},
		"route_attempt_logs": {
			"cost_usd",
		},
		"usage_records": {
			"input_cost_usd",
			"cache_read_cost_usd",
			"cache_write_cost_usd",
			"output_cost_usd",
			"cost_usd",
			"provider_cost_usd",
		},
	}

	// Pricing period price fields stored inside JSON arrays.
	billingBasePeriodPriceFields = []string{
		"input_price_usd_per_1m",
		"output_price_usd_per_1m",
		"cache_read_price_usd_per_1m",
		"cache_write_price_usd_per_1m",
		"cache_write_5m_price_usd_per_1m",
		"cache_write_1h_price_usd_per_1m",
	}

	// Model and provider-model metadata price keys stored as JSON strings.
	billingBaseMetadataPriceKeys = []string{
		"audio_price_usd_per_second",
		"text_price_usd",
		"search_unit_price_usd",
		"cached_input_price_usd_per_1m",
		"cache_read_price_usd_per_1m",
		"cached_read_price_usd_per_1m",
	}

	// Monetary fields stored in admin resource JSON payloads.
	billingBaseResourceMoneyKeys = []string{
		"amount_usd",
		"used_usd",
		"remaining_usd",
		"threshold_usd",
		"monthly_budget_usd",
		"daily_cost_usd",
		"monthly_cost_usd",
		"limit_daily_cost_usd",
		"limit_monthly_cost_usd",
		"cost_usd",
		"estimated_cost_usd",
		"estimated_margin_usd",
		"allocated_cost_usd",
		"provider_cost_usd",
	}
)

func convertBillingBaseCurrency(ctx context.Context, db dbschema.MigrationExecer) error {
	var schema string
	postgres := db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema) == nil
	if postgres {
		return convertBillingBaseCurrencyPostgres(ctx, db)
	}
	return convertBillingBaseCurrencySQLite(ctx, db)
}

func billingBaseMigrationSettings(ctx context.Context, db dbschema.MigrationExecer) (billingSettings, error) {
	var raw sql.NullString
	err := db.QueryRowContext(ctx, `SELECT fields FROM admin_resources WHERE kind = 'settings' AND id = 'cfg_gateway'`).Scan(&raw)
	if err != nil && err != sql.ErrNoRows {
		return billingSettings{}, fmt.Errorf("read billing settings for migration: %w", err)
	}
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return defaultBillingSettings(), nil
	}
	fields := map[string]any{}
	if err := json.Unmarshal([]byte(raw.String), &fields); err != nil {
		return billingSettings{}, fmt.Errorf("decode billing settings for migration: %w", err)
	}
	settings, err := billingSettingsFromFields(fields)
	if err != nil {
		return billingSettings{}, fmt.Errorf("validate billing settings for migration: %w", err)
	}
	return settings, nil
}

func convertBillingBaseCurrencySQLite(ctx context.Context, db dbschema.MigrationExecer) error {
	settings, err := billingBaseMigrationSettings(ctx, db)
	if err != nil {
		return err
	}
	if settings.base() == "USD" {
		return nil
	}
	rate := settings.usdRate()
	floatRate, err := strconv.ParseFloat(rate, 64)
	if err != nil || floatRate <= 0 {
		return fmt.Errorf("invalid billing exchange rate %q for migration", rate)
	}
	for table, columns := range billingBaseMoneyColumns {
		for _, column := range columns {
			statement := fmt.Sprintf(`UPDATE "%s" SET "%s" = ROUND("%s" * ?, 12) WHERE "%s" IS NOT NULL`, table, column, column, column)
			if _, err := db.ExecContext(ctx, statement, floatRate); err != nil {
				return fmt.Errorf("scale sqlite %s.%s: %w", table, column, err)
			}
		}
	}
	for _, table := range []string{"models", "provider_models"} {
		for _, field := range billingBasePeriodPriceFields {
			statement := fmt.Sprintf(`UPDATE "%[1]s" SET "pricing_periods" = (
	SELECT json_group_array(
		CASE WHEN json_type(j.value, '$.%[2]s') IN ('integer', 'real')
			THEN json_set(j.value, '$.%[2]s', ROUND(json_extract(j.value, '$.%[2]s') * ?, 12))
			ELSE j.value END)
	FROM json_each("%[1]s"."pricing_periods") AS j)
WHERE "pricing_periods" IS NOT NULL AND json_valid("pricing_periods") AND json_type("pricing_periods") = 'array'
	AND EXISTS (SELECT 1 FROM json_each("%[1]s"."pricing_periods") AS e WHERE json_type(e.value, '$.%[2]s') IN ('integer', 'real'))`, table, field)
			if _, err := db.ExecContext(ctx, statement, floatRate); err != nil {
				return fmt.Errorf("scale sqlite %s.pricing_periods.%s: %w", table, field, err)
			}
		}
		for _, key := range billingBaseMetadataPriceKeys {
			statement := fmt.Sprintf(`UPDATE "%[1]s" SET "metadata" = json_set("metadata", '$.%[2]s',
	CASE json_type("metadata", '$.%[2]s')
		WHEN 'integer' THEN ROUND(json_extract("metadata", '$.%[2]s') * ?, 12)
		WHEN 'real' THEN ROUND(json_extract("metadata", '$.%[2]s') * ?, 12)
		WHEN 'text' THEN CAST(ROUND(CAST(json_extract("metadata", '$.%[2]s') AS REAL) * ?, 12) AS TEXT)
		ELSE json_extract("metadata", '$.%[2]s') END)
WHERE "metadata" IS NOT NULL AND json_valid("metadata")
	AND json_type("metadata", '$.%[2]s') IN ('integer', 'real', 'text')
	AND (json_type("metadata", '$.%[2]s') <> 'text' OR TRIM(json_extract("metadata", '$.%[2]s')) <> '')`, table, key)
			if _, err := db.ExecContext(ctx, statement, floatRate, floatRate, floatRate); err != nil {
				return fmt.Errorf("scale sqlite %s.metadata.%s: %w", table, key, err)
			}
		}
	}
	for _, key := range billingBaseResourceMoneyKeys {
		statement := fmt.Sprintf(`UPDATE "admin_resources" SET "fields" = json_set("fields", '$.%[1]s',
	CASE json_type("fields", '$.%[1]s')
		WHEN 'integer' THEN ROUND(json_extract("fields", '$.%[1]s') * ?, 12)
		WHEN 'real' THEN ROUND(json_extract("fields", '$.%[1]s') * ?, 12)
		WHEN 'text' THEN CAST(ROUND(CAST(json_extract("fields", '$.%[1]s') AS REAL) * ?, 12) AS TEXT)
		ELSE json_extract("fields", '$.%[1]s') END)
WHERE "fields" IS NOT NULL AND json_valid("fields")
	AND json_type("fields", '$.%[1]s') IN ('integer', 'real', 'text')
	AND (json_type("fields", '$.%[1]s') <> 'text' OR TRIM(json_extract("fields", '$.%[1]s')) <> '')`, key)
		if _, err := db.ExecContext(ctx, statement, floatRate, floatRate, floatRate); err != nil {
			return fmt.Errorf("scale sqlite admin_resources.fields.%s: %w", key, err)
		}
	}
	return convertBillingBaseMeteringSQLite(ctx, db, settings, floatRate)
}

func convertBillingBaseMeteringSQLite(ctx context.Context, db dbschema.MigrationExecer, settings billingSettings, rate float64) error {
	statements := []struct {
		sql  string
		args []any
	}{
		{
			sql: `UPDATE "metering_entries" SET "payload" = json_set("payload", '$.rates',
	(SELECT json_group_object(e.key, CASE WHEN e.value IS NULL OR e.value = '' THEN e.value ELSE CAST(CAST(e.value AS REAL) * ? AS TEXT) END)
	 FROM json_each("metering_entries"."payload", '$.rates') AS e))
WHERE "kind" = 'rate_card' AND json_valid("payload")
	AND json_extract("payload", '$.kind') = 'tenant'
	AND json_extract("payload", '$.currency') <> ?
	AND json_type("payload", '$.rates') = 'object'`,
			args: []any{rate, settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = json_set("payload", '$.periods',
	(SELECT json_group_array(
		(SELECT json_group_object(e.key, CASE
			WHEN e.key = 'rates' AND e.type = 'object' THEN
				(SELECT json_group_object(r.key, CASE WHEN r.value IS NULL OR r.value = '' THEN r.value ELSE CAST(CAST(r.value AS REAL) * ? AS TEXT) END)
				 FROM json_each(p.value, '$.rates') AS r)
			WHEN e.key IN ('input_price_usd_per_1m', 'output_price_usd_per_1m', 'cache_read_price_usd_per_1m', 'cache_write_price_usd_per_1m', 'cache_write_5m_price_usd_per_1m', 'cache_write_1h_price_usd_per_1m')
				AND e.type IN ('integer', 'real') THEN e.value * ?
			ELSE e.value END)
		 FROM json_each(p.value) AS e))
	 FROM json_each("metering_entries"."payload", '$.periods') AS p))
WHERE "kind" = 'rate_card' AND json_valid("payload")
	AND json_extract("payload", '$.kind') = 'tenant'
	AND json_extract("payload", '$.currency') <> ?
	AND json_type("payload", '$.periods') = 'array'`,
			args: []any{rate, rate, settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = json_set("payload", '$.currency', ?)
WHERE "kind" = 'rate_card' AND json_valid("payload")
	AND json_extract("payload", '$.kind') = 'tenant'
	AND json_extract("payload", '$.currency') <> ?`,
			args: []any{settings.base(), settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = json_set("payload", '$.rate', CAST(CAST(json_extract("payload", '$.rate') AS REAL) * ? AS TEXT))
WHERE "kind" = 'exchange_rate' AND json_valid("payload")
	AND json_type("payload", '$.rate') IN ('integer', 'real', 'text')
	AND TRIM(COALESCE(json_extract("payload", '$.rate'), '')) <> ''
	AND json_extract("payload", '$.currency') <> ?`,
			args: []any{rate, settings.base()},
		},
	}
	for _, item := range statements {
		if _, err := db.ExecContext(ctx, item.sql, item.args...); err != nil {
			return fmt.Errorf("scale sqlite metering entries: %w", err)
		}
	}
	return nil
}

func convertBillingBaseCurrencyPostgres(ctx context.Context, db dbschema.MigrationExecer) error {
	settings, err := billingBaseMigrationSettings(ctx, db)
	if err != nil {
		return err
	}
	if settings.base() == "USD" {
		return nil
	}
	rate := settings.usdRate()
	for table, columns := range billingBaseMoneyColumns {
		for _, column := range columns {
			statement := fmt.Sprintf(`UPDATE "%s" SET "%s" = "%s" * $1::numeric WHERE "%s" IS NOT NULL`, table, column, column, column)
			if _, err := db.ExecContext(ctx, statement, rate); err != nil {
				return fmt.Errorf("scale postgres %s.%s: %w", table, column, err)
			}
		}
	}
	for _, table := range []string{"models", "provider_models"} {
		for _, field := range billingBasePeriodPriceFields {
			statement := fmt.Sprintf(`UPDATE "%[1]s" SET "pricing_periods" = (
	SELECT jsonb_agg(
		CASE WHEN jsonb_typeof(p.value -> '%[2]s') = 'number'
			THEN jsonb_set(p.value, '{%[2]s}', to_jsonb(trim_scale((p.value ->> '%[2]s')::numeric * $1::numeric)))
			ELSE p.value END ORDER BY p.ord)
	FROM jsonb_array_elements("%[1]s"."pricing_periods"::jsonb) WITH ORDINALITY AS p(value, ord)
)::text
WHERE "pricing_periods" IS NOT NULL AND "pricing_periods" <> '' AND jsonb_typeof("pricing_periods"::jsonb) = 'array'
	AND EXISTS (SELECT 1 FROM jsonb_array_elements("pricing_periods"::jsonb) AS e WHERE jsonb_typeof(e.value -> '%[2]s') = 'number')`, table, field)
			if _, err := db.ExecContext(ctx, statement, rate); err != nil {
				return fmt.Errorf("scale postgres %s.pricing_periods.%s: %w", table, field, err)
			}
		}
		for _, key := range billingBaseMetadataPriceKeys {
			statement := fmt.Sprintf(`UPDATE "%[1]s" SET "metadata" = jsonb_set("metadata"::jsonb, '{%[2]s}',
	CASE jsonb_typeof("metadata"::jsonb -> '%[2]s')
		WHEN 'number' THEN to_jsonb(trim_scale(("metadata"::jsonb ->> '%[2]s')::numeric * $1::numeric))
		WHEN 'string' THEN to_jsonb(trim_scale((("metadata"::jsonb ->> '%[2]s')::numeric * $1::numeric))::text)
		ELSE "metadata"::jsonb -> '%[2]s' END)::text
WHERE "metadata" IS NOT NULL AND "metadata" <> ''
	AND jsonb_typeof("metadata"::jsonb -> '%[2]s') IN ('number', 'string')
	AND ("metadata"::jsonb ->> '%[2]s') <> ''`, table, key)
			if _, err := db.ExecContext(ctx, statement, rate); err != nil {
				return fmt.Errorf("scale postgres %s.metadata.%s: %w", table, key, err)
			}
		}
	}
	for _, key := range billingBaseResourceMoneyKeys {
		statement := fmt.Sprintf(`UPDATE "admin_resources" SET "fields" = jsonb_set("fields"::jsonb, '{%[1]s}',
	CASE jsonb_typeof("fields"::jsonb -> '%[1]s')
		WHEN 'number' THEN to_jsonb(trim_scale(("fields"::jsonb ->> '%[1]s')::numeric * $1::numeric))
		WHEN 'string' THEN to_jsonb(trim_scale(("fields"::jsonb ->> '%[1]s')::numeric * $1::numeric)::text)
		ELSE "fields"::jsonb -> '%[1]s' END)::text
WHERE "fields" IS NOT NULL AND "fields" <> ''
	AND jsonb_typeof("fields"::jsonb -> '%[1]s') IN ('number', 'string')
	AND ("fields"::jsonb ->> '%[1]s') <> ''`, key)
		if _, err := db.ExecContext(ctx, statement, rate); err != nil {
			return fmt.Errorf("scale postgres admin_resources.fields.%s: %w", key, err)
		}
	}
	return convertBillingBaseMeteringPostgres(ctx, db, settings, rate)
}

func convertBillingBaseMeteringPostgres(ctx context.Context, db dbschema.MigrationExecer, settings billingSettings, rate string) error {
	statements := []struct {
		sql  string
		args []any
	}{
		{
			sql: `UPDATE "metering_entries" SET "payload" = jsonb_set("payload"::jsonb, '{rates}',
	COALESCE((SELECT jsonb_object_agg(r.key, CASE WHEN r.value = '' THEN r.value ELSE trim_scale((r.value)::numeric * $1::numeric)::text END)
		FROM jsonb_each_text("payload"::jsonb -> 'rates') AS r), '{}'::jsonb))::text
WHERE "kind" = 'rate_card' AND "payload"::jsonb ->> 'kind' = 'tenant'
	AND "payload"::jsonb ->> 'currency' <> $2
	AND jsonb_typeof("payload"::jsonb -> 'rates') = 'object'`,
			args: []any{rate, settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = jsonb_set("payload"::jsonb, '{periods}',
	COALESCE((SELECT jsonb_agg(
		(SELECT jsonb_object_agg(e.key, CASE
			WHEN e.key = 'rates' AND jsonb_typeof(e.value) = 'object' THEN
				(SELECT jsonb_object_agg(r.key, CASE WHEN r.value = '' THEN r.value ELSE trim_scale((r.value)::numeric * $1::numeric)::text END)
				 FROM jsonb_each_text(e.value) AS r)
			WHEN e.key IN ('input_price_usd_per_1m', 'output_price_usd_per_1m', 'cache_read_price_usd_per_1m', 'cache_write_price_usd_per_1m', 'cache_write_5m_price_usd_per_1m', 'cache_write_1h_price_usd_per_1m')
				AND jsonb_typeof(e.value) = 'number' THEN to_jsonb(trim_scale((e.value)::text::numeric * $1::numeric))
			ELSE e.value END)
		 FROM jsonb_each(p.value) AS e) ORDER BY p.ord)
		FROM jsonb_array_elements("payload"::jsonb -> 'periods') WITH ORDINALITY AS p(value, ord)), '[]'::jsonb))::text
WHERE "kind" = 'rate_card' AND "payload"::jsonb ->> 'kind' = 'tenant'
	AND "payload"::jsonb ->> 'currency' <> $2
	AND jsonb_typeof("payload"::jsonb -> 'periods') = 'array'`,
			args: []any{rate, settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = jsonb_set("payload"::jsonb, '{currency}', to_jsonb($1::text))::text
WHERE "kind" = 'rate_card' AND "payload"::jsonb ->> 'kind' = 'tenant'
	AND "payload"::jsonb ->> 'currency' <> $1`,
			args: []any{settings.base()},
		},
		{
			sql: `UPDATE "metering_entries" SET "payload" = jsonb_set("payload"::jsonb, '{rate}',
	to_jsonb(trim_scale(("payload"::jsonb ->> 'rate')::numeric * $1::numeric)::text))::text
WHERE "kind" = 'exchange_rate'
	AND jsonb_typeof("payload"::jsonb -> 'rate') IN ('number', 'string')
	AND COALESCE("payload"::jsonb ->> 'rate', '') <> ''
	AND "payload"::jsonb ->> 'currency' <> $2`,
			args: []any{rate, settings.base()},
		},
	}
	for _, item := range statements {
		if _, err := db.ExecContext(ctx, item.sql, item.args...); err != nil {
			return fmt.Errorf("scale postgres metering entries: %w", err)
		}
	}
	return nil
}
