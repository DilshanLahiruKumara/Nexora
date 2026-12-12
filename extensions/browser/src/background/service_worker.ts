import { collectRequestHeaders } from '../shared/headers';
import {
  DEFAULT_INTERCEPTION_SETTINGS,
  InterceptionSettings,
  extractFilenameFromUrl,
  extractExtension,
  isSupportedHttpUrl,
  loadInterceptionSettings,
  resolveBestDownloadFilename,
  saveInterceptionSettings,
  shouldInterceptDownload,
} from '../shared/interception';
import { isValidMediaItem, parseMediaCandidate } from '../shared/media';
import {
  sendAddDownload,
  sendAddTorrent,
  sendBatchDownloads,
  sendGetCaptureRules,
  sendGetProgress,
  sendMediaDetected,
  sendOpenUI,
  sendPing,
} from '../shared/native';
import { AddDownloadPayload, DetectedMediaItem } from '../shared/protocol';
import { RecentRequestMethods } from '../shared/request_methods';
import { runPausedHandoff } from '../shared/auto_handoff';

const CONTEXT_MENU_SINGLE = 'nexora-download-with';
const CONTEXT_MENU_BATCH = 'nexora-download-selected-links';
const CONTEXT_MENU_MAGNET = 'nexora-add-magnet';
const MAX_MEDIA_PER_TAB = 25;

// In-memory cache of detected media candidates per tabId (cleared when tab closes).
const tabMedia = new Map<number, Map<string, DetectedMediaItem>>();
const recentMethods = new RecentRequestMethods();
const bypassUrls = new Map<string, number>();
const activeAutoDownloads = new Set<number>();
const AUTO_PREFIX = 'auto-handoff:';
const RECOVERY_PREFIX = 'nexora-auto-recovery:';

chrome.webRequest.onBeforeRequest.addListener(
  (details) => { recentMethods.record(details.url, details.method, details.requestId); },
  { urls: ['<all_urls>'] }
);

// Cached settings are used by optional page overlays.
let cachedSettings: InterceptionSettings = { ...DEFAULT_INTERCEPTION_SETTINGS };
let settingsReady = false;
let settingsGeneration = 0;
let lastRulesSyncAt = 0;

async function hydrateSettings(): Promise<InterceptionSettings> {
  const generation = settingsGeneration;
  const data = await chrome.storage.local.get('interceptionSettings');
  if (generation === settingsGeneration) {
    cachedSettings = { ...DEFAULT_INTERCEPTION_SETTINGS, ...(data?.interceptionSettings || {}) };
  }
  settingsReady = true;
  return cachedSettings;
}

hydrateSettings().catch(() => {});

chrome.storage.onChanged.addListener((changes, area) => {
  if (area === 'local' && changes.interceptionSettings) {
    settingsGeneration++;
    cachedSettings = { ...DEFAULT_INTERCEPTION_SETTINGS, ...(changes.interceptionSettings.newValue || {}) };
    settingsReady = true;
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
  const count = tabMedia.get(tabId)?.size || 0;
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

    // Fast pre-check avoids unnecessary tab lookups on HTML/CSS/JS/image traffic.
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
  try { await chrome.storage.local.set({ lastHandoff: { state: 'uncertain', error: message } }); } catch { /* badge still signals failure */ }
  try { await chrome.action.setBadgeText({ text: '!' }); } catch { /* popup remains available */ }
}

async function resumeOriginal(id: number): Promise<void> {
  try { await chrome.downloads.resume(id); return; } catch { /* inspect before reporting failure */ }
  const [item] = await chrome.downloads.search({ id });
  if (item && (item.state === 'complete' || (item.state === 'in_progress' && !item.paused))) return;
  throw new Error('Browser download cannot be resumed.');
}

async function recoverAutoDownload(id: number): Promise<void> {
  if (activeAutoDownloads.has(id)) {
    await chrome.alarms.create(RECOVERY_PREFIX + id, { delayInMinutes: 1 });
    return;
  }
  const key = AUTO_PREFIX + id;
  const data = await chrome.storage.local.get(key);
  if (!data[key]) return;
  try {
    await resumeOriginal(id);
    await chrome.storage.local.remove(key);
    await chrome.alarms.clear(RECOVERY_PREFIX + id);
    await reportAutoFailure('An interrupted handoff was recovered in your browser. Check Nexora before retrying.');
  } catch {
    await reportAutoFailure('An interrupted browser download could not be resumed. Check your browser downloads and Nexora.');
  }
}

async function recoverPendingAutoDownloads(): Promise<void> {
  const all = await chrome.storage.local.get(null);
  for (const key of Object.keys(all)) {
    if (!key.startsWith(AUTO_PREFIX)) continue;
    const id = Number(key.slice(AUTO_PREFIX.length));
    if (Number.isSafeInteger(id) && id >= 0) await recoverAutoDownload(id);
  }
}

async function pingBeforeInterception(): Promise<boolean> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    const response = await Promise.race([
      sendPing(),
      new Promise<null>((resolve) => { timer = setTimeout(() => resolve(null), 3000); }),
    ]);
    return response?.ok === true;
  } finally {
    if (timer !== undefined) clearTimeout(timer);
  }
}

chrome.alarms.onAlarm.addListener((alarm) => {
  if (!alarm.name.startsWith(RECOVERY_PREFIX)) return;
  const id = Number(alarm.name.slice(RECOVERY_PREFIX.length));
  if (Number.isSafeInteger(id) && id >= 0) void recoverAutoDownload(id).catch(() => {});
});
void recoverPendingAutoDownloads().catch(() => {});

chrome.downloads.onCreated.addListener((item) => {
  if (activeAutoDownloads.has(item.id)) return;
  const url = item.url;
  const targetUrl = item.finalUrl || url;
  if (!settingsReady || !cachedSettings.enabled || !isSupportedHttpUrl(url) || !isSupportedHttpUrl(targetUrl)) return;
  const expiry = bypassUrls.get(targetUrl);
  if (expiry && expiry > Date.now()) { bypassUrls.delete(targetUrl); return; }
  if (expiry) bypassUrls.delete(targetUrl);
  if (!recentMethods.isUnambiguousGet(url, targetUrl)) return;
  const filename = resolveBestDownloadFilename(targetUrl, item.filename);
  const internal = new Set(['.crx', '.xpi', '.crdownload', '.part', '.tmp']);
  if (internal.has(extractExtension(filename)) || internal.has(extractExtension(url)) || internal.has(extractExtension(targetUrl))) return;
  if (!shouldInterceptDownload(url, filename, item.fileSize, item.mime || '', cachedSettings) ||
      !shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', cachedSettings)) return;

  activeAutoDownloads.add(item.id);
  void (async () => {
    try {
      // An unresponsive native host must never cause the original to be paused.
      if (!await pingBeforeInterception() || !settingsReady ||
          !shouldInterceptDownload(url, filename, item.fileSize, item.mime || '', cachedSettings) ||
          !shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', cachedSettings)) return;
      const requestId = `ext-${crypto.randomUUID()}`;
      const key = AUTO_PREFIX + item.id;
      const payload: AddDownloadPayload = {
        url: targetUrl, filename: filename || undefined, source_page_url: item.referrer || undefined,
        content_length: item.fileSize > 0 ? item.fileSize : undefined, mime_type: item.mime || undefined,
      };
      await runPausedHandoff(payload, {
        persist: (state) => chrome.storage.local.set({ [key]: { id: item.id, request_id: requestId, state, updated_at: Date.now() } }),
        scheduleRecovery: () => chrome.alarms.create(RECOVERY_PREFIX + item.id, { delayInMinutes: 1 }),
        pause: () => chrome.downloads.pause(item.id),
        resume: () => resumeOriginal(item.id),
        cancel: () => chrome.downloads.cancel(item.id),
        erase: async () => { await chrome.downloads.erase({ id: item.id }); },
        clear: async () => { await chrome.storage.local.remove(key); await chrome.alarms.clear(RECOVERY_PREFIX + item.id); },
        report: reportAutoFailure,
        send: async (request, signal) => {
          request.headers = await collectRequestHeaders(targetUrl, item.referrer);
          const response = await sendAddDownload(request, requestId, signal);
          if (response.ok && !response.payload?.job_id && !response.payload?.pending_id) {
            return { version: response.version, request_id: response.request_id, ok: false, error: 'Nexora returned no durable job or confirmation ID.' };
          }
          return response;
        },
      });
    } catch {
      await reportAutoFailure('The handoff could not be started. Check the browser download and Nexora.');
    } finally { activeAutoDownloads.delete(item.id); }
  })();
});

// Popup & Content Script RPC router
chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  (async () => {
    switch (message?.action) {
      case 'getPopupState': {
        await hydrateSettings();
        await syncCaptureRules(false);
        const [settings, pingResp, progressResp, activeTabs] = await Promise.all([
          loadInterceptionSettings(),
          sendPing(),
          sendGetProgress(),
          chrome.tabs.query({ active: true, currentWindow: true }),
        ]);
        cachedSettings = settings;
        const tabId = activeTabs[0]?.id ?? -1;
        const media =
          tabId >= 0
            ? Array.from(tabMedia.get(tabId)?.values() || []).filter((m) => isValidMediaItem(m))
            : [];
        const rawProgress = progressResp?.payload?.items || [];
        const activeProgress =
          (pingResp?.payload?.active_jobs ?? 0) === 0
            ? []
            : rawProgress.filter(
                (it) => it.status === 'active' || it.status === 'queued' || it.status === 'muxing'
              );
        sendResponse({
          settings,
          daemon: pingResp,
          progress: activeProgress,
          media: media.sort((a, b) => b.detected_at - a.detected_at),
        });
        return;
      }

      case 'getTabMedia': {
        const tabId = sender.tab?.id ?? -1;
        const media =
          tabId >= 0
            ? Array.from(tabMedia.get(tabId)?.values() || []).filter((m) => isValidMediaItem(m))
            : [];
        sendResponse({ media: media.sort((a, b) => b.detected_at - a.detected_at) });
        return;
      }

      case 'updateSettings': {
        const current = await loadInterceptionSettings();
        const next = { ...current, ...(message.patch || {}) };
        cachedSettings = next;
        await saveInterceptionSettings(next);
        sendResponse({ ok: true, settings: next });
        return;
      }

      case 'toggleInterception': {
        const current = await loadInterceptionSettings();
        const next = { ...current, enabled: Boolean(message.enabled) };
        cachedSettings = next;
        await saveInterceptionSettings(next);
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
        const resp = await sendAddDownload({
          url: item.url,
          filename: item.filename,
          source_page_url: item.source_page_url,
          content_length: item.content_length,
          mime_type: item.mime_type,
          headers,
        });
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
