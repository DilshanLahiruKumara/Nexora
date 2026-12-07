import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Download,
  Network,
  Sliders,
  Plus,
  Pause,
  Play,
  RotateCcw,
  Trash2,
  Sun,
  Moon,
  Search,
  ChevronDown,
  ChevronUp,
  Zap,
  ShieldCheck,
  RefreshCw,
  Film,
} from 'lucide-react';
import { api, bootstrapSessionToken, connectTelemetryWS } from './api';
import { formatBytes, formatETA, formatSpeed } from './format';
import {
  DetectedMedia,
  InterfaceOverview,
  Job,
  JobStatus,
  PoliteTelemetry,
  Recipe,
  Settings,
} from './types';
import { SpeedGraph, SpeedPoint } from './components/SpeedGraph';
import { XRayBlockMap } from './components/XRayBlockMap';
import { AddDownloadModal } from './components/AddDownloadModal';
import { RefreshAddressModal } from './components/RefreshAddressModal';
import { InterfacesView } from './components/InterfacesView';
import { MediaView } from './components/MediaView';
import { SettingsRecipesView } from './components/SettingsRecipesView';

type NavTab = 'downloads' | 'media' | 'interfaces' | 'settings';
type StatusFilter = 'all' | 'active' | 'queued' | 'completed' | 'failed';

export const App: React.FC = () => {
  const [dark, setDark] = useState(true);
  const [tab, setTab] = useState<NavTab>('downloads');
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [search, setSearch] = useState('');
  const [wsConnected, setWsConnected] = useState(false);

  const [jobs, setJobs] = useState<Job[]>([]);
  const [detectedMedia, setDetectedMedia] = useState<DetectedMedia[]>([]);
  const [interfaces, setInterfaces] = useState<InterfaceOverview[]>([]);
  const [recipes, setRecipes] = useState<Recipe[]>([]);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [polite, setPolite] = useState<PoliteTelemetry | null>(null);
  const [speedHistory, setSpeedHistory] = useState<SpeedPoint[]>([]);

  const [expandedJobId, setExpandedJobId] = useState<string | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [refreshJob, setRefreshJob] = useState<Job | null>(null);

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
  }, [dark]);

  const loadInitial = useCallback(async () => {
    bootstrapSessionToken();
    try {
      const [jRes, iRes, rRes, sRes, mRes] = await Promise.all([
        api.getJobs(),
        api.getInterfaces(),
        api.getRecipes(),
        api.getSettings(),
        api.getDetectedMedia(),
      ]);
      setJobs(jRes.jobs || []);
      setInterfaces(iRes.interfaces || []);
      setRecipes(rRes.recipes || []);
      setSettings(sRes);
      setDetectedMedia(mRes.media || []);
    } catch {
      // handled gracefully via reconnect
    }
  }, []);

  useEffect(() => {
    loadInitial();
    const disconnect = connectTelemetryWS(
      (frame) => {
        setJobs(frame.jobs || []);
        setInterfaces(frame.interfaces || []);
        setPolite(frame.polite || null);
        setSettings(frame.settings || null);
        if (frame.media) {
          setDetectedMedia(frame.media);
        }

        setSpeedHistory((prev) => {
          const next: SpeedPoint = {
            ts: frame.timestamp,
            totalBps: frame.total_speed_bps || 0,
            perIface: frame.interface_speeds || {},
            rttMs: frame.polite?.current_rtt_ms || 0,
          };
          const merged = [...prev, next];
          return merged.length > 60 ? merged.slice(merged.length - 60) : merged;
        });

        // Auto-expand X-Ray for the first active download if none selected.
        setExpandedJobId((cur) => {
          if (cur) return cur;
          const active = (frame.jobs || []).find((j) => j.status === 'active');
          return active ? active.id : null;
        });
      },
      (ok) => setWsConnected(ok)
    );
    return disconnect;
  }, [loadInitial]);

  // Keyboard shortcuts: Ctrl+N (Add), Escape (Close modal), Space (Pause/Resume active)
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'n') {
        e.preventDefault();
        setAddOpen(true);
      } else if (e.key === 'Escape' && addOpen) {
        setAddOpen(false);
      } else if (
        e.code === 'Space' &&
        !addOpen &&
        document.activeElement?.tagName !== 'INPUT' &&
        document.activeElement?.tagName !== 'SELECT'
      ) {
        const target = jobs.find((j) => j.id === expandedJobId) || jobs[0];
        if (!target) return;
        e.preventDefault();
        if (target.status === 'active' || target.status === 'queued') {
          api.jobAction(target.id, 'pause');
        } else if (target.status === 'paused' || target.status === 'failed') {
          api.jobAction(target.id, 'resume');
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [addOpen, jobs, expandedJobId]);

  const filteredJobs = useMemo(() => {
    const q = search.trim().toLowerCase();
    return jobs.filter((j) => {
      if (filter !== 'all') {
        if (filter === 'failed') {
          if (j.status !== 'failed' && j.status !== 'canceled' && j.status !== 'needs_refresh') return false;
        } else if (j.status !== filter) {
          return false;
        }
      }
      if (!q) return true;
      return (
        j.filename.toLowerCase().includes(q) ||
        j.url.toLowerCase().includes(q) ||
        j.category.toLowerCase().includes(q)
      );
    });
  }, [jobs, filter, search]);

  const ifaceNames = useMemo(
    () => interfaces.map((i) => i.interface.friendly_name),
    [interfaces]
  );

  const statusBadge = (st: JobStatus) => {
    const map: Record<JobStatus, string> = {
      active: 'bg-cyan-500/15 text-cyan-400 border-cyan-500/30',
      muxing: 'bg-violet-500/15 text-violet-300 border-violet-500/30',
      queued: 'bg-sky-500/15 text-sky-400 border-sky-500/30',
      paused: 'bg-amber-500/15 text-amber-400 border-amber-500/30',
      needs_refresh: 'bg-amber-500/20 text-amber-300 border-amber-500/40',
      completed: 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30',
      failed: 'bg-rose-500/15 text-rose-400 border-rose-500/30',
      canceled: 'bg-slate-500/15 text-slate-400 border-slate-500/30',
    };
    return map[st] || map.queued;
  };

  return (
    <div className="min-h-screen bg-slate-100 dark:bg-slate-950 text-slate-900 dark:text-slate-100 flex">
      {/* Sidebar */}
      <aside className="w-60 shrink-0 border-r border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/60 backdrop-blur flex flex-col justify-between p-4">
        <div className="space-y-6">
          <div className="flex items-center justify-between px-2">
            <div className="flex items-center gap-2.5">
              <div className="w-8 h-8 rounded-xl bg-gradient-to-br from-cyan-400 to-blue-600 flex items-center justify-center shadow-lg shadow-cyan-500/20">
                <Zap className="w-4 h-4 text-white" />
              </div>
              <div>
                <div className="font-bold tracking-tight text-base leading-none">Nexora</div>
                <div className="text-[10px] text-slate-500 mt-0.5">Multi-Net Engine</div>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setDark((d) => !d)}
              title="Toggle Dark / Light Theme"
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-200 hover:bg-slate-200 dark:hover:bg-slate-800"
            >
              {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
          </div>

          <button
            type="button"
            onClick={() => setAddOpen(true)}
            className="w-full inline-flex items-center justify-center gap-2 px-4 py-2.5 rounded-xl bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold text-sm shadow-lg shadow-cyan-500/20"
          >
            <Plus className="w-4 h-4" />
            Add Download
            <span className="text-[10px] opacity-70 ml-1 font-mono">Ctrl+N</span>
          </button>

          <nav className="space-y-1 text-sm">
            {[
              { id: 'downloads' as NavTab, label: 'Downloads', icon: Download, count: jobs.length },
              {
                id: 'media' as NavTab,
                label: 'Media & Video',
                icon: Film,
                count: detectedMedia.length,
              },
              {
                id: 'interfaces' as NavTab,
                label: 'Interfaces & Budgets',
                icon: Network,
                count: interfaces.length,
              },
              { id: 'settings' as NavTab, label: 'Recipes & Settings', icon: Sliders },
            ].map((item) => {
              const Icon = item.icon;
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setTab(item.id)}
                  className={`w-full flex items-center justify-between px-3 py-2.5 rounded-xl font-medium transition ${
                    active
                      ? 'bg-cyan-500/15 text-cyan-500 dark:text-cyan-400 border border-cyan-500/25'
                      : 'text-slate-600 dark:text-slate-400 hover:bg-slate-200/70 dark:hover:bg-slate-800/60'
                  }`}
                >
                  <span className="inline-flex items-center gap-2.5">
                    <Icon className="w-4 h-4" />
                    {item.label}
                  </span>
                  {item.count !== undefined && (
                    <span className="text-xs px-1.5 py-0.5 rounded-md bg-slate-200 dark:bg-slate-800 font-mono">
                      {item.count}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>
        </div>

        <div className="space-y-2 pt-4 border-t border-slate-200 dark:border-slate-800 text-xs">
          <div className="flex items-center justify-between text-slate-500">
            <span>Daemon Link</span>
            <span className="inline-flex items-center gap-1.5">
              <span
                className={`w-2 h-2 rounded-full ${
                  wsConnected ? 'bg-emerald-400 animate-pulse' : 'bg-rose-400'
                }`}
              />
              {wsConnected ? 'Live' : 'Reconnecting'}
            </span>
          </div>
          <div className="flex items-center justify-between text-slate-500">
            <span>Polite Mode</span>
            <span className={polite?.enabled ? 'text-amber-400 font-medium' : ''}>
              {polite?.enabled ? `${polite.state} (${polite.current_rtt_ms.toFixed(0)}ms)` : 'Off'}
            </span>
          </div>
        </div>
      </aside>

      {/* Main Content */}
      <main className="flex-1 min-w-0 p-6 overflow-y-auto">
        <div className="max-w-6xl mx-auto space-y-5">
          {tab === 'downloads' && (
            <>
              <SpeedGraph points={speedHistory} ifaceNames={ifaceNames} polite={polite} />

              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex flex-wrap items-center gap-1.5">
                  {(['all', 'active', 'queued', 'completed', 'failed'] as StatusFilter[]).map((f) => (
                    <button
                      key={f}
                      type="button"
                      onClick={() => setFilter(f)}
                      className={`px-3 py-1.5 rounded-xl text-xs font-medium capitalize transition ${
                        filter === f
                          ? 'bg-cyan-500 text-slate-950 font-semibold'
                          : 'bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300'
                      }`}
                    >
                      {f}
                    </button>
                  ))}
                </div>

                <div className="flex items-center gap-2">
                  <div className="relative">
                    <Search className="w-4 h-4 text-slate-400 absolute left-3 top-2" />
                    <input
                      type="text"
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      placeholder="Filter downloads..."
                      className="pl-9 pr-3 py-1.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 text-xs focus:outline-none focus:ring-2 focus:ring-cyan-500"
                    />
                  </div>
                  <button
                    type="button"
                    onClick={() => api.pauseAll()}
                    className="px-3 py-1.5 rounded-xl border border-slate-200 dark:border-slate-800 bg-white dark:bg-slate-900 text-xs font-medium hover:bg-slate-100 dark:hover:bg-slate-800"
                  >
                    Pause All
                  </button>
                </div>
              </div>

              {filteredJobs.length === 0 ? (
                <div className="rounded-2xl border border-dashed border-slate-300 dark:border-slate-800 p-12 text-center space-y-3">
                  <Download className="w-8 h-8 text-slate-400 mx-auto" />
                  <div className="text-sm font-medium">No downloads in this view</div>
                  <p className="text-xs text-slate-500">
                    Click <strong>Add Download</strong> or press <kbd className="px-1.5 py-0.5 rounded bg-slate-200 dark:bg-slate-800">Ctrl+N</kbd> to start a multi-interface transfer.
                  </p>
                </div>
              ) : (
                <div className="space-y-3">
                  {filteredJobs.map((job) => {
                    const pct =
                      job.total_size > 0
                        ? Math.min(100, (job.downloaded_bytes / job.total_size) * 100)
                        : job.status === 'completed'
                        ? 100
                        : 0;
                    const expanded = expandedJobId === job.id;

                    return (
                      <div
                        key={job.id}
                        className="rounded-2xl border border-slate-200 dark:border-slate-800/80 bg-white/80 dark:bg-slate-900/70 p-4 shadow-sm"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-3">
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="font-semibold text-sm truncate">{job.filename}</span>
                              <span className={`text-[11px] px-2 py-0.5 rounded-full border ${job.status === 'needs_refresh' ? '' : 'capitalize'} ${statusBadge(job.status)}`}>
                                {job.status === 'needs_refresh'
                                  ? 'Link Expired — Refresh Address'
                                  : job.status === 'muxing'
                                  ? 'Muxing / Converting'
                                  : job.status}
                              </span>
                              <span className="text-[11px] px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 text-slate-500 dark:text-slate-300">
                                {job.category}
                              </span>
                              {job.reliability_score > 0 && (
                                <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded-full bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
                                  <ShieldCheck className="w-3 h-3" /> {job.reliability_score}/100
                                </span>
                              )}
                              {job.recipe_id && (
                                <span className="text-[11px] text-cyan-400 font-mono">
                                  #{job.recipe_id}
                                </span>
                              )}
                            </div>
                            <div className="text-xs text-slate-500 truncate mt-0.5">{job.url}</div>
                          </div>

                          <div className="flex items-center gap-1.5">
                            {(job.status === 'active' || job.status === 'queued') && (
                              <button
                                type="button"
                                onClick={() => api.jobAction(job.id, 'pause')}
                                title="Pause"
                                className="p-2 rounded-xl hover:bg-slate-200 dark:hover:bg-slate-800 text-amber-400"
                              >
                                <Pause className="w-4 h-4" />
                              </button>
                            )}
                            {(job.status === 'paused' || job.status === 'canceled') && (
                              <button
                                type="button"
                                onClick={() => api.jobAction(job.id, 'resume')}
                                title="Resume"
                                className="p-2 rounded-xl hover:bg-slate-200 dark:hover:bg-slate-800 text-emerald-400"
                              >
                                <Play className="w-4 h-4" />
                              </button>
                            )}
                            {job.status === 'needs_refresh' && (
                              <button
                                type="button"
                                onClick={() => setRefreshJob(job)}
                                title="Refresh Expired Address"
                                className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-amber-500/15 hover:bg-amber-500/25 text-amber-300 border border-amber-500/30 text-xs font-medium"
                              >
                                <RefreshCw className="w-3.5 h-3.5" />
                                Refresh Address
                              </button>
                            )}
                            {job.status === 'failed' && (
                              <button
                                type="button"
                                onClick={() => api.jobAction(job.id, 'retry')}
                                title="Retry"
                                className="p-2 rounded-xl hover:bg-slate-200 dark:hover:bg-slate-800 text-cyan-400"
                              >
                                <RotateCcw className="w-4 h-4" />
                              </button>
                            )}
                            <button
                              type="button"
                              onClick={() => api.deleteJob(job.id, false)}
                              title="Remove from queue"
                              className="p-2 rounded-xl hover:bg-slate-200 dark:hover:bg-slate-800 text-rose-400"
                            >
                              <Trash2 className="w-4 h-4" />
                            </button>
                            <button
                              type="button"
                              onClick={() => setExpandedJobId(expanded ? null : job.id)}
                              title="Toggle X-Ray Block Map"
                              className="p-2 rounded-xl hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-400"
                            >
                              {expanded ? (
                                <ChevronUp className="w-4 h-4" />
                              ) : (
                                <ChevronDown className="w-4 h-4" />
                              )}
                            </button>
                          </div>
                        </div>

                        <div className="mt-3 space-y-1.5">
                          <div className="h-2 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
                            <div
                              className={`h-full transition-all duration-300 ${
                                job.status === 'completed'
                                  ? 'bg-emerald-500'
                                  : job.status === 'muxing'
                                  ? 'bg-violet-500'
                                  : job.status === 'needs_refresh'
                                  ? 'bg-amber-500'
                                  : job.status === 'failed'
                                  ? 'bg-rose-500'
                                  : 'bg-gradient-to-r from-cyan-500 to-blue-500'
                              }`}
                              style={{ width: `${job.status === 'muxing' ? Math.max(15, job.mux_progress ?? 0) : pct}%` }}
                            />
                          </div>
                          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-500 dark:text-slate-400 font-mono">
                            <span>
                              {pct.toFixed(1)}% &bull; {formatBytes(job.downloaded_bytes)} /{' '}
                              {formatBytes(job.total_size)}
                            </span>
                            <span>
                              {job.status === 'active'
                                ? `${formatSpeed(job.speed_bps)} • ETA ${formatETA(job.eta_seconds)} • Steals: ${job.total_steals}`
                                : job.status === 'muxing'
                                ? `Muxing / Converting... ${(job.mux_progress ?? 0).toFixed(0)}%`
                                : job.sha256
                                ? `SHA-256: ${job.sha256.slice(0, 16)}...`
                                : job.error || job.final_path}
                            </span>
                          </div>
                        </div>

                        {expanded && (
                          <XRayBlockMap
                            cells={job.block_map || []}
                            interfaces={job.interfaces || []}
                          />
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </>
          )}

          {tab === 'media' && (
            <MediaView
              recipes={recipes}
              detectedMedia={detectedMedia}
              defaultDir={settings?.download_dir || ''}
              onQueued={() => {
                setTab('downloads');
                loadInitial();
              }}
            />
          )}

          {tab === 'interfaces' && (
            <InterfacesView
              interfaces={interfaces}
              settings={settings}
              onRefresh={loadInitial}
              onSettingsSaved={setSettings}
            />
          )}

          {tab === 'settings' && settings && (
            <SettingsRecipesView
              settings={settings}
              recipes={recipes}
              polite={polite}
              onSettingsSaved={setSettings}
              onRecipesChanged={loadInitial}
            />
          )}
        </div>
      </main>

      <AddDownloadModal
        open={addOpen}
        recipes={recipes}
        defaultDir={settings?.download_dir || ''}
        onClose={() => setAddOpen(false)}
        onAdded={loadInitial}
      />

      <RefreshAddressModal
        job={refreshJob}
        onClose={() => setRefreshJob(null)}
        onRefreshed={() => {
          setRefreshJob(null);
          loadInitial();
        }}
      />
    </div>
  );
};

export default App;
