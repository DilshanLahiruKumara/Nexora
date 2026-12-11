import { DetectedMediaItem } from './protocol';
import { extractExtension, extractFilenameFromUrl, isSupportedHttpUrl } from './interception';

const MEDIA_MIME_PREFIXES = ['video/', 'audio/'];
const MEDIA_EXACT_MIMES = new Set([
  'application/vnd.apple.mpegurl',
  'application/x-mpegurl',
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

export function isBlockedNonMediaMime(contentType: string): boolean {
  const ct = contentType.split(';')[0].trim().toLowerCase();
  if (!ct) return false;
  return (
    NON_MEDIA_MIME_PREFIXES.some((p) => ct.startsWith(p)) ||
    NON_MEDIA_EXACT_MIMES.has(ct)
  );
}

export function isValidMediaItem(item: { mime_type?: string; url: string }): boolean {
  if (!item || !isSupportedHttpUrl(item.url)) return false;
  const ct = (item.mime_type || '').split(';')[0].trim().toLowerCase();
  if (isBlockedNonMediaMime(ct)) return false;
  if (ct && (MEDIA_MIME_PREFIXES.some((p) => ct.startsWith(p)) || MEDIA_EXACT_MIMES.has(ct))) {
    return true;
  }
  const ext = extractExtension(item.url);
  if ((!ct || ct === 'application/octet-stream' || ct === 'binary/octet-stream') && MEDIA_EXTENSIONS.has(ext)) {
    return true;
  }
  return false;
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

  for (const h of details.responseHeaders || []) {
    const name = h.name.toLowerCase();
    if (name === 'content-type' && h.value) {
      contentType = h.value.split(';')[0].trim().toLowerCase();
    } else if (name === 'content-length' && h.value) {
      const parsed = Number.parseInt(h.value.trim(), 10);
      if (Number.isFinite(parsed) && parsed > 0) {
        contentLength = parsed;
      }
    }
  }

  // Strictly reject HTML pages, scripts, CSS, JSON, fonts, and images even if URL ends in .mp4/.ts
  if (isBlockedNonMediaMime(contentType)) {
    return null;
  }

  const ext = extractExtension(details.url);
  const mimeMatch =
    MEDIA_MIME_PREFIXES.some((p) => contentType.startsWith(p)) ||
    MEDIA_EXACT_MIMES.has(contentType);
  const genericBinary =
    !contentType ||
    contentType === 'application/octet-stream' ||
    contentType === 'binary/octet-stream';
  const extMatch = genericBinary && MEDIA_EXTENSIONS.has(ext);

  if (!mimeMatch && !extMatch) {
    return null;
  }

  // Filter out tiny media tracking pixels or 2-second HLS chunk probes unless playlist/container
  const isPlaylist = ext === '.m3u8' || ext === '.mpd' || MEDIA_EXACT_MIMES.has(contentType);
  if (!isPlaylist && contentLength > 0 && contentLength < 64 * 1024) {
    return null;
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
