import { billingCurrencyCode, billingUSDExchangeRate } from "./billing-base";

export const statementCurrencies = ["USD", "CNY", "JPY", "RUB"] as const;
export type StatementCurrency = string;
export type StatementCurrencyPreferences = { currency: StatementCurrency; rates: Partial<Record<StatementCurrency, string>> };
export const statementCurrencyStorageKey = "tokenhub.billing-statement-currency.v1";

export function statementCurrencyOptions(): StatementCurrency[] {
  const base = billingCurrencyCode();
  const options: StatementCurrency[] = [...statementCurrencies];
  return options.includes(base) ? options : [base, ...options];
}

export function defaultStatementExchangeRate(currency: StatementCurrency): string {
  if (currency === "USD") return "1";
  return currency === billingCurrencyCode() ? billingUSDExchangeRate() : "";
}

export function normalizeStatementExchangeRateInput(value: string, locale: string): string {
  const separator = new Intl.NumberFormat(locale).formatToParts(1.1).find(part => part.type === "decimal")?.value;
  return separator && separator !== "." ? value.replaceAll(separator, ".") : value;
}

export function validStatementExchangeRate(value: string): boolean {
  return /^(0|[1-9][0-9]{0,17})(\.[0-9]{1,12})?$/.test(value) && /[1-9]/.test(value);
}

export function readStatementCurrencyPreferences(saved: string | null): StatementCurrencyPreferences {
  const base = billingCurrencyCode();
  const options = statementCurrencyOptions();
  const defaults: StatementCurrencyPreferences = {
    currency: base,
    rates: base === "USD" ? {} : { [base]: defaultStatementExchangeRate(base) },
  };
  try {
    const value = JSON.parse(saved ?? "null");
    if (!value || typeof value !== "object") return defaults;
    if (!options.includes(value.currency)) return defaults;
    const currency = String(value.currency);
    const rates: StatementCurrencyPreferences["rates"] = {};
    for (const code of options) {
      if (code !== "USD" && typeof value.rates?.[code] === "string" && validStatementExchangeRate(value.rates[code])) rates[code] = value.rates[code];
    }
    return { currency, rates };
  } catch { return defaults; }
}
