import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";

const sourceURL = new URL("../src/i18n/index.ts", import.meta.url);
const require = createRequire(sourceURL);
const code = ts.transpileModule(readFileSync(sourceURL, "utf8"), {
  compilerOptions: { module: ts.ModuleKind.CommonJS, esModuleInterop: true },
}).outputText;

function load({ saved = null, languages = ["en-US"], language = "en-US", blocked = false, server = false } = {}) {
  const writes = [];
  let reloads = 0;
  const context = { exports: {}, require };
  if (!server) {
    context.document = { documentElement: { lang: "en" } };
    context.window = {
      localStorage: {
        getItem(key) {
          assert.equal(key, "phalanx.locale");
          if (blocked) throw new Error("Storage blocked");
          return saved;
        },
        setItem(key, value) {
          if (blocked) throw new Error("Storage blocked");
          writes.push([key, value]);
        },
      },
      navigator: { languages, language },
      location: { reload: () => { reloads++; } },
    };
  }
  vm.runInNewContext(code, context, { filename: "i18n/index.js" });
  return { api: context.exports, document: context.document, writes, reloads: () => reloads };
}

test("app is English-only: source text is used verbatim and unknown keys fall back", () => {
  const { api, document } = load({ server: true });
  assert.equal(api.locale, "en");
  assert.equal(api.intlLocale, "en-US");
  assert.equal(api.t("Language"), "Language");
  assert.equal(api.t("Unknown {value}", { value: 3 }), "Unknown 3");
  // Server render (no document) does not throw; browser render sets lang="en".
  assert.equal(load().document.documentElement.lang, "en");
  assert.equal(document, undefined);
});

test("placeholders substitute, missing vars stay literal, prototype keys are safe", () => {
  const { api } = load();
  assert.equal(api.t("{count} tasks", { count: 3 }), "3 tasks");
  assert.equal(api.t("Task #{id}"), "Task #{id}");
  assert.equal(api.t("{count} tasks", Object.create({ count: 3 })), "{count} tasks");
  assert.equal(api.t("constructor"), "constructor");
  assert.equal(api.t("toString"), "toString");
  assert.equal(api.t("__proto__"), "__proto__");
});

test("locale stays English regardless of saved or browser preference", () => {
  assert.equal(load({ saved: "zh-CN", languages: ["zh-CN"] }).api.locale, "en");
  assert.equal(load({ saved: "invalid", languages: ["fr-FR"] }).api.locale, "en");
  assert.equal(load({ blocked: true, languages: ["fr-FR"] }).api.locale, "en");
  assert.equal(load({ languages: null, language: "fr-FR" }).api.locale, "en");
});

test("only English is offered and setLocale is a no-op", () => {
  const state = load();
  assert.equal(state.api.LOCALES.length, 1);
  assert.equal(state.api.LOCALES[0].code, "en");
  assert.equal(state.api.LOCALES[0].label, "English");
  state.api.setLocale("en");
  assert.deepEqual(state.writes, []);
  assert.equal(state.reloads(), 0);
});
