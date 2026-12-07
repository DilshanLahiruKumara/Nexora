import {
  DetectedMedia,
  InterfaceOverview,
  Job,
  MediaInfo,
  PreflightResponse,
  Recipe,
  Settings,
  TelemetryFrame,
  ToolsStatusReport,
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
  getInterfaces: () => apiFetch<{ interfaces: InterfaceOverview[] }>('/api/v1/interfaces'),
  probeInterfaces: () =>
    apiFetch<{ interfaces: InterfaceOverview[] }>('/api/v1/interfaces/probe', { method: 'POST' }),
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
