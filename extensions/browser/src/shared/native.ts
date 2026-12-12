import {
  AddBatchDownloadsPayload,
  AddDownloadPayload,
  AddTorrentPayload,
  CaptureRulesPayload,
  IpcMessage,
  IpcResponse,
  MediaDetectedPayload,
  NATIVE_HOST_NAME,
  ProgressSummaryItem,
  PROTOCOL_VERSION,
  StatusPayload,
} from './protocol';

function nextRequestId(): string {
  return `ext-${crypto.randomUUID()}`;
}

export async function sendNative<ReqPayload = unknown, RespPayload = unknown>(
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
        error: 'Empty response from Nexora Native Messaging host.',
      };
    }
    if (resp.request_id !== msg.request_id || resp.version !== PROTOCOL_VERSION) {
      return { version: PROTOCOL_VERSION, request_id: msg.request_id, ok: false, error: 'Native host response did not match the handoff request.' };
    }
    return resp;
  } catch (err) {
    const message =
      err instanceof Error
        ? err.message
        : 'Unable to connect to Nexora Native Messaging host.';
    return {
      version: PROTOCOL_VERSION,
      request_id: msg.request_id,
      ok: false,
      error: message,
    };
  }
}

export function sendPing(): Promise<IpcResponse<StatusPayload>> {
  return sendNative<undefined, StatusPayload>('ping');
}

export function sendAddDownload(
  payload: AddDownloadPayload,
  requestId?: string,
  signal?: AbortSignal
): Promise<IpcResponse<{ job_id?: string; pending_id?: string; confirm?: boolean; filename: string }>> {
  return (async () => {
    const id = requestId || nextRequestId();
    const key = `handoff:${id}`;
    // Do not persist cookies, URLs, or other request data in extension storage.
    await chrome.storage.local.set({ [key]: { request_id: id, state: 'pending', updated_at: Date.now() } });
    if (signal?.aborted) {
      return { version: PROTOCOL_VERSION, request_id: id, ok: false, error: 'Handoff timed out before sending.' };
    }
    const resp = await sendNative<AddDownloadPayload, { job_id?: string; pending_id?: string; confirm?: boolean; filename: string }>('add_download', payload, id);
    if (signal?.aborted) {
      return { version: PROTOCOL_VERSION, request_id: id, ok: false, error: 'Handoff timed out; check Nexora before retrying.' };
    }
    await chrome.storage.local.set({ [key]: { request_id: id, state: resp.ok ? 'accepted' : 'uncertain', error: resp.error || '', updated_at: Date.now() }, lastHandoff: { request_id: id, state: resp.ok ? 'accepted' : 'uncertain', error: resp.error || '' } });
    return resp;
  })();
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
