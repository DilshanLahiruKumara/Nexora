export interface InterceptionSettings {
  enabled: boolean;
  minSizeBytes: number;
  bypassHosts: string[];
  ignoredExtensions: string[];
  videoFloatingPanel: boolean;
  batchSelectionButton: boolean;
  miniProgressOverlay: boolean;
  askBeforeDownloading: boolean;
  dismissedOverlayHosts: string[];
}

export const DEFAULT_INTERCEPTION_SETTINGS: InterceptionSettings = {
  enabled: true,
  minSizeBytes: 1024 * 1024, // 1 MiB minimum unless explicit archive/binary extension matches
  bypassHosts: [],
  ignoredExtensions: ['.htm', '.html', '.txt', '.json', '.xml', '.css', '.js', '.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.ico', '.pdf'],
  videoFloatingPanel: true,
  batchSelectionButton: true,
  miniProgressOverlay: true,
  askBeforeDownloading: false,
  dismissedOverlayHosts: [],
};

const ALWAYS_INTERCEPT_EXTENSIONS = new Set([
  '.exe', '.msi', '.msix', '.zip', '.7z', '.rar', '.tar', '.gz', '.xz', '.zst',
  '.iso', '.img', '.bin', '.dmg', '.pkg', '.deb', '.rpm', '.appimage',
  '.mp4', '.mkv', '.webm', '.mov', '.avi', '.mp3', '.flac', '.wav', '.m4a',
]);

export function extractExtension(filenameOrUrl: string): string {
  try {
    const clean = filenameOrUrl.split('?')[0].split('#')[0];
    const lastDot = clean.lastIndexOf('.');
    const lastSlash = Math.max(clean.lastIndexOf('/'), clean.lastIndexOf('\\'));
    if (lastDot > lastSlash && lastDot !== -1) {
      return clean.slice(lastDot).toLowerCase();
    }
  } catch {
    // ignore malformed path
  }
  return '';
}

export function extractFilenameFromUrl(rawUrl: string): string {
  try {
    const u = new URL(rawUrl);
    const parts = u.pathname.split('/').filter(Boolean);
    const last = parts[parts.length - 1];
    if (last) return decodeURIComponent(last);
  } catch {
    // fallback below
  }
  return '';
}

export function isSupportedHttpUrl(rawUrl: string): boolean {
  return /^https?:\/\//i.test(rawUrl);
}

export function shouldInterceptDownload(
  url: string,
  filename: string,
  fileSize: number,
  mime: string,
  settings: InterceptionSettings,
  manualOverride = false
): boolean {
  if (!isSupportedHttpUrl(url)) {
    return false;
  }
  if (manualOverride) {
    return true;
  }
  if (!settings.enabled) {
    return false;
  }

  try {
    const host = new URL(url).hostname.toLowerCase();
    if (host === '127.0.0.1' || host === 'localhost') {
      // Never hijack downloads triggered from the Nexora Desktop UI itself unless user clicks context menu.
      return false;
    }
    if (settings.bypassHosts.some((h) => host === h.toLowerCase() || host.endsWith('.' + h.toLowerCase()))) {
      return false;
    }
  } catch {
    return false;
  }

  const ext = extractExtension(filename || url);
  if (ext && settings.ignoredExtensions.includes(ext)) {
    return false;
  }

  if (mime === 'application/x-bittorrent') {
    return false;
  }

  if (fileSize > 0 && fileSize < settings.minSizeBytes && !ALWAYS_INTERCEPT_EXTENSIONS.has(ext)) {
    return false;
  }

  if (fileSize <= 0 && ext && !ALWAYS_INTERCEPT_EXTENSIONS.has(ext) && mime.startsWith('text/')) {
    return false;
  }

  return true;
}

export async function loadInterceptionSettings(): Promise<InterceptionSettings> {
  try {
    const data = await chrome.storage.local.get('interceptionSettings');
    if (data?.interceptionSettings) {
      return { ...DEFAULT_INTERCEPTION_SETTINGS, ...data.interceptionSettings };
    }
  } catch {
    // use defaults
  }
  return { ...DEFAULT_INTERCEPTION_SETTINGS };
}

export async function saveInterceptionSettings(next: InterceptionSettings): Promise<void> {
  await chrome.storage.local.set({ interceptionSettings: next });
}
