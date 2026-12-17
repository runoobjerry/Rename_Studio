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
  describe("all 8 rule types in zh-CN and en-US", () => {
    it("formats padding rules", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const numRule = rule("padding", { mode: "number", length: 4 });
      expect(formatRuleSummary(numRule, tZh)).toEqual({
        text: "数字补零至 4 位",
        truncated: false,
        status: "ready",
      });
      expect(formatRuleSummary(numRule, tEn)).toEqual({
        text: "Pad numbers with zeros to length 4",
        truncated: false,
        status: "ready",
      });

      const leftText = rule("padding", { mode: "text", length: 8, fill_character: "_", side: "left" });
      expect(formatRuleSummary(leftText, tZh).text).toBe('从左侧用 "_" 填充至 8 个字符');
      expect(formatRuleSummary(leftText, tEn).text).toBe('Pad text on the left with "_" to length 8');

      const rightText = rule("padding", { mode: "text", length: 6, fill_character: "0", side: "right" });
      expect(formatRuleSummary(rightText, tZh).text).toBe('从右侧用 "0" 填充至 6 个字符');
      expect(formatRuleSummary(rightText, tEn).text).toBe('Pad text on the right with "0" to length 6');

      const missing = rule("padding", { mode: "text", length: 6, fill_character: "", side: "left" });
      expect(formatRuleSummary(missing, tZh)).toEqual({
        text: "未设置填充字符",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(missing, tEn)).toEqual({
        text: "Padding character not set",
        truncated: false,
        status: "incomplete",
      });
    });

    it("formats replace rules", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const basic = rule("replace", {
        search: "IMG",
        replacement: "Photo",
        occurrence: "all",
        case_sensitive: true,
        whole_word: false,
        ignore_extension: true,
      });
      expect(formatRuleSummary(basic, tZh)).toEqual({
        text: '将全部 "IMG" 替换为 "Photo"（区分大小写、忽略扩展名）',
        truncated: false,
        status: "ready",
      });
      expect(formatRuleSummary(basic, tEn)).toEqual({
        text: 'Replace all "IMG" with "Photo" (case-sensitive, skip extension)',
        truncated: false,
        status: "ready",
      });

      const toEmpty = rule("replace", {
        search: "draft",
        replacement: "",
        occurrence: "first",
        case_sensitive: false,
        whole_word: true,
        ignore_extension: false,
      });
      expect(formatRuleSummary(toEmpty, tZh).text).toBe(
        '将首个 "draft" 替换为空（不区分大小写、仅全字匹配、含扩展名）',
      );
      expect(formatRuleSummary(toEmpty, tEn).text).toBe(
        'Replace first "draft" with empty (case-insensitive, whole words only, include extension)',
      );

      const missing = rule("replace", { search: "", replacement: "x" });
      expect(formatRuleSummary(missing, tZh)).toEqual({
        text: "未设置查找内容",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(missing, tEn)).toEqual({
        text: "Find text not set",
        truncated: false,
        status: "incomplete",
      });
    });

    it("formats remove rules", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const basic = rule("remove", {
        search: "_copy",
        occurrence: "last",
        case_sensitive: true,
        whole_word: false,
        ignore_extension: true,
      });
      expect(formatRuleSummary(basic, tZh).text).toBe('移除末个 "_copy"（区分大小写、忽略扩展名）');
      expect(formatRuleSummary(basic, tEn).text).toBe('Remove last "_copy" (case-sensitive, skip extension)');

      const missing = rule("remove", { search: "" });
      expect(formatRuleSummary(missing, tZh)).toEqual({
        text: "未设置移除内容",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(missing, tEn)).toEqual({
        text: "Remove text not set",
        truncated: false,
        status: "incomplete",
      });
    });

    it("formats insert rules across all positions", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      expect(formatRuleSummary(rule("insert", { text: "2026_", position: "prefix" }), tZh).text).toBe(
        '在前缀插入 "2026_"',
      );
      expect(formatRuleSummary(rule("insert", { text: "2026_", position: "prefix" }), tEn).text).toBe(
        'Insert "2026_" as prefix',
      );

      expect(formatRuleSummary(rule("insert", { text: "_v2", position: "suffix" }), tZh).text).toBe(
        '在后缀插入 "_v2"',
      );
      expect(formatRuleSummary(rule("insert", { text: "_v2", position: "suffix" }), tEn).text).toBe(
        'Insert "_v2" as suffix',
      );

      expect(
        formatRuleSummary(rule("insert", { text: "-", position: "index", index: 3, from_right: false }), tZh).text,
      ).toBe('在第 3 位插入 "-"');
      expect(
        formatRuleSummary(rule("insert", { text: "-", position: "index", index: 3, from_right: false }), tEn).text,
      ).toBe('Insert "-" at position 3');

      expect(
        formatRuleSummary(rule("insert", { text: "-", position: "index", index: 2, from_right: true }), tZh).text,
      ).toBe('在从右第 2 位插入 "-"');
      expect(
        formatRuleSummary(rule("insert", { text: "-", position: "index", index: 2, from_right: true }), tEn).text,
      ).toBe('Insert "-" at position 2 from right');

      expect(
        formatRuleSummary(rule("insert", { text: "pre_", position: "before_text", anchor: "final" }), tZh).text,
      ).toBe('在 "final" 之前插入 "pre_"');
      expect(
        formatRuleSummary(rule("insert", { text: "pre_", position: "before_text", anchor: "final" }), tEn).text,
      ).toBe('Insert "pre_" before "final"');

      expect(
        formatRuleSummary(rule("insert", { text: "_post", position: "after_text", anchor: "final" }), tZh).text,
      ).toBe('在 "final" 之后插入 "_post"');
      expect(
        formatRuleSummary(rule("insert", { text: "_post", position: "after_text", anchor: "final" }), tEn).text,
      ).toBe('Insert "_post" after "final"');

      expect(formatRuleSummary(rule("insert", { text: "", position: "prefix" }), tZh)).toEqual({
        text: "未设置插入内容",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(rule("insert", { text: "", position: "prefix" }), tEn)).toEqual({
        text: "Insert text not set",
        truncated: false,
        status: "incomplete",
      });

      expect(formatRuleSummary(rule("insert", { text: "ok", position: "before_text", anchor: "" }), tZh)).toEqual({
        text: "未设置指定文本",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(rule("insert", { text: "ok", position: "after_text", anchor: "" }), tEn)).toEqual({
        text: "Specified text not set",
        truncated: false,
        status: "incomplete",
      });
    });

    it("formats delete rules", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const currentName = rule("delete", { delete_current_name: true, ignore_extension: false });
      expect(formatRuleSummary(currentName, tZh).text).toBe("删除当前名称（含扩展名）");
      expect(formatRuleSummary(currentName, tEn).text).toBe("Delete current name (include extension)");

      const countRule = rule("delete", {
        from_mode: "position",
        from_position: 2,
        until_mode: "count",
        until_count: 5,
        ignore_extension: true,
        from_right: true,
        keep_delimiters: false,
      });
      expect(formatRuleSummary(countRule, tZh).text).toBe("从第 2 位起删除 5 个字符（从右到左、忽略扩展名）");
      expect(formatRuleSummary(countRule, tEn).text).toBe(
        "Delete from position 2, count 5 (right to left, skip extension)",
      );

      const untilDelimiter = rule("delete", {
        from_mode: "delimiter",
        from_delimiter: "[",
        until_mode: "delimiter",
        until_delimiter: "]",
        keep_delimiters: true,
        ignore_extension: true,
      });
      expect(formatRuleSummary(untilDelimiter, tZh).text).toBe(
        '从分隔符 "["起删除直到分隔符 "]"（保留分隔符、忽略扩展名）',
      );
      expect(formatRuleSummary(untilDelimiter, tEn).text).toBe(
        'Delete from delimiter "[" until delimiter "]" (keep delimiters, skip extension)',
      );

      const untilEnd = rule("delete", {
        from_mode: "position",
        from_position: 4,
        until_mode: "end",
        ignore_extension: true,
      });
      expect(formatRuleSummary(untilEnd, tZh).text).toBe("从第 4 位起删除直到末尾（忽略扩展名）");
      expect(formatRuleSummary(untilEnd, tEn).text).toBe("Delete from position 4 until end (skip extension)");

      expect(
        formatRuleSummary(rule("delete", { from_mode: "delimiter", from_delimiter: "", until_mode: "end" }), tZh),
      ).toEqual({
        text: "未设置起点分隔符",
        truncated: false,
        status: "incomplete",
      });
      expect(
        formatRuleSummary(rule("delete", { from_mode: "position", until_mode: "delimiter", until_delimiter: "" }), tEn),
      ).toEqual({
        text: "Ending delimiter not set",
        truncated: false,
        status: "incomplete",
      });
    });

    it("formats case rules with extension override rules", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const withUpperExt = rule("case", {
        mode: "capitalize_words",
        fragments: "PDF, iOS",
        preserve_case: true,
        ignore_extension: true,
        extension_case: "upper",
      });
      expect(formatRuleSummary(withUpperExt, tZh).text).toBe(
        '每个单词首字母大写（保留其余大小写、固定词语 "PDF, iOS"、扩展名始终大写）',
      );
      expect(formatRuleSummary(withUpperExt, tEn).text).toBe(
        'Capitalize Each Word (preserve existing case, fixed words "PDF, iOS", extension always uppercase)',
      );

      const withLowerExt = rule("case", {
        mode: "upper",
        preserve_case: true,
        ignore_extension: false,
        extension_case: "lower",
      });
      expect(formatRuleSummary(withLowerExt, tZh).text).toBe("全部大写（扩展名始终小写）");
      expect(formatRuleSummary(withLowerExt, tEn).text).toBe("UPPERCASE (extension always lowercase)");

      const followExt = rule("case", {
        mode: "lower",
        ignore_extension: false,
        extension_case: "none",
      });
      expect(formatRuleSummary(followExt, tZh).text).toBe("全部小写（含扩展名）");
      expect(formatRuleSummary(followExt, tEn).text).toBe("lowercase (include extension)");
    });

    it("formats serialize rules across positions, systems, and modifiers", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const paddedPrefix = rule("serialize", {
        numbering_system: "decimal",
        start: 1,
        repeat: 1,
        step: 1,
        reset_every: null,
        pad_length: 3,
        position: "prefix",
        ignore_extension: true,
      });
      expect(formatRuleSummary(paddedPrefix, tZh).text).toBe(
        "在前缀添加十进制数字编号，起始 1，步长 1（补零至 3 位、忽略扩展名）",
      );
      expect(formatRuleSummary(paddedPrefix, tEn).text).toBe(
        "Prefix decimal sequence from 1, step 1 (pad to 3, skip extension)",
      );

      const indexRoman = rule("serialize", {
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
      });
      expect(formatRuleSummary(indexRoman, tZh).text).toBe(
        "在第 5 位添加罗马数字编号，起始 2，步长 2（重复 3 次、每 10 个重置、从右到左、含扩展名）",
      );
      expect(formatRuleSummary(indexRoman, tEn).text).toBe(
        "Insert Roman sequence at position 5 from 2, step 2 (repeat 3 times, reset every 10, right to left, include extension)",
      );

      const replaceChinese = rule("serialize", {
        numbering_system: "chinese",
        start: 1,
        step: 1,
        position: "replace",
        ignore_extension: true,
      });
      expect(formatRuleSummary(replaceChinese, tZh).text).toBe(
        "用简体中文数字编号替换名称，起始 1，步长 1（忽略扩展名）",
      );
      expect(formatRuleSummary(replaceChinese, tEn).text).toBe(
        "Replace name with Chinese sequence from 1, step 1 (skip extension)",
      );
    });

    it("formats user_input rules using only the first non-empty line", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const multiLine = rule("user_input", {
        text: "\r\n\nreport_01\r\nreport_02\nreport_03",
        position: "replace",
        ignore_extension: true,
      });
      expect(formatRuleSummary(multiLine, tZh)).toEqual({
        text: '替换当前名称："report_01"（忽略扩展名）',
        truncated: false,
        status: "ready",
      });
      expect(formatRuleSummary(multiLine, tEn)).toEqual({
        text: 'Replace current name: "report_01" (skip extension)',
        truncated: false,
        status: "ready",
      });

      const prefixWithLeadingSpaces = rule("user_input", {
        text: "  A\n\nB",
        position: "prefix",
        ignore_extension: false,
      });
      expect(formatRuleSummary(prefixWithLeadingSpaces, tZh).text).toBe('添加为前缀："  A"（含扩展名）');
      expect(formatRuleSummary(prefixWithLeadingSpaces, tEn).text).toBe('Add as prefix: "  A" (include extension)');

      const empty = rule("user_input", { text: "\n\r\n\n", position: "suffix" });
      expect(formatRuleSummary(empty, tZh)).toEqual({
        text: "未输入文件名",
        truncated: false,
        status: "incomplete",
      });
      expect(formatRuleSummary(empty, tEn)).toEqual({
        text: "No file names entered",
        truncated: false,
        status: "incomplete",
      });
    });
  });

  describe("edge cases: spaces, defaults, invalid params, truncation, unknown types", () => {
    it("treats spaces as valid values and falls back missing optional fields to defaults", async () => {
      const tZh = await tFor("zh-CN");

      expect(formatRuleSummary(rule("padding", { mode: "text", fill_character: " " }), tZh)).toEqual({
        text: '从左侧用 " " 填充至 3 个字符',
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
      const tEn = await tFor("en-US");

      const invalidCases: RuleSpec[] = [
        rule("padding", { mode: "number", length: Number.NaN }),
        rule("padding", { mode: "number", length: 0 }),
        rule("padding", { mode: "unknown_mode", length: 3 }),
        rule("replace", { search: 123 }),
        rule("insert", { text: "a", position: "index", index: 1.5 }),
        rule("serialize", { numbering_system: "roman", start: 4000 }),
        rule("serialize", { numbering_system: "decimal", pad_length: 0 }),
        rule("user_input", { text: "a", position: "invalid" }),
        { type: "replace", enabled: true, config: null as unknown as Record<string, unknown> },
      ];

      for (const spec of invalidCases) {
        expect(formatRuleSummary(spec, tZh)).toEqual({
          text: "参数无效，请编辑检查",
          truncated: false,
          status: "invalid",
        });
        expect(formatRuleSummary(spec, tEn)).toEqual({
          text: "Invalid parameters; open to review",
          truncated: false,
          status: "invalid",
        });
      }
    });

    it("normalizes newlines/tabs and truncates long values and emojis safely", async () => {
      const tZh = await tFor("zh-CN");

      const controlChars = rule("insert", { text: "a\r\nb\tc", position: "prefix" });
      expect(formatRuleSummary(controlChars, tZh).text).toBe('在前缀插入 "a b c"');

      const longEmoji = "🎉".repeat(50);
      const emojiRule = rule("insert", { text: longEmoji, position: "prefix" });
      const summary = formatRuleSummary(emojiRule, tZh);
      expect(summary.truncated).toBe(true);
      expect(summary.status).toBe("ready");
      expect(summary.text).toBe(`在前缀插入 "${"🎉".repeat(40)}…"`);
      // Verify no lone surrogate code units were created during truncation.
      const hasLoneSurrogate = Array.from(summary.text).some((ch) => {
        const cp = ch.codePointAt(0)!;
        return cp >= 0xd800 && cp <= 0xdfff;
      });
      expect(hasLoneSurrogate).toBe(false);

      const hugeText = "a".repeat(1000);
      const hugeUserInput = rule("user_input", { text: `\n${hugeText}\nsecond_line`, position: "replace" });
      const cardSummary = formatRuleSummary(hugeUserInput, tZh);
      const tooltipText = formatRuleSummaryTooltip(hugeUserInput, tZh);
      expect(cardSummary.truncated).toBe(true);
      expect(cardSummary.text.length).toBeLessThan(tooltipText.length);
      expect(tooltipText.length).toBeLessThanOrEqual(481);
    });

    it("handles unknown rule types with dictionary fallback or unsupported status", async () => {
      const tZh = await tFor("zh-CN");
      const tEn = await tFor("en-US");

      const unknown = rule("opaque_rule", { foo: "bar" });
      expect(formatRuleSummary(unknown, tZh)).toEqual({
        text: "当前版本不支持此规则",
        truncated: false,
        status: "unsupported",
      });
      expect(formatRuleSummary(unknown, tEn)).toEqual({
        text: "Unsupported rule type",
        truncated: false,
        status: "unsupported",
      });

      const customT = ((key: string) => {
        if (key === "rules:types.custom_future.description") return "Custom future rule description";
        return "";
      }) as unknown as TFunction;
      expect(formatRuleSummary(rule("custom_future", {}), customT)).toEqual({
        text: "Custom future rule description",
        truncated: false,
        status: "ready",
      });
    });
  });
});
