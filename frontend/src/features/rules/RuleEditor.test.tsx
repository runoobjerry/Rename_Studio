import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useState } from "react";

import { NotificationProvider } from "../../components/NotificationProvider";
import type { RuleDefinition, RuleSpec } from "../../types";
import { RuleEditor } from "./RuleEditor";
import { cloneRule, DEFAULT_RULES } from "./ruleDefaults";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
  vi.unstubAllGlobals();
});

const definition: RuleDefinition = {
  type: "padding",
  config_schema: {},
};

const replaceDefinition: RuleDefinition = {
  type: "replace",
  config_schema: {},
};

const textRule: RuleSpec = {
  type: "padding",
  enabled: true,
  config: {
    mode: "text",
    length: 8,
    fill_character: "_",
    side: "left",
  },
};

function stubReducedMotion() {
  vi.stubGlobal("matchMedia", vi.fn(() => ({ matches: true })));
}

describe("RuleEditor", () => {
  it("displays an unknown rule ID and keeps its original configuration when toggled", () => {
    const onChange = vi.fn();
    const rule = { type: "opaque_rule", enabled: true, config: { text: "原始值" } };
    render(
      <RuleEditor
        definitions={[{ type: rule.type, config_schema: {} }]}
        rules={[rule]}
        onChange={onChange}
        onConfirm={vi.fn()}
      />,
    );
    expect(screen.getByRole("switch", { name: "opaque_rule启用状态" })).toBeChecked();
    fireEvent.click(screen.getByRole("switch", { name: "opaque_rule启用状态" }));
    expect(onChange).toHaveBeenCalledWith([{ ...rule, enabled: false }]);
  });

  it("reorders, duplicates, and deletes rules from the card list", () => {
    const first: RuleSpec = { ...cloneRule(textRule), config: { ...textRule.config, fill_character: "_" } };
    const second: RuleSpec = { ...cloneRule(textRule), config: { ...textRule.config, fill_character: "-" } };
    const onChange = vi.fn();
    function Editor() {
      const [rules, setRules] = useState<RuleSpec[]>([first, second]);
      return (
        <RuleEditor
          definitions={[definition]}
          rules={rules}
          onChange={(next) => {
            onChange(next);
            setRules(next);
          }}
          onConfirm={vi.fn()}
        />
      );
    }
    render(<Editor />);

    fireEvent.click(screen.getAllByRole("button", { name: "下移规则" })[0]);
    expect(onChange).toHaveBeenLastCalledWith([second, first]);
    fireEvent.click(screen.getAllByRole("button", { name: "上移规则" })[1]);
    expect(onChange).toHaveBeenLastCalledWith([first, second]);
    fireEvent.click(screen.getAllByRole("button", { name: "复制规则" })[0]);
    const copied = (onChange.mock.lastCall![0] as RuleSpec[])[2];
    expect(copied).toEqual(first);
    expect(copied).not.toBe(first);
    expect(copied.config).not.toBe(first.config);
    fireEvent.click(screen.getAllByRole("button", { name: "删除规则" })[0]);
    expect(onChange).toHaveBeenLastCalledWith([second, copied]);
  });

  it("opens the menu and appends an independent rule without expanding when autoExpandOnAdd is false", async () => {
    const onChange = vi.fn();
    render(
      <RuleEditor
        definitions={[definition]}
        rules={[textRule]}
        onChange={onChange}
        onConfirm={vi.fn()}
        autoExpandOnAdd={false}
      />,
    );

    const addButton = screen.getByRole("button", { name: "添加" });
    addButton.focus();
    fireEvent.click(addButton);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitem", { name: "填充" }));
    expect(onChange).toHaveBeenCalledWith([textRule, DEFAULT_RULES.padding]);
    const added = onChange.mock.calls[0][0][1] as RuleSpec;
    expect(added).not.toBe(DEFAULT_RULES.padding);
    expect(added.config).not.toBe(DEFAULT_RULES.padding.config);
    await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "收起" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "添加" })).toHaveFocus();
  });

  it("limits the menu viewport to eight rows without dropping overflow options", () => {
    // 临时注入已适配规则模板，仅验证未来超过八项时的展示边界。
    const extras = Array.from({ length: 9 }, (_, index) => ({ ...definition, type: `test-${index}` }));
    const onChange = vi.fn();
    try {
      extras.forEach((extra) => { DEFAULT_RULES[extra.type] = { ...DEFAULT_RULES.padding, type: extra.type }; });
      render(<RuleEditor definitions={extras} rules={[]} onChange={onChange} onConfirm={vi.fn()} />);
      fireEvent.click(screen.getByRole("button", { name: "添加" }));
      expect(screen.getAllByRole("menuitem")).toHaveLength(9);
      expect(screen.getByRole("menu")).toHaveStyle({ maxHeight: "294px", overflowY: "auto" });
      fireEvent.click(screen.getByRole("menuitem", { name: "test-0" }));
      expect(onChange).toHaveBeenCalledWith([{ ...DEFAULT_RULES.padding, type: "test-0" }]);
    } finally {
      extras.forEach((extra) => { delete DEFAULT_RULES[extra.type]; });
    }
  });

  it("adds sequence numbering with the API defaults", () => {
    const onChange = vi.fn();
    render(
      <RuleEditor
        definitions={[{ type: "serialize", config_schema: {} }]}
        rules={[]}
        onChange={onChange}
        onConfirm={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "添加" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "序列编号" }));
    expect(onChange).toHaveBeenCalledWith([{
      type: "serialize",
      enabled: true,
      config: {
        numbering_system: "decimal", start: 1, repeat: 1, step: 1,
        reset_every: null, pad_length: null, position: "prefix", index: 1,
        from_right: false, ignore_extension: true,
      },
    }]);
  });

  it("adds a user input rule and shares its text between the parameter card and drawer", async () => {
    stubReducedMotion();
    vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} });
    const definitions = [{ type: "user_input", config_schema: {} }];
    const onChange = vi.fn();
    const onConfirm = vi.fn();
    function Editor() {
      const [rules, setRules] = useState<RuleSpec[]>([]);
      return (
        <NotificationProvider>
          <RuleEditor
            definitions={definitions}
            rules={rules}
            onChange={(next) => {
              onChange(next);
              setRules(next);
            }}
            onConfirm={(next) => {
              onConfirm(next);
              setRules(next);
            }}
          />
        </NotificationProvider>
      );
    }
    render(<Editor />);
    fireEvent.click(screen.getByRole("button", { name: "添加" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "自定义" }));
    await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
    expect(onChange).toHaveBeenLastCalledWith([{
      type: "user_input", enabled: true, config: { text: "", position: "replace", ignore_extension: true },
    }]);

    const textarea = await screen.findByRole("textbox", { name: "文件名输入" });
    expect(textarea).toHaveAttribute("wrap", "off");
    expect(textarea).toHaveAttribute("placeholder", "输入新的文件名，每行对应一个，按顺序应用。");
    fireEvent.change(textarea, { target: { value: "第一行\n\n第三行" } });
    fireEvent.click(screen.getByRole("radio", { name: "添加为后缀" }));
    fireEvent.click(screen.getByRole("checkbox", { name: "忽略扩展名" }));
    fireEvent.click(screen.getByRole("button", { name: "展开输入框" }));

    const drawer = screen.getByRole("dialog", { name: "输入新的文件名" });
    const expanded = within(drawer).getByRole("textbox", { name: "文件名输入" });
    expect(expanded).toHaveValue("第一行\n\n第三行");
    fireEvent.change(expanded, { target: { value: "  A\n\nB" } });

    fireEvent.click(within(drawer).getByRole("button", { name: "关闭" }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "输入新的文件名" })).not.toBeInTheDocument());
    expect(textarea).toHaveValue("  A\n\nB");

    fireEvent.click(screen.getByRole("button", { name: "应用" }));
    expect(onConfirm).toHaveBeenLastCalledWith([{
      type: "user_input", enabled: true, config: { text: "  A\n\nB", position: "suffix", ignore_extension: false },
    }]);
  });

  it("disables adding while loading and does not expose unimplemented rule types", () => {
    const { rerender } = render(
      <RuleEditor definitions={[definition]} rules={[]} onChange={vi.fn()} onConfirm={vi.fn()} isLoading />,
    );
    expect(screen.getByRole("button", { name: "添加" })).toBeDisabled();
    rerender(
      <RuleEditor definitions={[{ ...definition, type: "unknown" }]} rules={[]} onChange={vi.fn()} onConfirm={vi.fn()} />,
    );
    expect(screen.getByRole("button", { name: "添加" })).toBeDisabled();
  });

  it("saves non-transient rule defaults, shows a toast, and applies them to newly added rules", async () => {
    stubReducedMotion();
    const onChange = vi.fn();
    const onConfirm = vi.fn();
    const initialReplace: RuleSpec = {
      type: "replace",
      enabled: true,
      config: {
        search: "temp-search",
        replacement: "temp-replace",
        occurrence: "first",
        case_sensitive: false,
        whole_word: true,
        ignore_extension: false,
      },
    };
    render(
      <NotificationProvider>
        <RuleEditor
          definitions={[replaceDefinition]}
          rules={[initialReplace]}
          onChange={onChange}
          onConfirm={onConfirm}
        />
      </NotificationProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    const saveButton = await screen.findByRole("button", { name: "保存当前配置为默认" });
    fireEvent.click(saveButton);

    expect(await screen.findByText("已将当前配置保存为默认")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "收起" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "收起" })).not.toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "添加" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "替换" }));
    expect(onChange).toHaveBeenLastCalledWith([
      initialReplace,
      {
        type: "replace",
        enabled: true,
        config: {
          search: "",
          replacement: "",
          occurrence: "first",
          case_sensitive: false,
          whole_word: true,
          ignore_extension: false,
        },
      },
    ]);
  });

  it("renders rule summaries on cards and opens a tooltip only when truncated", async () => {
    stubReducedMotion();
    const shortRule: RuleSpec = {
      type: "insert",
      enabled: true,
      config: { text: "pre_", position: "prefix", index: 1, from_right: false, anchor: "" },
    };
    const longRule: RuleSpec = {
      type: "insert",
      enabled: true,
      config: { text: "a".repeat(60), position: "prefix", index: 1, from_right: false, anchor: "" },
    };

    render(
      <RuleEditor
        definitions={[{ type: "insert", config_schema: {} }]}
        rules={[shortRule, longRule]}
        onChange={vi.fn()}
        onConfirm={vi.fn()}
      />,
    );

    const shortSummary = screen.getByText('在前缀插入 "pre_"');
    expect(shortSummary).not.toHaveAttribute("title");
    fireEvent.mouseOver(shortSummary);
    expect(screen.queryByRole("tooltip")).not.toBeInTheDocument();

    const longSummary = screen.getByText(`在前缀插入 "${"a".repeat(40)}…"`);
    fireEvent.mouseOver(longSummary);
    expect(await screen.findByRole("tooltip")).toHaveTextContent(`在前缀插入 "${"a".repeat(60)}"`);
  });
});
