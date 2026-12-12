import { act, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import * as api from "../../api/client";
import { deferred } from "../../test/deferred";
import { storages } from "../../test/fixtures";
import {
  client,
  installWorkspaceTestHooks,
  listing,
  notify,
  openCloud,
  preview,
  readPreviewData,
  renderWorkspaceHarness,
  serverSettings,
  setupWorkspace,
  status,
} from "../../test/workspaceHarness";
import type { DirectoryListing, StorageInfo, StorageProviderDefinition } from "../../types";
import { readWorkspaceSession, workspaceSessionKey } from "../workspaceSession";

// Mock 注册保留在入口；真实 Hook、Store 和 Query 共同参与场景。
vi.mock("../../api/client", async (importOriginal) => {
  const { workspaceApiMock } = await import("../../test/workspaceApiMock");
  return workspaceApiMock(await importOriginal<typeof import("../../api/client")>());
});
vi.mock("../../components/NotificationProvider", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../components/NotificationProvider")>(),
  useNotification: () => notify,
}));
installWorkspaceTestHooks();

// 单独挂载存储上下文，以新查询缓存模拟刷新；云目录仍由调用方显式触发恢复。
function mountStorage() {
  return renderWorkspaceHarness();
}

describe("workspace provider capabilities", () => {
  it.each(["pending", "failed"] as const)("blocks auth and files while provider metadata is %s, then restores the remembered directory", async (state) => {
    const definitions = await api.fetchStorageProviders();
    const finish = deferred<StorageProviderDefinition[]>();
    if (state === "pending") vi.mocked(api.fetchStorageProviders).mockReturnValueOnce(finish.promise);
    else vi.mocked(api.fetchStorageProviders).mockRejectedValueOnce(new Error("Metadata unavailable"));
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({
      version: 1, activeStorageId: "user-onedrive", locations: { "user-onedrive": {
        revision: 1, accountId: "account-a", location: { kind: "id", value: "remembered-directory" },
      } },
    }));
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.storages.isSuccess).toBe(true));
    if (state !== "pending") await waitFor(() => expect(hook.result.current.queries.providerDefinitions.isPending).toBe(false));
    expect(hook.result.current.queries.ctx.locationReady).toBe(false);
    act(() => store.getState().commands.refreshFiles());
    expect(api.fetchStorageAuthStatus).not.toHaveBeenCalled();
    expect(api.fetchStorageFiles).not.toHaveBeenCalled();
    expect(readWorkspaceSession().session.locations["user-onedrive"].location)
      .toEqual({ kind: "id", value: "remembered-directory" });
    if (state === "pending") await act(async () => { finish.resolve(definitions); });
    else await act(async () => { await client.invalidateQueries({ queryKey: ["storage-providers"] }); });
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    await waitFor(() => expect(hook.result.current.queries.appSettingsReady).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("user-onedrive", { kind: "id", value: "remembered-directory" });
  });

  it("restores ID locations for a non-local provider without browser auth, and blocks unsupported path requests", async () => {
    const definitions = await api.fetchStorageProviders();
    vi.mocked(api.fetchStorageProviders).mockResolvedValue([{
      ...definitions[0], provider_type: "fixture_direct", local_picker: false, locations: ["root", "id"],
    }]);
    const list = await api.fetchStorages();
    vi.mocked(api.fetchStorages).mockResolvedValue([{
      ...list[0], storage_id: "direct", provider_type: "fixture_direct", revision: 7,
    }]);
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({
      version: 1, activeStorageId: "direct", locations: { direct: {
        revision: 7, accountId: null, location: { kind: "id", value: "remembered-id" },
      } },
    }));
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(hook.result.current.queries.ctx.requiresAuth).toBe(false);
    expect(hook.result.current.queries.ctx.supportsLocalPicker).toBe(false);
    expect(api.fetchStorageAuthStatus).not.toHaveBeenCalled();
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("direct", { kind: "id", value: "remembered-id" });
    act(() => store.getState().commands.setPath("unsupported-path"));
    expect(hook.result.current.queries.ctx.locationReady).toBe(false);
    act(() => store.getState().commands.refreshFiles());
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    act(() => store.getState().commands.setLocation({ kind: "id", value: "next-id" }));
    await waitFor(() => expect(readWorkspaceSession().session.locations.direct.location)
      .toEqual({ kind: "id", value: "next-id" }));
    hook.unmount();
    client.clear();
    const remounted = mountStorage();
    await waitFor(() => expect(remounted.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenLastCalledWith("direct", { kind: "id", value: "next-id" });
    expect(api.patchAppSettings).not.toHaveBeenCalled();
  });

  it("requires auth for an unfamiliar provider and ignores a default location kind it does not support", async () => {
    const definitions = await api.fetchStorageProviders();
    vi.mocked(api.fetchStorageProviders).mockResolvedValue([{
      ...definitions[1], provider_type: "fixture_oauth", locations: ["root", "id"],
    }]);
    const list = await api.fetchStorages();
    vi.mocked(api.fetchStorages).mockResolvedValue([{
      ...list[1], storage_id: "oauth", provider_type: "fixture_oauth",
    }]);
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({ version: 1, activeStorageId: "oauth", locations: {} }));
    serverSettings.preferences.cloud_default_locations.oauth = {
      account_id: "account-a", location: { kind: "path", value: "unsupported-default" },
    };
    vi.mocked(api.fetchStorageAuthStatus).mockResolvedValue({ ...status("account-a"), connected: false });
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.cloudStatus.isSuccess).toBe(true));
    expect(hook.result.current.queries.ctx.requiresAuth).toBe(true);
    expect(hook.result.current.queries.ctx.locationReady).toBe(false);
    expect(api.fetchStorageFiles).not.toHaveBeenCalled();
    act(() => client.setQueryData(["storage-auth", "oauth", 1], status("account-a")));
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    await waitFor(() => expect(hook.result.current.queries.appSettingsReady).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("oauth", { kind: "root" });
  });

  it("pauses on a metadata refresh failure without losing the known account or selection", async () => {
    const hook = await setupWorkspace(1);
    const { store } = hook.result.current;
    await openCloud(hook);
    act(() => store.getState().commands.selectAllFiles(["file-0.txt"]));
    await preview(hook);
    const selected = store.getState().selectedIds;
    const cloudSession = hook.result.current.queries.ctx.cloudSession;
    const definitions = hook.result.current.queries.providerDefinitions.data!;
    vi.mocked(api.fetchStorageProviders).mockRejectedValueOnce(new Error("Metadata refresh failed"));
    await act(async () => { await client.invalidateQueries({ queryKey: ["storage-providers"] }); });
    await waitFor(() => expect(hook.result.current.queries.providerDefinitions.isError).toBe(true));
    expect(hook.result.current.queries.ctx.locationReady).toBe(false);
    expect(hook.result.current.queries.ctx.cloudSession).toBe(cloudSession);
    expect(store.getState().selectedIds).toEqual(selected);
    vi.mocked(api.fetchStorageProviders).mockResolvedValue(definitions);
    await act(async () => { await client.invalidateQueries({ queryKey: ["storage-providers"] }); });
    await waitFor(() => expect(hook.result.current.queries.ctx.locationReady).toBe(true));
  });
});

describe("workspace storage", () => {
  it("keeps pending navigation and then selection and preview when clicking the current file source", async () => {
    const hook = await setupWorkspace(1);
    const { store } = hook.result.current;
    const resolveDirectory = deferred<DirectoryListing>();
    vi.mocked(api.fetchStorageFiles).mockImplementationOnce(() => resolveDirectory.promise);
    act(() => store.getState().commands.setPath("任务目录"));
    await waitFor(() => expect(hook.result.current.queries.files.isFetching).toBe(true));
    act(() => store.getState().commands.selectStorage("default-local"));
    expect(store.getState().location).toEqual({ kind: "path", value: "任务目录" });
    await act(async () => { resolveDirectory.resolve({ ...listing(1), location: { kind: "path", value: "任务目录" } }); });
    await waitFor(() => expect(readWorkspaceSession().session.locations["default-local"].location)
      .toEqual({ kind: "path", value: "任务目录" }));
    act(() => store.getState().commands.selectAllFiles(["file-0.txt"]));
    await preview(hook);
    const previousPreview = readPreviewData(hook);
    act(() => store.getState().commands.selectStorage("default-local"));
    expect(store.getState().location).toEqual({ kind: "path", value: "任务目录" });
    expect(store.getState().selectedIds).toEqual(["file-0.txt"]);
    expect(readPreviewData(hook)).toBe(previousPreview);
    expect(api.releaseStoragePreview).not.toHaveBeenCalled();
  });

  it("falls back to root when settings cannot be read", async () => {
    const hook = await setupWorkspace();
    const { store } = hook.result.current;
    vi.mocked(api.fetchAppSettings).mockRejectedValueOnce(new Error("Server unavailable"));
    await act(async () => { await client.resetQueries({ queryKey: ["app-settings"] }); });
    await waitFor(() => expect(hook.result.current.queries.appSettingsReady).toBe(true));
    await openCloud(hook);
    expect(store.getState().location).toEqual({ kind: "root" });
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("user-onedrive", { kind: "root" });
    expect(notify).toHaveBeenCalledWith({ key: "files:notifications.defaultUnavailable" }, "warning");
  });

  it("does not save a default from a failed directory request", async () => {
    const hook = await setupWorkspace();
    const { store } = hook.result.current;
    serverSettings.preferences.cloud_default_locations["user-onedrive"] = {
      account_id: "account-a", location: { kind: "id", value: "photos-id" },
    };
    await openCloud(hook);
    vi.mocked(api.fetchStorageFiles).mockRejectedValueOnce(new Error("Directory not found"));
    act(() => store.getState().commands.setLocation({ kind: "root" }));
    await waitFor(() => expect(hook.result.current.queries.files.error?.message).toBe("Directory not found"));
    act(() => store.getState().commands.setDefaultCloudPath());
    expect(api.patchAppSettings).not.toHaveBeenCalled();
    expect(serverSettings.preferences.cloud_default_locations["user-onedrive"].location)
      .toEqual({ kind: "id", value: "photos-id" });
  });
});

it("sends manual refreshes in live mode and later navigation in cache mode", async () => {
  const hook = mountStorage();
  const { store } = hook.result.current;
  await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
  const refreshed = listing(1);
  vi.mocked(api.fetchStorageFiles).mockResolvedValueOnce(refreshed);
  act(() => store.getState().commands.refreshFiles());
  await waitFor(() => expect(hook.result.current.queries.files.data).toEqual(refreshed));
  expect(api.fetchStorageFiles).toHaveBeenLastCalledWith("default-local", { kind: "root" }, true);
  act(() => store.getState().commands.setPath("another"));
  await waitFor(() => expect(api.fetchStorageFiles).toHaveBeenLastCalledWith("default-local", { kind: "path", value: "another" }));
});

describe("workspace session locations", () => {
  it("clears a deleted file source's memory and returns to the default local file source", async () => {
    const list = await api.fetchStorages();
    vi.mocked(api.fetchStorages).mockResolvedValue([...list, { ...list[0], storage_id: "second-local" }]);
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.selectStorage("second-local"));
    await waitFor(() => expect(readWorkspaceSession().session.locations["second-local"]).toBeDefined());
    act(() => store.getState().commands.setPath("即将删除的文件来源的位置"));
    await waitFor(() => expect(readWorkspaceSession().session.locations["second-local"].location)
      .toEqual({ kind: "path", value: "即将删除的文件来源的位置" }));
    vi.mocked(api.fetchStorages).mockResolvedValue(list);
    act(() => client.setQueryData(["storages"], list));
    await waitFor(() => expect(store.getState().storageId).toBe("default-local"));
    await waitFor(() => expect(hook.result.current.queries.ctx.locationReady).toBe(true));
    expect(store.getState().location).toEqual({ kind: "root" });
    expect(readWorkspaceSession().session.locations["second-local"]).toBeUndefined();
    expect(readWorkspaceSession().session.activeStorageId).toBe("default-local");
  });

  it("prunes remembered locations for inactive file sources after configuration changes", async () => {
    const list = await api.fetchStorages();
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({
      version: 1, activeStorageId: "default-local", locations: {
        "user-onedrive": { revision: 1, accountId: "account-a", location: { kind: "id", value: "old-directory" } },
      },
    }));
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(readWorkspaceSession().session.locations["user-onedrive"]).toBeDefined();
    const renamed = list.map((storage) => storage.storage_id === "user-onedrive" ? { ...storage, name: "新显示名称" } : storage);
    vi.mocked(api.fetchStorages).mockResolvedValue(renamed);
    act(() => client.setQueryData(["storages"], renamed));
    expect(readWorkspaceSession().session.locations["user-onedrive"]).toBeDefined();
    const changed = list.map((storage) => storage.storage_id === "user-onedrive" ? { ...storage, revision: 2 } : storage);
    vi.mocked(api.fetchStorages).mockResolvedValue(changed);
    act(() => client.setQueryData(["storages"], changed));
    await waitFor(() => expect(readWorkspaceSession().session.locations["user-onedrive"]).toBeUndefined());
    expect(store.getState().storageId).toBe("default-local");
  });

  it("clears cloud memory on disconnect before re-entering the same account", async () => {
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.selectStorage("user-onedrive"));
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.setLocation({ kind: "id", value: "directory-before-disconnect" }));
    await waitFor(() => expect(readWorkspaceSession().session.locations["user-onedrive"].location)
      .toEqual({ kind: "id", value: "directory-before-disconnect" }));
    act(() => client.setQueryData(["storage-auth", "user-onedrive", 1], { ...status(null), connected: false }));
    await waitFor(() => expect(readWorkspaceSession().session.locations["user-onedrive"]).toBeUndefined());
    expect(hook.result.current.queries.ctx.locationReady).toBe(false);
    act(() => store.getState().commands.restoreDefaultCloudPath());
    act(() => client.setQueryData(["storage-auth", "user-onedrive", 1], status("account-a")));
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.ctx.locationReady).toBe(true));
    expect(store.getState().location).toEqual({ kind: "root" });
  });

  it.each(["storage", "revision"] as const)("does not remember a late directory response after changing the %s", async (change) => {
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    const resolveDirectory = deferred<DirectoryListing>();
    vi.mocked(api.fetchStorageFiles).mockImplementationOnce(() => resolveDirectory.promise);
    act(() => store.getState().commands.setPath("迟到目录"));
    await waitFor(() => expect(hook.result.current.queries.files.isFetching).toBe(true));
    if (change === "storage") {
      act(() => store.getState().commands.selectStorage("user-onedrive"));
      await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
      act(() => store.getState().commands.restoreDefaultCloudPath());
      await waitFor(() => expect(readWorkspaceSession().session.locations["user-onedrive"]).toBeDefined());
    } else {
      const changed = client.getQueryData<StorageInfo[]>(["storages"])!.map((storage) =>
        storage.storage_id === "default-local" ? { ...storage, revision: 2, config: { root_path: "C:\\new-root" } } : storage);
      vi.mocked(api.fetchStorages).mockResolvedValue(changed);
      act(() => client.setQueryData(["storages"], changed));
      await waitFor(() => expect(readWorkspaceSession().session.locations["default-local"].revision).toBe(2));
    }
    await act(async () => { resolveDirectory.resolve({ ...listing(), location: { kind: "path", value: "迟到目录" } }); });
    await waitFor(() => expect(client.getQueryData(["files", "default-local", 1, { kind: "path", value: "迟到目录" }])).toBeDefined());
    expect(readWorkspaceSession().session.locations["default-local"])
      .toEqual({ revision: change === "storage" ? 1 : 2, accountId: null, location: { kind: "root" } });
    const activeId = change === "storage" ? "user-onedrive" : "default-local";
    expect(readWorkspaceSession().session.activeStorageId).toBe(activeId);
    expect(store.getState().storageId).toBe(activeId);
    expect(hook.result.current.queries.files.data?.storage_id).toBe(activeId);
    if (change === "storage") expect(readWorkspaceSession().session.locations[activeId].location).toEqual({ kind: "root" });
    expect(store.getState().location).toEqual({ kind: "root" });
  });

  it("restores the active cloud file source and canonical location after remount without reading root or the default", async () => {
    serverSettings.preferences.cloud_default_locations["user-onedrive"] = {
      account_id: "account-a", location: { kind: "id", value: "default-directory-id" },
    };
    vi.mocked(api.fetchStorageFiles).mockImplementation(async (storageId, location) => ({
      ...listing(), storage_id: storageId,
      provider: storages().find((storage) => storage.storage_id === storageId)!.provider_type,
      location,
    }));
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.selectStorage("user-onedrive"));
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    await waitFor(() => expect(hook.result.current.queries.appSettingsReady).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.setLocation({ kind: "id", value: "opaque-directory-id" }));
    await waitFor(() => expect(readWorkspaceSession().session.locations["user-onedrive"].location)
      .toEqual({ kind: "id", value: "opaque-directory-id" }));
    hook.unmount();
    client.clear();
    vi.mocked(api.fetchStorageFiles).mockClear();

    const refreshed = mountStorage();
    const { store: refreshedStore } = refreshed.result.current;
    await waitFor(() => expect(refreshed.result.current.queries.ctx.cloudAuthorized).toBe(true));
    await waitFor(() => expect(refreshed.result.current.queries.appSettingsReady).toBe(true));
    act(() => refreshedStore.getState().commands.refreshFiles());
    expect(api.fetchStorageFiles).not.toHaveBeenCalled();
    act(() => refreshedStore.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(refreshed.result.current.queries.files.isSuccess).toBe(true));
    expect(refreshedStore.getState().storageId).toBe("user-onedrive");
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("user-onedrive", { kind: "id", value: "opaque-directory-id" });
    expect(api.patchAppSettings).not.toHaveBeenCalled();
  });

  it("restores a local location before querying and starts at root in a fresh session", async () => {
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.setPath("工作目录"));
    await waitFor(() => expect(readWorkspaceSession().session.locations["default-local"].location)
      .toEqual({ kind: "path", value: "工作目录" }));
    hook.unmount();
    client.clear();
    vi.mocked(api.fetchStorageFiles).mockClear();
    const refreshed = mountStorage();
    await waitFor(() => expect(refreshed.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("default-local", { kind: "path", value: "工作目录" });
    refreshed.unmount();
    client.clear();
    window.sessionStorage.clear();
    const fresh = mountStorage();
    await waitFor(() => expect(fresh.result.current.queries.files.isSuccess).toBe(true));
    expect(fresh.result.current.store.getState().location).toEqual({ kind: "root" });
  });

  it.each(["{broken", JSON.stringify({ version: 2 }), JSON.stringify({
    version: 1, activeStorageId: "default-local", locations: { "default-local": {
      revision: 1, accountId: null, location: { kind: "id", value: 42 },
    } },
  })])("ignores invalid session data: %s", async (stored) => {
    window.sessionStorage.setItem(workspaceSessionKey, stored);
    const hook = mountStorage();
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    const { storageId, location } = hook.result.current.store.getState();
    expect(storageId).toBe("default-local");
    expect(location).toEqual({ kind: "root" });
  });

  it("does not reuse a location from an older storage revision", async () => {
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({
      version: 1, activeStorageId: "default-local", locations: { "default-local": {
        revision: 0, accountId: null, location: { kind: "path", value: "旧根目录下的位置" },
      } },
    }));
    const hook = mountStorage();
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("default-local", { kind: "root" });
  });

  it("uses the current account default instead of another account's remembered location", async () => {
    window.sessionStorage.setItem(workspaceSessionKey, JSON.stringify({
      version: 1, activeStorageId: "user-onedrive", locations: { "user-onedrive": {
        revision: 1, accountId: "account-b", location: { kind: "id", value: "other-account-directory" },
      } },
    }));
    serverSettings.preferences.cloud_default_locations["user-onedrive"] = {
      account_id: "account-a", location: { kind: "id", value: "current-account-directory" },
    };
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.ctx.cloudAuthorized).toBe(true));
    await waitFor(() => expect(hook.result.current.queries.appSettingsReady).toBe(true));
    act(() => store.getState().commands.restoreDefaultCloudPath());
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    expect(api.fetchStorageFiles).toHaveBeenCalledTimes(1);
    expect(api.fetchStorageFiles).toHaveBeenCalledWith("user-onedrive", { kind: "id", value: "current-account-directory" });
  });

  it("keeps the last successful location when navigation fails", async () => {
    const hook = mountStorage();
    const { store } = hook.result.current;
    await waitFor(() => expect(hook.result.current.queries.files.isSuccess).toBe(true));
    act(() => store.getState().commands.setPath("工作目录"));
    await waitFor(() => expect(readWorkspaceSession().session.locations["default-local"].location)
      .toEqual({ kind: "path", value: "工作目录" }));
    vi.mocked(api.fetchStorageFiles).mockRejectedValueOnce(new Error("Directory not found"));
    act(() => store.getState().commands.setPath("不存在的目录"));
    await waitFor(() => expect(hook.result.current.queries.files.isError).toBe(true));
    expect(readWorkspaceSession().session.locations["default-local"].location)
      .toEqual({ kind: "path", value: "工作目录" });
  });
});
