// UI text layer.
//
// The English source text is the key: t("System logs") returns the string as written,
// substituting {name} placeholders (t("{count} lines", { count: 3 })). The app ships
// English only; this thin layer stays so t() is usable anywhere (components, module
// constants, toasts, non-React helpers) and so locales can be re-added later without
// touching call sites.
//
// To translate the UI into another language, add locales/<code>.json and register it
// in Locale, LOCALES, DICTIONARIES and INTL_LOCALES below, then restore the saved-
// preference detection and reload in setLocale.

export type Locale = "en";

export const DEFAULT_LOCALE: Locale = "en";

export const LOCALES: { code: Locale; label: string }[] = [{ code: "en", label: "English" }];

const DICTIONARIES: Record<Locale, Record<string, string>> = {
  en: {},
};

const INTL_LOCALES: Record<Locale, string> = {
  en: "en-US",
};

export const locale: Locale = DEFAULT_LOCALE;

if (typeof document !== "undefined") document.documentElement.lang = locale;

/** BCP 47 tag for Intl / toLocaleString calls, e.g. date.toLocaleString(intlLocale). */
export const intlLocale = INTL_LOCALES[locale];

const dict = DICTIONARIES[locale];

export type TVars = Record<string, string | number>;

export function t(key: string, vars?: TVars): string {
  const s = Object.prototype.hasOwnProperty.call(dict, key) ? dict[key] : key;
  if (!vars) return s;
  return s.replace(/\{(\w+)\}/g, (m, name: string) =>
    Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : m,
  );
}

export function setLocale(next: Locale) {
  // English-only: the sole locale is always the current one, so this is a no-op.
  // Re-adding a locale restores the saved-preference storage and page reload here.
  if (next === locale) return;
}
