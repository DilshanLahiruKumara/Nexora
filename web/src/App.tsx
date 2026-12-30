import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Download, X } from 'lucide-react';
import { api } from './api';
import { formatFileActionError } from './downloadHelpers';
import { StatusFilter, SortKey, SortPref, canPause, canResume, canRetry, isActive, isFailed, isQueued, matchesStatus, sortJobs } from './jobStatus';
import { THEME_KEY, readDarkTheme, usePersistentState } from './prefs';
import { isMagnet, linkName } from './links';
import { matchesSearch } from './search';
import { useKeyboardNav } from './hooks/useKeyboardNav';
import { DropResult, useDropIntake } from './hooks/useDropIntake';
import { useClipboardWatcher } from './hooks/useClipboardWatcher';
import { ContextMenu, MenuEntry } from './components/ContextMenu';
import { ConfirmDialog } from './components/ConfirmDialog';
import { BatchAddModal } from './components/BatchAddModal';
import { useDaemon } from './useDaemon';
import { Job, Settings } from './types';
import { CommandBar, ViewMode } from './components/CommandBar';
import { NavTab, Sidebar } from './components/Sidebar';
import { DownloadCards, DownloadTable, RowHandlers } from './components/DownloadTable';
import { InspectorDrawer } from './components/InspectorDrawer';
import { StatusBar } from './components/StatusBar';
import { DownloadInfoModal } from './components/DownloadInfoModal';
import { RefreshAddressModal } from './components/RefreshAddressModal';
import { UpdateBanner, UpdateModal } from './components/UpdateBanner';
import { InterfacesView } from './components/InterfacesView';
import { MediaView } from './components/MediaView';
import { TorrentIntake, TorrentsView } from './components/TorrentsView';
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
  // Range selection runs from the anchor to the cursor (the focused row).
  const [anchorId, setAnchorId] = useState<string | null>(null);
  const [cursorId, setCursorId] = useState<string | null>(null);
  const [menu, setMenu] = useState<{ x: number; y: number; id: string } | null>(null);
  const [deleteIds, setDeleteIds] = useState<string[]>([]);
  const [addUrl, setAddUrl] = useState('');
  const [batch, setBatch] = useState<string[] | null>(null);
  const [torrentIntake, setTorrentIntake] = useState<TorrentIntake | null>(null);
  const [inspectorOpen, setInspectorOpen] = useState(false);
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
    const matched = jobs.filter(
      (j) =>
        matchesStatus(j, filter) &&
        (category === 'all' || j.category.toLowerCase() === category.toLowerCase()) &&
        matchesSearch(j, search)
    );
    return sortJobs(matched, sort);
  }, [jobs, filter, category, search, sort]);

  // Actions only ever touch rows the user can see.
  const selectedJobs = useMemo(() => {
    const ids = new Set(selectedIds);
    return visibleJobs.filter((job) => ids.has(job.id));
  }, [visibleJobs, selectedIds]);
  const selected = useMemo(() => new Set(selectedJobs.map((j) => j.id)), [selectedJobs]);
  const cursorJob =
    selectedJobs.find((j) => j.id === cursorId) || selectedJobs[selectedJobs.length - 1] || null;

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

  const selectOnly = (id: string) => {
    setAnchorId(id);
    setCursorId(id);
    setSelectedIds([id]);
  };

  const selectRange = (to: string): boolean => {
    const ids = visibleJobs.map((j) => j.id);
    const from = anchorId ? ids.indexOf(anchorId) : -1;
    const end = ids.indexOf(to);
    if (from < 0 || end < 0) return false;
    setSelectedIds(ids.slice(Math.min(from, end), Math.max(from, end) + 1));
    setCursorId(to);
    return true;
  };

  const toggle = (id: string) => {
    setAnchorId(id);
    setCursorId(id);
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const move = (delta: 1 | -1, extend: boolean) => {
    if (visibleJobs.length === 0) return;
    const focused = document.activeElement?.closest<HTMLElement>('[data-job-id]')?.dataset.jobId;
    const at = focused && !selected.has(focused)
      ? visibleJobs.findIndex((j) => j.id === focused)
      : cursorJob ? visibleJobs.indexOf(cursorJob) : -1;
    const next =
      at < 0 ? (delta > 0 ? 0 : visibleJobs.length - 1) : Math.max(0, Math.min(visibleJobs.length - 1, at + delta));
    const id = visibleJobs[next].id;
    if (!extend || !selectRange(id)) selectOnly(id);
    const row = document.querySelector<HTMLElement>(`[data-job-id="${CSS.escape(id)}"]`);
    row?.focus({ preventScroll: true });
    row?.scrollIntoView({ block: 'nearest' });
  };

  const togglePause = (targets: Job[]) => {
    if (targets.some(canPause)) pause(targets);
    else resume(targets);
  };

  const knownUrl = useCallback((url: string) => jobs.some((j) => j.url === url), [jobs]);
  const clipboard = useClipboardWatcher(knownUrl);

  const copy = (values: string[]) => {
    const text = values.filter(Boolean).join('\n');
    if (!text) return;
    clipboard.ignore(text);
    const failed = () => setNotice('Could not copy to the clipboard');
    if (!navigator.clipboard) return failed();
    navigator.clipboard.writeText(text).catch(failed);
  };

  const openAdd = (url = '') => {
    setAddUrl(url);
    setAddOpen(true);
  };

  const addLink = (link: string) => {
    if (isMagnet(link)) {
      setTorrentIntake({ magnet: link });
    } else {
      openAdd(link);
    }
  };

  const onDrop = (drop: DropResult) => {
    setNotice(drop.error || '');
    if (drop.torrent) {
      setTorrentIntake({ file: drop.torrent });
    } else if (drop.links.length === 1) {
      addLink(drop.links[0]);
    } else if (drop.links.length > 1) {
      setBatch(drop.links);
    }
  };

  const dialogOpen = Boolean(torrentIntake) || addOpen || Boolean(batch) || Boolean(refreshJob) || updateModalOpen || deleteIds.length > 0;
  const dragging = useDropIntake(!dialogOpen, onDrop);

  const deleteTargets = jobs.filter((j) => deleteIds.includes(j.id));
  useEffect(() => {
    if (deleteIds.length && !deleteTargets.length) setDeleteIds([]);
    if (menu && !visibleJobs.some((j) => j.id === menu.id)) setMenu(null);
  }, [deleteIds.length, deleteTargets.length, menu, visibleJobs]);
  const askDelete = (targets: Job[]) => setDeleteIds(targets.map((j) => j.id));

  const closeDialog = () => {
    if (torrentIntake) setTorrentIntake(null);
    else if (deleteIds.length) setDeleteIds([]);
    else if (batch) setBatch(null);
    else if (addOpen) setAddOpen(false);
    else if (refreshJob) setRefreshJob(null);
    else if (updateModalOpen) setUpdateModalOpen(false);
  };

  useKeyboardNav({
    dialogOpen,
    listActive: tab === 'downloads',
    escape: () => {
      if (dialogOpen) closeDialog();
      else if (inspectorOpen && tab === 'downloads') setInspectorOpen(false);
      else {
        setAnchorId(null);
        setCursorId(null);
        setSelectedIds([]);
      }
    },
    addUrl: () => openAdd(),
    focusSearch: () => {
      setTab('downloads');
      window.setTimeout(() => document.getElementById('download-search')?.focus(), 0);
    },
    selectAll: () => {
      setSelectedIds(visibleJobs.map((j) => j.id));
      setAnchorId(visibleJobs[0]?.id ?? null);
      setCursorId(visibleJobs[visibleJobs.length - 1]?.id ?? null);
    },
    move,
    open: () => {
      if (!cursorJob) return;
      if (cursorJob.status === 'completed') runOn([cursorJob], (j) => api.openJobFile(j.id));
      else setInspectorOpen((v) => !v);
    },
    toggleDetails: () => cursorJob && setInspectorOpen((v) => !v),
    togglePause: () => togglePause(selectedJobs),
    showInFolder: () => {
      if (cursorJob?.status === 'completed') showInFolder([cursorJob]);
    },
    remove: () => remove(selectedJobs),
    deleteFromDisk: () => askDelete(selectedJobs),
  });

  const handlers: RowHandlers = {
    select: (id, e) => {
      if (e.shiftKey && selectRange(id)) return;
      if (e.ctrlKey || e.metaKey) toggle(id);
      else selectOnly(id);
    },
    toggle,
    details: (id) => {
      selectOnly(id);
      setInspectorOpen(true);
    },
    menu: (job, e) => {
      e.preventDefault();
      // Right-click keeps a multi-selection that includes the row.
      if (selected.has(job.id)) setCursorId(job.id);
      else selectOnly(job.id);
      // The keyboard menu key reports no pointer position.
      const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
      const fromKeyboard = e.clientX === 0 && e.clientY === 0;
      setMenu({ x: fromKeyboard ? rect.left + 40 : e.clientX, y: fromKeyboard ? rect.bottom : e.clientY, id: job.id });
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

  const menuEntries = (): MenuEntry[] => {
    const job = jobs.find((j) => j.id === menu?.id);
    if (!job) return [];
    const targets = selected.has(job.id) ? selectedJobs : [job];
    const single = targets.length === 1;
    const done = single && job.status === 'completed';
    const pausing = targets.some(canPause);
    return [
      { label: 'Open File', shortcut: 'Enter', disabled: !done, run: () => handlers.openFile(job) },
      { label: 'Show in Folder', shortcut: 'Ctrl+Shift+O', disabled: !done, run: () => handlers.showInFolder(job) },
      'separator',
      {
        label: pausing ? 'Pause' : 'Resume',
        shortcut: 'Space',
        disabled: !pausing && !targets.some(canResume),
        run: () => (pausing ? pause(targets) : resume(targets)),
      },
      { label: 'Retry', disabled: !targets.some(canRetry), run: () => retry(targets) },
      {
        label: 'Update Download Link…',
        disabled: !single || job.status === 'completed',
        run: () => setRefreshJob(job),
      },
      'separator',
      { label: 'Copy Download URL', run: () => copy(targets.map((j) => j.url)) },
      { label: 'Copy File Path', run: () => copy(targets.map((j) => j.final_path)) },
      { label: 'Copy SHA-256', disabled: !targets.some((j) => j.sha256), run: () => copy(targets.map((j) => j.sha256 || '')) },
      'separator',
      { label: 'Pop Out Window', disabled: !single, run: () => handlers.popOut(job) },
      'separator',
      { label: 'Remove from List', shortcut: 'Del', run: () => remove(targets) },
      { label: 'Delete File from Disk…', shortcut: 'Shift+Del', danger: true, run: () => askDelete(targets) },
      'separator',
      { label: 'Details', shortcut: 'Alt+Enter', disabled: !single, run: () => handlers.details(job.id) },
    ];
  };

  const closeMenu = useCallback(() => setMenu(null), []);

  const revealJob = (job: Job) => {
    setTab('downloads');
    setFilter('all');
    setCategory('all');
    setSearch('');
    selectOnly(job.id);
    setInspectorOpen(true);
    requestAnimationFrame(() => {
      const row = document.querySelector<HTMLElement>(`[data-job-id="${CSS.escape(job.id)}"]`);
      row?.focus();
      row?.scrollIntoView({ block: 'nearest' });
    });
  };

  const saveSettings = async (next: Settings) => {
    daemon.setSettings(await api.saveSettings(next));
    // A new route needs fresh adapter and exit-address information.
    if (next.routing_mode !== settings?.routing_mode) await api.probeInterfaces();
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
    <div onKeyDownCapture={(event) => {
      if (dialogOpen && !event.defaultPrevented && event.key === 'Escape' && !event.nativeEvent.isComposing && event.keyCode !== 229) {
        event.preventDefault();
        closeDialog();
      }
    }} className="flex h-screen w-screen select-none flex-col overflow-hidden bg-canvas text-[13px] text-fg">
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
            onAdd={() => openAdd()}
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
                <InspectorDrawer job={cursorJob} onClose={() => setInspectorOpen(false)} onUpdated={reload} />
              )}
            </>
          ) : (
            <div className="tool-view min-h-0 flex-1 overflow-y-auto px-5 py-4">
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

        </main>
      </div>

      <StatusBar
        connected={daemon.connected}
        settings={settings}
        routingStatus={daemon.routingStatus}
        onSaveSettings={saveSettings}
        onOpenSettings={() => setTab('settings')}
        activeCount={jobs.filter(isActive).length}
        queuedCount={jobs.filter(isQueued).length}
        points={daemon.speedHistory}
        ifaceNames={daemon.interfaces.map((i) => i.interface.friendly_name)}
        polite={daemon.polite}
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
        initialUrl={addUrl}
        jobs={jobs}
        onOpenExisting={revealJob}
        recipes={daemon.recipes}
        categories={daemon.categories}
        queues={daemon.queues}
        defaultDir={settings?.download_dir || ''}
        autoCategorize={!!settings?.auto_categorize}
        onClose={() => setAddOpen(false)}
        onAdded={reload}
        onCategoriesChanged={reload}
      />

      {menu && <ContextMenu x={menu.x} y={menu.y} entries={menuEntries()} onClose={closeMenu} />}

      {torrentIntake && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div role="dialog" aria-modal="true" aria-label="Add torrent" className="max-h-full w-full max-w-2xl overflow-auto rounded-lg border border-line bg-raised p-4 shadow-dialog">
            <TorrentsView
              intake={torrentIntake}
              onCancel={() => setTorrentIntake(null)}
              torrents={daemon.torrents}
              interfaces={daemon.interfaces}
              defaultDir={settings?.download_dir || ''}
              onChanged={() => {
                setTorrentIntake(null);
                setTab('torrents');
                reload();
              }}
            />
          </div>
        </div>
      )}

      {batch && <BatchAddModal links={batch} onClose={() => setBatch(null)} onAdded={reload} />}

      {deleteTargets.length > 0 && (
        <ConfirmDialog
          title={deleteTargets.length === 1 ? 'Delete this file from disk?' : `Delete ${deleteTargets.length} files from disk?`}
          body="The downloaded data is permanently deleted and removed from the list. This cannot be undone."
          items={deleteTargets.map((j) => j.final_path || j.filename)}
          confirmLabel="Delete from Disk"
          onCancel={() => setDeleteIds([])}
          onConfirm={() => {
            setDeleteIds([]);
            runOn(deleteTargets, (j) => api.deleteJob(j.id, true));
          }}
        />
      )}

      {dragging && (
        <div className="pointer-events-none fixed inset-0 z-50 bg-canvas/80 p-3">
          <div className="flex h-full items-center justify-center rounded-lg border border-dashed border-fg3 text-sm text-fg">
            Drop a link, magnet, .torrent or .txt list to add it
          </div>
        </div>
      )}

      {clipboard.offer && !dialogOpen && (
        <div role="status" className="fixed bottom-8 right-2 z-20 flex max-w-[min(24rem,calc(100vw-1rem))] items-center gap-2 rounded-lg border border-line bg-raised py-1 pl-3 pr-1 text-xs shadow-dialog">
          <span className="min-w-0 flex-1 truncate" title={clipboard.offer}>
            Add {linkName(clipboard.offer)}?
          </span>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => {
              addLink(clipboard.offer!);
              clipboard.dismiss();
            }}
          >
            Add
          </button>
          <button type="button" className="btn" onClick={clipboard.dismiss}>
            Dismiss
          </button>
        </div>
      )}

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
