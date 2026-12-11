import React, { useEffect, useState } from 'react';
import {
  Activity,
  CheckSquare,
  ChevronDown,
  ChevronUp,
  Gauge,
  Minimize2,
  Pause,
  Pin,
  PinOff,
  Play,
  X,
} from 'lucide-react';
import { api } from '../api';
import { colorForInterface, formatBytes, formatETA, formatMbps, formatSpeed } from '../format';
import {
  nativeCloseWindow,
  nativeMinimizeToTray,
  nativeResize,
  nativeSetAlwaysOnTop,
  nativeSetTitle,
} from '../native';
import { Job, RoutingStatus, Settings } from '../types';
import { FileTypeIcon, routeBadgeLabel } from './CapturePopupView';
import { XRayBlockMap } from './XRayBlockMap';

interface Props {
  job: Job | null;
  settings: Settings | null;
  routingStatus: RoutingStatus | null;
  onCompleted: (job: Job) => void;
  onRefresh: () => void;
}

type PopupTab = 'status' | 'limiter' | 'completion';

const PRESET_CAPS_MIB = [2, 5, 10, 25];

export const TransferPopupView: React.FC<Props> = ({
  job,
  settings,
  routingStatus,
  onCompleted,
  onRefresh,
}) => {
  const [tab, setTab] = useState<PopupTab>('status');
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [customMiB, setCustomMiB] = useState('5');
  const [savingOpt, setSavingOpt] = useState(false);

  // Heartbeat every 2s keeps daemon from opening a duplicate Complete popup while Transfer window is open.
  useEffect(() => {
    if (!job?.id) return;
    api.transferHeartbeat(job.id).catch(() => {});
    const timer = window.setInterval(() => {
      api.transferHeartbeat(job.id).catch(() => {});
    }, 2000);
    return () => window.clearInterval(timer);
  }, [job?.id]);

  // Live titlebar percentage sync
  useEffect(() => {
    if (!job) return;
    const pct =
      job.total_size > 0
        ? Math.min(100, (job.downloaded_bytes / job.total_size) * 100)
        : job.status === 'completed'
        ? 100
        : 0;
    nativeSetTitle(`${pct.toFixed(1)}% • ${job.filename} — Nexora`);
  }, [job?.filename, job?.downloaded_bytes, job?.total_size, job?.status]);

  // Auto-morph into CompletePopupView on finish
  useEffect(() => {
    if (!job || job.status !== 'completed') return;
    if (settings?.show_complete_popup === false) return;
    const act = (job.completion_action || '').toLowerCase();
    if (act === '' || act === 'none' || act === 'notify' || act === 'show_complete') {
      onCompleted(job);
    }
  }, [job, settings?.show_complete_popup, onCompleted]);

  useEffect(() => {
    if (job?.speed_limit_bps && job.speed_limit_bps > 0) {
      setCustomMiB((job.speed_limit_bps / (1024 * 1024)).toFixed(1));
    }
  }, [job?.id]);

  const toggleDetails = async () => {
    const next = !detailsOpen;
    setDetailsOpen(next);
    await nativeResize(580, next ? 650 : 430);
  };

  const togglePin = async () => {
    const next = !pinned;
    setPinned(next);
    await nativeSetAlwaysOnTop(next);
  };

  if (!job) {
    return (
      <div className="h-screen w-screen bg-[#090D16] text-slate-300 flex items-center justify-center text-xs">
        Loading transfer telemetry...
      </div>
    );
  }

  const pct =
    job.total_size > 0
      ? Math.min(100, (job.downloaded_bytes / job.total_size) * 100)
      : job.status === 'completed'
      ? 100
      : 0;
  const route = routeBadgeLabel(routingStatus);
  const ifaceIds = (job.interfaces || []).map((i) => i.id);
  const workers = job.workers || [];
  const blockMap = job.block_map || [];
  const capActive = (job.speed_limit_bps ?? 0) > 0;

  const setCapMiB = async (mib: number) => {
    setSavingOpt(true);
    try {
      const bps = mib > 0 ? Math.round(mib * 1024 * 1024) : 0;
      await api.updateJobOptions(job.id, { speed_limit_bps: bps });
      onRefresh();
    } finally {
      setSavingOpt(false);
    }
  };

  const setCompletion = async (act: string) => {
    setSavingOpt(true);
    try {
      await api.updateJobOptions(job.id, { completion_action: act });
      onRefresh();
    } finally {
      setSavingOpt(false);
    }
  };

  const handleCancel = async () => {
    await api.jobAction(job.id, 'cancel');
    await nativeCloseWindow();
  };

  return (
    <div className="h-screen w-screen overflow-hidden bg-[#090D16] text-slate-100 flex flex-col p-4 gap-2.5 select-none">
      {/* Top Utility Strip */}
      <div className="shrink-0 flex items-center justify-between gap-2 pb-2 border-b border-slate-800/80">
        <div className="flex items-center gap-2.5 min-w-0">
          <div className="w-8 h-8 rounded-lg bg-cyan-500/10 border border-cyan-500/30 flex items-center justify-center shrink-0">
            <FileTypeIcon filename={job.filename} className="w-4 h-4" />
          </div>
          <div className="min-w-0">
            <div className="text-xs font-semibold truncate" title={job.filename}>
              {job.filename}
            </div>
            <div className="text-[10px] text-slate-400 truncate font-mono">{job.url}</div>
          </div>
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          <span
            className={`px-2 py-0.5 rounded-full text-[10px] font-medium border whitespace-nowrap ${
              route.tunneled
                ? 'bg-emerald-500/15 border-emerald-500/30 text-emerald-300'
                : 'bg-cyan-500/15 border-cyan-500/30 text-cyan-300'
            }`}
          >
            {route.label}
          </span>
          <button
            type="button"
            onClick={togglePin}
            title={pinned ? 'Unpin Always on Top' : 'Pin Always on Top'}
            className={`p-1.5 rounded-lg border transition ${
              pinned
                ? 'bg-cyan-500/20 border-cyan-500/40 text-cyan-300'
                : 'border-slate-800 text-slate-400 hover:bg-slate-800 hover:text-slate-200'
            }`}
          >
            {pinned ? <Pin className="w-3.5 h-3.5" /> : <PinOff className="w-3.5 h-3.5" />}
          </button>
          <button
            type="button"
            onClick={() => nativeMinimizeToTray()}
            title="Send Mini-Window to Tray (download continues)"
            className="p-1.5 rounded-lg border border-slate-800 text-slate-400 hover:bg-slate-800 hover:text-slate-200"
          >
            <Minimize2 className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      {/* 3 Sleek Nexora Pill Tabs */}
      <div className="shrink-0 inline-flex self-start rounded-xl bg-slate-900/90 p-1 border border-slate-800 text-[11px]">
        {[
          { id: 'status' as PopupTab, label: 'Download Status', icon: Activity },
          { id: 'limiter' as PopupTab, label: 'Speed Limiter', icon: Gauge },
          { id: 'completion' as PopupTab, label: 'On Completion', icon: CheckSquare },
        ].map((t) => {
          const Icon = t.icon;
          const active = tab === t.id;
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => setTab(t.id)}
              className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg font-medium transition ${
                active
                  ? 'bg-cyan-500 text-slate-950 font-semibold'
                  : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              <Icon className="w-3 h-3" />
              {t.label}
            </button>
          );
        })}
      </div>

      {/* Main Scroll-Safe Body */}
      <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
        {tab === 'status' && (
          <div className="flex-1 min-h-0 flex flex-col gap-2.5 overflow-hidden">
            {/* Aligned 2-Column Telemetry Card */}
            <div className="shrink-0 grid grid-cols-2 gap-x-5 gap-y-1.5 p-3 rounded-xl bg-slate-900/75 border border-slate-800/80 text-xs">
              <div className="flex items-center justify-between gap-2">
                <span className="text-slate-400 whitespace-nowrap">File Size</span>
                <span className="font-mono font-medium text-slate-200 whitespace-nowrap tabular-nums">
                  {job.total_size > 0 ? formatBytes(job.total_size) : 'Streaming'}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-slate-400 whitespace-nowrap">Transfer Rate</span>
                <span className="font-mono font-semibold text-cyan-400 whitespace-nowrap tabular-nums">
                  {formatSpeed(job.speed_bps)} &middot; {formatMbps(job.speed_bps)}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-slate-400 whitespace-nowrap">Downloaded</span>
                <span className="font-mono font-semibold text-slate-100 whitespace-nowrap tabular-nums">
                  {formatBytes(job.downloaded_bytes)} ({pct.toFixed(1)}%)
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-slate-400 whitespace-nowrap">Time Left</span>
                <span className="font-mono text-slate-200 whitespace-nowrap tabular-nums">
                  {job.status === 'active' ? formatETA(job.eta_seconds) : job.status}
                </span>
              </div>
              <div className="col-span-2 flex items-center justify-between gap-2 pt-1 border-t border-slate-800/70">
                <span className="text-slate-400 whitespace-nowrap">Resume Capability</span>
                <span
                  className={`font-medium whitespace-nowrap ${
                    job.single_stream_fallback ? 'text-amber-300' : 'text-emerald-400'
                  }`}
                >
                  {job.single_stream_fallback ? 'Single Stream (No Range)' : 'Verified Resumable'}
                </span>
              </div>
            </div>

            {/* Full-Width 0-100% Overall Progress Bar */}
            <div className="shrink-0 space-y-1">
              <div className="flex items-center justify-between text-[11px] font-mono">
                <span className="text-slate-400 capitalize">{job.status}</span>
                <span className="text-cyan-300 font-bold tabular-nums">{pct.toFixed(1)}%</span>
              </div>
              <div className="h-3 w-full rounded-full bg-slate-900 border border-slate-800 overflow-hidden shadow-inner">
                <div
                  className="h-full bg-gradient-to-r from-cyan-500 via-sky-400 to-emerald-400 transition-all duration-300"
                  style={{ width: `${pct}%` }}
                />
              </div>
              <div className="flex justify-between text-[9px] font-mono text-slate-500">
                <span>0%</span>
                <span>50%</span>
                <span>100%</span>
              </div>
            </div>

            {/* Always-Visible Multi-Connection Segmented File Progress Bar (0%-100%) */}
            <div className="shrink-0 space-y-1">
              <div className="flex items-center justify-between text-[11px]">
                <span className="text-slate-300 font-medium">Connection Segments (0%&ndash;100%)</span>
                <span className="font-mono text-[10px] px-2 py-0.5 rounded-full bg-slate-900 border border-slate-800 text-cyan-300">
                  {workers.length > 0 ? `${workers.length} streams` : job.status === 'active' ? '1 stream' : 'idle'}
                </span>
              </div>
              <div className="relative h-5 w-full rounded-lg bg-slate-900 border border-slate-800 overflow-hidden">
                {/* Persisted completed regions across the whole file */}
                {blockMap.length > 0 ? (
                  blockMap.map((cell, idx) => {
                    if (cell.state !== 'done') return null;
                    const leftPct = (idx / blockMap.length) * 100;
                    const widthPct = 100 / blockMap.length;
                    const c = cell.iface_id ? colorForInterface(cell.iface_id, ifaceIds).hex : '#10b981';
                    return (
                      <div
                        key={`done-${idx}`}
                        className="absolute inset-y-0 opacity-45"
                        style={{
                          left: `${leftPct}%`,
                          width: `${Math.max(0.5, widthPct)}%`,
                          backgroundColor: c,
                        }}
                      />
                    );
                  })
                ) : (
                  <div
                    className="absolute inset-y-0 left-0 bg-emerald-500/35 transition-all duration-300"
                    style={{ width: `${pct}%` }}
                  />
                )}

                {/* Active worker range slices + live download progress fill */}
                {job.total_size > 0 &&
                  workers.map((w) => {
                    if (w.range_end <= w.range_start) return null;
                    const leftPct = Math.max(0, Math.min(100, (w.range_start / job.total_size) * 100));
                    const span = Math.max(1, w.range_end - w.range_start);
                    const widthPct = Math.max(0.6, Math.min(100 - leftPct, (span / job.total_size) * 100));
                    const fillPct = Math.max(2, Math.min(100, (w.downloaded_bytes / span) * 100));
                    const c = colorForInterface(w.interface_id, ifaceIds);
                    return (
                      <div
                        key={`seg-${w.worker_id}`}
                        title={`Worker #${w.worker_id} (${w.interface_name}): ${formatBytes(w.downloaded_bytes)} / ${formatBytes(span)} • ${formatSpeed(w.speed_bps)}`}
                        className="absolute inset-y-0 border-r border-slate-950/80 bg-slate-800/35 overflow-hidden"
                        style={{ left: `${leftPct}%`, width: `${widthPct}%` }}
                      >
                        <div
                          className="h-full relative transition-all duration-300"
                          style={{ width: `${fillPct}%`, backgroundColor: c.hex }}
                        >
                          <div className="absolute right-0 inset-y-0 w-1 bg-white/75 animate-pulse" />
                        </div>
                      </div>
                    );
                  })}
              </div>
            </div>

            {/* Expandable Live X-Ray & Worker Table */}
            {detailsOpen && (
              <div className="flex-1 min-h-0 overflow-y-auto pr-1 space-y-2 pt-0.5">
                <XRayBlockMap
                  cells={blockMap}
                  interfaces={job.interfaces || []}
                  workers={workers}
                />
                <div className="rounded-xl border border-slate-800 bg-slate-950/70 overflow-hidden">
                  <div className="px-2.5 py-1.5 border-b border-slate-800 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
                    Live Connection Workers ({workers.length})
                  </div>
                  {workers.length === 0 ? (
                    <div className="px-2.5 py-2 text-[11px] text-slate-500">
                      Waiting for active worker streams...
                    </div>
                  ) : (
                    <table className="w-full text-[11px] font-mono">
                      <thead className="text-[10px] text-slate-500 bg-slate-900/70 font-sans">
                        <tr>
                          <th className="px-2.5 py-1 text-left">#</th>
                          <th className="px-2.5 py-1 text-left">Route / NIC</th>
                          <th className="px-2.5 py-1 text-right">Downloaded</th>
                          <th className="px-2.5 py-1 text-right">Speed</th>
                          <th className="px-2.5 py-1 text-right">Status</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-slate-800/60">
                        {workers.map((w) => {
                          const c = colorForInterface(w.interface_id, ifaceIds);
                          return (
                            <tr key={w.worker_id}>
                              <td className="px-2.5 py-1 text-slate-400">#{w.worker_id}</td>
                              <td className="px-2.5 py-1 font-sans truncate max-w-[140px]">
                                <span className="inline-flex items-center gap-1.5">
                                  <span className="w-1.5 h-1.5 rounded-full" style={{ backgroundColor: c.hex }} />
                                  {w.interface_name || w.interface_id}
                                </span>
                              </td>
                              <td className="px-2.5 py-1 text-right">{formatBytes(w.downloaded_bytes)}</td>
                              <td className="px-2.5 py-1 text-right text-cyan-400">{formatSpeed(w.speed_bps)}</td>
                              <td className="px-2.5 py-1 text-right text-slate-400">{w.state}</td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  )}
                </div>
              </div>
            )}
          </div>
        )}

        {tab === 'limiter' && (
          <div className="p-3 rounded-xl bg-slate-900/75 border border-slate-800 space-y-3 text-xs">
            <div className="flex items-center justify-between">
              <span className="font-medium text-slate-200">Per-Download Bandwidth Cap</span>
              <span className="font-mono text-cyan-400">
                {capActive ? formatSpeed(job.speed_limit_bps) : 'Unlimited'}
              </span>
            </div>
            <div className="flex flex-wrap gap-1.5">
              <button
                type="button"
                disabled={savingOpt}
                onClick={() => setCapMiB(0)}
                className={`px-2.5 py-1 rounded-lg border font-medium ${
                  !capActive
                    ? 'bg-cyan-500 text-slate-950 border-cyan-400 font-semibold'
                    : 'border-slate-700 hover:bg-slate-800'
                }`}
              >
                Unlimited
              </button>
              {PRESET_CAPS_MIB.map((m) => (
                <button
                  key={m}
                  type="button"
                  disabled={savingOpt}
                  onClick={() => {
                    setCustomMiB(String(m));
                    setCapMiB(m);
                  }}
                  className="px-2.5 py-1 rounded-lg border border-slate-700 hover:bg-slate-800 font-mono"
                >
                  {m} MiB/s
                </button>
              ))}
            </div>
            <div className="flex items-center gap-2">
              <input
                type="number"
                min={0.1}
                step={0.5}
                value={customMiB}
                onChange={(e) => setCustomMiB(e.target.value)}
                className="w-28 px-2.5 py-1 rounded-lg bg-slate-950 border border-slate-700 font-mono"
              />
              <span className="text-slate-400">MiB/s</span>
              <button
                type="button"
                disabled={savingOpt}
                onClick={() => setCapMiB(Number(customMiB) || 0)}
                className="ml-auto px-3 py-1 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold"
              >
                Apply Cap
              </button>
            </div>
          </div>
        )}

        {tab === 'completion' && (
          <div className="p-3 rounded-xl bg-slate-900/75 border border-slate-800 space-y-2.5 text-xs">
            <label className="block font-medium text-slate-200">When this download finishes:</label>
            <select
              value={job.completion_action || 'show_complete'}
              disabled={savingOpt}
              onChange={(e) => setCompletion(e.target.value)}
              className="w-full px-3 py-2 rounded-lg bg-slate-950 border border-slate-700 focus:border-cyan-500/60 focus:outline-none"
            >
              <option value="show_complete">Show Download Complete Dialog</option>
              <option value="open_file">Open File Automatically</option>
              <option value="open_folder">Show in Containing Folder</option>
              <option value="sleep">Sleep PC</option>
              <option value="shutdown">Shutdown PC (when Power Actions enabled)</option>
              <option value="none">Do Nothing</option>
            </select>
            <p className="text-[11px] text-slate-400">
              Power actions require &ldquo;Allow Power Actions&rdquo; enabled in Settings.
            </p>
          </div>
        )}
      </div>

      {/* Footer Buttons */}
      <div className="shrink-0 flex items-center justify-between gap-2 pt-2.5 border-t border-slate-800/80 text-xs">
        <button
          type="button"
          onClick={toggleDetails}
          className="inline-flex items-center gap-1 px-3 py-1.5 rounded-xl border border-slate-700 hover:bg-slate-800 text-slate-200 font-medium"
        >
          {detailsOpen ? (
            <>
              <ChevronUp className="w-3.5 h-3.5 text-cyan-400" /> Hide Details
            </>
          ) : (
            <>
              <ChevronDown className="w-3.5 h-3.5 text-cyan-400" /> Details
            </>
          )}
        </button>

        <div className="flex items-center gap-2">
          {job.status === 'active' || job.status === 'queued' ? (
            <button
              type="button"
              onClick={() => api.jobAction(job.id, 'pause').then(onRefresh)}
              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-amber-500/15 hover:bg-amber-500/25 border border-amber-500/35 text-amber-300 font-semibold"
            >
              <Pause className="w-3.5 h-3.5" /> Pause
            </button>
          ) : (
            <button
              type="button"
              onClick={() => api.jobAction(job.id, 'resume').then(onRefresh)}
              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-emerald-500/20 hover:bg-emerald-500/30 border border-emerald-500/35 text-emerald-300 font-semibold"
            >
              <Play className="w-3.5 h-3.5" /> Resume
            </button>
          )}
          <button
            type="button"
            onClick={handleCancel}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-500/30 bg-rose-500/10 hover:bg-rose-500/20 text-rose-300 font-medium"
          >
            <X className="w-3.5 h-3.5" /> Cancel
          </button>
        </div>
      </div>
    </div>
  );
};
