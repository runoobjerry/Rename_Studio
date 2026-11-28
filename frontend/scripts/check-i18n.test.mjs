import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { checkLocales, checkProject, namespaces, scanSource } from "./check-i18n.mjs";

let root;
const write = (path, value) => {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, typeof value === "string" ? value : JSON.stringify(value));
};
const localeRoot = () => join(root, "frontend/src/locales");
const dictionary = (code, ns, value) => write(join(localeRoot(), code, `${ns}.json`), value);
function language(code) {
  dictionary(code, "meta", { code, name: code });
  for (const ns of namespaces) dictionary(code, ns, { message: "{{count}} items" });
}
beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "rename-studio-i18n-"));
  language("en-US");
  language("zh-CN");
});
afterEach(() => rmSync(root, { recursive: true, force: true }));

describe("translation validation", () => {
  it("accepts partial community languages and lists missing keys", () => {
    language("fr-FR");
    for (const ns of namespaces) dictionary("fr-FR", ns, {});
    dictionary("fr-FR", "common", { message: "{{count}} éléments" });
    const result = checkLocales(localeRoot());
    expect(result.errors).toEqual([]);
    expect(result.warnings).toHaveLength(1);
    expect(result.warnings[0]).toContain(`fr-FR: ${namespaces.length - 1} missing keys`);
    expect(result.warnings[0]).toContain("settings:message");
    expect(result.warnings[0]).not.toContain("common:message");
  });

  it.each([
    ["invalid JSON", "common", '{"message":}', /JSON/],
    ["duplicate properties", "common", '{"message":"first","message":"second"}', /duplicate JSON key/],
    ["escaped duplicate properties", "common", '{"message":"first","\\u006dessage":"second"}', /duplicate JSON key/],
    ["wrong code", "meta", { code: "en-US", name: "Chinese" }, /duplicate language code/],
    ["invalid code", "meta", { code: "zh_CN", name: "Chinese" }, /canonical BCP 47/],
    ["missing name", "meta", { code: "zh-CN", name: " " }, /non-empty name/],
    ["null metadata", "meta", "null", /canonical BCP 47/],
    ["incompatible leaf", "common", { message: { nested: "text" } }, /incompatible structure/],
    ["empty incompatible branch", "common", { message: {} }, /incompatible structure/],
    ["non-string leaf", "common", { message: 123 }, /non-empty string/],
    ["unknown key", "common", { message: "{{count}}", other: "text" }, /unknown key/],
    ["wrong placeholder", "common", { message: "{{total}} items" }, /placeholders differ/],
    ["malformed placeholder", "common", { message: "{{count} items" }, /malformed interpolation/],
    ["Chinese missing key", "common", {}, /zh-CN: 1 missing keys/],
  ])("rejects %s", (_name, ns, value, error) => {
    dictionary("zh-CN", ns, value);
    expect(checkLocales(localeRoot()).errors.join("\n")).toMatch(error);
  });

  it("requires every namespace even for a partial language", () => {
    language("fr-FR");
    rmSync(join(localeRoot(), "fr-FR/files.json"));
    expect(checkLocales(localeRoot()).errors.join("\n")).toContain(join("fr-FR", "files.json"));
  });

  it("rejects invalid and noncanonical directory identifiers", () => {
    for (const code of ["auto", "en-us", "xx_YY"]) language(code);
    expect(checkLocales(localeRoot()).errors.filter((error) => error.includes("canonical BCP 47"))).toHaveLength(3);
  });

  it("checks placeholders in the English source as well", () => {
    dictionary("en-US", "common", { message: "{{count}" });
    expect(checkLocales(localeRoot()).errors.join("\n")).toContain("en-US/common:message: malformed interpolation");
  });

});

describe("code and registered metadata coverage", () => {
  const rulesFile = () => join(root, "backend/internal/rules/builtin.json");

  it("finds calls, conditional keys, notifications, phases and errors, and reports dynamic expressions", () => {
    const scan = scanSource(`const { t } = useTranslation("settings");
      t("title"); t(flag ? "common:save" : "common:cancel"); t(["files:title", "common:close"]);
      const notice = { key: "files:notifications.refreshed" }; const url = "about:blank";
      const codeKeys = new Map([["DEMO_ERROR", "errors:operationUnavailable"]]);
      const phaseLabels = { renaming: "files:rename.phases.renaming" };
      function Other() { const { t } = useTranslation(); t("loadingPage"); }
      t(variable); t(\`providers:\${type}.name\`);
    `, "Probe.tsx");
    expect(scan.errors).toEqual([]);
    expect([...scan.required]).toEqual(expect.arrayContaining([
      "settings:title", "common:save", "common:cancel", "common:close", "common:loadingPage", "files:title",
      "files:notifications.refreshed", "errors:operationUnavailable", "files:rename.phases.renaming",
    ]));
    expect(scan.required.has("about:blank")).toBe(false);
    expect(scan.dynamic.size).toBe(2);
    expect(scanSource('const ui = <button title="中文">硬编码</button>;', "Probe.tsx").errors).toHaveLength(2);
    expect(scanSource('const ui = <button aria-label="Untranslated">Press me</button>;', "Probe.tsx").errors).toHaveLength(2);
  });

  it("requires translations for registered rule types and provider fields", () => {
    const keys = [
      "rules:types.demo_rule.name", "rules:types.demo_rule.description", "providers:demo_provider.name",
      "providers:demo_provider.accountLabel", "providers:demo_provider.fields.raw_path.label",
    ];
    write(rulesFile(), [{ type: "demo_rule", config_schema: {} }]);
    write(join(root, "backend/internal/provider/builtin.json"), [
      { provider_type: "demo_provider", config_fields: [{ key: "raw_path" }] },
    ]);
    write(join(root, "frontend/src/Probe.tsx"), 't("common:missingRequired");');
    const errors = checkProject(root).errors.join("\n");
    expect(errors).toContain("missing required code/metadata key common:missingRequired");
    for (const key of keys) expect(errors).toContain(`missing required code/metadata key ${key}`);
  });

  it("reports an absent or empty rule definition list", () => {
    expect(checkProject(root).errors.join("\n")).toContain("backend/internal/rules/builtin.json: ENOENT");
    write(rulesFile(), []);
    expect(checkProject(root).errors.join("\n")).toContain("backend/internal/rules/builtin.json: expected a non-empty array");
  });

  it("checks the repository dictionaries and metadata keys together", () => {
    const result = checkProject(resolve(dirname(fileURLToPath(import.meta.url)), "../.."));
    expect(result.errors).toEqual([]);
    expect(result.summary).toContain("dynamic expressions require review");
  });
});
