import { DetectedMediaItem, IpcResponse, StatusPayload } from '../shared/protocol';
import { InterceptionSettings } from '../shared/interception';

interface PopupStateResponse {
  settings: InterceptionSettings;
  daemon: IpcResponse<StatusPayload>;
  media: DetectedMediaItem[];
}

function formatSize(bytes?: number): string {
  if (!bytes || bytes <= 0) return 'Stream';
  const units = ['B', 'KiB', 'MiB', 'GiB'];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

async function render(): Promise<void> {
  const statusPill = document.getElementById('status-pill')!;
  const statusError = document.getElementById('status-error')!;
  const toggleIntercept = document.getElementById('toggle-intercept') as HTMLInputElement;
  const toggleVideoPanel = document.getElementById('toggle-video-panel') as HTMLInputElement;
  const toggleBatchBtn = document.getElementById('toggle-batch-btn') as HTMLInputElement;
  const toggleMiniProgress = document.getElementById('toggle-mini-progress') as HTMLInputElement;
  const toggleAskConfirm = document.getElementById('toggle-ask-confirm') as HTMLInputElement;

  const statActive = document.getElementById('stat-active')!;
  const statTotal = document.getElementById('stat-total')!;
  const statRefresh = document.getElementById('stat-refresh')!;
  const mediaCount = document.getElementById('media-count')!;
  const mediaList = document.getElementById('media-list')!;
  const openUIBtn = document.getElementById('btn-open-ui') as HTMLButtonElement;

  const state = (await chrome.runtime.sendMessage({ action: 'getPopupState' })) as PopupStateResponse;
  const s = state?.settings;

  const bindToggle = (el: HTMLInputElement, key: keyof InterceptionSettings, defVal: boolean) => {
    el.checked = s?.[key] !== undefined ? Boolean(s[key]) : defVal;
    el.addEventListener('change', () => {
      chrome.runtime.sendMessage({ action: 'updateSettings', patch: { [key]: el.checked } });
    });
  };

  bindToggle(toggleIntercept, 'enabled', true);
  bindToggle(toggleVideoPanel, 'videoFloatingPanel', true);
  bindToggle(toggleBatchBtn, 'batchSelectionButton', true);
  bindToggle(toggleMiniProgress, 'miniProgressOverlay', true);
  bindToggle(toggleAskConfirm, 'askBeforeDownloading', false);

  if (state?.daemon?.ok && state.daemon.payload) {
    statusPill.textContent = 'Connected';
    statusPill.className = 'pill pill-ok';
    statusError.classList.add('hidden');
    statActive.textContent = String(state.daemon.payload.active_jobs ?? 0);
    statTotal.textContent = String(state.daemon.payload.total_jobs ?? 0);
    statRefresh.textContent = String(state.daemon.payload.needs_refresh_count ?? 0);
  } else {
    statusPill.textContent = 'Host Offline';
    statusPill.className = 'pill pill-offline';
    statusError.textContent =
      state?.daemon?.error ||
      'Native host not registered. Run: nexora install-native-host --chrome-id <extension-id>';
    statusError.classList.remove('hidden');
  }

  const items = state?.media || [];
  mediaCount.textContent = String(items.length);
  mediaList.innerHTML = '';

  if (items.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'empty';
    empty.textContent = 'No HTML5 media streams detected on this tab yet.';
    mediaList.appendChild(empty);
  } else {
    for (const item of items) {
      const row = document.createElement('div');
      row.className = 'media-item';

      const info = document.createElement('div');
      info.className = 'media-info';

      const name = document.createElement('div');
      name.className = 'media-name';
      name.textContent = item.filename || item.url;
      name.title = item.url;

      const meta = document.createElement('div');
      meta.className = 'media-meta';
      meta.textContent = `${item.mime_type || 'media'} • ${formatSize(item.content_length)}`;

      info.appendChild(name);
      info.appendChild(meta);

      const btn = document.createElement('button');
      btn.className = 'btn-send';
      btn.textContent = 'Download';
      btn.addEventListener('click', async () => {
        btn.disabled = true;
        btn.textContent = 'Sending...';
        const res = (await chrome.runtime.sendMessage({
          action: 'downloadMediaItem',
          item,
        })) as IpcResponse;
        btn.textContent = res?.ok ? 'Sent' : 'Retry';
        if (!res?.ok) btn.disabled = false;
      });

      row.appendChild(info);
      row.appendChild(btn);
      mediaList.appendChild(row);
    }
  }

  openUIBtn.addEventListener('click', async () => {
    openUIBtn.disabled = true;
    await chrome.runtime.sendMessage({ action: 'openUI' });
    openUIBtn.disabled = false;
  });
}

document.addEventListener('DOMContentLoaded', () => {
  render().catch(() => {});
});
