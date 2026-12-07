import { collectRequestHeaders } from '../shared/headers';
import {
  extractFilenameFromUrl,
  isSupportedHttpUrl,
  loadInterceptionSettings,
  resolveBestDownloadFilename,
  saveInterceptionSettings,
  shouldInterceptDownload,
} from '../shared/interception';
import { parseMediaCandidate } from '../shared/media';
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

const CONTEXT_MENU_SINGLE = 'nexora-download-with';
const CONTEXT_MENU_BATCH = 'nexora-download-selected-links';
const CONTEXT_MENU_MAGNET = 'nexora-add-magnet';
const MAX_MEDIA_PER_TAB = 25;

// In-memory cache of detected media candidates per tabId (cleared when tab closes).
const tabMedia = new Map<number, Map<string, DetectedMediaItem>>();
const pendingDownloadIds = new Set<number>();
let lastRulesSyncAt = 0;

async function syncCaptureRules(force = false): Promise<void> {
  const now = Date.now();
  if (!force && now - lastRulesSyncAt < 60_000) return;
  const resp = await sendGetCaptureRules();
  if (!resp.ok || !resp.payload) return;
  lastRulesSyncAt = now;
  const cur = await loadInterceptionSettings();
  await saveInterceptionSettings({
    ...cur,
    captureFileTypes: Array.isArray(resp.payload.capture_file_types)
      ? resp.payload.capture_file_types
      : cur.captureFileTypes,
    excludedSites: Array.isArray(resp.payload.excluded_sites)
      ? resp.payload.excluded_sites
      : cur.excludedSites,
    askBeforeDownloading: resp.payload.confirm_browser_downloads,
  });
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
  loadInterceptionSettings()
    .then((s) => {
      if (!s.miniProgressOverlay) return;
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
    })
    .catch(() => {});
}

chrome.runtime.onInstalled.addListener(() => {
  registerContextMenu();
  syncCaptureRules(true).catch(() => {});
});

chrome.runtime.onStartup.addListener(() => {
  registerContextMenu();
  syncCaptureRules(true).catch(() => {});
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
        filename: extractFilenameFromUrl(u) || undefined,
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
    filename: extractFilenameFromUrl(linkUrl) || undefined,
    source_page_url: info.pageUrl || tab?.url,
    headers,
  });
  if (resp.ok) notifyMiniProgress(tab?.id);
});

// Automatic browser download interception
chrome.downloads.onCreated.addListener((item) => {
  if (pendingDownloadIds.has(item.id)) return;
  const targetUrl = item.finalUrl || item.url;
  if (!isSupportedHttpUrl(targetUrl)) return;

  pendingDownloadIds.add(item.id);

  (async () => {
    try {
      await syncCaptureRules(false);
      const settings = await loadInterceptionSettings();
      const filename = resolveBestDownloadFilename(targetUrl, item.filename);
      if (!shouldInterceptDownload(targetUrl, filename, item.fileSize, item.mime || '', settings)) {
        return;
      }

      // Pause browser download while handing off to Nexora; resume automatically if Nexora is unreachable.
      try {
        await chrome.downloads.pause(item.id);
      } catch {
        // Download may already have completed/cancelled quickly.
      }

      const headers = await collectRequestHeaders(targetUrl, item.referrer);
      const resp = await sendAddDownload({
        url: targetUrl,
        filename: filename || undefined,
        source_page_url: item.referrer || undefined,
        content_length: item.fileSize > 0 ? item.fileSize : undefined,
        mime_type: item.mime || undefined,
        headers,
      });

      if (resp.ok) {
        try {
          await chrome.downloads.cancel(item.id);
          await chrome.downloads.erase({ id: item.id });
        } catch {
          // ignore if browser already removed item
        }
        notifyMiniProgress();
      } else {
        try {
          await chrome.downloads.resume(item.id);
        } catch {
          // ignore
        }
      }
    } finally {
      pendingDownloadIds.delete(item.id);
    }
  })();
});

// Popup & Content Script RPC router
chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  (async () => {
    switch (message?.action) {
      case 'getPopupState': {
        await syncCaptureRules(false);
        const [settings, pingResp, progressResp, activeTabs] = await Promise.all([
          loadInterceptionSettings(),
          sendPing(),
          sendGetProgress(),
          chrome.tabs.query({ active: true, currentWindow: true }),
        ]);
        const tabId = activeTabs[0]?.id ?? -1;
        const media = tabId >= 0 ? Array.from(tabMedia.get(tabId)?.values() || []) : [];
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
        const media = tabId >= 0 ? Array.from(tabMedia.get(tabId)?.values() || []) : [];
        sendResponse({ media: media.sort((a, b) => b.detected_at - a.detected_at) });
        return;
      }

      case 'updateSettings': {
        const current = await loadInterceptionSettings();
        const next = { ...current, ...(message.patch || {}) };
        await saveInterceptionSettings(next);
        sendResponse({ ok: true, settings: next });
        return;
      }

      case 'toggleInterception': {
        const current = await loadInterceptionSettings();
        const next = { ...current, enabled: Boolean(message.enabled) };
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
