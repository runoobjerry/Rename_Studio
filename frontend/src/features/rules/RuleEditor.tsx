import { useTranslation } from "react-i18next";
import { lazy, memo, Suspense, useCallback, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import ArrowDownwardRoundedIcon from "@mui/icons-material/ArrowDownwardRounded";
import ArrowUpwardRoundedIcon from "@mui/icons-material/ArrowUpwardRounded";
import ContentCopyRoundedIcon from "@mui/icons-material/ContentCopyRounded";
import DeleteOutlineRoundedIcon from "@mui/icons-material/DeleteOutlineRounded";
import DeleteSweepRoundedIcon from "@mui/icons-material/DeleteSweepRounded";
import EditOutlinedIcon from "@mui/icons-material/EditOutlined";
import AddRoundedIcon from "@mui/icons-material/AddRounded";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import IconButton from "@mui/material/IconButton";
import Menu from "@mui/material/Menu";
import MenuItem from "@mui/material/MenuItem";
import Switch from "@mui/material/Switch";
import Tooltip from "@mui/material/Tooltip";
import Skeleton from "@mui/material/Skeleton";

import type { RuleDefinition, RuleSpec } from "../../types";
import { cloneRule, createRuleFromDefault, DEFAULT_RULES } from "./ruleDefaults";
import { formatRuleSummary, formatRuleSummaryTooltip, type RuleSummaryStatus } from "./ruleSummary";
import { MENU_METRICS } from "../../theme";

const RuleParameterCard = lazy(() =>
  import("./RuleParameterCard").then((module) => ({ default: module.RuleParameterCard })),
);

const ruleActionSx = { width: 30, height: 30, p: "5px" } as const;
const summaryTooltipSlotProps = {
  tooltip: { sx: { overflowWrap: "anywhere", whiteSpace: "pre-wrap" } },
} as const;

function summaryColor(status: RuleSummaryStatus): string {
  if (status === "invalid") return "error.main";
  if (status === "incomplete") return "warning.main";
  return "text.secondary";
}

interface RuleCardProps {
  rule: RuleSpec;
  name: string;
  index: number;
  isFirst: boolean;
  isLast: boolean;
  isEditing: boolean;
  parameterCardId: string;
  onToggleEnabled: (index: number, enabled: boolean) => void;
  onEdit: (index: number, button: HTMLButtonElement) => void;
  onMove: (index: number, offset: -1 | 1) => void;
  onCopy: (index: number) => void;
  onRemove: (index: number) => void;
}

const RuleCard = memo(function RuleCard({
  rule,
  name,
  index,
  isFirst,
  isLast,
  isEditing,
  parameterCardId,
  onToggleEnabled,
  onEdit,
  onMove,
  onCopy,
  onRemove,
}: RuleCardProps) {
  const { t } = useTranslation();
  const summary = useMemo(() => formatRuleSummary(rule, t), [rule, t]);
  const summaryRef = useRef<HTMLParagraphElement>(null);
  const [tooltipState, setTooltipState] = useState<{ summary: typeof summary; text: string } | null>(null);
  const activeTooltipText = tooltipState?.summary === summary ? tooltipState.text : null;

  function handleSummaryOpen() {
    const element = summaryRef.current;
    const isOverflowing =
      summary.truncated ||
      (element !== null &&
        (element.scrollHeight > element.clientHeight || element.scrollWidth > element.clientWidth));
    if (isOverflowing) {
      setTooltipState({ summary, text: formatRuleSummaryTooltip(rule, t) });
    }
  }

  return (
    <article className="rule-card">
      <header className="rule-card-heading">
        <Box component="h3" sx={{ color: "text.primary" }}>{name}</Box>
        <span className="rule-card-number">{String(index + 1).padStart(2, "0")}</span>
      </header>

      <Tooltip
        describeChild
        placement="top-start"
        title={<span>{activeTooltipText ?? summary.text}</span>}
        open={activeTooltipText !== null}
        onOpen={handleSummaryOpen}
        onClose={() => setTooltipState(null)}
        slotProps={summaryTooltipSlotProps}
      >
        <Box
          component="p"
          ref={summaryRef}
          className="rule-card-summary"
          sx={{ color: summaryColor(summary.status) }}
        >
          {summary.text}
        </Box>
      </Tooltip>

      <footer className="rule-card-footer">
        <Switch
          size="small"
          checked={rule.enabled}
          onChange={(event) => onToggleEnabled(index, event.target.checked)}
          slotProps={{ input: { "aria-label": t("rules:editor.enabledLabel", { name }) } }}
        />
        <div className="rule-actions">
          <Tooltip title={t("rules:editor.editParameters")}>
            <IconButton
              size="small"
              aria-label={t("rules:editor.editParameters")}
              aria-expanded={isEditing}
              aria-controls={isEditing ? parameterCardId : undefined}
              onClick={(event) => onEdit(index, event.currentTarget)}
              sx={ruleActionSx}
            >
              <EditOutlinedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Tooltip title={t("rules:editor.moveUp")}>
            <span>
              <IconButton
                size="small"
                disabled={isFirst}
                onClick={() => onMove(index, -1)}
                aria-label={t("rules:editor.moveUp")}
                sx={ruleActionSx}
              >
                <ArrowUpwardRoundedIcon fontSize="small" />
              </IconButton>
            </span>
          </Tooltip>
          <Tooltip title={t("rules:editor.moveDown")}>
            <span>
              <IconButton
                size="small"
                disabled={isLast}
                onClick={() => onMove(index, 1)}
                aria-label={t("rules:editor.moveDown")}
                sx={ruleActionSx}
              >
                <ArrowDownwardRoundedIcon fontSize="small" />
              </IconButton>
            </span>
          </Tooltip>
          <Tooltip title={t("rules:editor.copy")}>
            <IconButton
              size="small"
              onClick={() => onCopy(index)}
              aria-label={t("rules:editor.copy")}
              sx={ruleActionSx}
            >
              <ContentCopyRoundedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
          <Tooltip title={t("rules:editor.remove")}>
            <IconButton
              size="small"
              color="error"
              onClick={() => onRemove(index)}
              aria-label={t("rules:editor.remove")}
              sx={ruleActionSx}
            >
              <DeleteOutlineRoundedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
        </div>
      </footer>
    </article>
  );
});

interface RuleEditorProps {
  definitions: RuleDefinition[];
  rules: RuleSpec[];
  onChange: (rules: RuleSpec[]) => void;
  onConfirm: (rules: RuleSpec[]) => void;
  confirmDisabled?: boolean;
  autoExpandOnAdd?: boolean;
  isLoading?: boolean;
}

export function RuleEditor({
  definitions,
  rules,
  onChange,
  onConfirm,
  confirmDisabled = false,
  autoExpandOnAdd = true,
  isLoading = false,
}: RuleEditorProps) {
  const { t } = useTranslation();
  const menuId = useId();
  const parameterCardId = useId();
  const panelRef = useRef<HTMLElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const editButtonRef = useRef<HTMLButtonElement | null>(null);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [editingKey, setEditingKey] = useState<number | null>(null);
  const identities = useRef({ keys: new WeakMap<RuleSpec, number>(), nextKey: 0 });
  const availableRules = definitions.filter(
    (definition) => DEFAULT_RULES[definition.type] !== undefined,
  );

  function ruleKey(rule: RuleSpec): number {
    let key = identities.current.keys.get(rule);
    if (key === undefined) {
      key = identities.current.nextKey++;
      identities.current.keys.set(rule, key);
    }
    return key;
  }

  const editingIndex = editingKey !== null ? rules.findIndex((rule) => ruleKey(rule) === editingKey) : -1;
  const editingRule = rules[editingIndex];
  const isEditing = editingRule !== undefined;

  useLayoutEffect(() => {
    listRef.current!.inert = isEditing;
    if (!isEditing) {
      const button = editButtonRef.current;
      editButtonRef.current = null;
      if (editingKey === null) button?.focus();
    }
  }, [editingKey, isEditing]);

  const latestRef = useRef({ rules, onChange });
  latestRef.current = { rules, onChange };

  function replaceRule(index: number, nextRule: RuleSpec): RuleSpec[] {
    const currentRules = latestRef.current.rules;
    // 编辑延续原身份；复制和父组件传入的新对象获得新身份，不按位置或内容猜测。
    identities.current.keys.set(nextRule, ruleKey(currentRules[index]));
    return currentRules.map((rule, ruleIndex) => (ruleIndex === index ? nextRule : rule));
  }

  const handleToggleEnabled = useCallback((index: number, enabled: boolean) => {
    const current = latestRef.current.rules[index];
    latestRef.current.onChange(replaceRule(index, { ...current, enabled }));
  }, []);

  const handleEdit = useCallback((index: number, button: HTMLButtonElement) => {
    editButtonRef.current = button;
    setEditingKey(ruleKey(latestRef.current.rules[index]));
  }, []);

  const handleMove = useCallback((index: number, offset: -1 | 1) => {
    const target = index + offset;
    const next = [...latestRef.current.rules];
    [next[index], next[target]] = [next[target], next[index]];
    latestRef.current.onChange(next);
  }, []);

  const handleCopy = useCallback((index: number) => {
    const currentRules = latestRef.current.rules;
    latestRef.current.onChange([...currentRules, cloneRule(currentRules[index])]);
  }, []);

  const handleRemove = useCallback((index: number) => {
    latestRef.current.onChange(
      latestRef.current.rules.filter((_, itemIndex) => itemIndex !== index),
    );
  }, []);

  function ruleName(type: string): string {
    return t(`rules:types.${type}.name`, { defaultValue: type });
  }

  return (
    <section ref={panelRef} className="rule-editor-panel" aria-labelledby="rules-title">
      <div className="panel-heading rule-editor-heading">
        <h2 id="rules-title">{t("rules:editor.title")}</h2>
        <div className="rule-heading-actions">
          <Button
            size="small"
            variant="outlined"
            color="error"
            startIcon={<DeleteSweepRoundedIcon />}
            onClick={() => onChange([])}
            disabled={rules.length === 0 || isEditing}
          >
            {t("rules:editor.clear")}
          </Button>
          <Button
            id={`${menuId}-button`}
            size="small"
            variant="contained"
            startIcon={<AddRoundedIcon />}
            aria-haspopup="menu"
            aria-expanded={Boolean(anchor)}
            aria-controls={anchor ? `${menuId}-menu` : undefined}
            onClick={(event) => setAnchor(event.currentTarget)}
            disabled={isLoading || availableRules.length === 0 || isEditing}
          >
            {t("rules:editor.add")}
          </Button>
        </div>
      </div>
      <Menu
        id={`${menuId}-menu`}
        anchorEl={anchor}
        open={Boolean(anchor)}
        onClose={() => setAnchor(null)}
        anchorOrigin={{ vertical: "bottom", horizontal: "right" }}
        transformOrigin={{ vertical: "top", horizontal: "right" }}
        slotProps={{
          paper: { sx: { minWidth: 96, maxWidth: "calc(100vw - 32px)" } },
          // 八项高度加上共享边缘留白、七处项间距，不截断可添加的规则。
          list: {
            "aria-labelledby": `${menuId}-button`, dense: true,
            sx: { maxHeight: MENU_METRICS.inset * 2 + MENU_METRICS.itemHeight * 8 + MENU_METRICS.gap * 7, overflowY: "auto", "& .MuiMenuItem-root": {justifyContent: "center",textAlign: "center", }, },
          },
        }}
      >
        {availableRules.map((definition) => (
          <Tooltip key={definition.type} title={t(`rules:types.${definition.type}.description`, { defaultValue: definition.type })} placement="left" describeChild>
            <MenuItem
              dense
              onClick={() => {
                const nextRule = createRuleFromDefault(definition.type);
                onChange([...rules, nextRule]);
                setAnchor(null);
                if (autoExpandOnAdd) {
                  setEditingKey(ruleKey(nextRule));
                }
              }}
            >
              {ruleName(definition.type)}
            </MenuItem>
          </Tooltip>
        ))}
      </Menu>
      <div className={isEditing ? "panel rule-editor-content rule-editor-content-editing" : "panel rule-editor-content"}>
        {isLoading ? (
          <div className="notice" role="status" aria-label={t("rules:editor.loading")}>
            <Skeleton height={28} />
            <Skeleton width="70%" height={28} />
          </div>
        ) : availableRules.length === 0 ? (
          <div className="notice">
            <strong>{t("rules:editor.unavailable")}</strong>
            <p>{t("rules:editor.checkRegistry")}</p>
          </div>
        ) : rules.length === 0 ? (
          <p className="empty-state">{t("rules:editor.empty")}</p>
        ) : null}

        <div ref={listRef} className="rule-list">
          {rules.map((rule, index) => (
            <RuleCard
              key={ruleKey(rule)}
              rule={rule}
              name={ruleName(rule.type)}
              index={index}
              isFirst={index === 0}
              isLast={index === rules.length - 1}
              isEditing={editingIndex === index}
              parameterCardId={parameterCardId}
              onToggleEnabled={handleToggleEnabled}
              onEdit={handleEdit}
              onMove={handleMove}
              onCopy={handleCopy}
              onRemove={handleRemove}
            />
          ))}
        </div>
        {editingRule && (
          <Suspense fallback={
            <div className="rule-parameter-card" role="status" aria-label={t("rules:editor.loading")}>
              <Skeleton height={30} sx={{ mx: 1.5, my: 1 }} />
            </div>
          }>
            <RuleParameterCard
              id={parameterCardId}
              name={ruleName(editingRule.type)}
              rule={editingRule}
              editorPanelRef={panelRef}
              confirmDisabled={confirmDisabled}
              onConfirm={(config) => onConfirm(config === editingRule.config
                ? rules : replaceRule(editingIndex, { ...editingRule, config }))}
              onCollapse={() => setEditingKey(null)}
            />
          </Suspense>
        )}
      </div>
    </section>
  );
}
