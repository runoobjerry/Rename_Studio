import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { animate } from "motion";
import KeyboardArrowDownRoundedIcon from "@mui/icons-material/KeyboardArrowDownRounded";
import SaveRoundedIcon from "@mui/icons-material/SaveRounded";
import Box from "@mui/material/Box";
import Button from "@mui/material/Button";
import IconButton from "@mui/material/IconButton";
import Tooltip from "@mui/material/Tooltip";

import { useNotification } from "../../components/NotificationProvider";
import type { RuleSpec } from "../../types";
import { DEFAULT_RULES, saveRuleDefault } from "./ruleDefaults";
import { RuleFields } from "./RuleFields";

const hiddenCard = { y: "100%", opacity: 0 } as const;
const enterTransition = { type: "spring", stiffness: 320, damping: 30 } as const;
const reducedEnterTransition = { duration: 0.15, ease: "easeOut" } as const;
const reducedExitTransition = { duration: 0.15, ease: "easeIn" } as const;

interface RuleParameterCardProps {
  id: string;
  name: string;
  rule: RuleSpec;
  editorPanelRef: RefObject<HTMLElement>;
  confirmDisabled: boolean;
  reducedMotion?: boolean;
  onConfirm: (config: RuleSpec["config"]) => void;
  onCollapse: () => void;
}

export function RuleParameterCard({
  id, name, rule, editorPanelRef, confirmDisabled, reducedMotion = false, onConfirm, onCollapse,
}: RuleParameterCardProps) {
  const { t } = useTranslation();
  const notify = useNotification();
  const cardRef = useRef<HTMLElement>(null);
  const animationRef = useRef<ReturnType<typeof animate> | null>(null);
  const enterFrameRef = useRef<number | null>(null);
  const [config, setConfig] = useState(rule.config);
  const canSaveDefault = DEFAULT_RULES[rule.type] !== undefined;

  useLayoutEffect(() => {
    const card = cardRef.current!;
    card.focus({ preventScroll: true });
    card.style.opacity = "0";
    if (!reducedMotion) {
      card.style.transform = "translateY(100%)";
    }
    enterFrameRef.current = requestAnimationFrame(() => {
      enterFrameRef.current = null;
      animationRef.current = reducedMotion
        ? animate(card, { opacity: [0, 1] }, reducedEnterTransition)
        : animate(card, { y: [hiddenCard.y, "0%"], opacity: [hiddenCard.opacity, 1] }, enterTransition);
    });
    return () => {
      if (enterFrameRef.current !== null) {
        cancelAnimationFrame(enterFrameRef.current);
        enterFrameRef.current = null;
      }
      const animation = animationRef.current;
      animationRef.current = null;
      animation?.stop();
    };
  }, [reducedMotion]);

  function collapse() {
    if (enterFrameRef.current !== null) {
      cancelAnimationFrame(enterFrameRef.current);
      enterFrameRef.current = null;
    }
    const card = cardRef.current!;
    card.inert = true;
    const animation = reducedMotion
      ? animate(card, { opacity: 0 }, reducedExitTransition)
      : animate(card, hiddenCard, { duration: 0.24, ease: "easeIn" });
    animationRef.current = animation;
    void animation.then(() => {
      if (animationRef.current === animation) onCollapse();
    });
  }

  function handleSaveDefault() {
    if (saveRuleDefault(rule.type, config)) {
      notify({ key: "rules:editor.saveDefaultSuccess" }, "success");
    } else {
      notify({ key: "rules:editor.saveDefaultFailed" }, "error");
    }
  }

  return (
    <section
      ref={cardRef}
      id={id}
      className="rule-parameter-card"
      aria-labelledby={`${id}-title`}
      tabIndex={-1}
    >
      <header className="rule-parameter-heading">
        <Box component="h3" id={`${id}-title`} sx={{ color: "text.primary" }}>{name}</Box>
        <Button
          size="small"
          variant="contained"
          disabled={confirmDisabled}
          onPointerDown={(event) => {
            // 数值字段在失焦时修正输入，须在应用参数前写入草稿。
            event.currentTarget.focus({ preventScroll: true });
          }}
          onClick={() => onConfirm(config)}
        >
          {t("common:apply")}
        </Button>
        <Box sx={{ display: "flex", alignItems: "center" }}>
          {canSaveDefault && (
            <Tooltip title={t("rules:editor.saveDefault")}>
              <IconButton
                size="small"
                aria-label={t("rules:editor.saveDefault")}
                onPointerDown={(event) => {
                  // 数值字段在失焦时修正输入，须在保存默认参数前写入草稿。
                  event.currentTarget.focus({ preventScroll: true });
                }}
                onClick={handleSaveDefault}
              >
                <SaveRoundedIcon fontSize="small" />
              </IconButton>
            </Tooltip>
          )}
          <Tooltip title={t("rules:editor.collapseParameters")}>
            <IconButton size="small" aria-label={t("rules:editor.collapseParameters")} onClick={collapse}>
              <KeyboardArrowDownRoundedIcon fontSize="small" />
            </IconButton>
          </Tooltip>
        </Box>
      </header>
      <div className="rule-parameter-fields">
        <RuleFields
          rule={{ ...rule, config }}
          editorPanelRef={editorPanelRef}
          onChange={(values) => setConfig((current) => ({ ...current, ...values }))}
        />
      </div>
    </section>
  );
}
