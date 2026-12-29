import React, { useEffect, useState } from 'react';
import { Check, Copy, X } from 'lucide-react';
import { api } from '../api';
import { formatFriendlyError } from '../downloadHelpers';
import { colorForInterface, formatBytes, formatSpeed, unitLabel } from '../format';
import { statusMeta } from '../jobStatus';
import { Job } from '../types';
import { XRayBlockMap } from './XRayBlockMap';

type InspectorTab = 'details' | 'segments' | 'connections';

interface Props {
  job: Job | null;
  onClose: () => void;
  onUpdated: () => void;
}

const CopyButton: React.FC<{ value: string; label: string }> = ({ value, label }) => {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      className="icon-btn"
      title={`Copy ${label}`}
      aria-label={`Copy ${label}`}
      onClick={() => {
        navigator.clipboard?.writeText(value);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      }}
    >
      {copied ? <Check className="h-3.5 w-3.5 text-ok" /> : <Copy className="h-3.5 w-3.5" />}
    </button>
  );
};

const Field: React.FC<{ label: string; value: string; mono?: boolean; copy?: boolean }> = ({
  label,
  value,
  mono,
  copy,
}) => (
  <div className="flex min-h-6 items-center gap-2">
    <span className="w-24 shrink-0 font-medium text-fg2 dark:text-zinc-300">{label}</span>
    <span className={`min-w-0 flex-1 select-text truncate ${mono ? 'font-mono' : ''}`} title={value}>
      {value}
    </span>
    {copy && <CopyButton value={value} label={label} />}
  </div>
);

/** Plain-language account of why a download is waiting, retrying or stopped. */
const Diagnostics: React.FC<{ job: Job }> = ({ job }) => {
  const [now, setNow] = useState(() => Date.now() / 1000);
  const waiting = job.status === 'waiting_network';
  useEffect(() => {
    if (!waiting) return;
    setNow(Date.now() / 1000);
    const timer = window.setInterval(() => setNow(Date.now() / 1000), 1000);
    return () => window.clearInterval(timer);
  }, [waiting, job.next_retry_at]);

  const retries = job.retry_count && job.max_retries ? `${job.retry_count} of ${job.max_retries}` : '';
  const lines: [string, string][] = [];
  if (waiting) {
    const left = Math.ceil((job.next_retry_at || 0) - now);
    lines.push([
      'Network',
      `No usable connection. ${left > 0 ? `Next try in ${left} s.` : 'Trying again now…'} Downloaded data is kept.`,
    ]);
  } else if (job.status === 'queued' && retries) {
    lines.push(['Retrying', `Attempt ${retries} is queued.`]);
  } else if (job.status === 'failed' && retries) {
    lines.push(['Retries', `Stopped after ${retries} automatic retries.`]);
  } else if (job.status === 'needs_refresh') {
    lines.push(['Next step', 'The link expired. Choose “Update Download Link” to continue from where it stopped.']);
  }
  if (job.error) lines.push([waiting ? 'Cause' : 'Last error', formatFriendlyError(job.error)]);
  if (job.single_stream_fallback && job.status !== 'completed') {
    lines.push(['Resume', 'This server does not support downloading in parts, so it uses one connection.']);
  }
  return (
    <>
      {lines.map(([label, value]) => (
        <Field key={label} label={label} value={value} />
      ))}
    </>
  );
};

const Options: React.FC<{ job: Job; onUpdated: () => void }> = ({ job, onUpdated }) => {
  const [limit, setLimit] = useState(() =>
    job.speed_limit_bps ? String(Number((job.speed_limit_bps / (1024 * 1024)).toFixed(2))) : '0'
  );
  const [action, setAction] = useState(job.completion_action || 'none');
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  const save = async (patch: Record<string, unknown>) => {
    setSaving(true);
    setError('');
    try {
      await api.updateJobOptions(job.id, patch);
      onUpdated();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not save');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line pt-2">
      <form
        className="flex items-center gap-1.5"
        onSubmit={(e) => {
          e.preventDefault();
          save({ speed_limit_bps: Math.round(Math.max(0, Number(limit) || 0) * 1024 * 1024) });
        }}
      >
        <label htmlFor="job-limit" className="text-fg2">
          Speed limit ({unitLabel('MB')}/s, 0 = unlimited)
        </label>
        <input
          id="job-limit"
          type="number"
          min={0}
          step="any"
          value={limit}
          onChange={(e) => setLimit(e.target.value)}
          className="field w-20"
        />
        <button type="submit" className="btn btn-outline" disabled={saving}>
          Apply
        </button>
      </form>
      <label className="flex items-center gap-1.5">
        <span className="text-fg2">When complete</span>
        <select
          value={action}
          disabled={saving}
          onChange={(e) => {
            setAction(e.target.value);
            save({ completion_action: e.target.value });
          }}
          className="field"
        >
          <option value="none">Do nothing</option>
          <option value="notify">Notify</option>
          <option value="open_folder">Open folder</option>
          <option value="open_file">Open file</option>
          <option value="shutdown">Shut down PC</option>
        </select>
      </label>
      {error && <span className="text-bad">{error}</span>}
    </div>
  );
};

const Connections: React.FC<{ job: Job }> = ({ job }) => {
  const adapters = job.interfaces || [];
  const workers = job.workers || [];
  const ids = adapters.map((a) => a.id);
  if (adapters.length === 0 && workers.length === 0) {
    return <p className="text-fg3">No open connections.</p>;
  }
  return (
    <div className="space-y-3">
      <table className="w-full text-left">
        <thead className="text-fg2">
          <tr>
            <th className="pr-3 font-medium">Adapter</th>
            <th className="pr-3 font-medium">Downloaded</th>
            <th className="pr-3 font-medium">Speed</th>
            <th className="pr-3 font-medium">Connections</th>
            <th className="font-medium">Reassigned parts</th>
          </tr>
        </thead>
        <tbody>
          {adapters.map((a) => (
            <tr key={a.id} className="border-t border-line">
              <td className="py-1 pr-3">
                <span
                  className="mr-1.5 inline-block h-1.5 w-1.5 rounded-full"
                  style={{ backgroundColor: colorForInterface(a.id, ids).hex }}
                />
                {a.name}
                {a.metered && <span className="ml-1.5 text-fg3">metered</span>}
              </td>
              <td className="pr-3">
                {formatBytes(a.downloaded_bytes)}
                {a.cap_bytes > 0 && ` of ${formatBytes(a.cap_bytes)}`}
              </td>
              <td className="pr-3">{formatSpeed(a.speed_bps)}</td>
              <td className="pr-3">{a.active_workers}</td>
              <td>{a.steals}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {workers.length > 0 && (
        <table className="w-full text-left">
          <thead className="text-fg2">
            <tr>
              <th className="pr-3 font-medium">#</th>
              <th className="pr-3 font-medium">Adapter</th>
              <th className="pr-3 font-medium">Downloaded</th>
              <th className="pr-3 font-medium">Speed</th>
              <th className="pr-3 font-medium">Byte range</th>
              <th className="font-medium">State</th>
            </tr>
          </thead>
          <tbody>
            {workers.map((w) => (
              <tr key={w.worker_id} className="border-t border-line">
                <td className="py-1 pr-3 text-fg3">{w.worker_id}</td>
                <td className="pr-3">{w.interface_name}</td>
                <td className="pr-3">{formatBytes(w.downloaded_bytes)}</td>
                <td className="pr-3">{formatSpeed(w.speed_bps)}</td>
                <td className="pr-3 text-fg3">
                  {formatBytes(w.range_start)} – {formatBytes(Math.max(w.range_start, w.range_end))}
                </td>
                <td>{w.state === 'Tail-Stealing' ? 'Helping finish' : w.state}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
};

export const InspectorDrawer: React.FC<Props> = ({ job, onClose, onUpdated }) => {
  const [tab, setTab] = useState<InspectorTab>('details');
  return (
    <section aria-label="Download details" className="flex h-60 max-h-[45%] shrink-0 flex-col border-t border-line bg-surface text-xs">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b border-line px-2">
        {(['details', 'segments', 'connections'] as const).map((id) => (
          <button
            key={id}
            type="button"
            onClick={() => setTab(id)}
            aria-pressed={tab === id}
            className={`h-8 border-b-2 px-2 ${
              tab === id ? 'border-accent text-fg' : 'border-transparent text-fg3 hover:text-fg'
            }`}
          >
            {id[0].toUpperCase() + id.slice(1)}
          </button>
        ))}
        <span className="ml-3 min-w-0 flex-1 truncate text-fg3">{job?.filename}</span>
        <button type="button" className="icon-btn" title="Close details" onClick={onClose}>
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-auto p-3">
        {!job && <p className="text-fg3">Select a download to see its details.</p>}
        {job && tab === 'details' && (
          <div className="space-y-1">
            <Field label="Status" value={statusMeta(job).label} />
            <Diagnostics job={job} />
            <Field label="Saved to" value={job.final_path} mono copy />
            <Field label="Address" value={job.url} mono copy />
            {job.sha256 && <Field label="SHA-256" value={job.sha256} mono copy />}
            <Field label="Queue" value={job.queue_id || 'main'} />
            {job.status !== 'completed' && <Options key={job.id} job={job} onUpdated={onUpdated} />}
          </div>
        )}
        {job && tab === 'segments' && (
          <XRayBlockMap cells={job.block_map || []} interfaces={job.interfaces || []} workers={job.workers || []} />
        )}
        {job && tab === 'connections' && <Connections job={job} />}
      </div>
    </section>
  );
};
