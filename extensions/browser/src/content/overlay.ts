import { DetectedMediaItem, ProgressSummaryItem } from '../shared/protocol';
import { DEFAULT_INTERCEPTION_SETTINGS, InterceptionSettings } from '../shared/interception';
import { isValidMediaItem, prioritizeMediaItems } from '../shared/media';
import { formatBytes, formatSpeed } from '../shared/format';

export function isRestrictedVideoHost(hostname: string): boolean {
  return /(^|\.)youtu(?:\.be|be(?:-nocookie)?\.com)\.?$/i.test(hostname);
}

(() => {
  if (window.top !== window.self && document.querySelectorAll('video').length === 0) {
    return;
  }

  const VIEWPORT_PAD = 12;

  const hostEl = document.createElement('div');
  hostEl.id = 'nexora-overlay-host';
  hostEl.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;';
  const shadow = hostEl.attachShadow({ mode: 'closed' });

  const style = document.createElement('style');
  style.textContent = `
    * { box-sizing: border-box; font-family: 'Segoe UI', system-ui, -apple-system, sans-serif; }
    :host {
      --nx-panel: #202023;
      --nx-fg: #f4f4f5;
      --nx-muted: #b4b4be;
      --nx-line: #414146;
      --nx-hover: #303034;
      --nx-accent: #8dbbff;
    }
    @media (prefers-color-scheme: light) {
      :host {
        --nx-panel: #fff;
        --nx-fg: #18181b;
        --nx-muted: #52525b;
        --nx-line: #d4d4d8;
        --nx-hover: #f4f4f5;
        --nx-accent: #0067c0;
      }
    }
    .nx-widget {
      pointer-events: auto;
      background: var(--nx-panel);
      color: var(--nx-fg);
      border: 1px solid var(--nx-line);
      border-radius: 6px;
      box-shadow: 0 3px 12px rgb(0 0 0 / 16%);
      font-size: 12px;
    }
    .nx-card {
      border-radius: 8px;
    }
    .nx-pill {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      padding: 6px 11px;
      cursor: pointer;
      font-weight: 600;
      letter-spacing: -0.01em;
      user-select: none;
      transition: border-color 0.16s ease, background 0.16s ease, box-shadow 0.16s ease;
    }
    .nx-pill:hover { background: var(--nx-hover); }
    .nx-widget button:focus-visible { outline: 2px solid var(--nx-accent); outline-offset: 1px; }
    .nx-grip {
      cursor: grab;
      color: var(--nx-muted);
      font-size: 12px;
      line-height: 1;
      letter-spacing: -1px;
      padding: 2px 3px 2px 0;
      user-select: none;
      touch-action: none;
    }
    .nx-grip:hover { color: var(--nx-fg); }
    .nx-grip:active { cursor: grabbing; color: var(--nx-accent); }
    .nx-bolt {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 17px;
      height: 17px;
      border-radius: 4px;
      background: var(--nx-fg);
      color: var(--nx-panel);
      font-weight: 900;
      font-size: 11px;
      flex-shrink: 0;
    }
    .nx-btn {
      background: var(--nx-panel);
      color: var(--nx-fg);
      border: 1px solid var(--nx-line);
      border-radius: 4px;
      padding: 4px 9px;
      font-size: 11px;
      font-weight: 600;
      cursor: pointer;
      transition: background 0.15s ease;
    }
    .nx-btn:hover { background: var(--nx-hover); }
    .nx-muted { color: var(--nx-muted); font-size: 10px; }
    .nx-close {
      background: transparent;
      border: none;
      color: var(--nx-muted);
      cursor: pointer;
      font-size: 13px;
      line-height: 1;
      padding: 0 3px;
      border-radius: 999px;
    }
    .nx-close:hover { color: var(--nx-fg); background: var(--nx-hover); }
    .nx-menu {
      position: absolute;
      width: 296px;
      max-width: calc(100vw - 24px);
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
      border-bottom: 1px solid var(--nx-line);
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
      background: var(--nx-line);
      border-radius: 999px;
      overflow: hidden;
    }
    .nx-bar-fill {
      height: 100%;
      background: var(--nx-accent);
      transition: width 0.25s ease;
    }
  `;
  shadow.appendChild(style);

  function downloadIcon(): HTMLSpanElement {
    const icon = document.createElement('span');
    icon.className = 'nx-bolt';
    icon.setAttribute('aria-hidden', 'true');
    icon.textContent = '↓';
    return icon;
  }

  const root = document.createElement('div');
  shadow.appendChild(root);

  let settings: InterceptionSettings = { ...DEFAULT_INTERCEPTION_SETTINGS };
  let videoAnchor: HTMLVideoElement | null = null;
  let videoMenuOpen = false;
  let videoMinimized = false;
  let hasCustomPos = false;
  let customLeft = 0;
  let customTop = 0;
  let suppressNextClick = false;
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

  // Media of unknown length (live or segmented streams) has no size to show.
  function fmtSize(bytes: number): string {
    return bytes > 0 ? formatBytes(bytes) : 'Stream';
  }

  function clampCoords(left: number, top: number, pillW: number, pillH: number): { left: number; top: number } {
    const maxL = Math.max(VIEWPORT_PAD, window.innerWidth - pillW - VIEWPORT_PAD);
    const maxT = Math.max(VIEWPORT_PAD, window.innerHeight - pillH - VIEWPORT_PAD);
    return {
      left: Math.min(maxL, Math.max(VIEWPORT_PAD, left)),
      top: Math.min(maxT, Math.max(VIEWPORT_PAD, top)),
    };
  }

  function positionMenuInsideViewport(): void {
    const menu = videoBox.querySelector('.nx-menu') as HTMLElement | null;
    if (!menu) return;
    const boxRect = videoBox.getBoundingClientRect();
    const menuW = Math.min(296, window.innerWidth - VIEWPORT_PAD * 2);

    // Anchor leftward whenever expanding right would overflow the viewport.
    if (boxRect.left + menuW > window.innerWidth - VIEWPORT_PAD) {
      menu.style.left = 'auto';
      menu.style.right = '0';
    } else {
      menu.style.left = '0';
      menu.style.right = 'auto';
    }

    const spaceBelow = window.innerHeight - boxRect.bottom - VIEWPORT_PAD - 6;
    const spaceAbove = boxRect.top - VIEWPORT_PAD - 6;
    if (spaceBelow < 180 && spaceAbove > spaceBelow) {
      menu.style.top = 'auto';
      menu.style.bottom = 'calc(100% + 6px)';
      menu.style.marginTop = '0';
      menu.style.maxHeight = `${Math.max(120, Math.min(250, spaceAbove))}px`;
    } else {
      menu.style.top = 'calc(100% + 6px)';
      menu.style.bottom = 'auto';
      menu.style.marginTop = '0';
      menu.style.maxHeight = `${Math.max(120, Math.min(250, spaceBelow))}px`;
    }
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
    const barEl = videoBox.firstElementChild as HTMLElement | null;
    const barRect = barEl?.getBoundingClientRect();
    const pillW = Math.max(barRect?.width || 0, videoMinimized ? 44 : 185);
    const pillH = Math.max(barRect?.height || 0, 32);

    const rawLeft = hasCustomPos ? customLeft : r.right - pillW - 10;
    const rawTop = hasCustomPos ? customTop : r.top + 10;
    const clamped = clampCoords(rawLeft, rawTop, pillW, pillH);

    if (hasCustomPos) {
      customLeft = clamped.left;
      customTop = clamped.top;
    }
    videoBox.style.left = `${clamped.left}px`;
    videoBox.style.top = `${clamped.top}px`;

    positionMenuInsideViewport();
  }

  function attachDragHandlers(gripEl: HTMLElement, barEl: HTMLElement): void {
    gripEl.addEventListener('pointerdown', (e: PointerEvent) => {
      e.preventDefault();
      e.stopPropagation();
      gripEl.setPointerCapture(e.pointerId);

      const startX = e.clientX;
      const startY = e.clientY;
      const rect = videoBox.getBoundingClientRect();
      const origLeft = rect.left;
      const origTop = rect.top;
      let moved = false;

      const onMove = (ev: PointerEvent) => {
        const dx = ev.clientX - startX;
        const dy = ev.clientY - startY;
        if (Math.abs(dx) > 4 || Math.abs(dy) > 4) {
          moved = true;
          hasCustomPos = true;
          const bRect = barEl.getBoundingClientRect();
          const clamped = clampCoords(origLeft + dx, origTop + dy, bRect.width || 185, bRect.height || 32);
          customLeft = clamped.left;
          customTop = clamped.top;
          videoBox.style.left = `${clamped.left}px`;
          videoBox.style.top = `${clamped.top}px`;
          positionMenuInsideViewport();
        }
      };

      const onUp = (ev: PointerEvent) => {
        if (gripEl.hasPointerCapture(ev.pointerId)) {
          gripEl.releasePointerCapture(ev.pointerId);
        }
        gripEl.removeEventListener('pointermove', onMove);
        gripEl.removeEventListener('pointerup', onUp);
        gripEl.removeEventListener('pointercancel', onUp);
        if (moved) {
          suppressNextClick = true;
          window.setTimeout(() => {
            suppressNextClick = false;
          }, 80);
        }
      };

      gripEl.addEventListener('pointermove', onMove);
      gripEl.addEventListener('pointerup', onUp);
      gripEl.addEventListener('pointercancel', onUp);
    });
  }

  async function renderVideoWidget(): Promise<void> {
    mountHost();
    if (!settings.videoFloatingPanel || isHostDismissed() || !videoAnchor) {
      videoBox.style.display = 'none';
      return;
    }

    videoBox.replaceChildren();
    if (videoMinimized) {
      const mini = document.createElement('button');
      mini.className = 'nx-widget nx-pill';
      mini.title = 'Expand Nexora Video Capture';
      mini.append(downloadIcon());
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

    const grip = document.createElement('span');
    grip.className = 'nx-grip';
    grip.title = 'Drag to reposition';
    grip.textContent = '⋮⋮';
    bar.appendChild(grip);

    const bolt = document.createElement('span');
    bolt.className = 'nx-bolt';
    bolt.textContent = '↓';
    bar.appendChild(bolt);

    const label = document.createElement('span');
    label.textContent = 'Download Video';
    bar.appendChild(label);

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

    attachDragHandlers(grip, bar);

    bar.onclick = () => {
      if (suppressNextClick) return;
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
      const items = prioritizeMediaItems((resp?.media || []).filter((m) => isValidMediaItem(m)));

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
              is_page_url: true,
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

  let scanScheduled = false;
  let videoObserver: ResizeObserver | null = null;

  function scheduleScanVideos(): void {
    if (document.hidden || scanScheduled) return;
    scanScheduled = true;
    window.requestAnimationFrame(() => {
      scanScheduled = false;
      if (!document.hidden) {
        scanVideos();
      }
    });
  }

  function observeVideoAnchor(el: HTMLVideoElement | null): void {
    if (videoObserver) {
      videoObserver.disconnect();
      videoObserver = null;
    }
    if (el && typeof ResizeObserver !== 'undefined') {
      videoObserver = new ResizeObserver(() => {
        positionVideoBox();
      });
      videoObserver.observe(el);
    }
  }

  function scanVideos(): void {
    // Exclude the short-link, standard and privacy-enhanced embed domains,
    // including their subdomains. Keep unrelated selection and progress tools.
    if (isRestrictedVideoHost(window.location.hostname)) return;
    const videos = Array.from(document.querySelectorAll('video'));
    const best =
      videos.find((v) => {
        const r = v.getBoundingClientRect();
        return r.width >= 180 && r.height >= 120;
      }) || null;

    if (best !== videoAnchor) {
      videoAnchor = best;
      videoMenuOpen = false;
      observeVideoAnchor(best);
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
    batchBox.replaceChildren();
    const pill = document.createElement('button');
    pill.className = 'nx-widget nx-pill';
    pill.append(downloadIcon(), `Download ${links.length} Selected Links`);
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
    progressBox.replaceChildren();
    const card = document.createElement('div');
    card.className = 'nx-widget nx-card nx-progress-card';

    const hdr = document.createElement('div');
    hdr.style.cssText = 'display:flex;justify-content:space-between;align-items:center;';
    const heading = document.createElement('strong');
    heading.append(downloadIcon(), ' Nexora Active');
    hdr.append(heading);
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
        const meta = document.createElement('div');
        meta.style.cssText = 'display:flex;justify-content:space-between;gap:6px;';
        const title = document.createElement('span');
        title.className = 'nx-title';
        title.textContent = it.filename;
        const stats = document.createElement('span');
        stats.className = 'nx-muted';
        stats.textContent = `${pct.toFixed(0)}% · ${formatSpeed(it.speed_bps)}`;
        meta.append(title, stats);
        const bar = document.createElement('div');
        bar.className = 'nx-bar-bg';
        const fill = document.createElement('div');
        fill.className = 'nx-bar-fill';
        fill.style.width = `${pct}%`;
        bar.append(fill);
        row.append(meta, bar);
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

  // Intentional Alt+Click bypass: let the browser download directly without Nexora capture.
  document.addEventListener(
    'click',
    (e: MouseEvent) => {
      if (!e.altKey || e.button !== 0) return;
      const path = typeof e.composedPath === 'function' ? e.composedPath() : [];
      let href = '';
      for (const node of path) {
        if (node instanceof HTMLAnchorElement && node.href && /^https?:\/\//i.test(node.href)) {
          href = node.href;
          break;
        }
      }
      void chrome.runtime
        .sendMessage({
          action: 'registerIntentionalBypass',
          url: href || undefined,
          pageUrl: window.location.href,
        })
        .catch(() => {});
    },
    true
  );

  refreshSettings().then(() => {
    scanVideos();
    const mutationObserver = new MutationObserver(() => {
      scheduleScanVideos();
    });
    if (document.documentElement) {
      mutationObserver.observe(document.documentElement, {
        childList: true,
        subtree: true,
      });
    }
    document.addEventListener('loadedmetadata', scheduleScanVideos, true);
    document.addEventListener('play', scheduleScanVideos, true);
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden) {
        scheduleScanVideos();
      }
    });
    window.addEventListener('scroll', positionVideoBox, { passive: true });
    window.addEventListener('resize', positionVideoBox, { passive: true });
    document.addEventListener('selectionchange', () => {
      window.setTimeout(updateBatchButton, 60);
    });
  });
})();
