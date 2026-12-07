import { DetectedMediaItem, ProgressSummaryItem } from '../shared/protocol';
import { DEFAULT_INTERCEPTION_SETTINGS, InterceptionSettings } from '../shared/interception';

(() => {
  if (window.top !== window.self && document.querySelectorAll('video').length === 0) {
    return;
  }

  const hostEl = document.createElement('div');
  hostEl.id = 'nexora-overlay-host';
  hostEl.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
  const shadow = hostEl.attachShadow({ mode: 'closed' });

  const style = document.createElement('style');
  style.textContent = `
    * { box-sizing: border-box; font-family: 'Segoe UI', system-ui, -apple-system, sans-serif; }
    .nx-widget {
      pointer-events: auto;
      background: rgba(9, 13, 22, 0.86);
      backdrop-filter: blur(12px);
      -webkit-backdrop-filter: blur(12px);
      color: #f1f5f9;
      border: 1px solid rgba(34, 211, 238, 0.35);
      border-radius: 999px;
      box-shadow: 0 10px 28px rgba(0, 0, 0, 0.48), 0 0 0 1px rgba(15, 23, 42, 0.4) inset;
      font-size: 11.5px;
    }
    .nx-card {
      border-radius: 14px;
    }
    .nx-pill {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      padding: 6px 12px;
      cursor: pointer;
      font-weight: 600;
      letter-spacing: -0.01em;
      transition: transform 0.16s ease, border-color 0.16s ease, background 0.16s ease, box-shadow 0.16s ease;
    }
    .nx-pill:hover {
      transform: translateY(-1px) scale(1.015);
      border-color: rgba(34, 211, 238, 0.8);
      background: rgba(9, 13, 22, 0.94);
      box-shadow: 0 12px 32px rgba(6, 182, 212, 0.22);
    }
    .nx-bolt {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 17px;
      height: 17px;
      border-radius: 999px;
      background: linear-gradient(135deg, #22d3ee, #10b981);
      color: #090d16;
      font-weight: 900;
      font-size: 11px;
      flex-shrink: 0;
    }
    .nx-btn {
      background: linear-gradient(90deg, rgba(6, 182, 212, 0.22), rgba(16, 185, 129, 0.18));
      color: #67e8f9;
      border: 1px solid rgba(34, 211, 238, 0.38);
      border-radius: 8px;
      padding: 4px 9px;
      font-size: 11px;
      font-weight: 600;
      cursor: pointer;
      transition: background 0.15s ease;
    }
    .nx-btn:hover { background: rgba(6, 182, 212, 0.34); }
    .nx-muted { color: #94a3b8; font-size: 10px; }
    .nx-close {
      background: transparent;
      border: none;
      color: #94a3b8;
      cursor: pointer;
      font-size: 13px;
      line-height: 1;
      padding: 0 3px;
      border-radius: 999px;
    }
    .nx-close:hover { color: #f8fafc; background: rgba(148, 163, 184, 0.15); }
    .nx-menu {
      margin-top: 6px;
      width: 290px;
      max-height: 250px;
      overflow-y: auto;
      padding: 9px;
      display: flex;
      flex-direction: column;
      gap: 6px;
    }
    .nx-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      padding: 6px 8px;
      border-radius: 9px;
      background: rgba(15, 23, 42, 0.72);
      border: 1px solid rgba(51, 65, 85, 0.55);
    }
    .nx-title {
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
      max-width: 175px;
      font-weight: 600;
      font-size: 11px;
    }
    .nx-progress-card {
      position: fixed;
      top: 14px;
      right: 14px;
      width: 280px;
      padding: 10px 12px;
      display: flex;
      flex-direction: column;
      gap: 6px;
    }
    .nx-bar-bg {
      height: 5px;
      width: 100%;
      background: #1e293b;
      border-radius: 999px;
      overflow: hidden;
    }
    .nx-bar-fill {
      height: 100%;
      background: linear-gradient(90deg, #06b6d4, #10b981);
      transition: width 0.25s ease;
    }
  `;
  shadow.appendChild(style);

  const root = document.createElement('div');
  shadow.appendChild(root);

  let settings: InterceptionSettings = { ...DEFAULT_INTERCEPTION_SETTINGS };
  let videoAnchor: HTMLVideoElement | null = null;
  let videoMenuOpen = false;
  let videoMinimized = false;
  let progressTimer: number | null = null;
  let progressVisibleUntil = 0;

  const videoBox = document.createElement('div');
  videoBox.style.cssText = 'position:fixed;display:none;';
  root.appendChild(videoBox);

  const batchBox = document.createElement('div');
  batchBox.style.cssText = 'position:fixed;bottom:18px;right:18px;display:none;';
  root.appendChild(batchBox);

  const progressBox = document.createElement('div');
  progressBox.style.cssText = 'display:none;';
  root.appendChild(progressBox);

  function mountHost(): void {
    if (!hostEl.isConnected && document.body) {
      document.body.appendChild(hostEl);
    }
  }

  function isHostDismissed(): boolean {
    const h = window.location.hostname.toLowerCase();
    return settings.dismissedOverlayHosts?.some((d) => d.toLowerCase() === h) ?? false;
  }

  async function refreshSettings(): Promise<void> {
    try {
      const data = await chrome.storage.local.get('interceptionSettings');
      if (data?.interceptionSettings) {
        settings = { ...DEFAULT_INTERCEPTION_SETTINGS, ...data.interceptionSettings };
      }
    } catch {
      // keep defaults
    }
  }

  function fmtSize(bytes: number): string {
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

  function fmtSpeed(bps: number): string {
    if (!bps || bps <= 0) return '0 KiB/s';
    return `${fmtSize(bps)}/s`;
  }

  function positionVideoBox(): void {
    if (!settings.videoFloatingPanel || isHostDismissed() || !videoAnchor || !videoAnchor.isConnected) {
      videoBox.style.display = 'none';
      return;
    }
    const r = videoAnchor.getBoundingClientRect();
    if (r.width < 180 || r.height < 120 || r.bottom < 0 || r.top > window.innerHeight) {
      videoBox.style.display = 'none';
      return;
    }
    videoBox.style.display = 'block';
    videoBox.style.top = `${Math.max(8, r.top + 10)}px`;
    videoBox.style.left = `${Math.max(8, r.right - (videoMinimized ? 44 : 185))}px`;
  }

  async function renderVideoWidget(): Promise<void> {
    mountHost();
    if (!settings.videoFloatingPanel || isHostDismissed() || !videoAnchor) {
      videoBox.style.display = 'none';
      return;
    }

    videoBox.innerHTML = '';
    if (videoMinimized) {
      const mini = document.createElement('button');
      mini.className = 'nx-widget nx-pill';
      mini.title = 'Expand Nexora Video Capture';
      mini.innerHTML = '<span class="nx-bolt">&#9889;</span>';
      mini.onclick = () => {
        videoMinimized = false;
        renderVideoWidget();
      };
      videoBox.appendChild(mini);
      positionVideoBox();
      return;
    }

    const bar = document.createElement('div');
    bar.className = 'nx-widget nx-pill';
    bar.innerHTML = '<span class="nx-bolt">&#9889;</span><span>Download Video</span>';

    const closeBtn = document.createElement('button');
    closeBtn.className = 'nx-close';
    closeBtn.textContent = '×';
    closeBtn.title = 'Minimize overlay';
    closeBtn.onclick = (e) => {
      e.stopPropagation();
      videoMinimized = true;
      videoMenuOpen = false;
      renderVideoWidget();
    };
    bar.appendChild(closeBtn);

    bar.onclick = () => {
      videoMenuOpen = !videoMenuOpen;
      renderVideoWidget();
    };
    videoBox.appendChild(bar);

    if (videoMenuOpen) {
      const menu = document.createElement('div');
      menu.className = 'nx-widget nx-card nx-menu';
      const resp = (await chrome.runtime.sendMessage({ action: 'getTabMedia' })) as {
        media?: DetectedMediaItem[];
      };
      const items = resp?.media || [];

      if (items.length === 0 && videoAnchor.currentSrc && /^https?:\/\//i.test(videoAnchor.currentSrc)) {
        items.push({
          id: 'dom-video',
          tab_id: 0,
          url: videoAnchor.currentSrc,
          filename: document.title ? `${document.title}.mp4` : 'video.mp4',
          mime_type: 'video/mp4',
          source_page_url: window.location.href,
          tab_title: document.title,
          detected_at: Date.now(),
        });
      }

      if (items.length === 0) {
        const msg = document.createElement('div');
        msg.className = 'nx-muted';
        msg.textContent = 'Start playback or send this page URL to Nexora Media Grabber.';
        menu.appendChild(msg);

        const pageBtn = document.createElement('button');
        pageBtn.className = 'nx-btn';
        pageBtn.textContent = 'Send Page URL to Nexora';
        pageBtn.onclick = async () => {
          await chrome.runtime.sendMessage({
            action: 'downloadMediaItem',
            item: {
              id: 'page-url',
              tab_id: 0,
              url: window.location.href,
              filename: document.title || 'media',
              source_page_url: window.location.href,
              tab_title: document.title,
              detected_at: Date.now(),
            },
          });
          videoMenuOpen = false;
          triggerProgressOverlay();
          renderVideoWidget();
        };
        menu.appendChild(pageBtn);
      } else {
        for (const item of items.slice(0, 6)) {
          const row = document.createElement('div');
          row.className = 'nx-row';
          const info = document.createElement('div');
          const title = document.createElement('div');
          title.className = 'nx-title';
          title.textContent = item.filename || item.url;
          const meta = document.createElement('div');
          meta.className = 'nx-muted';
          meta.textContent = `${item.mime_type || 'stream'} • ${fmtSize(item.content_length || 0)}`;
          info.appendChild(title);
          info.appendChild(meta);

          const btn = document.createElement('button');
          btn.className = 'nx-btn';
          btn.textContent = 'Download';
          btn.onclick = async () => {
            btn.disabled = true;
            btn.textContent = 'Sent';
            await chrome.runtime.sendMessage({ action: 'downloadMediaItem', item });
            triggerProgressOverlay();
          };
          row.appendChild(info);
          row.appendChild(btn);
          menu.appendChild(row);
        }
      }

      const dismiss = document.createElement('button');
      dismiss.className = 'nx-close';
      dismiss.style.cssText = 'text-align:right;font-size:10px;margin-top:2px;';
      dismiss.textContent = 'Mute on this site';
      dismiss.onclick = async () => {
        await chrome.runtime.sendMessage({
          action: 'dismissSiteOverlay',
          host: window.location.hostname,
        });
        await refreshSettings();
        renderVideoWidget();
      };
      menu.appendChild(dismiss);
      videoBox.appendChild(menu);
    }

    positionVideoBox();
  }

  function scanVideos(): void {
    const videos = Array.from(document.querySelectorAll('video'));
    const best =
      videos.find((v) => {
        const r = v.getBoundingClientRect();
        return r.width >= 180 && r.height >= 120;
      }) || null;

    if (best !== videoAnchor) {
      videoAnchor = best;
      videoMenuOpen = false;
      renderVideoWidget();
    } else if (videoAnchor) {
      positionVideoBox();
    }
  }

  function collectSelectedLinks(): string[] {
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) return [];
    const seen = new Set<string>();
    const range = sel.getRangeAt(0);
    const anchors = document.querySelectorAll<HTMLAnchorElement>('a[href]');
    for (const a of anchors) {
      try {
        if (range.intersectsNode(a) && /^https?:\/\//i.test(a.href)) {
          seen.add(a.href);
        }
      } catch {
        // ignore detached nodes
      }
    }
    return Array.from(seen);
  }

  function updateBatchButton(): void {
    mountHost();
    if (!settings.batchSelectionButton || isHostDismissed()) {
      batchBox.style.display = 'none';
      return;
    }
    const links = collectSelectedLinks();
    if (links.length < 2) {
      batchBox.style.display = 'none';
      return;
    }
    batchBox.style.display = 'block';
    batchBox.innerHTML = '';
    const pill = document.createElement('button');
    pill.className = 'nx-widget nx-pill';
    pill.innerHTML = `<span class="nx-bolt">&#9889;</span><span>Download ${links.length} Selected Links</span>`;
    pill.onclick = async () => {
      pill.disabled = true;
      await chrome.runtime.sendMessage({
        action: 'downloadBatch',
        urls: links,
        sourcePageUrl: window.location.href,
      });
      batchBox.style.display = 'none';
      triggerProgressOverlay();
    };
    batchBox.appendChild(pill);
  }

  async function pollProgressOverlay(): Promise<void> {
    if (!settings.miniProgressOverlay || isHostDismissed()) {
      progressBox.style.display = 'none';
      return;
    }
    const resp = (await chrome.runtime.sendMessage({ action: 'getProgress' })) as {
      ok?: boolean;
      payload?: { items?: ProgressSummaryItem[] };
    };
    const items = resp?.payload?.items || [];
    if (items.length === 0 && Date.now() > progressVisibleUntil) {
      progressBox.style.display = 'none';
      if (progressTimer !== null) {
        window.clearInterval(progressTimer);
        progressTimer = null;
      }
      return;
    }

    if (items.length > 0) {
      progressVisibleUntil = Date.now() + 4000;
    }

    mountHost();
    progressBox.style.display = 'block';
    progressBox.innerHTML = '';
    const card = document.createElement('div');
    card.className = 'nx-widget nx-card nx-progress-card';

    const hdr = document.createElement('div');
    hdr.style.cssText = 'display:flex;justify-content:space-between;align-items:center;';
    hdr.innerHTML =
      '<span style="display:inline-flex;align-items:center;gap:6px;font-weight:700;"><span class="nx-bolt">&#9889;</span> Nexora Active</span>';
    const closeBtn = document.createElement('button');
    closeBtn.className = 'nx-close';
    closeBtn.textContent = '×';
    closeBtn.onclick = () => {
      progressVisibleUntil = 0;
      progressBox.style.display = 'none';
      if (progressTimer !== null) {
        window.clearInterval(progressTimer);
        progressTimer = null;
      }
    };
    hdr.appendChild(closeBtn);
    card.appendChild(hdr);

    if (items.length === 0) {
      const doneNote = document.createElement('div');
      doneNote.className = 'nx-muted';
      doneNote.textContent = 'Transfer queued or completed.';
      card.appendChild(doneNote);
    } else {
      for (const it of items.slice(0, 2)) {
        const pct = it.total_size > 0 ? Math.min(100, (it.downloaded_bytes / it.total_size) * 100) : 0;
        const row = document.createElement('div');
        row.innerHTML = `
          <div style="display:flex;justify-content:space-between;gap:6px;">
            <span class="nx-title">${it.filename}</span>
            <span class="nx-muted">${pct.toFixed(0)}% • ${fmtSpeed(it.speed_bps)}</span>
          </div>
          <div class="nx-bar-bg"><div class="nx-bar-fill" style="width:${pct}%"></div></div>
        `;
        card.appendChild(row);
      }
    }

    progressBox.appendChild(card);
  }

  function triggerProgressOverlay(): void {
    if (!settings.miniProgressOverlay) return;
    progressVisibleUntil = Date.now() + 12000;
    pollProgressOverlay().catch(() => {});
    if (progressTimer === null) {
      progressTimer = window.setInterval(() => {
        pollProgressOverlay().catch(() => {});
      }, 1000);
    }
  }

  chrome.runtime.onMessage.addListener((msg) => {
    if (msg?.action === 'showMiniProgress') {
      triggerProgressOverlay();
    }
  });

  chrome.storage.onChanged.addListener(() => {
    refreshSettings().then(() => {
      renderVideoWidget();
      updateBatchButton();
    });
  });

  refreshSettings().then(() => {
    scanVideos();
    window.setInterval(scanVideos, 1500);
    window.addEventListener('scroll', positionVideoBox, { passive: true });
    window.addEventListener('resize', positionVideoBox, { passive: true });
    document.addEventListener('selectionchange', () => {
      window.setTimeout(updateBatchButton, 60);
    });
  });
})();
