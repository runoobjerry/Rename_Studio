import { useSyncExternalStore } from "react";

const AUTO_EXPAND_STORAGE_KEY = "rename_studio.rule_editor_auto_expand";

const listeners = new Set<() => void>();

function emitChange() {
  for (const listener of listeners) {
    listener();
  }
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function readAutoExpandOnAdd(): boolean {
  try {
    return window.localStorage.getItem(AUTO_EXPAND_STORAGE_KEY) !== "false";
  } catch {
    return true;
  }
}

function writeAutoExpandOnAdd(enabled: boolean): void {
  try {
    window.localStorage.setItem(AUTO_EXPAND_STORAGE_KEY, String(enabled));
  } catch {
    return;
  }
  emitChange();
}

export function clearRuleEditorPreferences(): void {
  try {
    window.localStorage.removeItem(AUTO_EXPAND_STORAGE_KEY);
  } catch {
    return;
  }
  emitChange();
}

export function useAutoExpandOnAdd(): [boolean, (enabled: boolean) => void] {
  const autoExpandOnAdd = useSyncExternalStore(subscribe, readAutoExpandOnAdd);
  return [autoExpandOnAdd, writeAutoExpandOnAdd];
}
