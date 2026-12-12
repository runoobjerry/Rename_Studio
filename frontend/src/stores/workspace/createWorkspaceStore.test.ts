import { StrictMode, createElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as api from "../../api/client";
import WorkspaceApp from "../../WorkspaceApp";
import { deferred } from "../../test/deferred";
import { appSettings, listing, previewResponse, providerDefinitions, status, storages } from "../../test/fixtures";
import { createWorkspaceStore } from "./createWorkspaceStore";
import { buildPreviewContextKey, derivePreviewData, deriveStorageContext } from "./selectors";
import type { DirectoryListing, PreviewResponse } from "../../types";

vi.mock("../../api/client", async (importOriginal) => {
  const { workspaceApiMock } = await import("../../test/workspaceApiMock");
  return workspaceApiMock(await importOriginal<typeof import("../../api/client")>());
});

describe("createWorkspaceStore (pure store unit tests)", () => {
  let queryClient: QueryClient;
  let notify: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    for (const value of Object.values(api)) if (vi.isMockFunction(value)) value.mockReset();
    window.sessionStorage.clear();
    queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    notify = vi.fn();
    vi.mocked(api.releaseStoragePreview).mockResolvedValue(undefined);
    vi.mocked(api.createStoragePreview).mockImplementation(async (_s, _l, ids) => previewResponse(ids));
  });

  afterEach(() => {
    cleanup();
    queryClient.clear();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  function makeStore() {
    const store = createWorkspaceStore({
      queryClient,
      notify,
      getTranslate: () => ((key: string) => key) as never,
      factoryResetSettings: async () => appSettings(),
      saveAppSettings: async () => appSettings(),
    });
    queryClient.setQueryData(["storages"], storages());
    queryClient.setQueryData(["storage-providers"], providerDefinitions());
    queryClient.setQueryData(["files", "default-local", 1, { kind: "root" }], listing(2));
    store.getState().commands.onDirectSessionReady();
    const ctx = deriveStorageContext(
      store.getState(),
      storages(),
      providerDefinitions(),
      true,
      undefined,
    );
    store.getState().commands.onWorkspaceSessionChanged(ctx.workspaceSession);
    return { store, ctx };
  }

  it("isolates independent store instances created by the factory", () => {
    const { store: storeA } = makeStore();
    const { store: storeB } = makeStore();
    storeA.getState().commands.selectAllFiles(["file-0.txt"]);
    expect(storeA.getState().selectedIds).toEqual(["file-0.txt"]);
    expect(storeB.getState().selectedIds).toEqual([]);
    storeA.getState().commands.dispose();
    storeB.getState().commands.dispose();
  });

  it("invalidates preview on selection change and releases late preview even if selection reverts", async () => {
    const { store, ctx } = makeStore();
    const pending = deferred<PreviewResponse>();
    vi.mocked(api.createStoragePreview).mockReturnValueOnce(pending.promise);

    store.getState().commands.selectAllFiles(["file-0.txt", "file-1.txt"]);
    store.getState().commands.requestPreview(true);
    expect(store.getState().pendingPreview).not.toBeNull();

    // Change selection and then revert to original selection while preview is in-flight
    store.getState().commands.toggleFile("file-0.txt");
    expect(store.getState().pendingPreview).toBeNull();
    store.getState().commands.toggleFile("file-0.txt");

    pending.resolve(previewResponse(["file-0.txt", "file-1.txt"], "late-preview"));
    await Promise.resolve();
    await Promise.resolve();

    expect(api.releaseStoragePreview).toHaveBeenCalledWith("default-local", "late-preview");
    expect(store.getState().pendingPreview).toBeNull();
    const contextKey = buildPreviewContextKey(ctx.workspaceSession, listing(2).items, [], store.getState().sort);
    expect(derivePreviewData(store.getState(), ctx.workspaceSession, contextKey)).toBeUndefined();

    // Follow-up preview must not be blocked
    store.getState().commands.requestPreview(true);
    await vi.waitFor(() => expect(store.getState().acceptedPreview).not.toBeNull());
    expect(store.getState().acceptedPreview?.response.preview_id).toBe("task-preview");
    store.getState().commands.dispose();
  });

  it.each(["success", "failure"])("ignores a late %s while the replacement preview is pending", async (outcome) => {
    const { store } = makeStore();
    const first = deferred<PreviewResponse>();
    const second = deferred<PreviewResponse>();
    vi.mocked(api.createStoragePreview).mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    const { commands } = store.getState();
    commands.selectAllFiles(["file-0.txt"]);
    commands.requestPreview();
    commands.toggleFile("file-1.txt");
    commands.requestPreview();
    const replacement = store.getState().pendingPreview;
    expect(replacement).not.toBeNull();

    if (outcome === "success") {
      first.resolve(previewResponse(["file-0.txt"], "old"));
      await first.promise;
      expect(api.releaseStoragePreview).toHaveBeenCalledWith("default-local", "old");
    } else {
      first.reject(new Error("Old request failed"));
      await expect(first.promise).rejects.toThrow("Old request failed");
    }
    expect(store.getState().pendingPreview).toBe(replacement);
    expect(store.getState().previewError).toBeNull();
    second.resolve(previewResponse(["file-0.txt", "file-1.txt"], "new"));
    await second.promise;
    expect(store.getState().acceptedPreview?.response.preview_id).toBe("new");
    expect(store.getState().pendingPreview).toBeNull();
    commands.dispose();
  });

  it("releases retained preview snapshot on dispose()", async () => {
    const { store } = makeStore();
    store.getState().commands.selectAllFiles(["file-0.txt"]);
    store.getState().commands.requestPreview(true);
    await vi.waitFor(() => expect(store.getState().acceptedPreview).not.toBeNull());

    store.getState().commands.dispose();
    expect(api.releaseStoragePreview).toHaveBeenCalledWith("default-local", "task-preview");
  });

  it("clears externalFlow back to idle on auth failure without leaking target state", async () => {
    const { store } = makeStore();
    const oneDrive = storages()[1];
    queryClient.setQueryData(["storage-auth", oneDrive.storage_id, oneDrive.revision], status("account-a"));

    const promise = store.getState().commands.openExternalTarget(
      {
        storage: { ...oneDrive, account_id: "account-a" },
        location: { kind: "id", value: "folder-1" },
        matchesAccount: (id) => id === "account-a",
        validateListing: () => {},
      },
      () => {},
      () => {},
    );
    expect(store.getState().externalFlow.kind).toBe("opening");

    // Simulate auth disconnecting
    queryClient.setQueryData(["storage-auth", oneDrive.storage_id, oneDrive.revision], status("account-a", false));
    store.getState().commands.onAuthSynced(false, null);

    await expect(promise).rejects.toMatchObject({ code: "auth_required" });
    expect(store.getState().externalFlow).toEqual({ kind: "idle" });
    store.getState().commands.dispose();
  });

  it("transitions externalFlow to failed on directory error and recovers on retry", async () => {
    const { store } = makeStore();
    const oneDrive = storages()[1];
    queryClient.setQueryData(["storage-auth", oneDrive.storage_id, oneDrive.revision], status("account-a"));

    const promise = store.getState().commands.openExternalTarget(
      {
        storage: { ...oneDrive, account_id: "account-a" },
        location: { kind: "id", value: "folder-1" },
        matchesAccount: (id) => id === "account-a",
        validateListing: () => {},
      },
      () => {},
      () => {},
    );

    store.getState().commands.onDirectorySettled({
      data: undefined,
      isSuccess: false,
      isFetching: false,
      isError: true,
      error: new Error("Temporary failure"),
    });

    await expect(promise).rejects.toThrow("Temporary failure");
    expect(store.getState().externalFlow.kind).toBe("failed");

    const recovered: DirectoryListing = {
      ...listing(1),
      storage_id: oneDrive.storage_id,
      provider: "onedrive",
      revision: oneDrive.revision,
      location: { kind: "id", value: "canonical-folder" },
    };
    store.getState().commands.onDirectorySettled({
      data: recovered,
      isSuccess: true,
      isFetching: false,
      isError: false,
      error: null,
    });

    expect(store.getState().externalFlow).toEqual({ kind: "idle" });
    expect(store.getState().location).toEqual({ kind: "id", value: "canonical-folder" });
    expect(
      queryClient.getQueryData(["files", oneDrive.storage_id, oneDrive.revision, { kind: "id", value: "canonical-folder" }]),
    ).toEqual(recovered);
    store.getState().commands.dispose();
  });

  it("resets failed externalFlow to idle when fallback to default-local occurs after storage removal", async () => {
    const { store } = makeStore();
    const oneDrive = storages()[1];
    queryClient.setQueryData(["storage-auth", oneDrive.storage_id, oneDrive.revision], status("account-a"));

    const promise = store.getState().commands.openExternalTarget(
      {
        storage: { ...oneDrive, account_id: "account-a" },
        location: { kind: "id", value: "folder-1" },
        matchesAccount: (id) => id === "account-a",
        validateListing: () => {},
      },
      () => {},
      () => {},
    );
    store.getState().commands.onDirectorySettled({
      data: undefined,
      isSuccess: false,
      isFetching: false,
      isError: true,
      error: new Error("Temporary failure"),
    });
    await expect(promise).rejects.toThrow("Temporary failure");
    expect(store.getState().externalFlow.kind).toBe("failed");

    // Simulate removing user-onedrive from storages list
    store.getState().commands.onStoragesSynced([storages()[0]], providerDefinitions(), true);
    expect(store.getState().storageId).toBe("default-local");
    expect(store.getState().externalFlow).toEqual({ kind: "idle" });
    store.getState().commands.dispose();
  });

  it("survives React.StrictMode mount-cleanup-remount and completes preview", async () => {
    vi.mocked(api.fetchAppSettings).mockResolvedValue(appSettings());
    vi.mocked(api.fetchStorages).mockResolvedValue(storages());
    vi.mocked(api.fetchStorageProviders).mockResolvedValue(providerDefinitions());
    vi.mocked(api.fetchStorageFiles).mockResolvedValue(listing(1));
    vi.mocked(api.fetchRules).mockResolvedValue([]);
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    );
    vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(() => ({
      x: 0, y: 0, top: 0, left: 0, bottom: 30, right: 1000, width: 1000, height: 30, toJSON: () => ({}),
    }));

    render(
      createElement(
        StrictMode,
        null,
        createElement(QueryClientProvider, { client: queryClient }, createElement(WorkspaceApp)),
      ),
    );

    fireEvent.click(await screen.findByRole("checkbox", { name: "选择文件 file-0.txt" }));
    fireEvent.click(screen.getByRole("button", { name: "刷新预览" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "开始修改" })).toBeEnabled());
  });
});
