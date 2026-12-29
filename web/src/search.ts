import { extractShortHost } from './downloadHelpers';
import { isActive, isFailed, isQueued } from './jobStatus';
import { Job } from './types';

const STATUS: Record<string, (j: Job) => boolean> = {
  active: isActive,
  queued: isQueued,
  waiting: (j) => j.status === 'waiting_network',
  paused: (j) => j.status === 'paused',
  completed: (j) => j.status === 'completed',
  done: (j) => j.status === 'completed',
  failed: isFailed,
  expired: (j) => j.status === 'needs_refresh',
};

/**
 * Plain words match the name, address or category. `status:`, `host:` and
 * `type:` (extension or category) narrow the list further.
 */
export function matchesSearch(job: Job, query: string): boolean {
  const words: string[] = [];
  for (const token of query.trim().toLowerCase().split(/\s+/)) {
    const match = /^(status|host|type):(.*)$/.exec(token);
    if (!match) {
      if (token) words.push(token);
      continue;
    }
    const [, field, value] = match;
    if (!value) continue; // still being typed
    if (field === 'status') {
      if (job.status !== value && !Object.entries(STATUS).some(([name, test]) => name.startsWith(value) && test(job))) {
        return false;
      }
    } else if (field === 'host') {
      if (!extractShortHost(job.url).toLowerCase().includes(value)) return false;
    } else {
      const wanted = value.replace(/^\./, '');
      const isExtension = job.filename.toLowerCase().endsWith(`.${wanted}`);
      if (!isExtension && !job.category.toLowerCase().startsWith(wanted)) return false;
    }
  }
  const phrase = words.join(' ');
  return !phrase || [job.filename, job.url, job.category].some((v) => v.toLowerCase().includes(phrase));
}
