import { DetectedMediaItem } from './protocol';
import { extractExtension, extractFilenameFromUrl, isSupportedHttpUrl } from './interception';

const MEDIA_MIME_PREFIXES = ['video/', 'audio/'];
const PLAYLIST_MIMES = new Set([
  'application/vnd.apple.mpegurl',
  'application/x-mpegurl',
  'audio/mpegurl',
  'audio/x-mpegurl',
  'application/dash+xml',
]);
const NON_MEDIA_MIME_PREFIXES = ['text/', 'image/', 'font/'];
const NON_MEDIA_EXACT_MIMES = new Set([
  'application/javascript',
  'application/x-javascript',
  'application/json',
  'application/xml',
  'application/xhtml+xml',
  'application/wasm',
]);
const MEDIA_EXTENSIONS = new Set([
  '.mp4', '.m4v', '.mkv', '.webm', '.mov', '.ts', '.m3u8', '.mpd',
  '.mp3', '.aac', '.m4a', '.ogg', '.opus', '.flac', '.wav',
]);
const SEGMENT_SPAM_RE = /(?:^|[-_/])(seg|segment|chunk|frag|part)[-_]?\d{1,6}(?:[-_.?]|$)/i;

export function isBlockedNonMediaMime(contentType: string): boolean {
  const ct = contentType.split(';')[0].trim().toLowerCase();
  if (!ct) return false;
  return (
    NON_MEDIA_MIME_PREFIXES.some((p) => ct.startsWith(p)) ||
    NON_MEDIA_EXACT_MIMES.has(ct)
  );
}

export function isStreamingPlaylistItem(item: {
  url: string;
  mime_type?: string;
  is_page_url?: boolean;
}): boolean {
  if (!item) return false;
  if (item.is_page_url) return true;
  const ct = (item.mime_type || '').split(';')[0].trim().toLowerCase();
  if (PLAYLIST_MIMES.has(ct)) return true;
  const ext = extractExtension(item.url || '');
  return ext === '.m3u8' || ext === '.mpd';
}

export function isValidMediaItem(item: { mime_type?: string; url: string }): boolean {
  if (!item || !isSupportedHttpUrl(item.url)) return false;
  const ct = (item.mime_type || '').split(';')[0].trim().toLowerCase();
  if (isBlockedNonMediaMime(ct)) return false;
  if (ct && (MEDIA_MIME_PREFIXES.some((p) => ct.startsWith(p)) || PLAYLIST_MIMES.has(ct))) {
    return true;
  }
  const ext = extractExtension(item.url);
  if ((!ct || ct === 'application/octet-stream' || ct === 'binary/octet-stream') && MEDIA_EXTENSIONS.has(ext)) {
    return true;
  }
  return false;
}

export function parseContentRangeTotal(contentRange: string): number {
  const m = /bytes\s+\d+-\d+\/(\d+)/i.exec(contentRange.trim());
  if (!m) return 0;
  const total = Number.parseInt(m[1], 10);
  return Number.isFinite(total) && total > 0 ? total : 0;
}

/**
 * Prioritizes HLS/DASH manifests over raw segments and hides noisy `.ts` chunks
 * whenever a playlist manifest is already detected on the same tab.
 */
export function prioritizeMediaItems(items: DetectedMediaItem[]): DetectedMediaItem[] {
  const valid = items.filter((m) => isValidMediaItem(m));
  const hasPlaylist = valid.some((m) => isStreamingPlaylistItem(m));
  const filtered = hasPlaylist
    ? valid.filter((m) => {
        if (isStreamingPlaylistItem(m)) return true;
        const ext = extractExtension(m.url);
        const ct = (m.mime_type || '').split(';')[0].trim().toLowerCase();
        if (ext === '.ts' || ct === 'video/mp2t') return false;
        return true;
      })
    : valid;

  return filtered.sort((a, b) => {
    const aPl = isStreamingPlaylistItem(a) ? 1 : 0;
    const bPl = isStreamingPlaylistItem(b) ? 1 : 0;
    if (aPl !== bPl) return bPl - aPl;
    return b.detected_at - a.detected_at;
  });
}

export function parseMediaCandidate(
  details: chrome.webRequest.WebResponseHeadersDetails,
  tabTitle?: string,
  tabUrl?: string
): DetectedMediaItem | null {
  if (details.tabId < 0 || !isSupportedHttpUrl(details.url)) {
    return null;
  }

  let contentType = '';
  let contentLength = 0;
  let rangeTotal = 0;

  for (const h of details.responseHeaders || []) {
    const name = h.name.toLowerCase();
    if (name === 'content-type' && h.value) {
      contentType = h.value.split(';')[0].trim().toLowerCase();
    } else if (name === 'content-length' && h.value) {
      const parsed = Number.parseInt(h.value.trim(), 10);
      if (Number.isFinite(parsed) && parsed > 0) {
        contentLength = parsed;
      }
    } else if (name === 'content-range' && h.value) {
      rangeTotal = parseContentRangeTotal(h.value);
    }
  }

  if (rangeTotal > 0) {
    contentLength = rangeTotal;
  }

  // Strictly reject HTML pages, scripts, CSS, JSON, fonts, and images even if URL ends in .mp4/.ts
  if (isBlockedNonMediaMime(contentType)) {
    return null;
  }

  const ext = extractExtension(details.url);
  // Ignore fragmented DASH/CMAF chunk files (.m4s) outright.
  if (ext === '.m4s') {
    return null;
  }

  const mimeMatch =
    MEDIA_MIME_PREFIXES.some((p) => contentType.startsWith(p)) ||
    PLAYLIST_MIMES.has(contentType);
  const genericBinary =
    !contentType ||
    contentType === 'application/octet-stream' ||
    contentType === 'binary/octet-stream';
  const extMatch = genericBinary && MEDIA_EXTENSIONS.has(ext);

  if (!mimeMatch && !extMatch) {
    return null;
  }

  const isPlaylist = ext === '.m3u8' || ext === '.mpd' || PLAYLIST_MIMES.has(contentType);
  if (!isPlaylist) {
    // Filter out tiny media tracking pixels or chunk probes.
    if (contentLength > 0 && contentLength < 64 * 1024) {
      return null;
    }
    // Suppress small/numbered MPEG-TS segment spam.
    if (ext === '.ts' || contentType === 'video/mp2t') {
      if ((contentLength > 0 && contentLength < 2 * 1024 * 1024) || SEGMENT_SPAM_RE.test(details.url)) {
        return null;
      }
    }
  }

  const filename = extractFilenameFromUrl(details.url) || `media${ext || '.mp4'}`;
  const cleanUrl = details.url.split('#')[0];

  return {
    id: `${details.tabId}:${cleanUrl}`,
    tab_id: details.tabId,
    url: details.url,
    filename,
    mime_type: contentType || (isPlaylist ? 'application/vnd.apple.mpegurl' : 'video/mp4'),
    content_length: contentLength > 0 ? contentLength : undefined,
    source_page_url: tabUrl || details.initiator || undefined,
    tab_title: tabTitle || undefined,
    detected_at: Date.now(),
  };
}
