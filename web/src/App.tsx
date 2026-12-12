import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowUpRight,
  CalendarClock,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  Download,
  ExternalLink,
  Film,
  FolderOpen,
  LayoutGrid,
  LayoutList,
  Magnet,
  Moon,
  Network,
  Pause,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldCheck,
  Sliders,
  Square,
  Sun,
  Trash2,
  X,
  Zap,
} from 'lucide-react';
import { api, bootstrapSessionToken, connectTelemetryWS } from './api';
import {
  CategoryNavIcon,
  FileBadgeIcon,
  extractShortHost,
  formatFriendlyError,
} from './downloadHelpers';
import { formatBytes, formatETA, formatSpeed } from './format';
import {
  CategoryRule,
  DetectedMedia,
  DownloadQueue,
  InterfaceOverview,
  Job,
  JobStatus,
  PoliteTelemetry,
  Recipe,
  RoutingStatus,
  Settings,
  TorrentSnapshot,
  UpdateStatus,
} from './types';
import { SpeedGraph, SpeedPoint } from './components/SpeedGraph';
import { JobInspector } from './components/JobInspector';
import { DownloadInfoModal } from './components/DownloadInfoModal';
import { RefreshAddressModal } from './components/RefreshAddressModal';
import { UpdateBanner, UpdateModal } from './components/UpdateBanner';
import { InterfacesView } from './components/InterfacesView';
import { MediaView } from './components/MediaView';
import { TorrentsView } from './components/TorrentsView';
import { SchedulerView } from './components/SchedulerView';
import { SettingsRecipesView } from './components/SettingsRecipesView';
import { PopupShell, PopupViewKind } from './components/PopupShell';

type NavTab = 'downloads' | 'media' | 'torrents' | 'interfaces' | 'scheduler' | 'settings';
type StatusFilter = 'all' | 'active' | 'queued' | 'completed' | 'failed';
type CategoryFilter = 'all' | 'unfinished' | 'finished' | string;

const VIEW_DENSITY_STORAGE_KEY = 'nexora_view_density';
const FALLBACK_APP_VERSION = '1.3.1';

export const App: React.FC = () => {
  const params = new URLSearchParams(window.location.search);
  const viewParam = params.get('view') as PopupViewKind | null;
  const idParam = params.get('id') || '';
  if (
    viewParam === 'capture' ||
    viewParam === 'transfer' ||
    viewParam === 'complete'
  ) {
    return <PopupShell initialView={viewParam} initialId={idParam} />;
  }
  return <DashboardApp />;
};

const DashboardApp: React.FC = () => {
  const [dark, setDark] = useState(true);
  const [tab, setTab] = useState<NavTab>('downloads');
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [categoryFilter, setCategoryFilter] = useState<CategoryFilter>('all');
  const [catTreeOpen, setCatTreeOpen] = useState(true);
  const [newCatOpen, setNewCatOpen] = useState(false);
  const [newCatName, setNewCatName] = useState('');
  const [newCatExts, setNewCatExts] = useState('');

  const [compactView, setCompactView] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem(VIEW_DENSITY_STORAGE_KEY) === 'compact';
    } catch {
      return false;
    }
  });
  const [selectedJobIds, setSelectedJobIds] = useState<string[]>([]);

  const [search, setSearch] = useState('');
  const [wsConnected, setWsConnected] = useState(false);

  const [jobs, setJobs] = useState<Job[]>([]);
  const [detectedMedia, setDetectedMedia] = useState<DetectedMedia[]>([]);
  const [torrents, setTorrents] = useState<TorrentSnapshot[]>([]);
  const [queues, setQueues] = useState<DownloadQueue[]>([]);
  const [categories, setCategories] = useState<CategoryRule[]>([]);
  const [interfaces, setInterfaces] = useState<InterfaceOverview[]>([]);
  const [routingStatus, setRoutingStatus] = useState<RoutingStatus | null>(null);
  const [recipes, setRecipes] = useState<Recipe[]>([]);
  const [settings, setSettings] = useState<Settings | null>(null);
  const [polite, setPolite] = useState<PoliteTelemetry | null>(null);
  const [speedHistory, setSpeedHistory] = useState<SpeedPoint[]>([]);

  const [expandedJobId, setExpandedJobId] = useState<string | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [refreshJob, setRefreshJob] = useState<Job | null>(null);
  const [updateStatus, setUpdateStatus] = useState<UpdateStatus | null>(null);
  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [updateBannerDismissed, setUpdateBannerDismissed] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
  }, [dark]);

  const setViewDensity = useCallback((compact: boolean) => {
    setCompactView(compact);
    try {
      window.localStorage.setItem(VIEW_DENSITY_STORAGE_KEY, compact ? 'compact' : 'cards');
    } catch {
      // ignore storage errors
    }
  }, []);

  const loadInitial = useCallback(async () => {
    bootstrapSessionToken();
    try {
      const [jRes, iRes, rRes, sRes, mRes, cRes, qRes, tRes, uRes] = await Promise.all([
        api.getJobs(),
        api.getInterfaces(),
        api.getRecipes(),
        api.getSettings(),
        api.getDetectedMedia(),
        api.getCategories(),
        api.getQueues(),
        api.getTorrents(),
        api.getUpdateStatus().catch(() => null),
      ]);
      setJobs(jRes.jobs || []);
      setInterfaces(iRes.interfaces || []);
      if (iRes.routing_status) setRoutingStatus(iRes.routing_status);
      setRecipes(rRes.recipes || []);
      setSettings(sRes);
      setDetectedMedia(mRes.media || []);
      setCategories(cRes.categories || []);
      setQueues(qRes.queues || []);
      setTorrents(tRes.torrents || []);
      if (uRes) setUpdateStatus(uRes);
    } catch {
      // handled gracefully via reconnect
    }
  }, []);

  useEffect(() => {
    loadInitial();
    const disconnect = connectTelemetryWS(
      (frame) => {
        setJobs((previous) => {
          const byId = new Map(previous.map((job) => [job.id, job]));
          return (frame.jobs || []).map((job) => {
            const old = byId.get(job.id);
            return old && JSON.stringify(old) === JSON.stringify(job) ? old : job;
          });
        });
        setInterfaces(frame.interfaces || []);
        if (frame.routing_status) setRoutingStatus(frame.routing_status);
        setPolite(frame.polite || null);
        setSettings(frame.settings || null);
        if (frame.media) setDetectedMedia(frame.media);
        if (frame.torrents) setTorrents(frame.torrents);
        if (frame.queues) setQueues(frame.queues);
        if (frame.categories) setCategories(frame.categories);
        if (frame.update) setUpdateStatus(frame.update);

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
        document.activeElement?.tagName !== 'SELECT' &&
        document.activeElement?.tagName !== 'TEXTAREA'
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

  const categoryScopedJobs = useMemo(() => {
    return jobs.filter((j) => {
      if (categoryFilter === 'unfinished') {
        return j.status !== 'completed';
      }
      if (categoryFilter === 'finished') {
        return j.status === 'completed';
      }
      if (categoryFilter !== 'all') {
        return j.category.toLowerCase() === categoryFilter.toLowerCase();
      }
      return true;
    });
  }, [jobs, categoryFilter]);

  const statusCounts = useMemo(() => {
    let active = 0;
    let queued = 0;
    let completed = 0;
    let failed = 0;
    for (const j of categoryScopedJobs) {
      if (j.status === 'active' || j.status === 'muxing') active++;
      else if (j.status === 'queued') queued++;
      else if (j.status === 'completed') completed++;
      else if (j.status === 'failed' || j.status === 'canceled' || j.status === 'needs_refresh') failed++;
    }
    return {
      all: categoryScopedJobs.length,
      active,
      queued,
      completed,
      failed,
    };
  }, [categoryScopedJobs]);

  const filteredJobs = useMemo(() => {
    const q = search.trim().toLowerCase();
    return categoryScopedJobs
      .filter((j) => {
        if (filter !== 'all') {
          if (filter === 'active') {
            if (j.status !== 'active' && j.status !== 'muxing') return false;
          } else if (filter === 'failed') {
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
      })
      .sort((a, b) => (b.created_at !== a.created_at ? b.created_at - a.created_at : a.id.localeCompare(b.id)));
  }, [categoryScopedJobs, filter, search]);

  const ifaceNames = useMemo(
    () => interfaces.map((i) => i.interface.friendly_name),
    [interfaces]
  );

  const toggleSelectJob = (id: string) => {
    setSelectedJobIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handleBulkAction = async (act: 'pause' | 'resume' | 'delete') => {
    await Promise.all(
      selectedJobIds.map((id) =>
        act === 'delete' ? api.deleteJob(id, false) : api.jobAction(id, act)
      )
    );
    setSelectedJobIds([]);
    loadInitial();
  };

  const handleResumeAll = async () => {
    const resumable = jobs.filter(
      (j) => j.status === 'paused' || j.status === 'queued' || j.status === 'canceled'
    );
    if (resumable.length === 0) return;
    await Promise.all(resumable.map((j) => api.jobAction(j.id, 'resume')));
    loadInitial();
  };

  const handleClearFailed = async () => {
    const failedJobs = jobs.filter((j) => j.status === 'failed' || j.status === 'canceled');
    if (failedJobs.length === 0) return;
    await Promise.all(failedJobs.map((j) => api.deleteJob(j.id, false)));
    setSelectedJobIds((prev) => prev.filter((id) => !failedJobs.some((f) => f.id === id)));
    loadInitial();
  };

  const handleTogglePolite = async () => {
    if (!settings) return;
    const nextEnabled = !settings.polite?.enabled;
    const updated: Settings = {
      ...settings,
      polite: {
        ...settings.polite,
        enabled: nextEnabled,
      },
    };
    try {
      const saved = await api.saveSettings(updated);
      setSettings(saved);
    } catch {
      // ignore transient errors; WS state will reconcile
    }
  };

  const handleVersionAction = async () => {
    if (updateStatus?.update_available) {
      setUpdateModalOpen(true);
      return;
    }
    setCheckingUpdate(true);
    try {
      const st = await api.checkUpdate();
      setUpdateStatus(st);
      setUpdateModalOpen(true);
    } catch {
      setUpdateModalOpen(true);
    } finally {
      setCheckingUpdate(false);
    }
  };

  const handleAddCategory = async (e: React.FormEvent) => {
    e.preventDefault();
    const clean = newCatName.trim();
    if (!clean) return;
    const exts = newCatExts
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    await api.saveCategory({
      id: clean.toLowerCase().replace(/\s+/g, '-'),
      name: clean,
      builtin: false,
      extensions: exts,
    });
    setNewCatName('');
    setNewCatExts('');
    setNewCatOpen(false);
    loadInitial();
  };

  const statusBadge = (st: JobStatus) => {
    const map: Record<JobStatus, string> = {
      active: 'bg-cyan-500/15 text-cyan-600 dark:text-cyan-400 border-cyan-500/30',
      muxing: 'bg-violet-500/15 text-violet-600 dark:text-violet-300 border-violet-500/30',
      queued: 'bg-sky-500/15 text-sky-600 dark:text-sky-400 border-sky-500/30',
      paused: 'bg-amber-500/15 text-amber-600 dark:text-amber-400 border-amber-500/30',
      needs_refresh: 'bg-amber-500/20 text-amber-600 dark:text-amber-300 border-amber-500/40',
      completed: 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border-emerald-500/30',
      failed: 'bg-rose-500/15 text-rose-600 dark:text-rose-400 border-rose-500/30',
      canceled: 'bg-slate-500/15 text-slate-500 dark:text-slate-400 border-slate-500/30',
    };
    return map[st] || map.queued;
  };

  const unfinishedCount = jobs.filter((j) => j.status !== 'completed').length;
  const finishedCount = jobs.filter((j) => j.status === 'completed').length;
  const activeJobsCount = jobs.filter((j) => j.status === 'active' || j.status === 'muxing').length;
  const failedClearableCount = jobs.filter((j) => j.status === 'failed' || j.status === 'canceled').length;
  const resumableCount = jobs.filter((j) => j.status === 'paused' || j.status === 'queued').length;

  const routeInfo = useMemo(() => {
    const mode = settings?.routing_mode || 'auto';
    const exitIP = routingStatus?.exit_ip || interfaces[0]?.public_ip;
    const reason = routingStatus?.reason;
    const isTunneled =
      mode === 'system_vpn' ||
      mode === 'custom_proxy' ||
      (mode === 'auto' && (reason === 'vpn_adapter' || reason === 'system_proxy'));

    let shortLabel = 'Auto: Direct';
    let fullLabel = 'Auto (Direct)';
    if (mode === 'auto') {
      if (reason === 'vpn_adapter' || reason === 'system_proxy') {
        shortLabel = 'Auto: VPN';
        fullLabel = `Auto (VPN / Proxy) • ${exitIP || 'Probing...'}`;
      } else if (reason === 'multi_nic') {
        const count = routingStatus?.active_nic_count || interfaces.length || 2;
        shortLabel = `Auto: ${count} NICs`;
        fullLabel = `Auto (Multi-NIC • ${count} NICs)`;
      } else {
        shortLabel = 'Auto: Direct';
        fullLabel = exitIP ? `Auto (Direct) • ${exitIP}` : 'Auto (Direct)';
      }
    } else if (mode === 'custom_proxy') {
      shortLabel = 'Proxy';
      fullLabel = `Custom Proxy • ${exitIP || 'Probing...'}`;
    } else if (mode === 'system_vpn') {
      shortLabel = 'VPN / Proxy';
      fullLabel = `VPN / Proxy • ${exitIP || 'Probing...'}`;
    } else {
      shortLabel = interfaces.length > 1 ? `${interfaces.length} NICs` : 'Direct';
      fullLabel = `Direct Multi-NIC${interfaces.length > 1 ? ` • ${interfaces.length} NICs` : ''}`;
    }
    return { shortLabel, fullLabel, isTunneled, exitIP };
  }, [settings?.routing_mode, routingStatus, interfaces]);

  const displayVersion = (updateStatus?.current_version || FALLBACK_APP_VERSION).replace(/^v/i, '');
  const showPinnedHeader =
    tab === 'downloads' || Boolean(updateStatus?.update_available && !updateBannerDismissed);

  return (
    <div className="h-screen w-screen overflow-hidden flex bg-slate-100 dark:bg-[#070B14] text-slate-900 dark:text-slate-100 select-none">
      {/* Fixed Left Sidebar */}
      <aside className="w-[252px] shrink-0 h-full flex flex-col border-r border-slate-200 dark:border-slate-800/80 bg-white dark:bg-[#0A101D]">
        {/* Pinned Top Brand & Primary CTA */}
        <div className="shrink-0 p-3.5 border-b border-slate-200/80 dark:border-slate-800/70 space-y-3">
          <div className="flex items-center justify-between px-0.5">
            <div className="flex items-center gap-2.5">
              <div className="w-8 h-8 rounded-xl bg-gradient-to-br from-cyan-400 to-blue-600 flex items-center justify-center shadow-lg shadow-cyan-500/25">
                <Zap className="w-4 h-4 text-white" />
              </div>
              <div>
                <div className="font-bold tracking-tight text-sm leading-none text-slate-900 dark:text-white">
                  Nexora
                </div>
                <div className="text-[10px] text-slate-500 dark:text-slate-400 mt-0.5">
                  Multi-Net Engine
                </div>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setDark((d) => !d)}
              title="Toggle Dark / Light Theme"
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:hover:text-slate-100 hover:bg-slate-200/70 dark:hover:bg-slate-800/80 transition"
            >
              {dark ? <Sun className="w-4 h-4" /> : <Moon className="w-4 h-4" />}
            </button>
          </div>

          <button
            type="button"
            onClick={() => setAddOpen(true)}
            className="w-full inline-flex items-center justify-center gap-2 px-3.5 py-2 rounded-xl bg-gradient-to-r from-cyan-400 to-sky-500 hover:from-cyan-300 hover:to-sky-400 text-slate-950 font-semibold text-xs shadow-lg shadow-cyan-500/20 transition"
          >
            <Plus className="w-4 h-4" />
            <span>Add Download</span>
            <kbd className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-slate-950/15 text-slate-950/80 ml-auto">
              Ctrl+N
            </kbd>
          </button>
        </div>

        {/* Independently Scrollable Navigation */}
        <nav className="flex-1 min-h-0 overflow-y-auto px-2.5 py-3 space-y-4">
          {/* Primary Workspace Views */}
          <div className="space-y-1">
            <div className="px-2.5 pb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500">
              Workspace
            </div>
            {[
              { id: 'downloads' as NavTab, label: 'Downloads', icon: Download, count: jobs.length },
              { id: 'media' as NavTab, label: 'Media & Video', icon: Film, count: detectedMedia.length },
              { id: 'torrents' as NavTab, label: 'Torrents', icon: Magnet, count: torrents.length },
              { id: 'interfaces' as NavTab, label: 'Interfaces & Budgets', icon: Network, count: interfaces.length },
              { id: 'scheduler' as NavTab, label: 'Scheduler & Queues', icon: CalendarClock, count: queues.length },
              { id: 'settings' as NavTab, label: 'Recipes & Settings', icon: Sliders },
            ].map((item) => {
              const Icon = item.icon;
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => {
                    setTab(item.id);
                    if (item.id === 'downloads' && !categoryFilter) {
                      setCategoryFilter('all');
                    }
                  }}
                  className={`w-full flex items-center justify-between px-2.5 py-2 rounded-xl text-[13px] font-medium transition border-l-2 ${
                    active
                      ? 'border-cyan-400 bg-cyan-500/12 text-cyan-600 dark:text-cyan-300'
                      : 'border-transparent text-slate-600 dark:text-slate-400 hover:bg-slate-200/60 dark:hover:bg-slate-800/50 hover:text-slate-900 dark:hover:text-slate-200'
                  }`}
                >
                  <span className="inline-flex items-center gap-2.5 truncate">
                    <Icon className="w-4 h-4 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </span>
                  {item.count !== undefined && (
                    <span
                      className={`text-[11px] px-1.5 py-0.5 rounded-md font-mono tabular-nums ${
                        active
                          ? 'bg-cyan-500/20 text-cyan-600 dark:text-cyan-200'
                          : 'bg-slate-200/80 dark:bg-slate-800/80 text-slate-500 dark:text-slate-400'
                      }`}
                    >
                      {item.count}
                    </span>
                  )}
                </button>
              );
            })}
          </div>

          {/* Collapsible Downloads Categories */}
          <div className="pt-2 border-t border-slate-200/70 dark:border-slate-800/70">
            <button
              type="button"
              onClick={() => setCatTreeOpen((v) => !v)}
              className="w-full flex items-center justify-between px-2.5 py-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500 hover:text-slate-600 dark:hover:text-slate-300 transition"
            >
              <span>Categories</span>
              {catTreeOpen ? (
                <ChevronDown className="w-3.5 h-3.5" />
              ) : (
                <ChevronRight className="w-3.5 h-3.5" />
              )}
            </button>

            {catTreeOpen && (
              <div className="mt-1 space-y-0.5 text-xs">
                {[
                  { id: 'all', label: 'All Downloads', count: jobs.length },
                  { id: 'unfinished', label: 'Unfinished', count: unfinishedCount },
                  { id: 'finished', label: 'Finished', count: finishedCount },
                  ...categories.map((c) => ({
                    id: c.name,
                    label: c.name,
                    count: jobs.filter((j) => j.category.toLowerCase() === c.name.toLowerCase()).length,
                  })),
                ].map((item) => {
                  const selected =
                    tab === 'downloads' && categoryFilter.toLowerCase() === item.id.toLowerCase();
                  return (
                    <button
                      key={item.id}
                      type="button"
                      onClick={() => {
                        setTab('downloads');
                        setCategoryFilter(item.id);
                      }}
                      className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded-lg transition border-l-2 ${
                        selected
                          ? 'border-cyan-400 bg-cyan-500/10 text-cyan-600 dark:text-cyan-300 font-semibold'
                          : 'border-transparent text-slate-500 dark:text-slate-400 hover:bg-slate-200/50 dark:hover:bg-slate-800/50 hover:text-slate-800 dark:hover:text-slate-200'
                      }`}
                    >
                      <span className="inline-flex items-center gap-2 truncate">
                        <CategoryNavIcon id={item.id} />
                        <span className="truncate">{item.label}</span>
                      </span>
                      <span className="text-[10px] font-mono tabular-nums opacity-80">
                        {item.count}
                      </span>
                    </button>
                  );
                })}

                <button
                  type="button"
                  onClick={() => setNewCatOpen((v) => !v)}
                  className="w-full flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-cyan-600 dark:text-cyan-400 hover:bg-slate-200/50 dark:hover:bg-slate-800/50 transition"
                >
                  <Plus className="w-3.5 h-3.5" /> New Category
                </button>

                {newCatOpen && (
                  <form
                    onSubmit={handleAddCategory}
                    className="p-2 mt-1 rounded-xl bg-slate-100 dark:bg-[#070B14] border border-slate-200 dark:border-slate-800 space-y-1.5"
                  >
                    <input
                      type="text"
                      required
                      value={newCatName}
                      onChange={(e) => setNewCatName(e.target.value)}
                      placeholder="Name (e.g. ISOs)"
                      className="w-full px-2 py-1 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-[11px] focus:outline-none focus:border-cyan-400"
                    />
                    <input
                      type="text"
                      value={newCatExts}
                      onChange={(e) => setNewCatExts(e.target.value)}
                      placeholder=".iso, .img"
                      className="w-full px-2 py-1 rounded-lg border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-900 text-[11px] focus:outline-none focus:border-cyan-400"
                    />
                    <button
                      type="submit"
                      className="w-full py-1 rounded-lg bg-cyan-500 hover:bg-cyan-400 text-slate-950 font-semibold text-[11px]"
                    >
                      Create Category
                    </button>
                  </form>
                )}
              </div>
            )}
          </div>
        </nav>

        {/* Pinned Bottom System Status & Version Footer */}
        <div className="shrink-0 border-t border-slate-200 dark:border-slate-800/80 bg-slate-50/90 dark:bg-[#080D18] p-3 space-y-2 text-xs">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-[11px] font-medium text-slate-600 dark:text-slate-300">
              <span
                className={`w-2 h-2 rounded-full ${
                  wsConnected ? 'bg-emerald-400 animate-pulse' : 'bg-rose-400'
                }`}
              />
              <span>Daemon</span>
              <span className={wsConnected ? 'text-emerald-500 dark:text-emerald-400' : 'text-rose-400'}>
                {wsConnected ? 'Live' : 'Offline'}
              </span>
            </span>

            <button
              type="button"
              onClick={() => setTab('interfaces')}
              title={`${routeInfo.fullLabel}${routingStatus?.reason ? ` (${routingStatus.reason})` : ''} — click to configure`}
              className={`max-w-[116px] truncate px-2 py-0.5 rounded-full border text-[10px] font-medium transition ${
                routeInfo.isTunneled
                  ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-600 dark:text-emerald-300 hover:bg-emerald-500/20'
                  : 'bg-cyan-500/10 border-cyan-500/25 text-cyan-600 dark:text-cyan-300 hover:bg-cyan-500/20'
              }`}
            >
              {routeInfo.shortLabel}
            </button>
          </div>

          <div className="flex items-center justify-between gap-2">
            <span className="text-[11px] text-slate-500 dark:text-slate-400">
              Polite Mode
              {polite?.enabled ? (
                <span className="ml-1.5 font-mono text-[10px] text-amber-500 dark:text-amber-400">
                  {polite.current_rtt_ms.toFixed(0)}ms
                </span>
              ) : null}
            </span>
            <button
              type="button"
              onClick={handleTogglePolite}
              disabled={!settings}
              aria-label="Toggle Polite Mode"
              title="Toggle Polite Mode (auto-throttles on latency spikes)"
              className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-[10px] font-semibold border transition ${
                settings?.polite?.enabled
                  ? 'bg-amber-500/15 border-amber-500/35 text-amber-600 dark:text-amber-300'
                  : 'bg-slate-200/70 dark:bg-slate-800/80 border-slate-300/70 dark:border-slate-700/70 text-slate-500 dark:text-slate-400 hover:text-slate-200'
              }`}
            >
              <span
                className={`w-1.5 h-1.5 rounded-full ${
                  settings?.polite?.enabled ? 'bg-amber-400' : 'bg-slate-400'
                }`}
              />
              {settings?.polite?.enabled ? 'On' : 'Off'}
            </button>
          </div>

          {/* Dedicated Version & Update Strip */}
          <div className="pt-2 border-t border-slate-200/70 dark:border-slate-800/70 flex items-center justify-between gap-2">
            <span className="text-[11px] font-mono text-slate-500 dark:text-slate-400 truncate">
              Nexora v{displayVersion}
            </span>
            <button
              type="button"
              onClick={handleVersionAction}
              disabled={checkingUpdate}
              className={`px-2 py-0.5 rounded-full text-[10px] font-semibold transition shrink-0 ${
                updateStatus?.update_available
                  ? 'bg-gradient-to-r from-cyan-500/20 to-emerald-500/20 border border-cyan-500/40 text-cyan-600 dark:text-cyan-300 hover:brightness-110'
                  : 'text-slate-500 dark:text-slate-400 hover:text-cyan-500 dark:hover:text-cyan-300 hover:bg-slate-200/60 dark:hover:bg-slate-800/60'
              }`}
            >
              {checkingUpdate
                ? 'Checking...'
                : updateStatus?.update_available
                ? `Update v${updateStatus.latest_version}`
                : 'Up to date'}
            </button>
          </div>
        </div>
      </aside>

      {/* Main Right Workspace */}
      <main className="flex-1 min-w-0 h-full flex flex-col overflow-hidden relative">
        {/* Pinned Top Telemetry & Filter Zone */}
        {showPinnedHeader && (
          <header className="shrink-0 border-b border-slate-200 dark:border-slate-800/70 bg-slate-100/95 dark:bg-[#070B14]/95 backdrop-blur-md px-5 py-3 space-y-2.5 z-10">
            <UpdateBanner
              status={updateStatus}
              dismissed={updateBannerDismissed}
              onDismiss={() => setUpdateBannerDismissed(true)}
              onOpenModal={() => setUpdateModalOpen(true)}
            />

            {tab === 'downloads' && (
              <>
                <SpeedGraph
                  points={speedHistory}
                  ifaceNames={ifaceNames}
                  polite={polite}
                  activeCount={activeJobsCount}
                  routeLabel={routeInfo.shortLabel}
                  isTunneled={routeInfo.isTunneled}
                />

                {/* Unified Downloads Toolbar */}
                <div className="flex flex-wrap items-center justify-between gap-2.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {(
                      [
                        { id: 'all', label: 'All', count: statusCounts.all },
                        { id: 'active', label: 'Active', count: statusCounts.active },
                        { id: 'queued', label: 'Queued', count: statusCounts.queued },
                        { id: 'completed', label: 'Completed', count: statusCounts.completed },
                        { id: 'failed', label: 'Failed', count: statusCounts.failed },
                      ] as { id: StatusFilter; label: string; count: number }[]
                    ).map((f) => {
                      const activePill = filter === f.id;
                      return (
                        <button
                          key={f.id}
                          type="button"
                          onClick={() => setFilter(f.id)}
                          className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-medium transition ${
                            activePill
                              ? 'bg-cyan-500 text-slate-950 font-semibold shadow-sm shadow-cyan-500/20'
                              : 'bg-white dark:bg-[#0C1322] border border-slate-200 dark:border-slate-800 text-slate-600 dark:text-slate-300 hover:border-slate-300 dark:hover:border-slate-700'
                          }`}
                        >
                          <span>{f.label}</span>
                          <span
                            className={`text-[10px] font-mono tabular-nums px-1 rounded ${
                              activePill
                                ? 'bg-slate-950/15 text-slate-950'
                                : 'bg-slate-100 dark:bg-slate-800/90 text-slate-500 dark:text-slate-400'
                            }`}
                          >
                            {f.count}
                          </span>
                        </button>
                      );
                    })}

                    {categoryFilter !== 'all' && (
                      <button
                        type="button"
                        onClick={() => setCategoryFilter('all')}
                        title="Click to clear category filter"
                        className="inline-flex items-center gap-1 text-[11px] px-2 py-1 rounded-lg bg-cyan-500/15 text-cyan-600 dark:text-cyan-300 border border-cyan-500/30 hover:bg-cyan-500/25 transition"
                      >
                        <span>{categoryFilter}</span>
                        <X className="w-3 h-3" />
                      </button>
                    )}
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <div className="relative">
                      <Search className="w-3.5 h-3.5 text-slate-400 absolute left-2.5 top-2" />
                      <input
                        type="text"
                        value={search}
                        onChange={(e) => setSearch(e.target.value)}
                        placeholder="Filter downloads..."
                        className="w-44 sm:w-52 pl-8 pr-7 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#0C1322] text-xs focus:outline-none focus:ring-1 focus:ring-cyan-400"
                      />
                      {search && (
                        <button
                          type="button"
                          onClick={() => setSearch('')}
                          title="Clear search"
                          className="absolute right-2 top-1.5 p-0.5 rounded text-slate-400 hover:text-slate-200"
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>

                    {/* View Density Toggle */}
                    <div className="inline-flex rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#0C1322] p-0.5">
                      <button
                        type="button"
                        onClick={() => setViewDensity(false)}
                        title="Card View"
                        className={`inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] font-medium transition ${
                          !compactView
                            ? 'bg-cyan-500/15 text-cyan-600 dark:text-cyan-300'
                            : 'text-slate-500 hover:text-slate-300'
                        }`}
                      >
                        <LayoutGrid className="w-3.5 h-3.5" />
                        <span className="hidden lg:inline">Cards</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => setViewDensity(true)}
                        title="Compact List View"
                        className={`inline-flex items-center gap-1 px-2 py-1 rounded-md text-[11px] font-medium transition ${
                          compactView
                            ? 'bg-cyan-500/15 text-cyan-600 dark:text-cyan-300'
                            : 'text-slate-500 hover:text-slate-300'
                        }`}
                      >
                        <LayoutList className="w-3.5 h-3.5" />
                        <span className="hidden lg:inline">Compact</span>
                      </button>
                    </div>

                    <button
                      type="button"
                      onClick={() => api.pauseAll()}
                      disabled={activeJobsCount === 0}
                      className="px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#0C1322] text-xs font-medium hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-45 disabled:pointer-events-none transition"
                    >
                      Pause All
                    </button>
                    <button
                      type="button"
                      onClick={handleResumeAll}
                      disabled={resumableCount === 0}
                      className="px-2.5 py-1.5 rounded-lg border border-slate-200 dark:border-slate-800 bg-white dark:bg-[#0C1322] text-xs font-medium hover:bg-slate-100 dark:hover:bg-slate-800 disabled:opacity-45 disabled:pointer-events-none transition"
                    >
                      Resume All
                    </button>
                    {failedClearableCount > 0 && (
                      <button
                        type="button"
                        onClick={handleClearFailed}
                        className="px-2.5 py-1.5 rounded-lg border border-rose-500/30 bg-rose-500/10 text-rose-500 dark:text-rose-300 text-xs font-medium hover:bg-rose-500/20 transition"
                      >
                        Clear Failed
                      </button>
                    )}
                  </div>
                </div>
              </>
            )}
          </header>
        )}

        {/* Independently Scrollable Content Area */}
        <div className="flex-1 min-h-0 overflow-y-auto px-5 py-4 pb-20">
          <div className="max-w-6xl mx-auto">
            {tab === 'downloads' && (
              <>
                {filteredJobs.length === 0 ? (
                  <div className="rounded-2xl border border-dashed border-slate-300 dark:border-slate-800 p-12 text-center space-y-3 bg-white/40 dark:bg-[#0B1221]/40">
                    <Download className="w-8 h-8 text-slate-400 mx-auto" />
                    <div className="text-sm font-medium">No downloads in this view</div>
                    <p className="text-xs text-slate-500">
                      Click <strong>Add Download</strong> or press{' '}
                      <kbd className="px-1.5 py-0.5 rounded bg-slate-200 dark:bg-slate-800 font-mono">
                        Ctrl+N
                      </kbd>{' '}
                      to start a multi-interface transfer.
                    </p>
                  </div>
                ) : compactView ? (
                  /* Dense Compact List View */
                  <div className="rounded-xl border border-slate-200 dark:border-slate-800/80 bg-white/90 dark:bg-[#0B1221]/90 overflow-hidden divide-y divide-slate-200/70 dark:divide-slate-800/70 shadow-sm">
                    <div className="hidden md:grid grid-cols-[24px_minmax(0,1.7fr)_90px_145px_150px_auto] items-center gap-3 px-3 py-2 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500 bg-slate-50/80 dark:bg-[#080D18]">
                      <span />
                      <span>Name &amp; Source</span>
                      <span>Category</span>
                      <span>Progress</span>
                      <span className="text-right">Status / Speed</span>
                      <span className="text-right">Actions</span>
                    </div>

                    {filteredJobs.map((job) => {
                      const pct =
                        job.total_size > 0
                          ? Math.min(100, (job.downloaded_bytes / job.total_size) * 100)
                          : job.status === 'completed'
                          ? 100
                          : 0;
                      const expanded = expandedJobId === job.id;
                      const checked = selectedJobIds.includes(job.id);
                      const shortHost = extractShortHost(job.url);
                      const friendlyErr = job.error ? formatFriendlyError(job.error) : '';

                      return (
                        <div key={job.id}>
                          <div
                            onDoubleClick={() => api.popoutJob(job.id)}
                            title="Double-click to open Standalone Mini-Window"
                            className="grid grid-cols-1 md:grid-cols-[24px_minmax(0,1.7fr)_90px_145px_150px_auto] items-center gap-3 px-3 py-2 hover:bg-slate-100/70 dark:hover:bg-slate-800/35 cursor-pointer transition-colors"
                          >
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                toggleSelectJob(job.id);
                              }}
                              className="text-slate-400 hover:text-cyan-400 justify-self-start"
                            >
                              {checked ? (
                                <CheckSquare className="w-4 h-4 text-cyan-400" />
                              ) : (
                                <Square className="w-4 h-4" />
                              )}
                            </button>

                            <div className="flex items-center gap-2.5 min-w-0">
                              <FileBadgeIcon
                                filename={job.filename}
                                category={job.category}
                                compact
                              />
                              <div className="min-w-0">
                                <div className="text-xs font-semibold truncate text-slate-900 dark:text-slate-100">
                                  {job.filename}
                                </div>
                                <div
                                  className="text-[11px] text-slate-500 truncate"
                                  title={job.error || job.url}
                                >
                                  {friendlyErr ? (
                                    <span className="text-rose-400">{friendlyErr}</span>
                                  ) : (
                                    shortHost
                                  )}
                                </div>
                              </div>
                            </div>

                            <div>
                              <span className="inline-block text-[10px] px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300 truncate max-w-full">
                                {job.category}
                              </span>
                            </div>

                            <div className="space-y-1">
                              <div className="h-1.5 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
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
                                  style={{
                                    width: `${
                                      job.status === 'muxing'
                                        ? Math.max(15, job.mux_progress ?? 0)
                                        : pct
                                    }%`,
                                  }}
                                />
                              </div>
                              <div className="flex items-center justify-between text-[10px] font-mono tabular-nums text-slate-500 dark:text-slate-400">
                                <span>{pct.toFixed(0)}%</span>
                                <span>{formatBytes(job.total_size || job.downloaded_bytes)}</span>
                              </div>
                            </div>

                            <div className="text-left md:text-right font-mono tabular-nums">
                              {job.status === 'active' ? (
                                <div className="text-[11px] text-cyan-500 dark:text-cyan-300 font-semibold">
                                  {formatSpeed(job.speed_bps)}
                                </div>
                              ) : (
                                <span
                                  className={`inline-block text-[10px] px-2 py-0.5 rounded-full border capitalize ${statusBadge(
                                    job.status
                                  )}`}
                                >
                                  {job.status === 'needs_refresh' ? 'Expired' : job.status}
                                </span>
                              )}
                              {job.status === 'active' && (
                                <div className="text-[10px] text-slate-500">
                                  ETA {formatETA(job.eta_seconds)}
                                </div>
                              )}
                            </div>

                            <div
                              className="flex items-center justify-end gap-0.5"
                              onClick={(e) => e.stopPropagation()}
                            >
                              {job.status === 'completed' && (
                                <>
                                  <button
                                    type="button"
                                    onClick={() => api.openJobFile(job.id)}
                                    title="Open File"
                                    className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-emerald-500 dark:text-emerald-400"
                                  >
                                    <ExternalLink className="w-3.5 h-3.5" />
                                  </button>
                                  <button
                                    type="button"
                                    onClick={() => api.openJobFolder(job.id)}
                                    title="Open Containing Folder"
                                    className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-500 dark:text-slate-300"
                                  >
                                    <FolderOpen className="w-3.5 h-3.5" />
                                  </button>
                                </>
                              )}
                              {(job.status === 'active' || job.status === 'queued') && (
                                <button
                                  type="button"
                                  onClick={() => api.jobAction(job.id, 'pause')}
                                  title="Pause"
                                  className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-amber-400"
                                >
                                  <Pause className="w-3.5 h-3.5" />
                                </button>
                              )}
                              {(job.status === 'paused' || job.status === 'canceled') && (
                                <button
                                  type="button"
                                  onClick={() => api.jobAction(job.id, 'resume')}
                                  title="Resume"
                                  className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-emerald-400"
                                >
                                  <Play className="w-3.5 h-3.5" />
                                </button>
                              )}
                              {job.status === 'needs_refresh' && (
                                <button
                                  type="button"
                                  onClick={() => setRefreshJob(job)}
                                  title="Refresh Expired Address"
                                  className="p-1.5 rounded-lg hover:bg-amber-500/20 text-amber-400"
                                >
                                  <RefreshCw className="w-3.5 h-3.5" />
                                </button>
                              )}
                              {job.status === 'failed' && (
                                <button
                                  type="button"
                                  onClick={() => api.jobAction(job.id, 'retry')}
                                  title="Retry"
                                  className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-cyan-400"
                                >
                                  <RotateCcw className="w-3.5 h-3.5" />
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() => api.popoutJob(job.id)}
                                title="Open Standalone Mini-Window"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-cyan-400"
                              >
                                <ArrowUpRight className="w-3.5 h-3.5" />
                              </button>
                              <button
                                type="button"
                                onClick={() => api.deleteJob(job.id, false)}
                                title="Delete"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-rose-400"
                              >
                                <Trash2 className="w-3.5 h-3.5" />
                              </button>
                              <button
                                type="button"
                                onClick={() => setExpandedJobId(expanded ? null : job.id)}
                                title="Show Details"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-400"
                              >
                                {expanded ? (
                                  <ChevronUp className="w-3.5 h-3.5" />
                                ) : (
                                  <ChevronDown className="w-3.5 h-3.5" />
                                )}
                              </button>
                            </div>
                          </div>

                          {expanded && (
                            <div className="px-3 pb-3 bg-slate-50/60 dark:bg-[#070B14]/60">
                              <JobInspector job={job} onUpdated={loadInitial} />
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  /* Pro-Grade Card View */
                  <div className="space-y-2.5">
                    {filteredJobs.map((job) => {
                      const pct =
                        job.total_size > 0
                          ? Math.min(100, (job.downloaded_bytes / job.total_size) * 100)
                          : job.status === 'completed'
                          ? 100
                          : 0;
                      const expanded = expandedJobId === job.id;
                      const checked = selectedJobIds.includes(job.id);
                      const shortHost = extractShortHost(job.url);
                      const friendlyErr = job.error ? formatFriendlyError(job.error) : '';

                      return (
                        <div
                          key={job.id}
                          onDoubleClick={() => api.popoutJob(job.id)}
                          title="Double-click to open Standalone Mini-Window"
                          className="rounded-xl border border-slate-200 dark:border-slate-800/80 bg-white/90 dark:bg-[#0B1221]/90 hover:border-slate-300 dark:hover:border-slate-700/90 shadow-sm cursor-pointer p-3.5 transition-colors"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-3">
                            <div className="flex items-center gap-3 min-w-0 flex-1">
                              <button
                                type="button"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  toggleSelectJob(job.id);
                                }}
                                className="text-slate-400 hover:text-cyan-400 shrink-0"
                              >
                                {checked ? (
                                  <CheckSquare className="w-4 h-4 text-cyan-400" />
                                ) : (
                                  <Square className="w-4 h-4" />
                                )}
                              </button>

                              <FileBadgeIcon filename={job.filename} category={job.category} />

                              <div className="min-w-0 flex-1">
                                <div className="flex flex-wrap items-center gap-2">
                                  <span className="font-semibold text-sm truncate text-slate-900 dark:text-slate-100">
                                    {job.filename}
                                  </span>
                                  <span
                                    className={`text-[11px] px-2 py-0.5 rounded-full border ${
                                      job.status === 'needs_refresh' || job.status === 'muxing'
                                        ? ''
                                        : 'capitalize'
                                    } ${statusBadge(job.status)}`}
                                  >
                                    {job.status === 'needs_refresh'
                                      ? 'Link Expired — Refresh Address'
                                      : job.status === 'muxing'
                                      ? 'Muxing / Converting'
                                      : job.status}
                                  </span>
                                  <span className="text-[11px] px-2 py-0.5 rounded-full bg-slate-100 dark:bg-slate-800 text-slate-600 dark:text-slate-300">
                                    {job.category}
                                  </span>
                                  {job.reliability_score > 0 && (
                                    <span className="inline-flex items-center gap-1 text-[11px] px-2 py-0.5 rounded-full bg-emerald-500/10 text-emerald-500 dark:text-emerald-400 border border-emerald-500/20">
                                      <ShieldCheck className="w-3 h-3" /> {job.reliability_score}/100
                                    </span>
                                  )}
                                </div>
                                <div className="flex items-center gap-2 text-xs text-slate-500 dark:text-slate-400 mt-0.5 truncate">
                                  <span className="truncate" title={job.url}>
                                    {shortHost}
                                  </span>
                                  {friendlyErr && (
                                    <>
                                      <span>&bull;</span>
                                      <span
                                        className="text-rose-500 dark:text-rose-400 truncate"
                                        title={job.error}
                                      >
                                        {friendlyErr}
                                      </span>
                                    </>
                                  )}
                                </div>
                              </div>
                            </div>

                            <div
                              className="flex items-center gap-1 shrink-0"
                              onClick={(e) => e.stopPropagation()}
                            >
                              {job.status === 'completed' && (
                                <>
                                  <button
                                    type="button"
                                    onClick={() => api.openJobFile(job.id)}
                                    title="Open File"
                                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-emerald-500/10 hover:bg-emerald-500/20 text-emerald-600 dark:text-emerald-400 border border-emerald-500/25 text-xs font-medium transition"
                                  >
                                    <ExternalLink className="w-3.5 h-3.5" />
                                    <span className="hidden sm:inline">Open</span>
                                  </button>
                                  <button
                                    type="button"
                                    onClick={() => api.openJobFolder(job.id)}
                                    title="Open Containing Folder"
                                    className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-slate-100 dark:bg-slate-800/80 hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-600 dark:text-slate-300 border border-slate-200 dark:border-slate-700/70 text-xs font-medium transition"
                                  >
                                    <FolderOpen className="w-3.5 h-3.5" />
                                    <span className="hidden lg:inline">Folder</span>
                                  </button>
                                </>
                              )}
                              {(job.status === 'active' || job.status === 'queued') && (
                                <button
                                  type="button"
                                  onClick={() => api.jobAction(job.id, 'pause')}
                                  title="Pause"
                                  className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-amber-400"
                                >
                                  <Pause className="w-4 h-4" />
                                </button>
                              )}
                              {(job.status === 'paused' || job.status === 'canceled') && (
                                <button
                                  type="button"
                                  onClick={() => api.jobAction(job.id, 'resume')}
                                  title="Resume"
                                  className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-emerald-400"
                                >
                                  <Play className="w-4 h-4" />
                                </button>
                              )}
                              {job.status === 'needs_refresh' && (
                                <button
                                  type="button"
                                  onClick={() => setRefreshJob(job)}
                                  title="Refresh Expired Address"
                                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-amber-500/15 hover:bg-amber-500/25 text-amber-500 dark:text-amber-300 border border-amber-500/30 text-xs font-medium"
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
                                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg bg-cyan-500/10 hover:bg-cyan-500/20 text-cyan-600 dark:text-cyan-400 border border-cyan-500/25 text-xs font-medium"
                                >
                                  <RotateCcw className="w-3.5 h-3.5" />
                                  <span className="hidden sm:inline">Retry</span>
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() => api.popoutJob(job.id)}
                                title="Open Standalone Mini-Window"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-cyan-400"
                              >
                                <ArrowUpRight className="w-4 h-4" />
                              </button>
                              <button
                                type="button"
                                onClick={() => api.deleteJob(job.id, false)}
                                title="Remove from queue"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-rose-400"
                              >
                                <Trash2 className="w-4 h-4" />
                              </button>
                              <button
                                type="button"
                                onClick={() => setExpandedJobId(expanded ? null : job.id)}
                                title="Show Details >>"
                                className="p-1.5 rounded-lg hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-400"
                              >
                                {expanded ? (
                                  <ChevronUp className="w-4 h-4" />
                                ) : (
                                  <ChevronDown className="w-4 h-4" />
                                )}
                              </button>
                            </div>
                          </div>

                          <div className="mt-2.5 space-y-1.5">
                            <div className="h-1.5 w-full rounded-full bg-slate-200 dark:bg-slate-800 overflow-hidden">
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
                                style={{
                                  width: `${
                                    job.status === 'muxing'
                                      ? Math.max(15, job.mux_progress ?? 0)
                                      : pct
                                  }%`,
                                }}
                              />
                            </div>
                            <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-slate-500 dark:text-slate-400 font-mono tabular-nums">
                              <span>
                                {pct.toFixed(1)}% &bull; {formatBytes(job.downloaded_bytes)} /{' '}
                                {formatBytes(job.total_size)}
                              </span>
                              <span className="truncate max-w-md" title={job.error || job.final_path}>
                                {job.status === 'active'
                                  ? `${formatSpeed(job.speed_bps)} • ETA ${formatETA(job.eta_seconds)} • Steals: ${job.total_steals}`
                                  : job.status === 'muxing'
                                  ? `Muxing / Converting... ${(job.mux_progress ?? 0).toFixed(0)}%`
                                  : job.sha256
                                  ? `SHA-256: ${job.sha256.slice(0, 16)}...`
                                  : friendlyErr || job.final_path}
                              </span>
                            </div>
                          </div>

                          {expanded && <JobInspector job={job} onUpdated={loadInitial} />}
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

            {tab === 'torrents' && (
              <TorrentsView
                torrents={torrents}
                interfaces={interfaces}
                defaultDir={settings?.download_dir || ''}
                onChanged={loadInitial}
              />
            )}

            {tab === 'interfaces' && (
              <InterfacesView
                interfaces={interfaces}
                settings={settings}
                routingStatus={routingStatus}
                onRefresh={loadInitial}
                onSettingsSaved={setSettings}
              />
            )}

            {tab === 'scheduler' && (
              <SchedulerView queues={queues} jobs={jobs} onChanged={loadInitial} />
            )}

            {tab === 'settings' && settings && (
              <SettingsRecipesView
                settings={settings}
                recipes={recipes}
                polite={polite}
                routingStatus={routingStatus}
                updateStatus={updateStatus}
                onSettingsSaved={setSettings}
                onRecipesChanged={loadInitial}
                onUpdateChanged={setUpdateStatus}
                onOpenUpdateModal={() => setUpdateModalOpen(true)}
              />
            )}
          </div>
        </div>

        {/* Floating Bulk Selection Bar */}
        {selectedJobIds.length > 0 && (
          <div className="absolute bottom-4 left-1/2 -translate-x-1/2 z-30 flex items-center gap-2 px-3.5 py-2 rounded-2xl border border-cyan-500/35 bg-slate-900/95 dark:bg-[#0B1221]/95 backdrop-blur-xl shadow-2xl shadow-black/50 text-xs text-slate-100">
            <span className="px-2 py-0.5 rounded-lg bg-cyan-500/15 text-cyan-300 font-mono font-semibold tabular-nums">
              {selectedJobIds.length} selected
            </span>
            <button
              type="button"
              onClick={() => setSelectedJobIds(filteredJobs.map((j) => j.id))}
              className="px-2.5 py-1 rounded-lg bg-slate-800 hover:bg-slate-700 text-slate-200 font-medium transition"
            >
              Select All
            </button>
            <button
              type="button"
              onClick={() => handleBulkAction('resume')}
              className="px-2.5 py-1 rounded-lg bg-emerald-500/15 hover:bg-emerald-500/25 text-emerald-300 border border-emerald-500/25 font-medium transition"
            >
              Resume
            </button>
            <button
              type="button"
              onClick={() => handleBulkAction('pause')}
              className="px-2.5 py-1 rounded-lg bg-amber-500/15 hover:bg-amber-500/25 text-amber-300 border border-amber-500/25 font-medium transition"
            >
              Pause
            </button>
            <button
              type="button"
              onClick={() => handleBulkAction('delete')}
              className="px-2.5 py-1 rounded-lg bg-rose-500/15 hover:bg-rose-500/25 text-rose-300 border border-rose-500/25 font-medium transition"
            >
              Delete Selected
            </button>
            <button
              type="button"
              onClick={() => setSelectedJobIds([])}
              className="px-2 py-1 text-slate-400 hover:text-slate-200 transition"
            >
              Clear
            </button>
          </div>
        )}
      </main>

      <UpdateModal
        open={updateModalOpen}
        status={updateStatus}
        onClose={() => setUpdateModalOpen(false)}
        onStatusUpdated={setUpdateStatus}
      />

      <DownloadInfoModal
        open={addOpen}
        pending={null}
        recipes={recipes}
        categories={categories}
        queues={queues}
        defaultDir={settings?.download_dir || ''}
        onClose={() => setAddOpen(false)}
        onAdded={loadInitial}
        onCategoriesChanged={loadInitial}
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
