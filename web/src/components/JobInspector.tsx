import React, { useState } from 'react';
import { Check, Copy, FolderOpen, Gauge, Activity, CheckSquare } from 'lucide-react';
import { api } from '../api';
import { colorForInterface, formatBytes, formatSpeed } from '../format';
import { Job } from '../types';
import { XRayBlockMap } from './XRayBlockMap';

interface Props {
  job: Job;
  onUpdated: () => void;
}

type InspectorTab = 'status' | 'limiter' | 'completion';

export const JobInspector: React.FC<Props> = ({ job, onUpdated }) => {
  const [tab, setTab] = useState<InspectorTab>('status');
  const [capEnabled, setCapEnabled] = useState((job.speed_limit_bps ?? 0) > 0);
  const [capMBps, setCapMBps] = useState(() =>
    job.speed_limit_bps && job.speed_limit_bps > 0
      ? Number((job.speed_limit_bps / (1024 * 1024)).toFixed(2))
      : 4
  );
  const [completionAction, setCompletionAction] = useState(job.completion_action || 'none');
  const [saving, setSaving] = useState(false);
  const [copied, setCopied] = useState(false);

  const ifaceIds = (job.interfaces || []).map((i) => i.id);
  const workers = job.workers || [];

  const applySpeedLimit = async (enabled: boolean, mibPerSec: number) => {
    setSaving(true);
    try {
      const bps = enabled && mibPerSec > 0 ? Math.round(mibPerSec * 1024 * 1024) : 0;
      await api.updateJobOptions(job.id, { speed_limit_bps: bps });
      onUpdated();
    } finally {
      setSaving(false);
    }
  };

  const applyCompletion = async (act: string) => {
    setCompletionAction(act);
    setSaving(true);
    try {
      await api.updateJobOptions(job.id, { completion_action: act });
      onUpdated();
    } finally {
      setSaving(false);
    }
  };

  const copySha = () => {
    if (!job.sha256) return;
    navigator.clipboard?.writeText(job.sha256);
    setCopied(true);
    setTimeout(() => setCopied(false), 1500);
  };

  return (
    <div className="mt-3 pt-3 border-t border-slate-200 dark:border-slate-800/80 space-y-3">
      {/* Inspector Sub-Tabs */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-xl bg-slate-100 dark:bg-slate-950 p-1 border border-slate-200 dark:border-slate-800 text-xs">
          {[
            { id: 'status' as InspectorTab, label: 'Download Status', icon: Activity },
            { id: 'limiter' as InspectorTab, label: 'Speed Limiter', icon: Gauge },
            { id: 'completion' as InspectorTab, label: 'On Completion', icon: CheckSquare },
          ].map((t) => {
            const Icon = t.icon;
            const active = tab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => setTab(t.id)}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg font-medium transition ${
                  active
                    ? 'bg-cyan-500 text-slate-950 font-semibold'
                    : 'text-slate-600 dark:text-slate-400 hover:text-slate-200'
                }`}
              >
                <Icon className="w-3.5 h-3.5" />
                {t.label}
              </button>
            );
          })}
        </div>

        <button
          type="button"
          onClick={() => api.openJobFolder(job.id)}
          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 dark:border-slate-700 text-xs font-medium hover:bg-slate-100 dark:hover:bg-slate-800"
        >
          <FolderOpen className="w-3.5 h-3.5 text-cyan-400" />
          Open Folder
        </button>
      </div>

      {tab === 'status' && (
        <div className="space-y-3">
          <XRayBlockMap
            cells={job.block_map || []}
            interfaces={job.interfaces || []}
            workers={workers}
          />

          {/* Live Per-Connection Breakdown Table (IDM-style) */}
          <div className="rounded-xl border border-slate-200 dark:border-slate-800 overflow-hidden bg-slate-50/70 dark:bg-slate-950/60">
            <div className="px-3 py-2 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between text-[11px] font-semibold uppercase tracking-wider text-slate-500">
              <span>Live Connection Workers ({workers.length})</span>
              <span className="font-mono normal-case">Queue: {job.queue_id || 'main'}</span>
            </div>
            {workers.length === 0 ? (
              <div className="px-3 py-3 text-xs text-slate-500">
                {job.status === 'active'
                  ? 'Establishing connections across bound interfaces...'
                  : `No active worker sockets (job state: ${job.status}).`}
              </div>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-xs text-left">
                  <thead className="text-[11px] text-slate-500 bg-slate-100/80 dark:bg-slate-900/80">
                    <tr>
                      <th className="px-3 py-1.5 font-medium">#</th>
                      <th className="px-3 py-1.5 font-medium">Interface</th>
                      <th className="px-3 py-1.5 font-medium">Downloaded</th>
                      <th className="px-3 py-1.5 font-medium">Speed</th>
                      <th className="px-3 py-1.5 font-medium">Byte Range</th>
                      <th className="px-3 py-1.5 font-medium">Status</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-200 dark:divide-slate-800/70 font-mono">
                    {workers.map((w) => {
                      const c = colorForInterface(w.interface_id, ifaceIds);
                      return (
                        <tr key={w.worker_id} className="hover:bg-slate-100/60 dark:hover:bg-slate-900/50">
                          <td className="px-3 py-1.5 text-slate-400">#{w.worker_id}</td>
                          <td className="px-3 py-1.5 font-sans">
                            <span className="inline-flex items-center gap-1.5">
                              <span className="w-2 h-2 rounded-full" style={{ backgroundColor: c.hex }} />
                              {w.interface_name}
                            </span>
                          </td>
                          <td className="px-3 py-1.5">{formatBytes(w.downloaded_bytes)}</td>
                          <td className="px-3 py-1.5 text-cyan-400">{formatSpeed(w.speed_bps)}</td>
                          <td className="px-3 py-1.5 text-slate-500">
                            {formatBytes(w.range_start)} – {formatBytes(Math.max(w.range_start, w.range_end))}
                          </td>
                          <td className="px-3 py-1.5 font-sans">
                            <span
                              className={`px-2 py-0.5 rounded-full text-[11px] ${
                                w.state === 'Tail-Stealing'
                                  ? 'bg-amber-500/15 text-amber-300'
                                  : w.state === 'Retrying'
                                  ? 'bg-rose-500/15 text-rose-300'
                                  : 'bg-cyan-500/15 text-cyan-300'
                              }`}
                            >
                              {w.state}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}

      {tab === 'limiter' && (
        <div className="rounded-xl border border-slate-200 dark:border-slate-800 p-4 bg-slate-50/70 dark:bg-slate-950/60 space-y-3 text-xs">
          <label className="flex items-center justify-between cursor-pointer">
            <div>
              <div className="font-semibold">Live Per-Job Speed Limiter</div>
              <div className="text-slate-500">Caps read throughput for this job dynamically without pausing connections.</div>
            </div>
            <input
              type="checkbox"
              checked={capEnabled}
              onChange={(e) => {
                const next = e.target.checked;
                setCapEnabled(next);
                applySpeedLimit(next, capMBps);
              }}
              className="rounded border-slate-600 text-cyan-500"
            />
          </label>

          {capEnabled && (
            <div className="flex flex-wrap items-center gap-3 pt-1">
              <input
                type="range"
                min={0.25}
                max={50}
                step={0.25}
                value={capMBps}
                onChange={(e) => setCapMBps(Number(e.target.value))}
                className="flex-1 accent-cyan-400"
              />
              <input
                type="number"
                min={0.1}
                step={0.1}
                value={capMBps}
                onChange={(e) => setCapMBps(Number(e.target.value))}
                className="w-24 px-2.5 py-1.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 font-mono"
              />
              <span className="text-slate-400">MiB/s</span>
              <button
                type="button"
                disabled={saving}
                onClick={() => applySpeedLimit(true, capMBps)}
                className="px-3 py-1.5 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold"
              >
                {saving ? 'Applying...' : 'Apply Cap'}
              </button>
            </div>
          )}
        </div>
      )}

      {tab === 'completion' && (
        <div className="rounded-xl border border-slate-200 dark:border-slate-800 p-4 bg-slate-50/70 dark:bg-slate-950/60 space-y-3 text-xs">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="space-y-1">
              <label className="block font-semibold text-slate-400">Action When Transfer Completes</label>
              <select
                value={completionAction}
                disabled={saving}
                onChange={(e) => applyCompletion(e.target.value)}
                className="w-full px-3 py-2 rounded-xl border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900"
              >
                <option value="none">Do Nothing (Leave in Queue)</option>
                <option value="notify">Notify Only</option>
                <option value="open_folder">Open Containing Folder</option>
                <option value="open_file">Open Downloaded File</option>
                <option value="shutdown">Shutdown PC When Complete</option>
              </select>
            </div>

            <div className="space-y-1">
              <label className="block font-semibold text-slate-400">Destination File</label>
              <div className="px-3 py-2 rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 font-mono truncate">
                {job.final_path}
              </div>
            </div>
          </div>

          {job.sha256 && (
            <div className="flex items-center justify-between gap-2 pt-1 border-t border-slate-200 dark:border-slate-800">
              <span className="font-mono text-emerald-400 truncate">SHA-256: {job.sha256}</span>
              <button
                type="button"
                onClick={copySha}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-700 hover:bg-slate-800 shrink-0"
              >
                {copied ? <Check className="w-3.5 h-3.5 text-emerald-400" /> : <Copy className="w-3.5 h-3.5" />}
                {copied ? 'Copied' : 'Copy SHA-256'}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
};
