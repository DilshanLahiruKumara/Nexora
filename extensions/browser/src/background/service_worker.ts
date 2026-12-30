import { collectRequestHeaders } from '../shared/headers';
import {
  DEFAULT_INTERCEPTION_SETTINGS,
  InterceptionSettings,
  extractExtension,
  extractFilenameFromUrl,
  isSupportedHttpUrl,
  loadInterceptionSettings,
  resolveBestDownloadFilename,
  saveInterceptionSettings,
  shouldInterceptDownload,
} from '../shared/interception';
import {
  isStreamingPlaylistItem,
  parseMediaCandidate,
  prioritizeMediaItems,
} from '../shared/media';
import {
  ensureNativeReady,
  getNativeConnectionState,
  sendAddDownload,
  sendAddMediaDownload,
  sendAddTorrent,
  sendBatchDownloads,
  sendGetCaptureRules,
  sendGetHandoffStatus,
  sendGetProgress,
  sendMediaDetected,
  sendOpenUI,
  sendStatus,
  setNativeEnabled,
} from '../shared/native';
import { AddDownloadPayload, DetectedMediaItem, IpcResponse, StatusPayload } from '../shared/protocol';
import { RecentRequestMethods } from '../shared/request_methods';
import { cancelWithRetry, runPausedHandoff, withinRetention } from '../shared/auto_handoff';

const CONTEXT_MENU_SINGLE = 'nexora-download-with';
const CONTEXT_MENU_BATCH = 'nexora-download-selected-links';
const CONTEXT_MENU_MAGNET = 'nexora-add-magnet';
const MAX_MEDIA_PER_TAB = 25;

const INTERNAL_EXTENSIONS = new Set(['.crx', '.xpi', '.crdownload', '.part', '.tmp']);

// In-memory cache of detected media candidates per tabId (cleared when tab closes).
const tabMedia = new Map<number, Map<string, DetectedMediaItem>>();
const recentMethods = new RecentRequestMethods();
const bypassUrls = new Map<string, number>();
const bypassPages = new Map<string, number>();
const activeAutoDownloads = new Set<number>();
// Remember a decision across both events, including a consumed one-shot bypass.
const recentClaims = new Map<number, { expires: number; waiting: boolean }>();
const filenameGates = new Map<number, { suggest: () => void; timer: ReturnType<typeof setTimeout> }>();
const FILENAME_GUARD_MS = 90_000; // allow one recovery alarm before abandoning a stale callback
interface AutoRecord {
  id: number;
  request_id?: string;
  state: string;
  started_at?: number;
  updated_at?: number;
}
const AUTO_PREFIX = 'auto-handoff:';
const RECOVERY_PREFIX = 'nexora-auto-recovery:';

function releaseFilenameGate(id: number): void {
  const claim = recentClaims.get(id);
  if (claim) claim.waiting = false;
  const gate = filenameGates.get(id);
  if (!gate) return;
  clearTimeout(gate.timer);
  filenameGates.delete(id);
  try {
    gate.suggest();
  } catch {
    // browser may have already canceled/erased the download
  }
}

function registerBypass(url?: string, pageUrl?: string): void {
  const now = Date.now();
  if (url && isSupportedHttpUrl(url)) {
    bypassUrls.set(url, now + 10_000);
  }
  if (pageUrl && isSupportedHttpUrl(pageUrl)) {
    bypassPages.set(pageUrl, now + 4_000);
  }
}

function consumeIntentionalBypass(url: string, targetUrl: string, referrer?: string): boolean {
  const now = Date.now();
  for (const candidate of [url, targetUrl]) {
    const expiry = bypassUrls.get(candidate);
    if (expiry) {
      bypassUrls.delete(candidate);
      if (expiry > now) return true;
    }
  }
  if (referrer) {
    const pageExpiry = bypassPages.get(referrer);
    if (pageExpiry) {
      if (pageExpiry > now) {
        bypassPages.delete(referrer);
        return true;
      }
      bypassPages.delete(referrer);
    }
  }
  return false;
}

chrome.webRequest.onBeforeRequest.addListener(
  (details) => {
    recentMethods.record(details.url, details.method, details.requestId);
  },
  { urls: ['<all_urls>'] }
);

chrome.webRequest.onBeforeRedirect?.addListener(
  (details) => {
    recentMethods.recordRedirect(details.url, details.redirectUrl, details.requestId);
  },
  { urls: ['<all_urls>'] }
);

// Cached settings are kept in sync with storage and pushed to the persistent native port manager.
let cachedSettings: InterceptionSettings = { ...DEFAULT_INTERCEPTION_SETTINGS };
let settingsReady = false;
let settingsGeneration = 0;
let lastRulesSyncAt = 0;

async function hydrateSettings(): Promise<InterceptionSettings> {
  const generation = settingsGeneration;
  const data = await chrome.storage.local.get('interceptionSettings');
  if (generation === settingsGeneration) {
    cachedSettings = { ...DEFAULT_INTERCEPTION_SETTINGS, ...(data?.interceptionSettings || {}) };
    setNativeEnabled(cachedSettings.enabled);
  }
  settingsReady = true;
  return cachedSettings;
}

hydrateSettings()
  .then((st) => {
    if (st.enabled) {
      void ensureNativeReady();
    }
  })
  .catch(() => {});

chrome.storage.onChanged.addListener((changes, area) => {
  if (area === 'local' && changes.interceptionSettings) {
    settingsGeneration++;
    cachedSettings = { ...DEFAULT_INTERCEPTION_SETTINGS, ...(changes.interceptionSettings.newValue || {}) };
    settingsReady = true;
    setNativeEnabled(cachedSettings.enabled);
    if (cachedSettings.enabled) {
      void ensureNativeReady();
    }
  }
});

async function syncCaptureRules(force = false): Promise<void> {
  const now = Date.now();
  if (!force && now - lastRulesSyncAt < 60_000) return;
  const resp = await sendGetCaptureRules();
  if (!resp.ok || !resp.payload) return;
  lastRulesSyncAt = now;
  const cur = await hydrateSettings();
  const next: InterceptionSettings = {
    ...cur,
    captureFileTypes: Array.isArray(resp.payload.capture_file_types)
      ? resp.payload.capture_file_types
      : cur.captureFileTypes,
    excludedSites: Array.isArray(resp.payload.excluded_sites)
      ? resp.payload.excluded_sites
      : cur.excludedSites,
    askBeforeDownloading: resp.payload.confirm_browser_downloads,
  };
  cachedSettings = next;
  await saveInterceptionSettings(next);
}

function updateBadge(tabId: number): void {
  if (tabId < 0) return;
  const items = tabMedia.get(tabId);
  const count = items ? prioritizeMediaItems(Array.from(items.values())).length : 0;
  const text = count > 0 ? String(count) : '';
  chrome.action.setBadgeText({ tabId, text }).catch(() => {});
  if (count > 0) {
    chrome.action.setBadgeBackgroundColor({ tabId, color: '#3b82f6' }).catch(() => {});
  }
}

function registerContextMenu(): void {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: CONTEXT_MENU_SINGLE,
      title: 'Download with Nexora',
      contexts: ['link', 'video', 'audio', 'image'],
    });
    chrome.contextMenus.create({
      id: CONTEXT_MENU_BATCH,
      title: 'Download All Selected Links with Nexora',
      contexts: ['selection'],
    });
    chrome.contextMenus.create({
      id: CONTEXT_MENU_MAGNET,
      title: 'Add Magnet Link to Nexora',
      contexts: ['link'],
      targetUrlPatterns: ['magnet:*'],
    });
  });
}

function notifyMiniProgress(tabId?: number): void {
  if (!cachedSettings.miniProgressOverlay) return;
  if (tabId !== undefined && tabId >= 0) {
    chrome.tabs.sendMessage(tabId, { action: 'showMiniProgress' }).catch(() => {});
    return;
  }
  chrome.tabs
    .query({ active: true, currentWindow: true })
    .then((tabs) => {
      if (tabs[0]?.id !== undefined) {
        chrome.tabs.sendMessage(tabs[0].id, { action: 'showMiniProgress' }).catch(() => {});
      }
    })
    .catch(() => {});
}

chrome.runtime.onInstalled.addListener(() => {
  registerContextMenu();
  hydrateSettings()
    .then(() => syncCaptureRules(true))
    .catch(() => {});
});

chrome.runtime.onStartup.addListener(() => {
  registerContextMenu();
  hydrateSettings()
    .then(() => syncCaptureRules(true))
    .catch(() => {});
});

chrome.tabs.onRemoved.addListener((tabId) => {
  tabMedia.delete(tabId);
});

chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo.status === 'loading' && changeInfo.url) {
    tabMedia.delete(tabId);
    updateBadge(tabId);
  }
});

// Passive HTML5 media / stream detector
chrome.webRequest.onHeadersReceived.addListener(
  (details) => {
    if (details.tabId < 0 || !isSupportedHttpUrl(details.url)) return;
    const quick = parseMediaCandidate(details);
    if (!quick) return;

    chrome.tabs
      .get(details.tabId)
      .then((tab) => {
        const item = parseMediaCandidate(details, tab?.title, tab?.url);
        if (!item) return;

        let list = tabMedia.get(details.tabId);
        if (!list) {
          list = new Map<string, DetectedMediaItem>();
          tabMedia.set(details.tabId, list);
        }
        if (list.has(item.url)) return;
        if (list.size >= MAX_MEDIA_PER_TAB) {
          const oldestKey = list.keys().next().value;
          if (oldestKey) list.delete(oldestKey);
        }
        list.set(item.url, item);
        updateBadge(details.tabId);
      })
      .catch(() => {
        // Tab may have closed mid-flight.
      });
  },
  { urls: ['<all_urls>'] },
  ['responseHeaders']
);

// Right-click context menu handoff
chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  const linkUrl = info.linkUrl || info.srcUrl || '';

  if (info.menuItemId === CONTEXT_MENU_MAGNET && /^magnet:\?/i.test(linkUrl)) {
    await sendAddTorrent(linkUrl);
    return;
  }

  if (info.menuItemId === CONTEXT_MENU_BATCH && info.selectionText) {
    const matches = info.selectionText.match(/https?:\/\/[^\s"'<>]+/gi) || [];
    const unique = Array.from(new Set(matches));
    if (unique.length > 0) {
      const items: AddDownloadPayload[] = unique.map((u) => ({
        url: u,
        filename: resolveBestDownloadFilename(u) || undefined,
        source_page_url: info.pageUrl || tab?.url,
      }));
      await sendBatchDownloads(items);
      notifyMiniProgress(tab?.id);
    }
    return;
  }

  if (info.menuItemId !== CONTEXT_MENU_SINGLE) return;
  if (/^magnet:\?/i.test(linkUrl)) {
    await sendAddTorrent(linkUrl);
    return;
  }
  if (!isSupportedHttpUrl(linkUrl)) return;

  const headers = await collectRequestHeaders(linkUrl, info.pageUrl || tab?.url);
  const resp = await sendAddDownload({
    url: linkUrl,
    filename: resolveBestDownloadFilename(linkUrl) || undefined,
    source_page_url: info.pageUrl || tab?.url,
    headers,
  });
  if (resp.ok) {
    notifyMiniProgress(tab?.id);
    await showResolved(resp.request_id).catch(() => {});
  }
});

async function reportAutoFailure(message: string): Promise<void> {
  try {
    await chrome.storage.local.set({ lastHandoff: { state: 'uncertain', error: message } });
  } catch {
    // badge still signals issue
  }
  try {
    await chrome.action.setBadgeText({ text: '!' });
  } catch {
    // popup remains available
  }
}

async function resumeOriginal(id: number): Promise<void> {
  releaseFilenameGate(id);
  try {
    await chrome.downloads.resume(id);
    return;
  } catch {
    // inspect state before reporting failure
  }
  const [item] = await chrome.downloads.search({ id });
  if (item && (item.state === 'complete' || (item.state === 'in_progress' && !item.paused))) return;
  throw new Error('Browser download cannot be resumed.');
}

async function cancelAndEraseOriginal(id: number): Promise<boolean> {
  const canceled = await cancelWithRetry(() => chrome.downloads.cancel(id));
  releaseFilenameGate(id);
  if (canceled) await chrome.downloads.erase({ id });
  return canceled;
}

async function clearRecovery(id: number, requestId?: string): Promise<void> {
  await chrome.storage.local.remove(AUTO_PREFIX + id);
  await chrome.alarms.clear(RECOVERY_PREFIX + id);
  if (requestId) await chrome.storage.local.remove('handoff:' + requestId);
}

async function showResolved(requestId?: string): Promise<void> {
  // An unrelated success must not hide another paused download.
  const all = await chrome.storage.local.get(null);
  const unresolved = Object.keys(all).some(key => key.startsWith(AUTO_PREFIX));
  if (unresolved) return;
  await chrome.storage.local.set({ lastHandoff: { state: 'resolved', request_id: requestId } });
  await chrome.action.setBadgeText({ text: '' });
}

async function reconcile(id: number, record: AutoRecord): Promise<void> {
  const requestId = record.request_id;
  if (record.state === 'manual') return;
  const unsent = record.state === 'pausing' || record.state === 'paused';
  let accepted = record.state === 'accepted';
  if (!accepted && !unsent) {
    const response = requestId ? await sendGetHandoffStatus(requestId) : undefined;
    const state = response?.ok ? response.payload?.state : undefined;
    accepted = state === 'accepted';
    if (!accepted && state !== 'rejected') {
      if (!withinRetention(record.started_at ?? record.updated_at)) {
        await chrome.storage.local.set({ [AUTO_PREFIX + id]: { ...record, state: 'manual' } });
        await chrome.alarms.clear(RECOVERY_PREFIX + id);
        await reportAutoFailure('Confirmation expired. Check Nexora and browser downloads before manually resuming or canceling the paused item.');
        return;
      }
      if (state !== 'absent') {
        throw new Error('Confirmation unavailable');
      }
    }
  }

  if (accepted) {
    await chrome.storage.local.set({ [AUTO_PREFIX + id]: { ...record, state: 'accepted' } });
    if (!(await cancelAndEraseOriginal(id))) {
      await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
      await reportAutoFailure('Nexora accepted this download. Cancel the paused browser entry manually.');
      return;
    }
  } else {
    await resumeOriginal(id);
  }
  await clearRecovery(id, requestId);
  await showResolved(requestId);
}

async function recoverAutoDownload(id: number): Promise<void> {
  const alarm = RECOVERY_PREFIX + id;
  if (activeAutoDownloads.has(id)) {
    await chrome.alarms.create(alarm, { delayInMinutes: 1 });
    return;
  }
  activeAutoDownloads.add(id);
  recentClaims.set(id, { expires: Date.now() + FILENAME_GUARD_MS, waiting: true });
  try {
    const key = AUTO_PREFIX + id;
    const record = (await chrome.storage.local.get(key))[key] as AutoRecord | undefined;
    if (!record) {
      releaseFilenameGate(id);
      return;
    }
    await reconcile(id, record);
  } catch {
    await reportAutoFailure('An interrupted handoff needs confirmation. Check Nexora before resuming the browser download.');
    await chrome.alarms.create(alarm, { delayInMinutes: 1 });
  } finally {
    activeAutoDownloads.delete(id);
  }
}

async function recoverPendingAutoDownloads(): Promise<void> {
  const all = await chrome.storage.local.get(null);
  for (const key of Object.keys(all)) {
    if (!key.startsWith(AUTO_PREFIX)) continue;
    const id = Number(key.slice(AUTO_PREFIX.length));
    if (Number.isSafeInteger(id) && id >= 0) {
      await recoverAutoDownload(id);
    }
  }
}

chrome.alarms.onAlarm.addListener((alarm) => {
  if (!alarm.name.startsWith(RECOVERY_PREFIX)) return;
  const id = Number(alarm.name.slice(RECOVERY_PREFIX.length));
  if (Number.isSafeInteger(id) && id >= 0) {
    void recoverAutoDownload(id).catch(() => {});
  }
});
void recoverPendingAutoDownloads().catch(() => {});

// A manual decision about an expired handoff also retires its warning.
async function clearManualDecision(id: number): Promise<void> {
  const key = AUTO_PREFIX + id;
  const record = (await chrome.storage.local.get(key))[key] as AutoRecord | undefined;
  if (record?.state !== 'manual') return;
  releaseFilenameGate(id);
  await clearRecovery(id, record.request_id);
  await showResolved(record.request_id);
}
chrome.downloads.onChanged?.addListener((delta) => {
  if (delta.paused?.current === false || delta.state?.current === 'complete' || delta.state?.current === 'interrupted') {
    void clearManualDecision(delta.id).catch(() => {});
  }
});
chrome.downloads.onErased?.addListener((id) => { void clearManualDecision(id).catch(() => {}); });

// Both events must decide synchronously. Neither event is guaranteed to be first.
function claimDownload(item: chrome.downloads.DownloadItem): boolean {
  const id = item.id;
  if (filenameGates.has(id)) return true;
  // A late event during resume/erase must not re-close a released gate.
  if (activeAutoDownloads.has(id)) return recentClaims.get(id)?.waiting ?? true;
  const now = Date.now();
  for (const [key, claim] of recentClaims) {
    if (claim.expires <= now) recentClaims.delete(key);
  }
  // The filename event can arrive after an inconclusive native response.
  const previous = recentClaims.get(id);
  if (previous) return previous.waiting;
  const claim = { expires: now + FILENAME_GUARD_MS, waiting: false };
  recentClaims.set(id, claim);

  const url = item.url;
  const targetUrl = item.finalUrl || url;
  if (item.paused || (item.state && item.state !== 'in_progress')) return false;
  if (!isSupportedHttpUrl(url) || !isSupportedHttpUrl(targetUrl)) return false;
  if (consumeIntentionalBypass(url, targetUrl, item.referrer)) return false;
  const filename = resolveBestDownloadFilename(targetUrl, item.filename);
  const eligible = () => cachedSettings.enabled &&
    recentMethods.isAllowedDownloadMethod(url, targetUrl) &&
    shouldInterceptDownload(url, filename, item.fileSize, item.mime || '', cachedSettings) &&
    shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', cachedSettings);
  if (!recentMethods.isAllowedDownloadMethod(url, targetUrl) ||
      [filename, url, targetUrl].some(name => INTERNAL_EXTENSIONS.has(extractExtension(name))) ||
      (settingsReady && !eligible())) return false;

  claim.waiting = true;
  activeAutoDownloads.add(id);
  void (async () => {
    const key = AUTO_PREFIX + id;
    let hold = false;
    try {
      // A restarted worker may receive the second event before startup recovery.
      const prior = (await chrome.storage.local.get(key))[key] as AutoRecord | undefined;
      if (prior) {
        hold = true;
        await reconcile(id, prior);
        return;
      }
      const requestId = 'ext-' + crypto.randomUUID();
      const payload: AddDownloadPayload = {
        url: targetUrl,
        filename: filename || undefined,
        source_page_url: item.referrer || undefined,
        content_length: item.fileSize > 0 ? item.fileSize : undefined,
        mime_type: item.mime || undefined,
      };
      let dispatched = false;
      let reported = false;
      // One owner for cold and warm pauses. There is no unjournaled early pause.
      const outcome = await runPausedHandoff(payload, {
        requestId,
        persist: (state) => chrome.storage.local.set({
          [key]: { id, request_id: requestId, state, started_at: now, updated_at: Date.now() },
        }),
        scheduleRecovery: async () => { await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 }); },
        pause: () => chrome.downloads.pause(id),
        prepare: async () => {
          if (!settingsReady) await hydrateSettings();
          if (!eligible()) return false;
          payload.headers = await collectRequestHeaders(targetUrl, item.referrer);
          return eligible();
        },
        dispatched: () => dispatched,
        resume: () => resumeOriginal(id),
        cancel: () => chrome.downloads.cancel(id),
        releaseGate: () => releaseFilenameGate(id),
        erase: async () => { await chrome.downloads.erase({ id }); },
        clear: () => clearRecovery(id, requestId),
        report: (message) => {
          reported = true;
          return reportAutoFailure(message);
        },
        checkStatus: sendGetHandoffStatus,
        send: async (request, signal) => {
          const response = await sendAddDownload(request, requestId, signal, () => { dispatched = true; });
          if (response.ok && !response.payload?.job_id && !response.payload?.pending_id) {
            return { version: response.version, ok: false, error_code: 'internal_error' };
          }
          return response;
        },
      });
      hold = outcome === 'uncertain';
      if (!hold && !reported) await showResolved(requestId);
      if (outcome === 'accepted') notifyMiniProgress();
    } catch {
      await reportAutoFailure('Could not finish the handoff. Check browser downloads and Nexora.');
      if (hold) await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
    } finally {
      if (!hold) releaseFilenameGate(id);
      activeAutoDownloads.delete(id);
    }
  })();
  return true;
}

chrome.downloads.onDeterminingFilename?.addListener((item, suggest) => {
  if (!claimDownload(item) || filenameGates.has(item.id)) return false;
  const timer = setTimeout(() => releaseFilenameGate(item.id), FILENAME_GUARD_MS);
  filenameGates.set(item.id, { suggest, timer });
  return true;
});

chrome.downloads.onCreated.addListener((item) => { claimDownload(item); });

// Popup & Content Script RPC router
chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  (async () => {
    switch (message?.action) {
      case 'registerIntentionalBypass': {
        registerBypass(message.url, message.pageUrl || sender.tab?.url);
        sendResponse({ ok: true });
        return;
      }

      case 'getPopupState': {
        const settings = await hydrateSettings();
        if (settings.enabled) {
          await syncCaptureRules(false);
        }
        const disabledResp: IpcResponse<StatusPayload> = {
          version: 1,
          ok: false,
          error_code: 'daemon_unavailable',
          error: 'Interception is disabled.',
        };
        const [daemonResp, progressResp, activeTabs] = await Promise.all([
          settings.enabled ? sendStatus() : Promise.resolve(disabledResp),
          settings.enabled
            ? sendGetProgress()
            : Promise.resolve({ version: 1, ok: true, payload: { items: [] } }),
          chrome.tabs.query({ active: true, currentWindow: true }),
        ]);
        const tabId = activeTabs[0]?.id ?? -1;
        const media =
          tabId >= 0
            ? prioritizeMediaItems(Array.from(tabMedia.get(tabId)?.values() || []))
            : [];
        const rawProgress = progressResp?.payload?.items || [];
        const activeProgress =
          (daemonResp?.payload?.active_jobs ?? 0) === 0
            ? []
            : rawProgress.filter(
                (it) => it.status === 'active' || it.status === 'queued' || it.status === 'muxing'
              );
        sendResponse({
          settings,
          connectionState: getNativeConnectionState(),
          daemon: daemonResp,
          progress: activeProgress,
          media,
        });
        return;
      }

      case 'getTabMedia': {
        const tabId = sender.tab?.id ?? -1;
        const media =
          tabId >= 0
            ? prioritizeMediaItems(Array.from(tabMedia.get(tabId)?.values() || []))
            : [];
        sendResponse({ media });
        return;
      }

      case 'updateSettings': {
        const current = await loadInterceptionSettings();
        const next = { ...current, ...(message.patch || {}) };
        cachedSettings = next;
        setNativeEnabled(next.enabled);
        await saveInterceptionSettings(next);
        if (next.enabled) {
          void ensureNativeReady();
        }
        sendResponse({ ok: true, settings: next });
        return;
      }

      case 'toggleInterception': {
        const current = await loadInterceptionSettings();
        const next = { ...current, enabled: Boolean(message.enabled) };
        cachedSettings = next;
        setNativeEnabled(next.enabled);
        await saveInterceptionSettings(next);
        if (next.enabled) {
          void ensureNativeReady();
        }
        sendResponse({ ok: true, settings: next });
        return;
      }

      case 'dismissSiteOverlay': {
        const host = String(message.host || '').trim().toLowerCase();
        const current = await loadInterceptionSettings();
        const set = new Set(current.dismissedOverlayHosts || []);
        if (host) set.add(host);
        const next = { ...current, dismissedOverlayHosts: Array.from(set) };
        cachedSettings = next;
        await saveInterceptionSettings(next);
        sendResponse({ ok: true, settings: next });
        return;
      }

      case 'downloadBatch': {
        const urls = Array.isArray(message.urls) ? (message.urls as string[]) : [];
        const items: AddDownloadPayload[] = [];
        for (const u of urls) {
          if (!isSupportedHttpUrl(u)) continue;
          const headers = await collectRequestHeaders(u, message.sourcePageUrl);
          items.push({
            url: u,
            filename: extractFilenameFromUrl(u) || undefined,
            source_page_url: message.sourcePageUrl,
            headers,
          });
        }
        const resp = await sendBatchDownloads(items);
        sendResponse(resp);
        return;
      }

      case 'downloadMediaItem': {
        const item = message.item as DetectedMediaItem | undefined;
        if (!item || !isSupportedHttpUrl(item.url)) {
          sendResponse({ ok: false, error: 'Invalid media URL' });
          return;
        }
        const headers = await collectRequestHeaders(item.url, item.source_page_url);
        await sendMediaDetected({
          url: item.url,
          filename: item.filename,
          mime_type: item.mime_type,
          content_length: item.content_length,
          source_page_url: item.source_page_url,
          tab_title: item.tab_title,
          headers,
        });

        let resp;
        if (isStreamingPlaylistItem(item) || item.id === 'page-url') {
          resp = await sendAddMediaDownload({
            url: item.url,
            title: item.tab_title || item.filename,
            filename: item.filename,
            mime_type: item.mime_type,
            source_page_url: item.source_page_url,
            quality: 'best',
            headers,
          });
        } else {
          resp = await sendAddDownload({
            url: item.url,
            filename: item.filename,
            source_page_url: item.source_page_url,
            content_length: item.content_length,
            mime_type: item.mime_type,
            headers,
          });
        }
        if (resp.ok) notifyMiniProgress(sender.tab?.id);
        sendResponse(resp);
        return;
      }

      case 'getProgress': {
        const resp = await sendGetProgress();
        sendResponse(resp);
        return;
      }

      case 'openUI': {
        const resp = await sendOpenUI();
        sendResponse(resp);
        return;
      }

      default:
        sendResponse({ ok: false, error: 'Unknown popup action' });
    }
  })();

  return true;
});
