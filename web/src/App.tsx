import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Download, X } from 'lucide-react';
import { api } from './api';
import { formatFileActionError } from './downloadHelpers';
import { StatusFilter, SortKey, SortPref, canPause, canResume, canRetry, isActive, isFailed, isQueued, matchesStatus, sortJobs } from './jobStatus';
import { THEME_KEY, readDarkTheme, usePersistentState } from './prefs';
import { useDaemon } from './useDaemon';
import { Job, Settings } from './types';
import { CommandBar, ViewMode } from './components/CommandBar';
import { NavTab, Sidebar } from './components/Sidebar';
import { DownloadCards, DownloadTable, RowHandlers } from './components/DownloadTable';
import { InspectorDrawer } from './components/InspectorDrawer';
import { StatusBar } from './components/StatusBar';
import { ThroughputChart } from './components/SpeedGraph';
import { DownloadInfoModal } from './components/DownloadInfoModal';
import { RefreshAddressModal } from './components/RefreshAddressModal';
import { UpdateBanner, UpdateModal } from './components/UpdateBanner';
import { InterfacesView } from './components/InterfacesView';
import { MediaView } from './components/MediaView';
import { TorrentsView } from './components/TorrentsView';
import { SchedulerView } from './components/SchedulerView';
import { SettingsRecipesView } from './components/SettingsRecipesView';
import { PopupShell, PopupViewKind } from './components/PopupShell';

export const App: React.FC = () => {
  const params = new URLSearchParams(window.location.search);
  const viewParam = params.get('view') as PopupViewKind | null;
  const idParam = params.get('id') || '';
  if (viewParam === 'capture' || viewParam === 'transfer' || viewParam === 'complete') {
    return <PopupShell initialView={viewParam} initialId={idParam} />;
  }
  return <DashboardApp />;
};

const isTypingTarget = (el: Element | null) =>
  Boolean(el && ['INPUT', 'SELECT', 'TEXTAREA', 'BUTTON'].includes(el.tagName));

const DashboardApp: React.FC = () => {
  const daemon = useDaemon();
  const { jobs, settings, updateStatus, reload } = daemon;

  const [dark, setDark] = useState(readDarkTheme);
  const [tab, setTab] = useState<NavTab>('downloads');
  const [filter, setFilter] = useState<StatusFilter>('all');
  const [category, setCategory] = useState('all');
  const [search, setSearch] = useState('');
  const [view, setView] = usePersistentState<ViewMode>('nexora_view_mode', 'table');
  const [sort, setSort] = usePersistentState<SortPref | null>('nexora_sort', null);
  const [collapsed, setCollapsed] = usePersistentState('nexora_sidebar_collapsed', window.innerWidth < 720);

  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [anchorId, setAnchorId] = useState<string | null>(null);
  const [inspectorOpen, setInspectorOpen] = useState(false);
  const [chartOpen, setChartOpen] = useState(false);
  const [notice, setNotice] = useState('');

  const [addOpen, setAddOpen] = useState(false);
  const [refreshJob, setRefreshJob] = useState<Job | null>(null);
  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [updateBannerDismissed, setUpdateBannerDismissed] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    document.documentElement.style.background = '';
    try {
      window.localStorage.setItem(THEME_KEY, dark ? 'dark' : 'light');
    } catch {
      // ignore storage errors
    }
  }, [dark]);

  const visibleJobs = useMemo(() => {
    const q = search.trim().toLowerCase();
    const matched = jobs.filter(
      (j) =>
        matchesStatus(j, filter) &&
        (category === 'all' || j.category.toLowerCase() === category.toLowerCase()) &&
        (!q || [j.filename, j.url, j.category].some((v) => v.toLowerCase().includes(q)))
    );
    return sortJobs(matched, sort);
  }, [jobs, filter, category, search, sort]);

  // Actions only ever touch rows the user can see.
  const selectedJobs = useMemo(() => visibleJobs.filter((j) => selectedIds.includes(j.id)), [visibleJobs, selectedIds]);
  const selected = useMemo(() => new Set(selectedJobs.map((j) => j.id)), [selectedJobs]);
  const inspected =
    selectedJobs.find((j) => j.id === anchorId) || selectedJobs[selectedJobs.length - 1] || null;

  /** Runs a daemon action on each job and reports the first failure. */
  const runOn = useCallback(
    async (targets: Job[], action: (job: Job) => Promise<unknown>) => {
      if (targets.length === 0) return;
      setNotice('');
      const results = await Promise.allSettled(targets.map(action));
      const failed = results.find((r): r is PromiseRejectedResult => r.status === 'rejected');
      if (failed) setNotice(formatFileActionError(failed.reason));
      reload();
    },
    [reload]
  );

  const pause = useCallback((t: Job[]) => runOn(t.filter(canPause), (j) => api.jobAction(j.id, 'pause')), [runOn]);
  const resume = useCallback((t: Job[]) => runOn(t.filter(canResume), (j) => api.jobAction(j.id, 'resume')), [runOn]);
  const retry = useCallback((t: Job[]) => runOn(t.filter(canRetry), (j) => api.jobAction(j.id, 'retry')), [runOn]);
  const remove = (t: Job[]) => runOn(t, (j) => api.deleteJob(j.id, false));
  const showInFolder = (t: Job[]) => runOn(t, (j) => api.openJobFolder(j.id));

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const typing = isTypingTarget(document.activeElement);
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'n') {
        e.preventDefault();
        setAddOpen(true);
        return;
      }
      if (addOpen || refreshJob || updateModalOpen) {
        if (e.key === 'Escape') setAddOpen(false);
        return;
      }
      if (tab !== 'downloads' || typing) return;
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'a') {
        e.preventDefault();
        setSelectedIds(visibleJobs.map((j) => j.id));
      } else if (e.key === 'Escape') {
        setSelectedIds([]);
      } else if (e.code === 'Space' && selectedJobs.length > 0) {
        e.preventDefault();
        if (selectedJobs.some(canPause)) pause(selectedJobs);
        else resume(selectedJobs.filter((j) => j.status !== 'canceled'));
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [addOpen, refreshJob, updateModalOpen, tab, visibleJobs, selectedJobs, pause, resume]);

  const toggle = (id: string) => {
    setAnchorId(id);
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const handlers: RowHandlers = {
    select: (id, e) => {
      if (e.shiftKey && anchorId) {
        const ids = visibleJobs.map((j) => j.id);
        const [a, b] = [ids.indexOf(anchorId), ids.indexOf(id)].sort((x, y) => x - y);
        if (a >= 0) {
          setSelectedIds(ids.slice(a, b + 1));
          return;
        }
      }
      if (e.ctrlKey || e.metaKey) {
        toggle(id);
        return;
      }
      setAnchorId(id);
      setSelectedIds([id]);
    },
    toggle,
    details: (id) => {
      setAnchorId(id);
      setSelectedIds([id]);
      setInspectorOpen(true);
    },
    popOut: (job) => runOn([job], (j) => api.popoutJob(j.id)),
    openFile: (job) => runOn([job], (j) => api.openJobFile(j.id)),
    showInFolder: (job) => showInFolder([job]),
    pause: (job) => pause([job]),
    resume: (job) => resume([job]),
    retry: (job) => retry([job]),
    refresh: setRefreshJob,
    remove: (job) => remove([job]),
  };

  const onSort = (key: SortKey) => {
    // Ascending, then descending, then back to the default order.
    if (sort?.key !== key) setSort({ key, dir: 'asc' });
    else setSort(sort.dir === 'asc' ? { key, dir: 'desc' } : null);
  };

  const counts = useMemo(() => {
    const scoped = jobs.filter((j) => category === 'all' || j.category.toLowerCase() === category.toLowerCase());
    return {
      all: scoped.length,
      active: scoped.filter(isActive).length,
      queued: scoped.filter(isQueued).length,
      completed: scoped.filter((j) => j.status === 'completed').length,
      failed: scoped.filter(isFailed).length,
    };
  }, [jobs, category]);

  const categoryCounts = useMemo(() => {
    const out: Record<string, number> = {};
    for (const j of jobs) out[j.category.toLowerCase()] = (out[j.category.toLowerCase()] || 0) + 1;
    return out;
  }, [jobs]);

  const addCategory = async (name: string, extensions: string[]) => {
    try {
      await api.saveCategory({ id: name.toLowerCase().replace(/\s+/g, '-'), name, builtin: false, extensions });
      reload();
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'Could not create the category');
    }
  };

  const togglePolite = async () => {
    if (!settings) return;
    const updated: Settings = { ...settings, polite: { ...settings.polite, enabled: !settings.polite?.enabled } };
    try {
      daemon.setSettings(await api.saveSettings(updated));
    } catch {
      // the next telemetry frame restores the real state
    }
  };

  const onVersion = async () => {
    if (!updateStatus?.update_available) {
      setCheckingUpdate(true);
      try {
        daemon.setUpdateStatus(await api.checkUpdate());
      } catch {
        // the dialog shows the last known status
      } finally {
        setCheckingUpdate(false);
      }
    }
    setUpdateModalOpen(true);
  };

  const failedClearable = jobs.filter((j) => j.status === 'failed' || j.status === 'canceled');
  const bulkTargets = selectedJobs.length ? selectedJobs : jobs;

  return (
    <div className="flex h-screen w-screen select-none flex-col overflow-hidden bg-canvas text-[13px] text-fg">
      <div className="flex min-h-0 flex-1">
        <Sidebar
          collapsed={collapsed}
          onToggleCollapsed={() => setCollapsed(!collapsed)}
          tab={tab}
          onTab={setTab}
          filter={filter}
          onFilter={setFilter}
          counts={counts}
          categories={daemon.categories}
          categoryCounts={categoryCounts}
          category={category}
          onCategory={setCategory}
          onAddCategory={addCategory}
          toolCounts={{
            media: daemon.detectedMedia.length,
            torrents: daemon.torrents.length,
            scheduler: daemon.queues.length,
          }}
        />

        <main className="flex min-w-0 flex-1 flex-col">
          <CommandBar
            dark={dark}
            onToggleTheme={() => setDark((d) => !d)}
            onAdd={() => setAddOpen(true)}
            downloads={
              tab !== 'downloads'
                ? undefined
                : {
                    selectedCount: selectedJobs.length,
                    resume: {
                      enabled: bulkTargets.some(canResume),
                      run: () => resume(bulkTargets),
                    },
                    pause: {
                      enabled: bulkTargets.some(canPause),
                      run: () =>
                        selectedJobs.length ? pause(selectedJobs) : runOn([jobs[0]], () => api.pauseAll()),
                    },
                    retry: { enabled: selectedJobs.some(canRetry), run: () => retry(selectedJobs) },
                    showInFolder: {
                      enabled: selectedJobs.length === 1 && selectedJobs[0].status === 'completed',
                      run: () => showInFolder(selectedJobs),
                    },
                    remove: { enabled: selectedJobs.length > 0, run: () => remove(selectedJobs) },
                    clearFailed: { enabled: failedClearable.length > 0, run: () => remove(failedClearable) },
                    search,
                    onSearch: setSearch,
                    view,
                    onView: setView,
                    inspectorOpen,
                    onToggleInspector: () => setInspectorOpen((v) => !v),
                  }
            }
          />

          {updateStatus?.update_available && !updateBannerDismissed && (
            <div className="shrink-0 px-2 pt-2">
              <UpdateBanner
                status={updateStatus}
                dismissed={updateBannerDismissed}
                onDismiss={() => setUpdateBannerDismissed(true)}
                onOpenModal={() => setUpdateModalOpen(true)}
              />
            </div>
          )}

          {notice && (
            <div role="alert" className="flex shrink-0 items-center gap-2 border-b border-line bg-surface px-3 py-1 text-xs text-bad">
              <span className="min-w-0 flex-1 truncate" title={notice}>
                {notice}
              </span>
              <button type="button" className="icon-btn" title="Dismiss" onClick={() => setNotice('')}>
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          {tab === 'downloads' ? (
            <>
              <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden bg-surface">
                {visibleJobs.length === 0 ? (
                  <div className="flex h-full flex-col items-center justify-center gap-2 text-xs text-fg3">
                    <Download className="h-6 w-6" />
                    <p className="text-fg2">{jobs.length === 0 ? 'No downloads yet' : 'Nothing matches this view'}</p>
                    {jobs.length === 0 && <p>Click Add URL or press Ctrl+N.</p>}
                  </div>
                ) : view === 'cards' ? (
                  <DownloadCards jobs={visibleJobs} selected={selected} handlers={handlers} />
                ) : (
                  <DownloadTable
                    jobs={visibleJobs}
                    selected={selected}
                    handlers={handlers}
                    sort={sort}
                    onSort={onSort}
                    onToggleAll={() =>
                      setSelectedIds(selectedJobs.length === visibleJobs.length ? [] : visibleJobs.map((j) => j.id))
                    }
                  />
                )}
              </div>
              {inspectorOpen && (
                <InspectorDrawer job={inspected} onClose={() => setInspectorOpen(false)} onUpdated={reload} />
              )}
            </>
          ) : (
            <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
              <div className="mx-auto max-w-5xl">
                {tab === 'media' && (
                  <MediaView
                    recipes={daemon.recipes}
                    detectedMedia={daemon.detectedMedia}
                    defaultDir={settings?.download_dir || ''}
                    onQueued={() => {
                      setTab('downloads');
                      reload();
                    }}
                  />
                )}
                {tab === 'torrents' && (
                  <TorrentsView
                    torrents={daemon.torrents}
                    interfaces={daemon.interfaces}
                    defaultDir={settings?.download_dir || ''}
                    onChanged={reload}
                  />
                )}
                {tab === 'interfaces' && (
                  <InterfacesView
                    interfaces={daemon.interfaces}
                    settings={settings}
                    routingStatus={daemon.routingStatus}
                    onRefresh={reload}
                    onSettingsSaved={daemon.setSettings}
                  />
                )}
                {tab === 'scheduler' && <SchedulerView queues={daemon.queues} jobs={jobs} onChanged={reload} />}
                {tab === 'settings' && settings && (
                  <SettingsRecipesView
                    settings={settings}
                    recipes={daemon.recipes}
                    polite={daemon.polite}
                    routingStatus={daemon.routingStatus}
                    updateStatus={updateStatus}
                    onSettingsSaved={daemon.setSettings}
                    onRecipesChanged={reload}
                    onUpdateChanged={daemon.setUpdateStatus}
                    onOpenUpdateModal={() => setUpdateModalOpen(true)}
                  />
                )}
              </div>
            </div>
          )}

          {chartOpen && (
            <ThroughputChart
              points={daemon.speedHistory}
              ifaceNames={daemon.interfaces.map((i) => i.interface.friendly_name)}
              polite={daemon.polite}
            />
          )}
        </main>
      </div>

      <StatusBar
        connected={daemon.connected}
        settings={settings}
        routingStatus={daemon.routingStatus}
        onOpenNetwork={() => setTab('interfaces')}
        activeCount={jobs.filter(isActive).length}
        queuedCount={jobs.filter(isQueued).length}
        points={daemon.speedHistory}
        chartOpen={chartOpen}
        onToggleChart={() => setChartOpen((v) => !v)}
        polite={daemon.polite}
        onTogglePolite={togglePolite}
        updateStatus={updateStatus}
        checkingUpdate={checkingUpdate}
        onVersion={onVersion}
      />

      <UpdateModal
        open={updateModalOpen}
        status={updateStatus}
        onClose={() => setUpdateModalOpen(false)}
        onStatusUpdated={daemon.setUpdateStatus}
      />

      <DownloadInfoModal
        open={addOpen}
        pending={null}
        recipes={daemon.recipes}
        categories={daemon.categories}
        queues={daemon.queues}
        defaultDir={settings?.download_dir || ''}
        onClose={() => setAddOpen(false)}
        onAdded={reload}
        onCategoriesChanged={reload}
      />

      <RefreshAddressModal
        job={refreshJob}
        onClose={() => setRefreshJob(null)}
        onRefreshed={() => {
          setRefreshJob(null);
          reload();
        }}
      />
    </div>
  );
};

export default App;
