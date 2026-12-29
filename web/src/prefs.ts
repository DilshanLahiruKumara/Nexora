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
