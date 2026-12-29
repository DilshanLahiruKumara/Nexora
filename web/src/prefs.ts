import { useCallback, useState } from 'react';

/** State persisted in localStorage; falls back silently when storage is unavailable. */
export function usePersistentState<T>(key: string, initial: T): [T, (next: T) => void] {
  const [value, setValue] = useState<T>(() => {
    try {
      const raw = window.localStorage.getItem(key);
      return raw === null ? initial : (JSON.parse(raw) as T);
    } catch {
      return initial;
    }
  });
  const update = useCallback(
    (next: T) => {
      setValue(next);
      try {
        window.localStorage.setItem(key, JSON.stringify(next));
      } catch {
        // ignore storage errors
      }
    },
    [key]
  );
  return [value, update];
}

/** The theme is stored as a bare string so index.html can read it before React loads. */
export const THEME_KEY = 'nexora_theme';

export function readDarkTheme(): boolean {
  try {
    return window.localStorage.getItem(THEME_KEY) !== 'light';
  } catch {
    return true;
  }
}

const CLIPBOARD_KEY = 'nexora_clipboard_watch';

/** Off unless the user opts in. */
export function getClipboardWatch(): boolean {
  try {
    return window.localStorage.getItem(CLIPBOARD_KEY) === 'true';
  } catch {
    return false;
  }
}

export function setClipboardWatch(enabled: boolean): void {
  try {
    window.localStorage.setItem(CLIPBOARD_KEY, String(enabled));
    window.dispatchEvent(new Event('clipboard-watch-change'));
  } catch {
    // ignore storage errors
  }
}
