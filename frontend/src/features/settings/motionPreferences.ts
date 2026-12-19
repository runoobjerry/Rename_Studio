import { useSyncExternalStore } from "react";

const REDUCED_MOTION_STORAGE_KEY = "rename_studio.reduced_motion";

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

function readReducedMotion(): boolean {
  try {
    return window.localStorage.getItem(REDUCED_MOTION_STORAGE_KEY) === "true";
  } catch {
    return false;
  }
}

function writeReducedMotion(enabled: boolean): void {
  try {
    window.localStorage.setItem(REDUCED_MOTION_STORAGE_KEY, String(enabled));
  } catch {
    return;
  }
  emitChange();
}

export function clearMotionPreferences(): void {
  try {
    window.localStorage.removeItem(REDUCED_MOTION_STORAGE_KEY);
  } catch {
    return;
  }
  emitChange();
}

export function useReducedMotionPreference(): [boolean, (enabled: boolean) => void] {
  const reducedMotion = useSyncExternalStore(subscribe, readReducedMotion);
  return [reducedMotion, writeReducedMotion];
}
