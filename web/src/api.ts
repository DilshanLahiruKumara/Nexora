import {
  CategoryRule,
  DetectedMedia,
  DownloadQueue,
  InterfaceOverview,
  Job,
  MediaInfo,
  PendingConfirmation,
  PreflightResponse,
  Recipe,
  RoutingMode,
  RoutingStatus,
  RoutingTestResponse,
  Settings,
  TelemetryFrame,
  ToolsStatusReport,
  TorrentProbeInfo,
  TorrentSnapshot,
  UpdateStatus,
  NativeHostStatus,
} from './types';

const TOKEN_STORAGE_KEY = 'nexora_session_token';

export function bootstrapSessionToken(): string {
  const params = new URLSearchParams(window.location.search);
  const urlToken = params.get('token');
  if (urlToken) {
    sessionStorage.setItem(TOKEN_STORAGE_KEY, urlToken);
    params.delete('token');
    const nextSearch = params.toString();
    const cleanUrl = `${window.location.pathname}${nextSearch ? '?' + nextSearch : ''}${window.location.hash}`;
    window.history.replaceState({}, '', cleanUrl);
    return urlToken;
  }
  return sessionStorage.getItem(TOKEN_STORAGE_KEY) || '';
}

async function apiFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = bootstrapSessionToken();
  const headers = new Headers(init.headers || {});
  if (token) {
    headers.set('Authorization', `Bearer ${token}`);
  }
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  const res = await fetch(path, { ...init, headers });
  if (!res.ok) {
    let msg = `HTTP ${res.status}`;
    try {
      const errBody = await res.json();
      if (errBody?.error) msg = errBody.error;
    } catch {
      // ignore non-json error bodies
    }
    throw new Error(msg);
  }
  return res.json() as Promise<T>;
}

export const api = {
  getJobs: () => apiFetch<{ jobs: Job[] }>('/api/v1/jobs'),
  preflight: (url: string) =>
    apiFetch<PreflightResponse>('/api/v1/preflight', {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),
  addJob: (payload: Record<string, unknown>) =>
    apiFetch<Job>('/api/v1/jobs', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  jobAction: (id: string, action: 'pause' | 'resume' | 'retry' | 'cancel') =>
    apiFetch<Job>(`/api/v1/jobs/${encodeURIComponent(id)}/${action}`, { method: 'POST' }),
  refreshJob: (id: string, url: string) =>
    apiFetch<Job>(`/api/v1/jobs/${encodeURIComponent(id)}/refresh`, {
      method: 'POST',
      body: JSON.stringify({ url }),
    }),
  deleteJob: (id: string, deleteFile: boolean) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}?delete_file=${deleteFile}`, {
      method: 'DELETE',
    }),
  pauseAll: () => apiFetch<{ ok: boolean }>('/api/v1/jobs/pause-all', { method: 'POST' }),
  getInterfaces: () =>
    apiFetch<{ interfaces: InterfaceOverview[]; routing_status?: RoutingStatus }>('/api/v1/interfaces'),
  probeInterfaces: () =>
    apiFetch<{ interfaces: InterfaceOverview[]; routing_status?: RoutingStatus }>('/api/v1/interfaces/probe', { method: 'POST' }),
  testRouting: (payload: {
    routing_mode: RoutingMode;
    proxy_url?: string;
    proxy_username?: string;
    proxy_password?: string;
  }) =>
    apiFetch<RoutingTestResponse>('/api/v1/routing/test', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getRecipes: () => apiFetch<{ recipes: Recipe[] }>('/api/v1/recipes'),
  saveRecipe: (r: Recipe) =>
    apiFetch<Recipe>('/api/v1/recipes', { method: 'PUT', body: JSON.stringify(r) }),
  deleteRecipe: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/recipes/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  getSettings: () => apiFetch<Settings>('/api/v1/settings'),
  saveSettings: (s: Settings) =>
    apiFetch<Settings>('/api/v1/settings', { method: 'PUT', body: JSON.stringify(s) }),
  getToolsStatus: () => apiFetch<ToolsStatusReport>('/api/v1/tools/status'),
  getDetectedMedia: () => apiFetch<{ media: DetectedMedia[] }>('/api/v1/media'),
  probeMedia: (url: string, playlistMode = false) =>
    apiFetch<MediaInfo>('/api/v1/media/probe', {
      method: 'POST',
      body: JSON.stringify({ url, playlist_mode: playlistMode }),
    }),
  addMediaJob: (payload: Record<string, unknown>) =>
    apiFetch<Job>('/api/v1/media/download', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateJobOptions: (id: string, patch: Record<string, unknown>) =>
    apiFetch<Job>(`/api/v1/jobs/${encodeURIComponent(id)}/options`, {
      method: 'PUT',
      body: JSON.stringify(patch),
    }),
  openJobFolder: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/open-folder`, {
      method: 'POST',
    }),
  getCategories: () => apiFetch<{ categories: CategoryRule[] }>('/api/v1/categories'),
  saveCategory: (c: CategoryRule) =>
    apiFetch<CategoryRule>('/api/v1/categories', { method: 'PUT', body: JSON.stringify(c) }),
  deleteCategory: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/categories/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  getQueues: () => apiFetch<{ queues: DownloadQueue[] }>('/api/v1/queues'),
  saveQueue: (q: DownloadQueue) =>
    apiFetch<DownloadQueue>('/api/v1/queues', { method: 'PUT', body: JSON.stringify(q) }),
  deleteQueue: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/queues/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  reorderQueue: (id: string, jobIds: string[]) =>
    apiFetch<{ ok: boolean }>(`/api/v1/queues/${encodeURIComponent(id)}/reorder`, {
      method: 'POST',
      body: JSON.stringify({ job_ids: jobIds }),
    }),
  getTorrents: () => apiFetch<{ torrents: TorrentSnapshot[] }>('/api/v1/torrents'),
  probeTorrent: (payload: { magnet_or_path?: string; torrent_base64?: string }) =>
    apiFetch<TorrentProbeInfo>('/api/v1/torrents/probe', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  addTorrent: (payload: Record<string, unknown>) =>
    apiFetch<TorrentSnapshot>('/api/v1/torrents', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateTorrentFiles: (id: string, selectedFiles: number[]) =>
    apiFetch<TorrentSnapshot>(`/api/v1/torrents/${encodeURIComponent(id)}/files`, {
      method: 'POST',
      body: JSON.stringify({ selected_files: selectedFiles }),
    }),
  torrentAction: (id: string, action: 'pause' | 'resume' | 'stop-seeding') =>
    apiFetch<TorrentSnapshot>(`/api/v1/torrents/${encodeURIComponent(id)}/${action}`, {
      method: 'POST',
    }),
  deleteTorrent: (id: string, deleteFiles: boolean) =>
    apiFetch<{ ok: boolean }>(
      `/api/v1/torrents/${encodeURIComponent(id)}?delete_files=${deleteFiles}`,
      { method: 'DELETE' }
    ),
  confirmPending: (id: string, overrides: Record<string, unknown>) =>
    apiFetch<Job>(`/api/v1/pending/${encodeURIComponent(id)}/confirm`, {
      method: 'POST',
      body: JSON.stringify(overrides),
    }),
  getPending: (id: string) =>
    apiFetch<PendingConfirmation>(`/api/v1/pending/${encodeURIComponent(id)}`),
  dismissPending: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/pending/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  openJobFile: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/open-file`, {
      method: 'POST',
    }),
  openJobWith: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/open-with`, {
      method: 'POST',
    }),
  copyJobFile: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/copy-file`, {
      method: 'POST',
    }),
  popoutJob: (id: string, mode?: 'transfer' | 'complete') =>
    apiFetch<{ ok: boolean; mode: string }>(
      `/api/v1/jobs/${encodeURIComponent(id)}/popout${mode ? `?mode=${mode}` : ''}`,
      { method: 'POST' }
    ),
  transferHeartbeat: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/transfer-heartbeat`, {
      method: 'POST',
    }),
  completionDisplayed: (id: string) =>
    apiFetch<{ ok: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/completion-displayed`, { method: 'POST' }),
  getUpdateStatus: () => apiFetch<UpdateStatus>('/api/v1/update/status'),
  checkUpdate: () => apiFetch<UpdateStatus>('/api/v1/update/check', { method: 'POST' }),
  downloadUpdate: () => apiFetch<UpdateStatus>('/api/v1/update/download', { method: 'POST' }),
  installUpdate: () => apiFetch<UpdateStatus>('/api/v1/update/install', { method: 'POST' }),
  getNativeHostStatus: () => apiFetch<NativeHostStatus>('/api/v1/native-host/status'),
  registerNativeHost: (payload: Record<string, unknown>) =>
    apiFetch<NativeHostStatus>('/api/v1/native-host/register', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
};

export function connectTelemetryWS(
  onFrame: (frame: TelemetryFrame) => void,
  onStatus: (connected: boolean) => void
): () => void {
  let ws: WebSocket | null = null;
  let closed = false;
  let timer: number | undefined;

  const connect = () => {
    if (closed) return;
    const token = bootstrapSessionToken();
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${proto}//${window.location.host}/api/v1/events?token=${encodeURIComponent(token)}`;
    ws = new WebSocket(url);

    ws.onopen = () => onStatus(true);
    ws.onmessage = (ev) => {
      try {
        const data = JSON.parse(ev.data) as TelemetryFrame;
        if (data?.type === 'telemetry') {
          onFrame(data);
        }
      } catch {
        // ignore malformed telemetry frames
      }
    };
    ws.onclose = () => {
      onStatus(false);
      if (!closed) {
        timer = window.setTimeout(connect, 1500);
      }
    };
    ws.onerror = () => {
      ws?.close();
    };
  };

  connect();
  return () => {
    closed = true;
    if (timer) window.clearTimeout(timer);
    ws?.close();
  };
}
