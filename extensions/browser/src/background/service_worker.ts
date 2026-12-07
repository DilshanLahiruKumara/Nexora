import { collectRequestHeaders } from '../shared/headers';
import {
  extractFilenameFromUrl,
  isSupportedHttpUrl,
  loadInterceptionSettings,
  saveInterceptionSettings,
  shouldInterceptDownload,
} from '../shared/interception';
import { parseMediaCandidate } from '../shared/media';
import { sendAddDownload, sendMediaDetected, sendOpenUI, sendPing } from '../shared/native';
import { DetectedMediaItem } from '../shared/protocol';

const CONTEXT_MENU_ID = 'nexora-download-with';
const MAX_MEDIA_PER_TAB = 25;

// In-memory cache of detected media candidates per tabId (cleared when tab closes).
const tabMedia = new Map<number, Map<string, DetectedMediaItem>>();
const pendingDownloadIds = new Set<number>();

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
      id: CONTEXT_MENU_ID,
      title: 'Download with Nexora',
      contexts: ['link', 'video', 'audio'],
    });
  });
}

chrome.runtime.onInstalled.addListener(() => {
  registerContextMenu();
});

chrome.runtime.onStartup.addListener(() => {
  registerContextMenu();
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
  if (info.menuItemId !== CONTEXT_MENU_ID) return;
  const targetUrl = info.linkUrl || info.srcUrl || '';
  if (!isSupportedHttpUrl(targetUrl)) return;

  const headers = await collectRequestHeaders(targetUrl, info.pageUrl || tab?.url);
  await sendAddDownload({
    url: targetUrl,
    filename: extractFilenameFromUrl(targetUrl) || undefined,
    source_page_url: info.pageUrl || tab?.url,
    headers,
  });
});

// Automatic browser download interception
chrome.downloads.onCreated.addListener((item) => {
  if (pendingDownloadIds.has(item.id)) return;
  const targetUrl = item.finalUrl || item.url;
  if (!isSupportedHttpUrl(targetUrl)) return;

  pendingDownloadIds.add(item.id);

  (async () => {
    try {
      const settings = await loadInterceptionSettings();
      const filename = item.filename || extractFilenameFromUrl(targetUrl);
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
        filename: filename ? filename.split(/[\\/]/).pop() : undefined,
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

// Popup RPC router
chrome.runtime.onMessage.addListener((message, _sender, sendResponse) => {
  (async () => {
    switch (message?.action) {
      case 'getPopupState': {
        const [settings, pingResp, activeTabs] = await Promise.all([
          loadInterceptionSettings(),
          sendPing(),
          chrome.tabs.query({ active: true, currentWindow: true }),
        ]);
        const tabId = activeTabs[0]?.id ?? -1;
        const media = tabId >= 0 ? Array.from(tabMedia.get(tabId)?.values() || []) : [];
        sendResponse({
          settings,
          daemon: pingResp,
          media: media.sort((a, b) => b.detected_at - a.detected_at),
        });
        return;
      }

      case 'toggleInterception': {
        const current = await loadInterceptionSettings();
        const next = { ...current, enabled: Boolean(message.enabled) };
        await saveInterceptionSettings(next);
        sendResponse({ ok: true, settings: next });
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
