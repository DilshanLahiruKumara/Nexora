import { DetectedMediaItem, IpcResponse, ProgressSummaryItem, StatusPayload } from '../shared/protocol';
import { InterceptionSettings } from '../shared/interception';

interface PopupStateResponse {
  settings: InterceptionSettings;
  daemon: IpcResponse<StatusPayload>;
  progress?: ProgressSummaryItem[];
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

  const statActive = document.getElementById('stat-active')!;
  const statCompleted = document.getElementById('stat-completed')!;
  const statRoute = document.getElementById('stat-route')!;
  const liveCard = document.getElementById('live-transfer')!;
  const liveName = document.getElementById('live-name')!;
  const livePct = document.getElementById('live-pct')!;
  const liveBar = document.getElementById('live-bar') as HTMLElement;

  const mediaCount = document.getElementById('media-count')!;
  const mediaList = document.getElementById('media-list')!;
  const openUIBtn = document.getElementById('btn-open-ui') as HTMLButtonElement;

  const drawerToggle = document.getElementById('drawer-toggle')!;
  const drawerBody = document.getElementById('drawer-body')!;
  const drawerArrow = document.getElementById('drawer-arrow')!;

  drawerToggle.addEventListener('click', () => {
    const hidden = drawerBody.classList.toggle('hidden');
    drawerArrow.classList.toggle('chevron-open', !hidden);
  });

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
  bindToggle(toggleMiniProgress, 'miniProgressOverlay', false);

  if (state?.daemon?.ok && state.daemon.payload) {
    statusPill.textContent = 'Connected';
    statusPill.className = 'pill pill-ok';
    statusError.classList.add('hidden');
    statActive.textContent = String(state.daemon.payload.active_jobs ?? 0);
    statCompleted.textContent = String(state.daemon.payload.completed_jobs ?? 0);
    statRoute.textContent = state.daemon.payload.routing_label || 'Smart Auto';
  } else {
    statusPill.textContent = 'Offline';
    statusPill.className = 'pill pill-offline';
    statusError.textContent =
      state?.daemon?.error ||
      'Native host offline. Check Settings -> Browser Integration Status or run: nexora install-native-host --auto';
    statusError.classList.remove('hidden');
  }

  const activeItems = state?.progress || [];
  if (activeItems.length > 0) {
    const first = activeItems[0];
    const pct =
      first.total_size > 0
        ? Math.min(100, (first.downloaded_bytes / first.total_size) * 100)
        : 0;
    liveCard.classList.remove('hidden');
    liveName.textContent = first.filename;
    livePct.textContent = `${pct.toFixed(0)}% • ${formatSize(first.speed_bps)}/s`;
    liveBar.style.width = `${pct}%`;
  } else {
    liveCard.classList.add('hidden');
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

      const chips = document.createElement('div');
      chips.className = 'media-chips';
      const fmtChip = document.createElement('span');
      fmtChip.className = 'chip';
      fmtChip.textContent = (item.mime_type || 'media').split('/').pop() || 'stream';
      const szChip = document.createElement('span');
      szChip.className = 'chip';
      szChip.textContent = formatSize(item.content_length);
      chips.appendChild(fmtChip);
      chips.appendChild(szChip);

      info.appendChild(name);
      info.appendChild(chips);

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
