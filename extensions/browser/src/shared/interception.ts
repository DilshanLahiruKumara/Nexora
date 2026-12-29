export interface InterceptionSettings {
  enabled: boolean;
  minSizeBytes: number;
  bypassHosts: string[];
  ignoredExtensions: string[];
  captureFileTypes: string[];
  excludedSites: string[];
  videoFloatingPanel: boolean;
  batchSelectionButton: boolean;
  miniProgressOverlay: boolean;
  askBeforeDownloading: boolean;
  dismissedOverlayHosts: string[];
}

export const DEFAULT_CAPTURE_FILE_TYPES: string[] = [
  '3GP', '7Z', 'AAC', 'AVI', 'BIN', 'BZ2', 'DMG', 'EXE', 'FLV', 'GZ',
  'IMG', 'ISO', 'M4A', 'M4V', 'MKV', 'MOV', 'MP3', 'MP4', 'MPEG', 'MPG',
  'MSI', 'OGG', 'PDF', 'PPT', 'PPTX', 'RAR', 'TAR', 'TGZ', 'WAV', 'WEBM',
  'WMV', 'ZIP',
];

export const DEFAULT_EXCLUDED_SITES: string[] = [
  '*.update.microsoft.com',
  '*.windowsupdate.com',
  'download.windowsupdate.com',
  '*.delivery.mp.microsoft.com',
  '*.msedge.net',
  'clients2.google.com',
  'clients2.googleusercontent.com',
  'update.googleapis.com',
  '*.gvt1.com',
  'addons.mozilla.org',
  '*.addons.mozilla.net',
];

export const DEFAULT_INTERCEPTION_SETTINGS: InterceptionSettings = {
  enabled: true,
  minSizeBytes: 1024 * 1024, // 1 MiB minimum unless captured file extension matches
  bypassHosts: [],
  ignoredExtensions: ['.htm', '.html', '.txt', '.json', '.xml', '.css', '.js', '.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.ico'],
  captureFileTypes: [...DEFAULT_CAPTURE_FILE_TYPES],
  excludedSites: [...DEFAULT_EXCLUDED_SITES],
  videoFloatingPanel: true,
  batchSelectionButton: true,
  miniProgressOverlay: false,
  askBeforeDownloading: true,
  dismissedOverlayHosts: [],
};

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

const UUID_OR_HEX_RE = /^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{24,})$/i;

export function looksLikeOpaqueFilename(name: string): boolean {
  const cleaned = name.replace(/\\/g, '/').split('/').pop()?.trim() || '';
  if (!cleaned || cleaned === '.' || cleaned === '..') return true;
  const lower = cleaned.toLowerCase();
  if (lower === 'download.bin' || lower === 'download') return true;
  const ext = extractExtension(cleaned);
  if (!ext) return true;
  const stem = cleaned.slice(0, cleaned.length - ext.length);
  return UUID_OR_HEX_RE.test(stem);
}

export function extractFilenameFromContentDisposition(cd: string): string {
  const trimmed = cd.trim();
  if (!trimmed) return '';
  const parts = trimmed.split(';');
  let fallback = '';
  for (const rawPart of parts) {
    const part = rawPart.trim();
    const lower = part.toLowerCase();
    if (lower.startsWith('filename*=')) {
      let val = part.slice('filename*='.length).trim().replace(/^["']|["']$/g, '');
      const idx = val.indexOf("''");
      if (idx >= 0) val = val.slice(idx + 2);
      try {
        const decoded = decodeURIComponent(val).trim();
        if (decoded) return decoded;
      } catch {
        if (val) return val;
      }
    } else if (lower.startsWith('filename=') && !fallback) {
      let val = part.slice('filename='.length).trim().replace(/^["']|["']$/g, '');
      if (val) {
        try {
          fallback = val.includes('%') ? decodeURIComponent(val).trim() : val;
        } catch {
          fallback = val;
        }
      }
    }
  }
  return fallback;
}

export function extractFilenameFromUrl(rawUrl: string): string {
  try {
    const u = new URL(rawUrl);
    const lowerParams = new Map<string, string>();
    u.searchParams.forEach((v, k) => {
      const kl = k.trim().toLowerCase();
      if (v && !lowerParams.has(kl)) lowerParams.set(kl, v);
    });

    const rcd = lowerParams.get('response-content-disposition');
    if (rcd) {
      const fromCD = extractFilenameFromContentDisposition(rcd);
      if (fromCD) return fromCD;
    }

    for (const key of ['filename', 'file', 'name']) {
      const val = lowerParams.get(key)?.trim().replace(/^["']|["']$/g, '');
      if (val && !/^https?:\/\//i.test(val)) {
        return val;
      }
    }

    const parts = u.pathname.split('/').filter(Boolean);
    const last = parts[parts.length - 1];
    if (last) return decodeURIComponent(last);
  } catch {
    // fallback below
  }
  return '';
}

export function resolveBestDownloadFilename(rawUrl: string, browserFilename?: string): string {
  const fromQueryUrl = extractFilenameFromUrl(rawUrl);
  const browserBase = browserFilename ? browserFilename.split(/[\\/]/).pop()?.trim() || '' : '';
  if (fromQueryUrl && !looksLikeOpaqueFilename(fromQueryUrl)) {
    if (!browserBase || looksLikeOpaqueFilename(browserBase)) {
      return fromQueryUrl;
    }
  }
  if (browserBase && !looksLikeOpaqueFilename(browserBase)) {
    return browserBase;
  }
  return fromQueryUrl || browserBase;
}

export function isSupportedHttpUrl(rawUrl: string): boolean {
  return /^https?:\/\//i.test(rawUrl);
}

export function matchesWildcardHost(host: string, pattern: string): boolean {
  const h = host.trim().toLowerCase();
  const pat = pattern.trim().toLowerCase();
  if (!h || !pat) return false;
  if (h === pat) return true;
  if (pat.startsWith('*.')) {
    const bare = pat.slice(2);
    const suffix = pat.slice(1);
    return h === bare || h.endsWith(suffix);
  }
  if (pat.includes('*') || pat.includes('?')) {
    const escaped = pat.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.');
    return new RegExp(`^${escaped}$`, 'i').test(h);
  }
  return h.endsWith('.' + pat);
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
      return false;
    }
    if (settings.bypassHosts?.some((h) => matchesWildcardHost(host, h))) {
      return false;
    }
    if (settings.excludedSites?.some((p) => matchesWildcardHost(host, p))) {
      return false;
    }
  } catch {
    return false;
  }

  if (mime === 'application/x-bittorrent') {
    return false;
  }

  const ext = extractExtension(filename || url);
  const extUpper = ext.replace(/^\./, '').toUpperCase();
  const capturedSet = new Set(
    (settings.captureFileTypes || DEFAULT_CAPTURE_FILE_TYPES).map((t) =>
      t.trim().replace(/^\./, '').toUpperCase()
    )
  );
  const isCapturedType = extUpper !== '' && capturedSet.has(extUpper);

  if (isCapturedType) {
    return true;
  }

  if (ext && settings.ignoredExtensions.includes(ext)) {
    return false;
  }

  if (fileSize > 0 && fileSize < settings.minSizeBytes) {
    return false;
  }

  if (fileSize <= 0 && ext && mime.startsWith('text/')) {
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
