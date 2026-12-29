import { Job } from './types';

export type StatusFilter = 'all' | 'active' | 'queued' | 'completed' | 'failed';
export type SortKey = 'name' | 'size' | 'progress' | 'speed' | 'eta' | 'source' | 'completed';
export interface SortPref {
  key: SortKey;
  dir: 'asc' | 'desc';
}

export const isActive = (j: Job) => j.status === 'active' || j.status === 'muxing';
export const isQueued = (j: Job) => j.status === 'queued' || j.status === 'waiting_network';
export const isFailed = (j: Job) =>
  j.status === 'failed' || j.status === 'canceled' || j.status === 'needs_refresh';

export const canPause = (j: Job) => j.status === 'active' || isQueued(j);
export const canResume = (j: Job) => j.status === 'paused' || j.status === 'canceled';
export const canRetry = (j: Job) => j.status === 'failed';

export function matchesStatus(j: Job, filter: StatusFilter): boolean {
  switch (filter) {
    case 'active':
      return isActive(j);
    case 'queued':
      return isQueued(j);
    case 'completed':
      return j.status === 'completed';
    case 'failed':
      return isFailed(j);
    default:
      return true;
  }
}

export interface StatusMeta {
  label: string;
  /** Tailwind background class for the 6px status dot. */
  dot: string;
  /** Tailwind background class for the progress fill. */
  bar: string;
}

export function statusMeta(j: Job): StatusMeta {
  switch (j.status) {
    case 'active':
      return { label: 'Downloading', dot: 'bg-dot-active', bar: 'bg-accent' };
    case 'muxing':
      return { label: 'Converting', dot: 'bg-dot-active', bar: 'bg-accent' };
    case 'queued':
      return { label: 'Queued', dot: 'bg-fg3', bar: 'bg-fg3' };
    case 'waiting_network':
      return { label: 'Waiting for network', dot: 'bg-dot-wait', bar: 'bg-dot-wait' };
    case 'paused':
      return { label: 'Paused', dot: 'bg-dot-wait', bar: 'bg-fg3' };
    case 'completed':
      return { label: 'Completed', dot: 'bg-dot-done', bar: 'bg-dot-done' };
    case 'needs_refresh':
      return { label: 'Link expired', dot: 'bg-dot-fail', bar: 'bg-dot-fail' };
    case 'canceled':
      return { label: 'Canceled', dot: 'bg-fg3', bar: 'bg-fg3' };
    default:
      return { label: 'Failed', dot: 'bg-dot-fail', bar: 'bg-dot-fail' };
  }
}

export function progressPct(j: Job): number {
  if (j.status === 'completed') return 100;
  if (j.status === 'muxing') return Math.min(100, j.mux_progress ?? 0);
  return j.total_size > 0 ? Math.min(100, (j.downloaded_bytes / j.total_size) * 100) : 0;
}

export const sizeOf = (j: Job) => j.total_size || j.downloaded_bytes;
export const completedAt = (j: Job) => (j.status === 'completed' ? j.completed_at || j.updated_at : 0);

/** Active, then waiting/queued/paused, then failed/expired, then newest completions. */
function defaultRank(j: Job): number {
  switch (j.status) {
    case 'active':
    case 'muxing':
      return 0;
    case 'waiting_network':
      return 1;
    case 'queued':
      return 2;
    case 'paused':
      return 3;
    case 'completed':
      return 5;
    default:
      return 4;
  }
}

function defaultCompare(a: Job, b: Job): number {
  return (
    defaultRank(a) - defaultRank(b) ||
    completedAt(b) - completedAt(a) ||
    b.created_at - a.created_at ||
    a.id.localeCompare(b.id)
  );
}

const sortValue: Record<SortKey, (j: Job) => number | string> = {
  name: (j) => j.filename.toLowerCase(),
  size: sizeOf,
  progress: progressPct,
  speed: (j) => (j.status === 'active' ? j.speed_bps : 0),
  eta: (j) => (j.status === 'active' && j.eta_seconds > 0 ? j.eta_seconds : Number.MAX_SAFE_INTEGER),
  source: (j) => j.url.replace(/^[a-z]+:\/\/(www\.)?/i, '').toLowerCase(),
  completed: completedAt,
};

export function sortJobs(jobs: Job[], sort: SortPref | null): Job[] {
  if (!sort) return [...jobs].sort(defaultCompare);
  const value = sortValue[sort.key];
  const sign = sort.dir === 'asc' ? 1 : -1;
  return [...jobs].sort((a, b) => {
    const x = value(a);
    const y = value(b);
    const order =
      typeof x === 'string' ? x.localeCompare(y as string, undefined, { numeric: true }) : x - (y as number);
    return order * sign || defaultCompare(a, b);
  });
}
