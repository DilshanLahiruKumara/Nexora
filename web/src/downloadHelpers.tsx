import type { CategoryRule, Recipe } from './types';
import React from 'react';
import {
  AppWindow,
  CheckCircle2,
  Clock,
  File,
  FileArchive,
  FileText,
  Film,
  Folder,
  Inbox,
  Magnet,
  Music,
  Package,
} from 'lucide-react';

export const CategoryNavIcon: React.FC<{ id: string; className?: string }> = ({
  id,
  className = 'w-3.5 h-3.5 shrink-0',
}) => {
  const key = id.trim().toLowerCase();
  switch (key) {
    case 'all':
      return <Inbox className={className} />;
    case 'unfinished':
      return <Clock className={className} />;
    case 'finished':
      return <CheckCircle2 className={className} />;
    case 'archives':
      return <FileArchive className={className} />;
    case 'documents':
      return <FileText className={className} />;
    case 'music':
      return <Music className={className} />;
    case 'programs':
      return <AppWindow className={className} />;
    case 'torrents':
      return <Magnet className={className} />;
    case 'videos':
      return <Film className={className} />;
    default:
      return <Folder className={className} />;
  }
};

type FileVisualKind =
  | 'video'
  | 'archive'
  | 'program'
  | 'document'
  | 'audio'
  | 'torrent'
  | 'other';

function detectFileVisualKind(filename: string, category?: string): FileVisualKind {
  const cleanName = filename.split('?')[0].toLowerCase();
  const dotIdx = cleanName.lastIndexOf('.');
  const ext = dotIdx >= 0 ? cleanName.slice(dotIdx + 1) : '';
  const cat = (category || '').trim().toLowerCase();

  if (
    ['mp4', 'mkv', 'webm', 'mov', 'avi', 'flv', 'm4v', 'mpeg', 'mpg', 'wmv', 'ts'].includes(ext) ||
    cat === 'videos'
  ) {
    return 'video';
  }
  if (
    ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz', 'iso', 'dmg', 'img'].includes(ext) ||
    cat === 'archives'
  ) {
    return 'archive';
  }
  if (
    ['exe', 'msi', 'msix', 'appx', 'deb', 'rpm', 'apk', 'bin'].includes(ext) ||
    cat === 'programs'
  ) {
    return 'program';
  }
  if (
    ['pdf', 'doc', 'docx', 'ppt', 'pptx', 'xls', 'xlsx', 'txt', 'md', 'csv', 'epub'].includes(ext) ||
    cat === 'documents'
  ) {
    return 'document';
  }
  if (
    ['mp3', 'flac', 'm4a', 'aac', 'wav', 'ogg', 'opus', 'wma'].includes(ext) ||
    cat === 'music'
  ) {
    return 'audio';
  }
  if (ext === 'torrent' || cat === 'torrents') {
    return 'torrent';
  }
  return 'other';
}

const FILE_ICONS: Record<FileVisualKind, typeof File> = {
  video: Film,
  archive: FileArchive,
  program: Package,
  document: FileText,
  audio: Music,
  torrent: Magnet,
  other: File,
};

export const FileBadgeIcon: React.FC<{ filename: string; category?: string }> = ({ filename, category }) => {
  const Icon = FILE_ICONS[detectFileVisualKind(filename, category)];
  return <Icon className="h-4 w-4 shrink-0 text-fg3" />;
};

export function extractShortHost(rawUrl: string): string {
  const trimmed = (rawUrl || '').trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    return parsed.hostname.replace(/^www\./i, '') || trimmed;
  } catch {
    return trimmed.length > 48 ? `${trimmed.slice(0, 45)}...` : trimmed;
  }
}

/** Turns a Show in Folder / Open failure from the daemon into plain guidance. */
export function formatFileActionError(err: unknown): string {
  const msg = err instanceof Error ? err.message : '';
  if (/cannot find|no such file|not found/i.test(msg)) {
    return 'The file is no longer at its saved location. It may have been moved, renamed or deleted.';
  }
  if (/access is denied/i.test(msg)) return 'Windows denied access to this file.';
  return msg || 'Action failed';
}

// Keep original URLs for requests and explicit copy actions only.
export function displayAddress(value: string): string {
  return value.replace(/(https?:\/\/)[^/\s?#]+@/gi, '$1').replace(/[?#][^\s"'<>]*/g, '');
}

export function formatFriendlyError(raw?: string): string {
  const msg = displayAddress(raw || '').trim();
  if (!msg) return '';
  const lower = msg.toLowerCase();

  if (lower.includes('tls handshake timeout')) {
    return 'TLS handshake timeout — host did not respond';
  }
  if (lower.includes('http 404') || lower.includes('404 not found') || lower.includes('status 404')) {
    return 'File not found (HTTP 404)';
  }
  if (lower.includes('http 403') || lower.includes('403 forbidden') || lower.includes('status 403')) {
    return 'Access expired or forbidden (HTTP 403)';
  }
  if (lower.includes('http 401') || lower.includes('401 unauthorized') || lower.includes('status 401')) {
    return 'Authentication required or expired (HTTP 401)';
  }
  if (lower.includes('http 410') || lower.includes('410 gone') || lower.includes('status 410')) {
    return 'Download link expired (HTTP 410)';
  }
  if (lower.includes('http 429') || lower.includes('too many requests')) {
    return 'Rate limited by server (HTTP 429)';
  }
  if (/http 50[0234]|status 50[0234]|\b50[0234]\b/.test(lower)) {
    return 'Server error (HTTP 5xx) — try again';
  }
  if (lower.includes('connection refused')) {
    return 'Connection refused by host';
  }
  if (lower.includes('connection reset')) {
    return 'Connection reset by remote host';
  }
  if (lower.includes('no such host')) {
    return 'DNS lookup failed — host unreachable';
  }
  if (lower.includes('context deadline exceeded') || lower.includes('i/o timeout')) {
    return 'Request timed out — check connection';
  }
  if (lower.includes('no space left') || lower.includes('not enough space')) {
    return 'Insufficient disk space';
  }
  if (lower.includes('eof')) {
    return 'Unexpected connection drop (EOF)';
  }

  // Strip verbose wrapper prefixes like "preflight: preflight GET range=0-0: "
  const segments = msg.split(': ');
  const cleaned = segments.length > 2 ? segments.slice(-2).join(': ') : msg;
  return cleaned.length > 90 ? `${cleaned.slice(0, 87)}...` : cleaned;
}

// Derived hints stay out of save_dir. Only typed or picked paths override
// the queue's category rules when a user confirms the download.
export function destinationPreview(
  base: string, category: string, categories: CategoryRule[],
  auto: boolean, recipe?: Recipe, requested?: string,
): string {
  if (requested?.trim()) return requested.trim();
  const rule = categories.find(c => c.name.toLowerCase() === category.toLowerCase());
  if (rule?.remember_path && rule.save_dir?.trim()) return rule.save_dir.trim();
  const organize = recipe && !recipe.builtin ? recipe.auto_categorize : auto;
  if (!base) return '';
  if (!organize) return base;
  if (!category) return 'Automatic category folder';
  return base.replace(/[\\/]+$/, '') + '\\' + category;
}
