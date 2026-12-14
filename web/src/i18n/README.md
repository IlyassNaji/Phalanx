# UI text

English source text is the key. `t(key, vars)` is shared by React components, module
constants, toasts and non-React helpers; it returns the key as written and substitutes
`{name}` placeholders. The app ships English only, so there is no translation
dictionary: the thin layer stays so `t()` can be used anywhere and so locales can be
re-added later without touching call sites.

The Preferences language control renders `LOCALES`, and hides itself while only one
locale is registered. `intlLocale` ("en-US") is used for date/number formatting, and
the HTML `lang` attribute is set to the locale.

To add a locale, add `locales/<code>.json`, register it in `Locale`, `LOCALES`,
`DICTIONARIES` and `INTL_LOCALES` in `index.ts`, and restore the saved-preference
detection (`phalanx.locale`) plus page reload in `setLocale`. Keep keys, `{name}`
placeholders, HTML formatting tags, Go template actions and literal command/API
examples intact in any translation.

Run `npm run test:i18n` and `npm run build:static` from `web/`. The checker scans
literal `t()` call sites and validates every registered dictionary's keys and
placeholders; with no dictionary it confirms the English-only setup. Runtime tests
exercise placeholder substitution, prototype-safe lookups and the English-only locale.
