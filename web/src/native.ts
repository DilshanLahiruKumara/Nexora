declare global {
  interface Window {
    nexoraCompleted?: () => Promise<void> | void;
    nexoraSetTitle?: (title: string) => Promise<void> | void;
    nexoraResize?: (width: number, height: number) => Promise<void> | void;
    nexoraSetAlwaysOnTop?: (pinned: boolean) => Promise<void> | void;
    nexoraMinimizeToTray?: () => Promise<void> | void;
    nexoraCloseWindow?: () => Promise<void> | void;
    nexoraPickFolder?: (initialDir: string) => Promise<string>;
  }
}

export function isNativeWebView(): boolean {
  return typeof window.nexoraCloseWindow === 'function';
}

export async function nativeSetTitle(title: string): Promise<void> {
  document.title = title;
  try {
    await window.nexoraSetTitle?.(title);
  } catch {
    // ignore outside native host
  }
}

export async function nativeResize(width: number, height: number): Promise<void> {
  try {
    await window.nexoraResize?.(width, height);
  } catch {
    // ignore outside native host
  }
}

export async function nativeSetAlwaysOnTop(pinned: boolean): Promise<void> {
  try {
    await window.nexoraSetAlwaysOnTop?.(pinned);
  } catch {
    // ignore outside native host
  }
}

export async function nativeMinimizeToTray(): Promise<void> {
  try {
    if (window.nexoraMinimizeToTray) {
      await window.nexoraMinimizeToTray();
      return;
    }
  } catch {
    // fallback below
  }
  window.close();
}

export async function nativeCloseWindow(): Promise<void> {
  try {
    if (window.nexoraCloseWindow) {
      await window.nexoraCloseWindow();
      return;
    }
  } catch {
    // fallback below
  }
  window.close();
}

export async function nativePickFolder(initialDir: string): Promise<string> {
  try {
    if (window.nexoraPickFolder) {
      return (await window.nexoraPickFolder(initialDir || '')) || '';
    }
  } catch {
    // ignore
  }
  return '';
}
