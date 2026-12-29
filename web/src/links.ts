const LINK = /^(https?:\/\/[^\s"'<>]+|magnet:\?[^\s"'<>]+)$/i;

/** Every distinct http(s) or magnet link in a block of text, in order. */
export function extractLinks(text: string): string[] {
  const found = text
    .split(/\s+/)
    .map((s) => s.trim())
    .filter((s) => LINK.test(s));
  return Array.from(new Set(found));
}

export const isMagnet = (link: string) => /^magnet:/i.test(link);

const FILE_PATH =
  /\.(zip|rar|7z|tar|gz|tgz|bz2|xz|iso|img|dmg|exe|msi|msix|apk|deb|rpm|bin|pdf|docx?|xlsx?|pptx?|epub|mp4|mkv|webm|mov|avi|m4v|mp3|flac|m4a|wav|ogg|torrent)$/i;

/** True for a magnet link or a URL that points straight at a downloadable file. */
export function isDirectDownload(link: string): boolean {
  if (isMagnet(link)) return true;
  try {
    return FILE_PATH.test(new URL(link).pathname);
  } catch {
    return false;
  }
}

export function linkName(link: string): string {
  try {
    const url = new URL(link);
    if (isMagnet(link)) return url.searchParams.get('dn') || 'magnet link';
    return decodeURIComponent(url.pathname.split('/').filter(Boolean).pop() || url.hostname);
  } catch {
    return link.slice(0, 60);
  }
}
