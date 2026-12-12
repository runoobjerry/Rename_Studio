import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Alert,
  Box,
  CssBaseline,
  Drawer,
  LinearProgress,
  ThemeProvider,
  useMediaQuery,
} from "@mui/material";
import { useTranslation } from "react-i18next";
import { LanguageProvider, useLanguagePreference } from "./i18n/LanguageProvider";
import { NotificationProvider, useNotification } from "./components/NotificationProvider";
import { settingsFailureMessage } from "./features/settings/settingsMessages";
import { useThemePreference, type ThemePreference } from "./features/settings/useThemePreference";
import { useBrowserNavigation } from "./integrations/browser/useBrowserNavigation";
import {
  useWorkspaceQueryContext,
  WorkspaceStoreProvider,
  type WorkspaceStoreApi,
} from "./stores/workspace";
import { createAppTheme } from "./theme";
import { useWorkspacePreviewDerivation } from "./workspace/hooks/useWorkspacePreviewDerivation";
import { WorkspacePrimaryPanel } from "./workspace/components/WorkspacePrimaryPanel";
import { WorkspaceRulesPanel } from "./workspace/components/WorkspaceRulesPanel";
import { WorkspaceSettingsContainer } from "./workspace/components/WorkspaceSettingsContainer";
import { WorkspaceSidebarContainer } from "./workspace/components/WorkspaceSidebarContainer";
import { WorkspaceSingleRenameContainer } from "./workspace/components/WorkspaceSingleRenameContainer";

type AppView = "workspace" | "settings";

const drawerWidth = 244;

interface WorkspaceAppProps {
  storeRef?: { current: WorkspaceStoreApi | null };
}

export default function WorkspaceApp({ storeRef }: WorkspaceAppProps = {}) {
  return (
    <LanguageProvider>
      <ThemedWorkspace storeRef={storeRef} />
    </LanguageProvider>
  );
}

function ThemedWorkspace({ storeRef }: WorkspaceAppProps) {
  const { locale } = useLanguagePreference();
  const { mode, preference, setPreference, settingsError, hasSettings } = useThemePreference();
  const theme = useMemo(() => createAppTheme(mode, locale), [mode, locale]);
  return (
    <ThemeProvider theme={theme}>
      <NotificationProvider>
        <WorkspaceStoreProvider storeRef={storeRef}>
          <Workspace
            preference={preference}
            setPreference={setPreference}
            settingsError={settingsError}
            hasSettings={hasSettings}
          />
        </WorkspaceStoreProvider>
      </NotificationProvider>
    </ThemeProvider>
  );
}

function Workspace({
  preference,
  setPreference,
  settingsError,
  hasSettings,
}: {
  preference: ThemePreference;
  setPreference: (preference: ThemePreference) => Promise<void>;
  settingsError: Error | null;
  hasSettings: boolean;
}) {
  const { t } = useTranslation();
  const notify = useNotification();
  const { failedLanguage } = useLanguagePreference();
  const { ctx, storages, providerDefinitions, providerDefinitionError, definitions, cloudStatus } =
    useWorkspaceQueryContext();

  useEffect(() => {
    if (failedLanguage) notify({ key: "settings:languageLoadFailed", values: { code: failedLanguage } }, "warning");
  }, [failedLanguage, notify]);
  useEffect(() => {
    if (settingsError) notify({ key: hasSettings ? "settings:readFailedCached" : "settings:readFailed" }, "warning");
  }, [settingsError, hasSettings, notify]);

  const changeTheme = useCallback(
    (next: ThemePreference) => {
      void setPreference(next).catch((error: Error) => notify(settingsFailureMessage(error, "theme"), "error"));
    },
    [setPreference, notify],
  );

  const compactNavigation = useMediaQuery("(max-width: 950px)");
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [view, setView] = useState<AppView>("workspace");

  useBrowserNavigation({
    onBeforeSwitch: () => {
      setView("workspace");
      setMobileNavOpen(false);
    },
  });

  const loadError =
    storages.error ?? providerDefinitionError ?? definitions.error ?? (ctx.requiresAuth ? cloudStatus.error : null);

  return (
    <>
      <CssBaseline />
      <Box sx={{ minHeight: "100vh", bgcolor: "background.default" }}>
        <Drawer
          variant={compactNavigation ? "temporary" : "permanent"}
          open={compactNavigation ? mobileNavOpen : true}
          onClose={() => setMobileNavOpen(false)}
          ModalProps={{ keepMounted: true }}
          slotProps={{ paper: { sx: { width: drawerWidth } } }}
          sx={{ width: drawerWidth, flexShrink: 0 }}
        >
          <WorkspaceSidebarContainer
            view={view}
            onSelectViewWorkspace={() => {
              setView("workspace");
              setMobileNavOpen(false);
            }}
            onOpenSettings={() => {
              setView("settings");
              setMobileNavOpen(false);
            }}
          />
        </Drawer>

        <Box
          component="main"
          className="app-main"
          sx={{ ml: compactNavigation ? 0 : `${drawerWidth}px`, minHeight: "100vh" }}
        >
          <Box
            className={view === "workspace" ? "workspace-page" : undefined}
            sx={{ width: "100%", maxWidth: 1680, mx: "auto", p: 1.5 }}
          >
            {loadError && (
              <Alert severity="error" sx={{ mb: 2 }}>
                {t("files:workspace.loadFailed")}
              </Alert>
            )}
            {(storages.isPending || providerDefinitions.isPending || definitions.isPending) && (
              <LinearProgress aria-label={t("files:workspace.loading")} sx={{ flexShrink: 0, mb: 1 }} />
            )}

            {view === "settings" && (
              <WorkspaceSettingsContainer
                preference={preference}
                onPreferenceChange={changeTheme}
                onBack={() => setView("workspace")}
              />
            )}

            {view === "workspace" && (
              <WorkspaceContent
                compactNavigation={compactNavigation}
                onOpenNavigation={() => setMobileNavOpen(true)}
              />
            )}
          </Box>
        </Box>
      </Box>
    </>
  );
}

function WorkspaceContent(props: { compactNavigation: boolean; onOpenNavigation: () => void }) {
  const model = useWorkspacePreviewDerivation();
  return (
    <>
      <div className="workspace-grid">
        <WorkspacePrimaryPanel {...props} model={model} />
        <WorkspaceRulesPanel model={model} />
      </div>
      <WorkspaceSingleRenameContainer model={model} />
    </>
  );
}
