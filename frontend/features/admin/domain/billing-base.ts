import type { AppData } from "../core/types";
import { activeBillingCurrency, activeBillingUSDExchangeRate, languageLocale, setActiveBillingSettings } from "../i18n/runtime";

export function billingCurrencyCode(): string {
  return activeBillingCurrency;
}

export function billingUSDExchangeRate(): string {
  return activeBillingUSDExchangeRate;
}

export function billingCurrencySettingsFromData(data: Pick<AppData, "billing_currency" | "usd_exchange_rate" | "resources">): boolean {
  if (typeof data.billing_currency === "string" && data.billing_currency.trim()) {
    setActiveBillingSettings(data.billing_currency, data.usd_exchange_rate);
    return true;
  }
  const settings = data.resources?.settings?.find((item) => item.id === "cfg_gateway") ?? data.resources?.settings?.[0];
  const fields = settings?.fields as { billing_currency?: unknown; usd_exchange_rate?: unknown } | undefined;
  if (typeof fields?.billing_currency === "string" && fields.billing_currency.trim()) {
    setActiveBillingSettings(fields.billing_currency, fields.usd_exchange_rate);
    return true;
  }
  return false;
}

export function billingMoneySymbol(currency = activeBillingCurrency): string {
  try {
    return new Intl.NumberFormat("en", { style: "currency", currency, currencyDisplay: "narrowSymbol" })
      .formatToParts(0)
      .find((part) => part.type === "currency")?.value ?? currency;
  } catch {
    return currency;
  }
}

export function formatBillingCurrency(value: number, options: Intl.NumberFormatOptions = {}): string {
  const amount = Number.isFinite(value) ? value : 0;
  return new Intl.NumberFormat(languageLocale(), {
    style: "currency",
    currency: activeBillingCurrency,
    currencyDisplay: "narrowSymbol",
    ...options,
  }).format(amount);
}

export function formatBillingNumber(value: number): string {
  return formatBillingCurrency(value, { minimumFractionDigits: value >= 1 ? 2 : 6, maximumFractionDigits: value >= 1 ? 2 : 6 });
}
