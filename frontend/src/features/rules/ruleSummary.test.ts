import { describe, expect, it } from "vitest";
import type { TFunction } from "i18next";

import { i18n, loadLanguageResources } from "../../i18n";
import type { RuleSpec } from "../../types";
import { formatRuleSummary, formatRuleSummaryTooltip } from "./ruleSummary";

async function tFor(language: "zh-CN" | "en-US"): Promise<TFunction> {
  await loadLanguageResources(language);
  await i18n.changeLanguage(language);
  return i18n.getFixedT(language);
}

function rule(type: string, config: Record<string, unknown>): RuleSpec {
  return { type, enabled: true, config };
}

describe("ruleSummary", () => {
  it("formats all 8 rule types across core branches and incomplete states", async () => {
    const tZh = await tFor("zh-CN");

    expect(formatRuleSummary(rule("padding", { mode: "number", length: 4 }), tZh)).toEqual({
      text: "数字补零至 4 位（忽略扩展名）",
      truncated: false,
      status: "ready",
    });
    expect(
      formatRuleSummary(
        rule("padding", { mode: "text", length: 6, fill_character: "0", side: "right", ignore_extension: false }),
        tZh,
      ).text,
    ).toBe('从右侧用 "0" 填充至 6 个字符（含扩展名）');
    expect(formatRuleSummary(rule("padding", { mode: "text", length: 6, fill_character: "" }), tZh).status).toBe(
      "incomplete",
    );

    expect(
      formatRuleSummary(
        rule("replace", {
          search: "IMG",
          replacement: "Photo",
          occurrence: "all",
          case_sensitive: true,
          whole_word: false,
          ignore_extension: true,
        }),
        tZh,
      ).text,
    ).toBe('将全部 "IMG" 替换为 "Photo"（区分大小写、忽略扩展名）');
    expect(
      formatRuleSummary(
        rule("replace", {
          search: "draft",
          replacement: "",
          occurrence: "first",
          case_sensitive: false,
          whole_word: true,
          ignore_extension: false,
        }),
        tZh,
      ).text,
    ).toBe('将首个 "draft" 替换为空（不区分大小写、仅全字匹配、含扩展名）');
    expect(formatRuleSummary(rule("replace", { search: "", replacement: "x" }), tZh).status).toBe("incomplete");

    expect(formatRuleSummary(rule("remove", { search: "_copy", occurrence: "last" }), tZh).text).toBe(
      '移除末个 "_copy"（区分大小写、忽略扩展名）',
    );
    expect(formatRuleSummary(rule("remove", { search: "" }), tZh).status).toBe("incomplete");

    expect(formatRuleSummary(rule("insert", { text: "2026_", position: "prefix" }), tZh).text).toBe(
      '在前缀插入 "2026_"',
    );
    expect(
      formatRuleSummary(rule("insert", { text: "-", position: "index", index: 2, from_right: true }), tZh).text,
    ).toBe('在从右第 2 位插入 "-"');
    expect(
      formatRuleSummary(rule("insert", { text: "pre_", position: "before_text", anchor: "final" }), tZh).text,
    ).toBe('在 "final" 之前插入 "pre_"');
    expect(formatRuleSummary(rule("insert", { text: "ok", position: "before_text", anchor: "" }), tZh).status).toBe(
      "incomplete",
    );

    expect(formatRuleSummary(rule("delete", { delete_current_name: true, ignore_extension: false }), tZh).text).toBe(
      "删除当前名称（含扩展名）",
    );
    expect(
      formatRuleSummary(
        rule("delete", {
          from_mode: "delimiter",
          from_delimiter: "[",
          until_mode: "delimiter",
          until_delimiter: "]",
          keep_delimiters: true,
          ignore_extension: true,
        }),
        tZh,
      ).text,
    ).toBe('从分隔符 "["起删除直到分隔符 "]"（保留分隔符、忽略扩展名）');
    expect(
      formatRuleSummary(rule("delete", { from_mode: "delimiter", from_delimiter: "", until_mode: "end" }), tZh).status,
    ).toBe("incomplete");

    // extension_case override replaces skip/include extension instead of repeating it.
    expect(
      formatRuleSummary(
        rule("case", {
          mode: "capitalize_words",
          fragments: "PDF, iOS",
          preserve_case: true,
          ignore_extension: true,
          extension_case: "upper",
        }),
        tZh,
      ).text,
    ).toBe('每个单词首字母大写（保留其余大小写、固定词语 "PDF, iOS"、扩展名始终大写）');
    expect(
      formatRuleSummary(rule("case", { mode: "upper", preserve_case: true, extension_case: "lower" }), tZh).text,
    ).toBe("全部大写（扩展名始终小写）");

    expect(
      formatRuleSummary(
        rule("serialize", {
          numbering_system: "roman",
          start: 2,
          repeat: 3,
          step: 2,
          reset_every: 10,
          pad_length: 4,
          position: "index",
          index: 5,
          from_right: true,
          ignore_extension: false,
        }),
        tZh,
      ).text,
    ).toBe("在第 5 位添加罗马数字编号，起始 2，步长 2（重复 3 次、每 10 个重置、从右到左、含扩展名）");

    expect(
      formatRuleSummary(
        rule("user_input", { text: "\r\n\n  A\r\nB", position: "prefix", ignore_extension: false }),
        tZh,
      ),
    ).toEqual({
      text: '添加为前缀："  A"（含扩展名）',
      truncated: false,
      status: "ready",
    });
    expect(formatRuleSummary(rule("user_input", { text: "\n\r\n\n", position: "replace" }), tZh).status).toBe(
      "incomplete",
    );
  });

  it("formats localized English modifiers and punctuation", async () => {
    const tEn = await tFor("en-US");

    expect(
      formatRuleSummary(
        rule("replace", {
          search: "IMG",
          replacement: "Photo",
          occurrence: "all",
          case_sensitive: true,
          whole_word: true,
          ignore_extension: true,
        }),
        tEn,
      ).text,
    ).toBe('Replace all "IMG" with "Photo" (case-sensitive, whole words only, skip extension)');
    expect(formatRuleSummary(rule("padding", { mode: "number", length: 3, ignore_extension: false }), tEn).text).toBe(
      "Pad numbers with zeros to length 3 (include extension)",
    );
  });

  it("treats spaces as valid values and falls back missing optional fields to defaults", async () => {
    const tZh = await tFor("zh-CN");

    expect(formatRuleSummary(rule("padding", { mode: "text", fill_character: " " }), tZh)).toEqual({
      text: '从左侧用 " " 填充至 3 个字符（忽略扩展名）',
      truncated: false,
      status: "ready",
    });
    expect(formatRuleSummary(rule("replace", { search: "   ", replacement: "_" }), tZh).text).toBe(
      '将全部 "   " 替换为 "_"（区分大小写、忽略扩展名）',
    );
    expect(formatRuleSummary(rule("insert", { text: " " }), tZh).text).toBe('在前缀插入 " "');
  });

  it("degrades invalid parameter values without throwing", async () => {
    const tZh = await tFor("zh-CN");
    const invalidCases: RuleSpec[] = [
      rule("padding", { mode: "number", length: Number.NaN }),
      rule("serialize", { numbering_system: "roman", start: 4000 }),
      rule("user_input", { text: "a", position: "invalid" }),
    ];

    for (const spec of invalidCases) {
      expect(formatRuleSummary(spec, tZh)).toEqual({
        text: "参数无效，请编辑检查",
        truncated: false,
        status: "invalid",
      });
    }
  });

  it("normalizes control whitespace and truncates long values and emojis safely", async () => {
    const tZh = await tFor("zh-CN");

    expect(formatRuleSummary(rule("insert", { text: "a\r\nb\tc", position: "prefix" }), tZh).text).toBe(
      '在前缀插入 "a b c"',
    );

    const emojiSummary = formatRuleSummary(rule("insert", { text: "🎉".repeat(50), position: "prefix" }), tZh);
    expect(emojiSummary).toEqual({
      text: `在前缀插入 "${"🎉".repeat(40)}…"`,
      truncated: true,
      status: "ready",
    });

    const hugeUserInput = rule("user_input", { text: `\n${"a".repeat(1000)}\nsecond_line`, position: "replace" });
    const cardSummary = formatRuleSummary(hugeUserInput, tZh);
    const tooltipText = formatRuleSummaryTooltip(hugeUserInput, tZh);
    expect(cardSummary.truncated).toBe(true);
    expect(cardSummary.text.length).toBeLessThan(tooltipText.length);
    expect(tooltipText.length).toBeLessThanOrEqual(481);
  });

  it("handles unknown rule types with dictionary fallback or unsupported status", async () => {
    const tZh = await tFor("zh-CN");

    expect(formatRuleSummary(rule("opaque_rule", { foo: "bar" }), tZh)).toEqual({
      text: "当前版本不支持此规则",
      truncated: false,
      status: "unsupported",
    });

    const customT = ((key: string) =>
      key === "rules:types.custom_future.description" ? "Custom future rule description" : "") as unknown as TFunction;
    expect(formatRuleSummary(rule("custom_future", {}), customT)).toEqual({
      text: "Custom future rule description",
      truncated: false,
      status: "ready",
    });
  });
});
