import { alpha, createTheme } from "@mui/material/styles";
import type { PaletteMode } from "@mui/material";
import * as muiLocales from "@mui/material/locale";

const LAYOUT_METRICS = {
  cornerRadius: 12,
  inputRadius: 10,
  tableRowHeight: "38px",
  // 菜单共享几何参数；有可见条数限制的菜单也按这些值计算滚动高度。
  menu: { itemHeight: 34, inset: 4, gap: 2 },
} as const;

export const MENU_METRICS = LAYOUT_METRICS.menu;

export function focusOutline(color: string, offset = -2) {
  return { outline: `2px solid ${color}`, outlineOffset: offset };
}

interface ThemeTokens {
  brand: {
    primary: string;
    primaryDark: string;
    onPrimary: string;
  };
  semantic: {
    warning: string;
    onWarning: string;
    error: string;
    onError: string;
    info: string;
    onInfo: string;
  };
  surface: {
    canvas: string;
    base: string;
    muted: string;
    overlay: string;
  };
  text: {
    primary: string;
    secondary: string;
    disabled: string;
  };
  border: {
    divider: string;
    input: string;
    outlinedInput: string;
  };
  interaction: {
    selectedOpacity: number;
    disabledOpacity: number;
    itemHover: string;
    itemSelected: string;
    itemSelectedHover: string;
  };
  scrollbar: {
    thumb: string;
    thumbHover: string;
  };
  shadow: {
    panel: string;
    overlay: string;
  };
}

function createInteractionStyles(mode: PaletteMode, tokens: ThemeTokens) {
  const dark = mode === "dark";
  const itemHover = {
    backgroundColor: tokens.interaction.itemHover,
    "@media (hover: none)": { backgroundColor: "transparent" },
  };
  const itemFocusOutline = { "&.Mui-focusVisible, &:focus-visible": focusOutline(tokens.brand.primary) };
  const itemInteraction = {
    "&.Mui-selected, &.Mui-selected.Mui-focusVisible": {
      backgroundColor: tokens.interaction.itemSelected,
      color: tokens.text.primary,
    },
    "&.Mui-selected:hover": {
      backgroundColor: tokens.interaction.itemSelectedHover,
      "@media (hover: none)": { backgroundColor: tokens.interaction.itemSelected },
    },
    ...itemFocusOutline,
  };
  const listItemInteraction = {
    "&.Mui-focusVisible": { backgroundColor: "transparent" },
    ...(dark ? {
      "&:hover": itemHover,
      ...itemInteraction,
    } : {
      "&.Mui-selected.Mui-focusVisible:not(:hover)": {
        backgroundColor: alpha(tokens.brand.primary, tokens.interaction.selectedOpacity),
      },
      ...itemFocusOutline,
    }),
  };
  return { itemHover, itemInteraction, listItemInteraction };
}

const WHITE = "#ffffff";
const LIGHT_TEXT_PRIMARY = "#10291f";
const LIGHT_TEXT_DISABLED = "#87958f";
const LIGHT_SURFACE_MUTED = "#f4f7f6";
const LIGHT_DIVIDER = alpha(LIGHT_TEXT_PRIMARY, 0.1);
const LIGHT_SHADOW_RGB = "6, 25, 17";

const DARK_TEXT_SECONDARY = "#a6a6a6";
const DARK_CONTROL_BORDER = "#787878";

const THEME_TOKENS: Record<PaletteMode, ThemeTokens> = {
  light: {
    brand: {
      primary: "#007a4b",
      primaryDark: "#005c38",
      onPrimary: WHITE,
    },
    semantic: {
      warning: "#8a570d",
      onWarning: WHITE,
      error: "#b42318",
      onError: WHITE,
      info: "#146c64",
      onInfo: WHITE,
    },
    surface: {
      canvas: LIGHT_SURFACE_MUTED,
      base: WHITE,
      muted: LIGHT_SURFACE_MUTED,
      overlay: LIGHT_SURFACE_MUTED,
    },
    text: {
      primary: LIGHT_TEXT_PRIMARY,
      secondary: "#586a62",
      disabled: LIGHT_TEXT_DISABLED,
    },
    border: {
      divider: LIGHT_DIVIDER,
      input: "#75877e",
      outlinedInput: LIGHT_DIVIDER,
    },
    interaction: {
      selectedOpacity: 0.12,
      disabledOpacity: 0.12,
      itemHover: alpha(LIGHT_TEXT_PRIMARY, 0.04),
      itemSelected: alpha(LIGHT_TEXT_PRIMARY, 0.08),
      itemSelectedHover: alpha(LIGHT_TEXT_PRIMARY, 0.12),
    },
    scrollbar: {
      thumb: "#c4d0ca",
      thumbHover: LIGHT_TEXT_DISABLED,
    },
    shadow: {
      panel: `0 8px 28px rgba(${LIGHT_SHADOW_RGB}, 0.05)`,
      overlay: `0 8px 28px rgba(${LIGHT_SHADOW_RGB}, 0.16)`,
    },
  },
  dark: {
    brand: {
      primary: "#00ff9d",
      primaryDark: "#00be72",
      onPrimary: "#04130d",
    },
    semantic: {
      warning: "#ffc56d",
      onWarning: "#261500",
      error: "#ff9189",
      onError: WHITE,
      info: "#72d8cc",
      onInfo: "#04130d",
    },
    surface: {
      canvas: "#181818",
      base: "#1f1f1f",
      muted: "#262626",
      overlay: "#303030",
    },
    text: {
      primary: "#f2f2f2",
      secondary: DARK_TEXT_SECONDARY,
      disabled: "#505050",
    },
    border: {
      divider: alpha(WHITE, 0.09),
      input: DARK_CONTROL_BORDER,
      outlinedInput: DARK_CONTROL_BORDER,
    },
    interaction: {
      selectedOpacity: 0.14,
      disabledOpacity: 0.14,
      itemHover: alpha(WHITE, 0.06),
      itemSelected: alpha(WHITE, 0.1),
      itemSelectedHover: alpha(WHITE, 0.14),
    },
    scrollbar: {
      thumb: DARK_CONTROL_BORDER,
      thumbHover: DARK_TEXT_SECONDARY,
    },
    shadow: {
      panel: "0 3px 12px rgba(0, 0, 0, 0.24), 0 1px 3px rgba(0, 0, 0, 0.18)",
      overlay: "0 5px 18px rgba(0, 0, 0, 0.34), 0 2px 5px rgba(0, 0, 0, 0.22)",
    },
  },
};

export function createAppTheme(mode: PaletteMode, locale = "en-US") {
  const dark = mode === "dark";
  const tokens = THEME_TOKENS[mode];
  const { cornerRadius, inputRadius, tableRowHeight, menu } = LAYOUT_METRICS;
  const { itemHover, itemInteraction, listItemInteraction } = createInteractionStyles(mode, tokens);
  const overlayPaper = { backgroundColor: tokens.surface.overlay, backgroundImage: "none" };

  return createTheme({
    palette: {
      mode,
      primary: {
        main: tokens.brand.primary,
        dark: tokens.brand.primaryDark,
        contrastText: tokens.brand.onPrimary,
      },
      success: {
        main: tokens.brand.primary,
        contrastText: tokens.brand.onPrimary,
      },
      warning: {
        main: tokens.semantic.warning,
        contrastText: tokens.semantic.onWarning,
      },
      error: {
        main: tokens.semantic.error,
        contrastText: tokens.semantic.onError,
      },
      info: {
        main: tokens.semantic.info,
        contrastText: tokens.semantic.onInfo,
      },
      background: {
        default: tokens.surface.canvas,
        paper: tokens.surface.base,
      },
      text: {
        primary: tokens.text.primary,
        secondary: tokens.text.secondary,
        disabled: tokens.text.disabled,
      },
      action: {
        active: tokens.text.secondary,
        disabled: tokens.text.disabled,
        disabledBackground: alpha(tokens.text.disabled, tokens.interaction.disabledOpacity),
        selectedOpacity: tokens.interaction.selectedOpacity,
      },
      divider: tokens.border.divider,
    },
    shape: { borderRadius: cornerRadius },
    typography: {
      fontFamily: '-apple-system, BlinkMacSystemFont, "Inter Variable", "Inter", "Noto Sans SC", "Noto Sans CJK SC", "Source Han Sans SC", "Helvetica Neue", "Microsoft YaHei", sans-serif',
      h4: { fontWeight: 700, letterSpacing: "-0.035em" },
      h6: { fontWeight: 700, letterSpacing: "-0.015em" },
      button: { fontWeight: 600, textTransform: "none" },
    },
    components: {
      ...(dark && {
        MuiDialog: { styleOverrides: { paper: overlayPaper } },
        MuiDrawer: { styleOverrides: { paper: { backgroundImage: "none" } } },
        MuiPopover: { styleOverrides: { paper: overlayPaper } },
        MuiTableRow: {
          styleOverrides: {
            root: {
              "&.MuiTableRow-hover:hover": itemHover,
              ...itemInteraction,
              "&.Mui-selected > .MuiTableCell-root": { color: tokens.text.primary },
            },
          },
        },
      }),
      MuiButton: {
        defaultProps: { disableElevation: true, disableFocusRipple: true },
        styleOverrides: {
          root: ({ ownerState, theme }) => {
            const { variant, color = "primary" } = ownerState;
            const buttonColor = color === "inherit" ? undefined : theme.palette[color];
            if (variant === "contained") {
              return {
                "&.Mui-focusVisible:not(.Mui-disabled)": {
                  backgroundColor: buttonColor?.dark ?? (dark ? theme.palette.grey[700] : theme.palette.grey.A100),
                  ...focusOutline(buttonColor?.main ?? "currentColor", 2),
                },
              };
            }
            if (variant === "outlined") {
              return {
                "&.Mui-focusVisible:not(.Mui-disabled)": {
                  borderColor: buttonColor?.main ?? "currentColor",
                  backgroundColor: theme.alpha(buttonColor?.main ?? tokens.text.primary, theme.palette.action.hoverOpacity),
                },
              };
            }
            return { "&.MuiButton-text.Mui-focusVisible": focusOutline("currentColor") };
          },
        },
      },
      MuiIconButton: {
        styleOverrides: {
          root: { borderRadius: cornerRadius },
        },
      },
      MuiCard: {
        styleOverrides: {
          root: {
            backgroundImage: "none",
            borderColor: tokens.border.divider,
          },
        },
      },
      MuiChip: {
        styleOverrides: {
          root: { fontWeight: 600 },
        },
      },
      MuiFormLabel: {
        styleOverrides: {
          root: { color: tokens.text.secondary },
        },
      },
      MuiInputBase: {
        styleOverrides: {
          root: { color: tokens.text.primary },
          input: {
            "&::placeholder": {
              color: tokens.text.secondary,
              opacity: 1,
            },
            "&:disabled::placeholder": { color: tokens.text.disabled },
          },
        },
      },
      MuiOutlinedInput: {
        styleOverrides: {
          root: {
            borderRadius: inputRadius,
            backgroundColor: tokens.surface.muted,
            "&:hover:not(.Mui-error, .Mui-focused, .Mui-disabled) .MuiOutlinedInput-notchedOutline": {
              borderColor: tokens.border.outlinedInput,
              "@media (hover: hover)": { borderColor: tokens.text.secondary },
            },
          },
          notchedOutline: { borderColor: tokens.border.outlinedInput },
        },
      },
      MuiListItemButton: {
        styleOverrides: {
          root: {
            borderRadius: cornerRadius,
            color: tokens.text.secondary,
            ...listItemInteraction,
            "&.Mui-selected :is(.MuiListItemIcon-root, .MuiListItemText-root)": { color: tokens.brand.primary },
            ...(!dark && {
              "&.Mui-selected": { color: tokens.text.primary },
              "@media (hover: hover)": {
                "&.Mui-selected:hover :is(.MuiListItemIcon-root, .MuiListItemText-root)": { color: tokens.brand.primaryDark },
              },
            }),
          },
        },
      },
      MuiListItemIcon: {
        styleOverrides: {
          root: { color: "inherit" },
        },
      },
      MuiMenu: {
        styleOverrides: {
          paper: {
            marginTop: 4,
            padding: 0,
            border: `1px solid ${tokens.border.divider}`,
            backgroundImage: "none",
          },
          list: {
            boxSizing: "border-box",
            // MuiList-padding 的默认纵向留白优先级较高，显式覆盖后保证各类菜单一致。
            "&.MuiList-padding": { padding: menu.inset },
            display: "flex",
            flexDirection: "column",
            gap: menu.gap,
          },
        },
      },
      MuiMenuItem: {
        styleOverrides: {
          root: {
            boxSizing: "border-box",
            height: menu.itemHeight,
            minHeight: menu.itemHeight,
            margin: 0,
            // 覆盖 MenuItem 的默认 6px/16px 留白，确保紧凑菜单的预期尺寸。
            "&.MuiMenuItem-root": { padding: "4px 12px", minHeight: menu.itemHeight },
            gap: 6,
            borderRadius: cornerRadius,
            fontSize: 13,
            ...listItemInteraction,
          },
        },
      },
      MuiTableCell: {
        styleOverrides: {
          root: {
            height: "var(--app-table-row-height)",
            padding: "6px 12px",
            borderColor: tokens.border.divider,
            color: tokens.text.secondary,
            fontSize: 12,
            whiteSpace: "nowrap",
          },
          head: {
            color: tokens.text.primary,
            backgroundColor: tokens.surface.muted,
            fontWeight: 600,
          },
        },
      },
      MuiCssBaseline: {
        styleOverrides: {
          ":root": {
            "--accent-text": tokens.brand.primary,
            "--app-surface": tokens.surface.base,
            "--app-surface-muted": tokens.surface.muted,
            "--app-surface-overlay": tokens.surface.overlay,
            "--app-border": tokens.border.divider,
            "--app-input-border": tokens.border.input,
            "--app-corner-radius": `${cornerRadius}px`,
            "--app-table-row-height": tableRowHeight,
            "--app-text": tokens.text.primary,
            "--app-text-muted": tokens.text.secondary,
            "--app-item-hover": itemHover.backgroundColor,
            "--app-success-text": tokens.brand.primary,
            "--app-panel-shadow": tokens.shadow.panel,
            "--app-overlay-shadow": tokens.shadow.overlay,
            "--app-scrollbar-thumb": tokens.scrollbar.thumb,
            "--app-scrollbar-thumb-hover": tokens.scrollbar.thumbHover,
          },
          body: { minWidth: 320 },
          "button, input, select": { font: "inherit" },
        },
      },
    },
  }, muiLocales[locale.replaceAll("-", "") as keyof typeof muiLocales] ?? muiLocales.enUS);
}
