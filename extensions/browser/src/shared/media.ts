import { DetectedMediaItem } from './protocol';
import { extractExtension, extractFilenameFromUrl, isSupportedHttpUrl } from './interception';

const MEDIA_MIME_PREFIXES = ['video/', 'audio/'];
const MEDIA_EXACT_MIMES = new Set([
  'application/vnd.apple.mpegurl',
  'application/x-mpegurl',
  'application/dash+xml',
]);
const MEDIA_EXTENSIONS = new Set([
  '.mp4', '.m4v', '.mkv', '.webm', '.mov', '.ts', '.m3u8', '.mpd',
  '.mp3', '.aac', '.m4a', '.ogg', '.opus', '.flac', '.wav',
]);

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

  const ext = extractExtension(details.url);
  const mimeMatch =
    MEDIA_MIME_PREFIXES.some((p) => contentType.startsWith(p)) ||
    MEDIA_EXACT_MIMES.has(contentType);
  const extMatch = MEDIA_EXTENSIONS.has(ext);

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
