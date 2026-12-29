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
import { runPausedHandoff } from '../shared/auto_handoff';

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
const filenameGates = new Map<number, (suggestion?: chrome.downloads.DownloadFilenameSuggestion) => void>();
const AUTO_PREFIX = 'auto-handoff:';
const RECOVERY_PREFIX = 'nexora-auto-recovery:';

function releaseFilenameGate(id: number): void {
  const suggest = filenameGates.get(id);
  if (!suggest) return;
  filenameGates.delete(id);
  try {
    suggest();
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
    chrome.action.setBadgeBackgroundColor({ tabId, color: '#06b6d4' }).catch(() => {});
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
  if (resp.ok) notifyMiniProgress(tab?.id);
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
  releaseFilenameGate(id);
  let canceled = false;
  for (let i = 0; i < 3; i++) {
    try {
      await chrome.downloads.cancel(id);
      canceled = true;
      break;
    } catch {
      // retry immediately
    }
  }
  if (canceled) {
    try {
      await chrome.downloads.erase({ id });
    } catch {
      // ignore erase failure
    }
  }
  return canceled;
}

async function recoverAutoDownload(id: number): Promise<void> {
  if (activeAutoDownloads.has(id)) {
    await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
    return;
  }
  const key = AUTO_PREFIX + id;
  const data = await chrome.storage.local.get(key);
  const record = data[key] as { id?: number; request_id?: string; state?: string } | undefined;
  if (!record) return;

  const clearRecord = async () => {
    await chrome.storage.local.remove(key);
    await chrome.alarms.clear(RECOVERY_PREFIX + id);
  };

  try {
    // Already confirmed accepted -> cancel + erase (NEVER resume!).
    if (record.state === 'accepted') {
      const canceled = await cancelAndEraseOriginal(id);
      await clearRecord();
      if (!canceled) {
        await reportAutoFailure(
          'Nexora accepted the download, but the browser entry could not be canceled. Do not restart it in your browser.'
        );
      }
      return;
    }

    // Never reached sending (paused before dispatch) -> safe to resume browser download.
    if (record.state === 'pausing' || record.state === 'paused' || !record.request_id) {
      await resumeOriginal(id);
      await clearRecord();
      return;
    }

    // Reconcile uncertain/in-flight handoff with Nexora daemon before deciding!
    const statusResp = await sendGetHandoffStatus(record.request_id);
    if (statusResp.ok && statusResp.payload) {
      if (statusResp.payload.state === 'accepted') {
        const canceled = await cancelAndEraseOriginal(id);
        await clearRecord();
        if (!canceled) {
          await reportAutoFailure(
            'Nexora accepted the download, but the browser entry could not be canceled. Do not restart it in your browser.'
          );
        }
        return;
      }
      if (statusResp.payload.state === 'absent' || statusResp.payload.state === 'rejected') {
        await resumeOriginal(id);
        await clearRecord();
        return;
      }
    }

    // Daemon unreachable or outcome still unknown -> keep paused and retry later (NEVER double-download!).
    await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
    await reportAutoFailure(
      'An interrupted handoff is awaiting Nexora confirmation. The browser download stays paused to avoid downloading twice.'
    );
  } catch {
    await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
    await reportAutoFailure(
      'Could not reconcile an interrupted browser download. Check your browser downloads and Nexora.'
    );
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

// Suppress Chrome/Edge "Ask where to save" modal while a Nexora handoff is in flight.
chrome.downloads.onDeterminingFilename?.addListener((item, suggest) => {
  if (!activeAutoDownloads.has(item.id)) {
    return false;
  }
  filenameGates.set(item.id, suggest);
  return true;
});

chrome.downloads.onCreated.addListener((item) => {
  if (activeAutoDownloads.has(item.id)) return;
  const url = item.url;
  const targetUrl = item.finalUrl || url;
  if (!isSupportedHttpUrl(url) || !isSupportedHttpUrl(targetUrl)) return;
  if (consumeIntentionalBypass(url, targetUrl, item.referrer)) return;
  if (!recentMethods.isAllowedDownloadMethod(url, targetUrl)) return;

  const filename = resolveBestDownloadFilename(targetUrl, item.filename);
  if (
    INTERNAL_EXTENSIONS.has(extractExtension(filename)) ||
    INTERNAL_EXTENSIONS.has(extractExtension(url)) ||
    INTERNAL_EXTENSIONS.has(extractExtension(targetUrl))
  ) {
    return;
  }

  // Only skip synchronously if settings are ALREADY hydrated and explicitly disable/exclude it.
  if (settingsReady) {
    if (!cachedSettings.enabled) return;
    if (
      !shouldInterceptDownload(url, filename, item.fileSize, item.mime || '', cachedSettings) ||
      !shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', cachedSettings)
    ) {
      return;
    }
  }

  activeAutoDownloads.add(item.id);
  const coldStart = !settingsReady;

  void (async () => {
    try {
      // Cold-start MV3 race: hold/pause IMMEDIATELY, then hydrate settings asynchronously.
      if (coldStart) {
        let pausedEarly = false;
        try {
          await chrome.downloads.pause(item.id);
          pausedEarly = true;
        } catch {
          return;
        }
        const st = await hydrateSettings();
        if (
          !st.enabled ||
          consumeIntentionalBypass(url, targetUrl, item.referrer) ||
          !shouldInterceptDownload(url, filename, item.fileSize, item.mime || '', st) ||
          !shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', st)
        ) {
          if (pausedEarly) {
            await resumeOriginal(item.id);
          }
          return;
        }
      }

      const requestId = `ext-${crypto.randomUUID()}`;
      const key = AUTO_PREFIX + item.id;
      const payload: AddDownloadPayload = {
        url: targetUrl,
        filename: filename || undefined,
        source_page_url: item.referrer || undefined,
        content_length: item.fileSize > 0 ? item.fileSize : undefined,
        mime_type: item.mime || undefined,
      };

      const outcome = await runPausedHandoff(payload, {
        requestId,
        persist: (state) =>
          chrome.storage.local.set({
            [key]: { id: item.id, request_id: requestId, state, updated_at: Date.now() },
          }),
        scheduleRecovery: () => chrome.alarms.create(RECOVERY_PREFIX + item.id, { delayInMinutes: 1 }),
        pause: async () => {
          if (!coldStart) {
            await chrome.downloads.pause(item.id);
          }
        },
        resume: () => resumeOriginal(item.id),
        cancel: async () => {
          releaseFilenameGate(item.id);
          await chrome.downloads.cancel(item.id);
        },
        erase: async () => {
          await chrome.downloads.erase({ id: item.id });
        },
        clear: async () => {
          await chrome.storage.local.remove(key);
          await chrome.alarms.clear(RECOVERY_PREFIX + item.id);
        },
        report: reportAutoFailure,
        checkStatus: (reqId) => sendGetHandoffStatus(reqId),
        send: async (request, signal) => {
          request.headers = await collectRequestHeaders(targetUrl, item.referrer);
          const response = await sendAddDownload(request, requestId, signal);
          if (
            response.ok &&
            !response.payload?.job_id &&
            !response.payload?.pending_id
          ) {
            return {
              version: response.version,
              request_id: response.request_id,
              ok: false,
              error_code: 'internal_error',
              error: 'Nexora returned no durable job or confirmation ID.',
            };
          }
          return response;
        },
      });

      if (outcome === 'accepted') {
        notifyMiniProgress();
      }
    } catch {
      await reportAutoFailure(
        'The handoff encountered an unexpected error. Check the browser download and Nexora.'
      );
    } finally {
      releaseFilenameGate(item.id);
      activeAutoDownloads.delete(item.id);
    }
  })();
});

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
