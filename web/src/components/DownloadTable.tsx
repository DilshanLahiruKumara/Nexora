import React from 'react';
import {
  ChevronDown,
  ChevronUp,
  ExternalLink,
  FolderOpen,
  Info,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  SquareArrowOutUpRight,
  Trash2,
} from 'lucide-react';
import { FileBadgeIcon, extractShortHost, formatFriendlyError } from '../downloadHelpers';
import { formatBytes, formatETA, formatSpeed } from '../format';
import {
  SortKey,
  SortPref,
  canPause,
  canResume,
  canRetry,
  completedAt,
  progressPct,
  sizeOf,
  statusMeta,
} from '../jobStatus';
import { Job } from '../types';

export interface RowHandlers {
  select: (id: string, e: { ctrlKey: boolean; metaKey: boolean; shiftKey: boolean }) => void;
  toggle: (id: string) => void;
  details: (id: string) => void;
  menu: (job: Job, e: React.MouseEvent) => void;
  popOut: (job: Job) => void;
  openFile: (job: Job) => void;
  showInFolder: (job: Job) => void;
  pause: (job: Job) => void;
  resume: (job: Job) => void;
  retry: (job: Job) => void;
  refresh: (job: Job) => void;
  remove: (job: Job) => void;
}

interface Props {
  jobs: Job[];
  selected: Set<string>;
  handlers: RowHandlers;
}

interface TableProps extends Props {
  sort: SortPref | null;
  onSort: (key: SortKey) => void;
  onToggleAll: () => void;
}

const statusText = (job: Job): string => {
  const meta = statusMeta(job);
  if (job.status === 'active') return job.total_size > 0 ? `${progressPct(job).toFixed(0)}%` : meta.label;
  if (job.status === 'muxing') return `${meta.label} ${progressPct(job).toFixed(0)}%`;
  if (job.status === 'paused' && job.total_size > 0) return `Paused · ${progressPct(job).toFixed(0)}%`;
  return meta.label;
};

/** Tooltip text: the reason behind a failure or a wait, in plain words. */
const statusDetail = (job: Job): string => {
  if (job.status === 'waiting_network') return 'Reconnecting… the download resumes when the network is back.';
  return job.error ? formatFriendlyError(job.error) : statusMeta(job).label;
};

const Dot: React.FC<{ job: Job }> = ({ job }) => (
  <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${statusMeta(job).dot}`} />
);

const Bar: React.FC<{ job: Job }> = ({ job }) => (
  <div className="h-[3px] w-full overflow-hidden bg-line">
    <div className={`h-full ${statusMeta(job).bar}`} style={{ width: `${progressPct(job)}%` }} />
  </div>
);

const RowActions: React.FC<{ job: Job; handlers: RowHandlers }> = ({ job, handlers: h }) => {
  const button = (title: string, icon: React.ReactNode, run: () => void) => (
    <button type="button" className="icon-btn" title={title} aria-label={title} onClick={run}>
      {icon}
    </button>
  );
  const icon = 'h-3.5 w-3.5';
  return (
    <div
      className="flex items-center justify-end"
      onClick={(e) => e.stopPropagation()}
      onDoubleClick={(e) => e.stopPropagation()}
    >
      {job.status === 'completed' && (
        <>
          {button('Open file', <ExternalLink className={icon} />, () => h.openFile(job))}
          {button('Show in Folder', <FolderOpen className={icon} />, () => h.showInFolder(job))}
        </>
      )}
      {canPause(job) && button('Pause', <Pause className={icon} />, () => h.pause(job))}
      {canResume(job) && button('Resume', <Play className={icon} />, () => h.resume(job))}
      {canRetry(job) && button('Retry', <RotateCcw className={icon} />, () => h.retry(job))}
      {job.status === 'needs_refresh' &&
        button('Refresh address', <RefreshCw className={icon} />, () => h.refresh(job))}
      {button('Pop out window', <SquareArrowOutUpRight className={icon} />, () => h.popOut(job))}
      {button('Remove', <Trash2 className={icon} />, () => h.remove(job))}
      {button('Details', <Info className={icon} />, () => h.details(job.id))}
    </div>
  );
};

const COLUMNS: { key: SortKey; label: string; className: string }[] = [
  { key: 'name', label: 'Name', className: '' },
  { key: 'size', label: 'Size', className: 'hidden sm:table-cell w-[76px] text-right' },
  { key: 'progress', label: 'Progress', className: 'w-[148px]' },
  { key: 'speed', label: 'Speed', className: 'hidden md:table-cell w-[84px] text-right' },
  { key: 'eta', label: 'ETA', className: 'hidden md:table-cell w-[68px] text-right' },
  { key: 'source', label: 'Source', className: 'hidden xl:table-cell w-[150px]' },
  { key: 'completed', label: 'Completed', className: 'hidden lg:table-cell w-[116px]' },
];

const cell = (key: SortKey) => `truncate px-2 ${COLUMNS.find((c) => c.key === key)!.className}`;

const formatDate = (seconds: number): string =>
  seconds
    ? new Date(seconds * 1000).toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      })
    : '';

export const DownloadTable: React.FC<TableProps> = ({
  jobs,
  selected,
  handlers,
  sort,
  onSort,
  onToggleAll,
}) => (
  <table className="w-full table-fixed border-separate border-spacing-0 text-xs">
    <thead>
      <tr className="h-[30px] text-fg3">
        <th className="sticky top-0 z-10 w-8 border-b border-line bg-surface pl-3 text-left">
          <input
            type="checkbox"
            aria-label="Select all downloads"
            checked={jobs.length > 0 && jobs.every((j) => selected.has(j.id))}
            onChange={onToggleAll}
            className="accent-accent align-middle"
          />
        </th>
        {COLUMNS.map((c) => (
          <th
            key={c.key}
            aria-sort={sort?.key === c.key ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none'}
            className={`sticky top-0 z-10 border-b border-line bg-surface px-2 text-left font-medium ${c.className}`}
          >
            <button
              type="button"
              onClick={() => onSort(c.key)}
              className="inline-flex max-w-full items-center gap-1 hover:text-fg"
            >
              <span className="truncate">{c.label}</span>
              {sort?.key === c.key &&
                (sort.dir === 'asc' ? <ChevronUp className="h-3 w-3" /> : <ChevronDown className="h-3 w-3" />)}
            </button>
          </th>
        ))}
        {/* Zero-width column: row actions float over the row on hover. */}
        <th className="sticky top-0 z-10 w-0 border-b border-line bg-surface p-0" aria-label="Actions" />
      </tr>
    </thead>
    <tbody>
      {jobs.map((job) => {
        const isSelected = selected.has(job.id);
        const done = job.status === 'completed';
        const running = job.status === 'active';
        return (
          <tr
            key={job.id}
            tabIndex={0}
            aria-selected={isSelected}
            onClick={(e) => handlers.select(job.id, e)}
            data-job-id={job.id}
            onDoubleClick={() => handlers.popOut(job)}
            onContextMenu={(e) => handlers.menu(job, e)}
            className={`group h-[34px] cursor-default scroll-mt-[30px] outline-none focus-visible:outline-none ${isSelected ? 'bg-accent/10' : 'hover:bg-hover'} ${
              done && !isSelected ? 'text-fg3' : 'text-fg2'
            }`}
          >
            <td
              className={`border-b border-l-2 border-b-line pl-2.5 ${
                isSelected ? 'border-l-accent' : 'border-l-transparent'
              }`}
              onClick={(e) => e.stopPropagation()}
            >
              <input
                type="checkbox"
                aria-label={`Select ${job.filename}`}
                checked={isSelected}
                onChange={() => handlers.toggle(job.id)}
                className="accent-accent align-middle"
              />
            </td>
            <td className={`${cell('name')} border-b border-line`}>
              <div className="flex min-w-0 items-center gap-2">
                <FileBadgeIcon filename={job.filename} category={job.category} />
                <span className={`truncate ${done ? '' : 'text-fg'}`} title={job.filename}>
                  {job.filename}
                </span>
              </div>
            </td>
            <td className={`${cell('size')} border-b border-line`}>
              {sizeOf(job) > 0 ? formatBytes(sizeOf(job)) : '—'}
            </td>
            <td className={`${cell('progress')} border-b border-line`} title={statusDetail(job)}>
              <div className="flex items-center gap-1.5">
                <Dot job={job} />
                <span className="truncate">{statusText(job)}</span>
              </div>
              {!done && (
                <div className="mt-0.5">
                  <Bar job={job} />
                </div>
              )}
            </td>
            <td className={`${cell('speed')} border-b border-line`}>
              {running ? formatSpeed(job.speed_bps) : ''}
            </td>
            <td className={`${cell('eta')} border-b border-line`}>
              {running ? formatETA(job.eta_seconds) : ''}
            </td>
            <td className={`${cell('source')} border-b border-line`} title={job.url}>
              {extractShortHost(job.url)}
            </td>
            <td className={`${cell('completed')} border-b border-line`}>{formatDate(completedAt(job))}</td>
            <td className="relative w-0 border-b border-line p-0">
              <div className="invisible absolute inset-y-0 right-1 z-[5] flex items-center group-focus-within:visible group-hover:visible">
                <div className="rounded border border-line bg-raised px-0.5">
                  <RowActions job={job} handlers={handlers} />
                </div>
              </div>
            </td>
          </tr>
        );
      })}
    </tbody>
  </table>
);

export const DownloadCards: React.FC<Props> = ({ jobs, selected, handlers }) => (
  <ul className="space-y-1 p-2">
    {jobs.map((job) => {
      const isSelected = selected.has(job.id);
      const done = job.status === 'completed';
      const details = [
        statusText(job),
        done || !job.total_size
          ? formatBytes(sizeOf(job))
          : `${formatBytes(job.downloaded_bytes)} of ${formatBytes(job.total_size)}`,
        job.status === 'active' ? formatSpeed(job.speed_bps) : '',
        job.status === 'active' && job.eta_seconds > 0 ? `${formatETA(job.eta_seconds)} left` : '',
        extractShortHost(job.url),
      ].filter(Boolean);
      return (
        <li
          key={job.id}
          tabIndex={0}
          aria-selected={isSelected}
          onClick={(e) => handlers.select(job.id, e)}
          data-job-id={job.id}
          onDoubleClick={() => handlers.popOut(job)}
          onContextMenu={(e) => handlers.menu(job, e)}
          className={`flex cursor-default items-center gap-2.5 rounded-lg border border-l-2 border-line px-2.5 py-1.5 text-xs ${
            isSelected ? 'border-l-accent bg-accent/10' : 'bg-surface hover:bg-hover'
          }`}
        >
          <FileBadgeIcon filename={job.filename} category={job.category} />
          <div className="min-w-0 flex-1">
            <div className={`truncate text-[13px] ${done ? 'text-fg2' : 'font-medium text-fg'}`}>
              {job.filename}
            </div>
            <div className="flex items-center gap-1.5 text-fg3" title={statusDetail(job)}>
              <Dot job={job} />
              <span className="truncate">{details.join(' · ')}</span>
            </div>
            {!done && (
              <div className="mt-1">
                <Bar job={job} />
              </div>
            )}
          </div>
          <RowActions job={job} handlers={handlers} />
        </li>
      );
    })}
  </ul>
);
