import {
  AddBatchDownloadsPayload,
  AddDownloadPayload,
  AddMediaDownloadPayload,
  AddTorrentPayload,
  CaptureRulesPayload,
  GetHandoffStatusPayload,
  HandoffStatusPayload,
  IpcErrorCode,
  IpcMessage,
  IpcResponse,
  MediaDetectedPayload,
  NATIVE_HOST_NAME,
  NativeConnectionState,
  ProgressSummaryItem,
  PROTOCOL_VERSION,
  StatusPayload,
} from './protocol';

interface PendingPortCall {
  requestId: string;
  resolve: (resp: IpcResponse<unknown>) => void;
  timer: ReturnType<typeof setTimeout>;
}

const SESSION_STATE_KEY = 'nativeConnectionState';
const DEFAULT_REQUEST_TIMEOUT_MS = 10_000;
const COLD_START_TIMEOUT_MS = 12_000;
const RECONNECT_BACKOFF_MS = [500, 1500, 4000];
const MAX_HANDOFF_RECORDS = 32;
const HANDOFF_RECORD_TTL_MS = 10 * 60 * 1000;

let port: chrome.runtime.Port | null = null;
let connectionState: NativeConnectionState = 'OFFLINE';
let nativeEnabled = true;
let reconnectAttempt = 0;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let connectingPromise: Promise<boolean> | null = null;
const pendingCalls = new Map<string, PendingPortCall>();

function nextRequestId(): string {
  return `ext-${crypto.randomUUID()}`;
}

function setConnectionState(next: NativeConnectionState): void {
  connectionState = next;
  try {
    chrome.storage?.session?.set?.({
      [SESSION_STATE_KEY]: { state: next, updatedAt: Date.now() },
    })?.catch?.(() => {});
  } catch {
    // storage.session may be unavailable in older/mock contexts
  }
}

export function getNativeConnectionState(): NativeConnectionState {
  return connectionState;
}

export function setNativeEnabled(enabled: boolean): void {
  nativeEnabled = enabled;
  if (!enabled) {
    if (reconnectTimer !== null) {
      clearTimeout(reconnectTimer);
      reconnectTimer = null;
    }
    reconnectAttempt = 0;
    const oldPort = port;
    port = null;
    if (oldPort) {
      try {
        oldPort.disconnect();
      } catch {
        // ignore disconnect errors
      }
    }
    rejectPendingCalls('daemon_unavailable', 'Nexora browser interception is disabled.');
    setConnectionState('DISABLED');
    return;
  }
  if (connectionState === 'DISABLED') {
    setConnectionState('OFFLINE');
  }
}

function rejectPendingCalls(errorCode: IpcErrorCode, message: string): void {
  for (const [reqId, call] of pendingCalls) {
    clearTimeout(call.timer);
    pendingCalls.delete(reqId);
    call.resolve({
      version: PROTOCOL_VERSION,
      request_id: reqId,
      ok: false,
      error_code: errorCode,
      error: message,
    });
  }
}

function scheduleReconnect(): void {
  if (!nativeEnabled || reconnectTimer !== null) return;
  if (reconnectAttempt >= RECONNECT_BACKOFF_MS.length) return;
  const delay = RECONNECT_BACKOFF_MS[reconnectAttempt++];
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    if (!nativeEnabled || port) return;
    void ensureNativeReady(COLD_START_TIMEOUT_MS).catch(() => {});
  }, delay);
}

function handlePortMessage(raw: unknown): void {
  const resp = raw as IpcResponse<unknown> | undefined;
  if (!resp || typeof resp !== 'object') return;
  const reqId = resp.request_id;
  if (!reqId) return;
  const pending = pendingCalls.get(reqId);
  if (!pending) return;
  clearTimeout(pending.timer);
  pendingCalls.delete(reqId);
  if (resp.version !== PROTOCOL_VERSION) {
    pending.resolve({
      version: PROTOCOL_VERSION,
      request_id: reqId,
      ok: false,
      error_code: 'internal_error',
      error: 'Native host response version mismatch.',
    });
    return;
  }
  pending.resolve(resp);
}

function handlePortDisconnect(disconnectedPort: chrome.runtime.Port): void {
  if (port !== disconnectedPort) return;
  port = null;
  const lastErr =
    chrome.runtime?.lastError?.message ||
    'Nexora Native Messaging host disconnected.';
  rejectPendingCalls('transport_disconnected', lastErr);
  if (!nativeEnabled) {
    setConnectionState('DISABLED');
    return;
  }
  setConnectionState('OFFLINE');
  scheduleReconnect();
}

function openPersistentPort(): chrome.runtime.Port | null {
  if (typeof chrome.runtime?.connectNative !== 'function') {
    return null;
  }
  try {
    const nextPort = chrome.runtime.connectNative(NATIVE_HOST_NAME);
    nextPort.onMessage.addListener(handlePortMessage);
    nextPort.onDisconnect.addListener(() => handlePortDisconnect(nextPort));
    port = nextPort;
    return nextPort;
  } catch {
    port = null;
    return null;
  }
}

function sendViaPort<ReqPayload, RespPayload>(
  activePort: chrome.runtime.Port,
  msg: IpcMessage<ReqPayload>,
  timeoutMs: number
): Promise<IpcResponse<RespPayload>> {
  const reqId = msg.request_id || nextRequestId();
  msg.request_id = reqId;
  return new Promise<IpcResponse<RespPayload>>((resolve) => {
    const timer = setTimeout(() => {
      pendingCalls.delete(reqId);
      resolve({
        version: PROTOCOL_VERSION,
        request_id: reqId,
        ok: false,
        error_code: 'transport_disconnected',
        error: 'Timed out waiting for response from Nexora Native Messaging host.',
      });
    }, timeoutMs);

    pendingCalls.set(reqId, {
      requestId: reqId,
      resolve: resolve as (r: IpcResponse<unknown>) => void,
      timer,
    });

    try {
      activePort.postMessage(msg);
    } catch (err) {
      clearTimeout(timer);
      pendingCalls.delete(reqId);
      const message =
        err instanceof Error ? err.message : 'Unable to post message to Nexora Native Messaging host.';
      resolve({
        version: PROTOCOL_VERSION,
        request_id: reqId,
        ok: false,
        error_code: 'daemon_unavailable',
        error: message,
        not_sent: true,
      } as IpcResponse<RespPayload>);
    }
  });
}

export async function ensureNativeReady(timeoutMs = COLD_START_TIMEOUT_MS): Promise<boolean> {
  if (!nativeEnabled) {
    setConnectionState('DISABLED');
    return false;
  }
  if (port && connectionState === 'READY') {
    return true;
  }
  if (connectingPromise) {
    return connectingPromise;
  }
  if (reconnectTimer !== null) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }

  connectingPromise = (async () => {
    setConnectionState('CONNECTING');
    if (typeof chrome.runtime?.connectNative !== 'function') {
      // Fallback for legacy environments/mocks exposing only sendNativeMessage.
      const pingResp = await sendStatelessNative<undefined, StatusPayload>('ping');
      if (pingResp.ok) {
        setConnectionState('READY');
        reconnectAttempt = 0;
        return true;
      }
      setConnectionState('OFFLINE');
      return false;
    }

    const activePort = port || openPersistentPort();
    if (!activePort) {
      setConnectionState('OFFLINE');
      scheduleReconnect();
      return false;
    }

    const pingMsg: IpcMessage<undefined> = {
      version: PROTOCOL_VERSION,
      request_id: nextRequestId(),
      type: 'ping',
    };
    const resp = await sendViaPort<undefined, StatusPayload>(activePort, pingMsg, timeoutMs);
    if (resp.ok && nativeEnabled && port === activePort) {
      setConnectionState('READY');
      reconnectAttempt = 0;
      return true;
    }
    if (port === activePort) {
      port = null;
      try {
        activePort.disconnect();
      } catch {
        // ignore disconnect error
      }
    }
    if (nativeEnabled) {
      setConnectionState('OFFLINE');
    }
    return false;
  })().finally(() => {
    connectingPromise = null;
  });

  return connectingPromise;
}

async function sendStatelessNative<ReqPayload = unknown, RespPayload = unknown>(
  type: IpcMessage['type'],
  payload?: ReqPayload,
  requestId?: string
): Promise<IpcResponse<RespPayload>> {
  const msg: IpcMessage<ReqPayload> = {
    version: PROTOCOL_VERSION,
    request_id: requestId || nextRequestId(),
    type,
    payload,
  };
  try {
    const resp = (await chrome.runtime.sendNativeMessage(
      NATIVE_HOST_NAME,
      msg
    )) as IpcResponse<RespPayload> | undefined;
    if (!resp || typeof resp !== 'object') {
      return {
        version: PROTOCOL_VERSION,
        request_id: msg.request_id,
        ok: false,
        error_code: 'transport_disconnected',
        error: 'Empty response from Nexora Native Messaging host.',
      };
    }
    if (resp.request_id !== msg.request_id || resp.version !== PROTOCOL_VERSION) {
      return {
        version: PROTOCOL_VERSION,
        request_id: msg.request_id,
        ok: false,
        error_code: 'internal_error',
        error: 'Native host response did not match the handoff request.',
      };
    }
    return resp;
  } catch (err) {
    const message =
      err instanceof Error ? err.message : 'Unable to connect to Nexora Native Messaging host.';
    return {
      version: PROTOCOL_VERSION,
      request_id: msg.request_id,
      ok: false,
      error_code: 'daemon_unavailable',
      error: message,
    };
  }
}

export async function sendNative<ReqPayload = unknown, RespPayload = unknown>(
  type: IpcMessage['type'],
  payload?: ReqPayload,
  requestId?: string,
  timeoutMs = DEFAULT_REQUEST_TIMEOUT_MS
): Promise<IpcResponse<RespPayload>> {
  const id = requestId || nextRequestId();
  const msg: IpcMessage<ReqPayload> = {
    version: PROTOCOL_VERSION,
    request_id: id,
    type,
    payload,
  };

  if (typeof chrome.runtime?.connectNative !== 'function') {
    const resp = await sendStatelessNative<ReqPayload, RespPayload>(type, payload, id);
    if (resp.ok && nativeEnabled) {
      setConnectionState('READY');
    } else if (!resp.ok && resp.error_code === 'daemon_unavailable' && nativeEnabled) {
      setConnectionState('OFFLINE');
    }
    return resp;
  }

  if (!port || connectionState !== 'READY') {
    const ready = await ensureNativeReady(COLD_START_TIMEOUT_MS);
    if (!ready || !port) {
      return {
        version: PROTOCOL_VERSION,
        request_id: id,
        ok: false,
        error_code: 'daemon_unavailable',
        error: nativeEnabled
          ? 'Nexora Native Messaging host is offline.'
          : 'Nexora browser interception is disabled.',
      };
    }
  }

  return sendViaPort<ReqPayload, RespPayload>(port, msg, timeoutMs);
}

export async function pruneTerminalHandoffRecords(now = Date.now()): Promise<void> {
  try {
    const all = await chrome.storage.local.get(null);
    const terminal: Array<{ key: string; updatedAt: number }> = [];
    const keysToRemove: string[] = [];

    for (const [key, value] of Object.entries(all || {})) {
      if (!key.startsWith('handoff:')) continue;
      const rec = value as { state?: string; updated_at?: number } | undefined;
      if (!rec || rec.state === 'pending' || rec.state === 'uncertain') continue;
      const updatedAt = typeof rec.updated_at === 'number' ? rec.updated_at : 0;
      if (now - updatedAt >= HANDOFF_RECORD_TTL_MS) {
        keysToRemove.push(key);
      } else {
        terminal.push({ key, updatedAt });
      }
    }

    if (terminal.length > MAX_HANDOFF_RECORDS) {
      terminal.sort((a, b) => a.updatedAt - b.updatedAt);
      const excess = terminal.length - MAX_HANDOFF_RECORDS;
      for (let i = 0; i < excess; i++) {
        keysToRemove.push(terminal[i].key);
      }
    }

    if (keysToRemove.length > 0 && typeof chrome.storage.local.remove === 'function') {
      await chrome.storage.local.remove(keysToRemove);
    }
  } catch {
    // non-fatal cleanup
  }
}

export function sendPing(): Promise<IpcResponse<StatusPayload>> {
  return sendNative<undefined, StatusPayload>('ping');
}

export function sendStatus(): Promise<IpcResponse<StatusPayload>> {
  return sendNative<undefined, StatusPayload>('status');
}

export async function sendGetHandoffStatus(requestId: string): Promise<IpcResponse<HandoffStatusPayload>> {
  const payload = { request_id: requestId };
  // Recovery while disabled sends only an ID, never cookies or a new add.
  let response: IpcResponse<HandoffStatusPayload>;
  if (nativeEnabled) {
    response = await sendNative('get_handoff_status', payload);
  } else {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const timeout = new Promise<IpcResponse<HandoffStatusPayload>>(resolve => {
        timer = setTimeout(() => resolve({
          version: PROTOCOL_VERSION, ok: false, error_code: 'transport_disconnected',
        }), COLD_START_TIMEOUT_MS);
      });
      response = await Promise.race([
        sendStatelessNative<GetHandoffStatusPayload, HandoffStatusPayload>('get_handoff_status', payload),
        timeout,
      ]);
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }
  }
  if (response.ok && response.payload?.request_id !== requestId) {
    return { version: PROTOCOL_VERSION, ok: false, error_code: 'internal_error', error: 'Mismatched handoff status.' };
  }
  return response;
}

export function sendAddDownload(
  payload: AddDownloadPayload,
  requestId?: string,
  signal?: AbortSignal,
  onDispatch?: () => void
): Promise<
  IpcResponse<{ job_id?: string; pending_id?: string; confirm?: boolean; filename?: string }> & {
    not_sent?: boolean;
  }
> {
  return (async () => {
    const id = requestId || nextRequestId();
    const key = `handoff:${id}`;
    // Never persist cookies, URLs, or request headers in extension storage.
    await chrome.storage.local.set({
      [key]: { request_id: id, state: 'pending', updated_at: Date.now() },
    });

    if (signal?.aborted) {
      await chrome.storage.local.set({
        [key]: { request_id: id, state: 'rejected', error: 'aborted_before_send', updated_at: Date.now() },
      });
      void pruneTerminalHandoffRecords();
      return {
        version: PROTOCOL_VERSION,
        request_id: id,
        ok: false,
        error_code: 'daemon_unavailable' as IpcErrorCode,
        error: 'Handoff timed out before sending.',
        not_sent: true,
      };
    }

    // Ensure persistent port is connected before claiming dispatch occurred.
    let sentOverWire = false;
    let resp: IpcResponse<{ job_id?: string; pending_id?: string; confirm?: boolean; filename?: string }>;
    if (typeof chrome.runtime?.connectNative === 'function') {
      if (!port || connectionState !== 'READY') {
        const ready = await ensureNativeReady(COLD_START_TIMEOUT_MS);
        if (!ready || !port || !nativeEnabled || getNativeConnectionState() !== 'READY') {
          await chrome.storage.local.set({
            [key]: { request_id: id, state: 'rejected', error: 'host_offline', updated_at: Date.now() },
          });
          void pruneTerminalHandoffRecords();
          return {
            version: PROTOCOL_VERSION,
            request_id: id,
            ok: false,
            error_code: 'daemon_unavailable' as IpcErrorCode,
            error: 'Nexora Native Messaging host is offline.',
            not_sent: true,
          };
        }
      }
      if (signal?.aborted) {
        await chrome.storage.local.set({
          [key]: { request_id: id, state: 'rejected', error: 'aborted_before_send', updated_at: Date.now() },
        });
        void pruneTerminalHandoffRecords();
        return {
          version: PROTOCOL_VERSION,
          request_id: id,
          ok: false,
          error_code: 'daemon_unavailable' as IpcErrorCode,
          error: 'Handoff timed out before sending.',
          not_sent: true,
        };
      }
      onDispatch?.();
      sentOverWire = true;
      resp = await sendViaPort<
        AddDownloadPayload,
        { job_id?: string; pending_id?: string; confirm?: boolean; filename?: string }
      >(port, { version: PROTOCOL_VERSION, request_id: id, type: 'add_download', payload }, DEFAULT_REQUEST_TIMEOUT_MS);
    } else {
      onDispatch?.();
      sentOverWire = true;
      resp = await sendStatelessNative<
        AddDownloadPayload,
        { job_id?: string; pending_id?: string; confirm?: boolean; filename?: string }
      >('add_download', payload, id);
    }

    if (signal?.aborted) {
      await chrome.storage.local.set({
        [key]: { request_id: id, state: 'uncertain', error: 'timeout_after_send', updated_at: Date.now() },
      });
      return {
        version: PROTOCOL_VERSION,
        request_id: id,
        ok: false,
        error_code: 'transport_disconnected' as IpcErrorCode,
        error: 'Handoff timed out; reconciling with Nexora.',
        not_sent: !sentOverWire,
      };
    }

    const isRejected =
      !resp.ok && (resp.error_code === 'excluded' || resp.error_code === 'invalid_url');
    const state = resp.ok && (resp.payload?.job_id || resp.payload?.pending_id)
      ? 'accepted' : isRejected || (resp as { not_sent?: boolean }).not_sent ? 'rejected' : 'uncertain';
    await chrome.storage.local.set({
      [key]: { request_id: id, state, error: resp.error_code || '', updated_at: Date.now() },
      // The auto-handoff owner publishes status after browser cleanup.
      ...(!signal && { lastHandoff: { request_id: id, state, error: resp.error_code || '' } }),
    }).catch(() => {}); // a local status write must not discard an ACK
    if (state === 'accepted' || state === 'rejected') {
      void pruneTerminalHandoffRecords();
    }
    return { ...resp, not_sent: (resp as { not_sent?: boolean }).not_sent ?? !sentOverWire };
  })();
}

export function sendAddMediaDownload(
  payload: AddMediaDownloadPayload
): Promise<IpcResponse<{ job_id: string; filename: string; media_kind?: string }>> {
  return sendNative<AddMediaDownloadPayload, { job_id: string; filename: string; media_kind?: string }>(
    'add_media_download',
    payload,
    undefined,
    25_000
  );
}

export function sendBatchDownloads(
  items: AddDownloadPayload[]
): Promise<IpcResponse<{ queued: number; job_ids: string[] }>> {
  return sendNative<AddBatchDownloadsPayload, { queued: number; job_ids: string[] }>(
    'add_batch_downloads',
    { items }
  );
}

export function sendAddTorrent(
  magnetOrPath: string
): Promise<IpcResponse<{ torrent_id: string; name: string }>> {
  return sendNative<AddTorrentPayload, { torrent_id: string; name: string }>(
    'add_torrent',
    { magnet_or_path: magnetOrPath }
  );
}

export function sendGetProgress(): Promise<IpcResponse<{ items: ProgressSummaryItem[] }>> {
  return sendNative<undefined, { items: ProgressSummaryItem[] }>('get_progress');
}

export function sendMediaDetected(payload: MediaDetectedPayload): Promise<IpcResponse> {
  return sendNative<MediaDetectedPayload>('media_detected', payload);
}

export function sendOpenUI(): Promise<IpcResponse<{ ok: boolean }>> {
  return sendNative<undefined, { ok: boolean }>('open_ui');
}

export function sendGetCaptureRules(): Promise<IpcResponse<CaptureRulesPayload>> {
  return sendNative<undefined, CaptureRulesPayload>('get_capture_rules');
}
