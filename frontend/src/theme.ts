import { alpha, createTheme } from "@mui/material/styles";
import type { PaletteMode } from "@mui/material";
import * as muiLocales from "@mui/material/locale";

const lightGreen = "#007a4b";
const white = "#ffffff";
const cornerRadius = 12;

// 菜单共享几何参数；有可见条数限制的菜单也按这些值计算滚动高度。
export const MENU_METRICS = { itemHeight: 34, inset: 4, gap: 2 } as const;

export function focusOutline(color: string, offset = -2) {
  return { outline: `2px solid ${color}`, outlineOffset: offset };
}

export function createAppTheme(mode: PaletteMode, locale = "en-US") {
  const dark = mode === "dark";
  const textPrimary = dark ? "#f2f2f2" : "#10291F";
  const textSecondary = dark ? "#a6a6a6" : "#586a62";
  const textDisabled = dark ? "#505050" : "#87958f";
  const accentText = dark ? "#35f2a3" : lightGreen;
  const primaryMain = dark ? "#00ff9d" : lightGreen;
  const primaryLight = dark ? "#72ffc4" : "#2f9b6d";
  const primaryDark = dark ? accentText : "#005c38";
  const onAccent = dark ? "#04130d" : white;
  const success = dark ? "#45e6a4" : lightGreen;
  const warning = dark ? "#ffc56d" : "#8a570d";
  const error = dark ? "#ff9189" : "#b42318";
  const info = dark ? "#72d8cc" : "#146c64";
  const surface = dark ? "#1f1f1f" : white;
  const surfaceMuted = dark ? "#262626" : "#f6f9f7";
  const surfaceOverlay = dark ? "#303030" : surfaceMuted;
  const divider = dark ? alpha(white, 0.09) : alpha(textPrimary, 0.10);
  const inputBorder = dark ? "#7c7c7c" : "#75877e";
  const outlinedInputBorder = dark ? inputBorder : divider;
  const selectedOpacity = dark ? 0.14 : 0.12;
  const itemSelected = alpha(white, 0.10);
  const itemHover = {
    backgroundColor: alpha(white, 0.06),
    "@media (hover: none)": { backgroundColor: "transparent" },
  };
  const itemFocusOutline = { "&.Mui-focusVisible, &:focus-visible": focusOutline(primaryMain) };
  const itemInteraction = {
    "&.Mui-selected, &.Mui-selected.Mui-focusVisible": {
      backgroundColor: itemSelected,
      color: textPrimary,
    },
    "&.Mui-selected:hover": {
      backgroundColor: alpha(white, 0.14),
      "@media (hover: none)": { backgroundColor: itemSelected },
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
        backgroundColor: alpha(primaryMain, selectedOpacity),
      },
      ...itemFocusOutline,
    }),
  };
  const overlayPaper = { backgroundColor: surfaceOverlay, backgroundImage: "none" };

  return createTheme({
    palette: {
      mode,
      primary: {
        main: primaryMain,
        light: primaryLight,
        dark: primaryDark,
        contrastText: onAccent,
      },
      success: {
        main: success,
        contrastText: onAccent,
      },
      warning: {
        main: warning,
        contrastText: dark ? "#261500" : white,
      },
      error: {
        main: error,
        contrastText: white,
      },
      info: {
        main: info,
        contrastText: onAccent,
      },
      background: {
        default: dark ? "#181818" : "#f4f7f6",
        paper: surface,
      },
      text: {
        primary: textPrimary,
        secondary: textSecondary,
        disabled: textDisabled,
      },
      action: {
        active: textSecondary,
        disabled: textDisabled,
        disabledBackground: alpha(textDisabled, dark ? 0.14 : 0.12),
        selectedOpacity,
      },
      divider,
    },
    shape: { borderRadius: cornerRadius },
    typography: {
      fontFamily: 'Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif',
      h4: { fontWeight: 760, letterSpacing: "-0.035em" },
      h6: { fontWeight: 720, letterSpacing: "-0.015em" },
      button: { fontWeight: 700, textTransform: "none" },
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
              "&.Mui-selected > .MuiTableCell-root": { color: textPrimary },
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
                  backgroundColor: theme.alpha(buttonColor?.main ?? textPrimary, theme.palette.action.hoverOpacity),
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
            borderColor: divider,
          },
        },
      },
      MuiChip: {
        styleOverrides: {
          root: { fontWeight: 700 },
        },
      },
      MuiFormLabel: {
        styleOverrides: {
          root: { color: textSecondary },
        },
      },
      MuiInputBase: {
        styleOverrides: {
          root: { color: textPrimary },
          input: {
            "&::placeholder": {
              color: textSecondary,
              opacity: 1,
            },
            "&:disabled::placeholder": { color: textDisabled },
          },
        },
      },
      MuiOutlinedInput: {
        styleOverrides: {
          root: {
            borderRadius: 10,
            backgroundColor: surfaceMuted,
            "&:hover:not(.Mui-error, .Mui-focused, .Mui-disabled) .MuiOutlinedInput-notchedOutline": {
              borderColor: outlinedInputBorder,
              "@media (hover: hover)": { borderColor: textSecondary },
            },
          },
          notchedOutline: { borderColor: outlinedInputBorder },
        },
      },
      MuiListItemButton: {
        styleOverrides: {
          root: {
            borderRadius: cornerRadius,
            color: textSecondary,
            ...listItemInteraction,
            "&.Mui-selected :is(.MuiListItemIcon-root, .MuiListItemText-root)": { color: primaryMain },
            ...(!dark && {
              "&.Mui-selected": { color: textPrimary },
              "@media (hover: hover)": {
                "&.Mui-selected:hover :is(.MuiListItemIcon-root, .MuiListItemText-root)": { color: primaryDark },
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
            border: `1px solid ${divider}`,
            backgroundImage: "none",
          },
          list: {
            boxSizing: "border-box",
            // MuiList-padding 的默认纵向留白优先级较高，显式覆盖后保证各类菜单一致。
            "&.MuiList-padding": { padding: MENU_METRICS.inset },
            display: "flex",
            flexDirection: "column",
            gap: MENU_METRICS.gap,
          },
        },
      },
      MuiMenuItem: {
        styleOverrides: {
          root: {
            boxSizing: "border-box",
            height: MENU_METRICS.itemHeight,
            minHeight: MENU_METRICS.itemHeight,
            margin: 0,
            // 覆盖 MenuItem 的默认 6px/16px 留白，确保紧凑菜单的预期尺寸。
            "&.MuiMenuItem-root": { padding: "4px 12px", minHeight: MENU_METRICS.itemHeight },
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
            borderColor: divider,
            color: textSecondary,
            fontSize: 12,
            whiteSpace: "nowrap",
          },
          head: {
            color: textPrimary,
            backgroundColor: surfaceMuted,
            fontWeight: 700,
          },
        },
      },
      MuiCssBaseline: {
        styleOverrides: {
          ":root": {
            "--accent-text": accentText,
            "--app-surface": surface,
            "--app-surface-muted": surfaceMuted,
            "--app-surface-overlay": surfaceOverlay,
            "--app-border": divider,
            "--app-input-border": inputBorder,
            "--app-corner-radius": `${cornerRadius}px`,
            "--app-table-row-height": "38px",
            "--app-text": textPrimary,
            "--app-text-muted": textSecondary,
            "--app-item-hover": itemHover.backgroundColor,
            "--app-success-text": success,
            "--app-panel-shadow": dark
              ? "0 3px 12px rgba(0, 0, 0, 0.24), 0 1px 3px rgba(0, 0, 0, 0.18)"
              : "0 8px 28px rgba(6, 25, 17, 0.05)",
            "--app-overlay-shadow": dark
              ? "0 5px 18px rgba(0, 0, 0, 0.34), 0 2px 5px rgba(0, 0, 0, 0.22)"
              : "0 8px 28px rgba(6, 25, 17, 0.16)",
            "--app-scrollbar-thumb": dark ? "#707070" : "#c4d0ca",
            "--app-scrollbar-thumb-hover": dark ? "#8a8a8a" : "#98aaa1",
          },
          body: { minWidth: 320 },
          "button, input, select": { font: "inherit" },
        },
      },
    },
  }, muiLocales[locale.replaceAll("-", "") as keyof typeof muiLocales] ?? muiLocales.enUS);
}
