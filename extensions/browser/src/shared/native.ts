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
  return `ext-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
}

export async function sendNative<ReqPayload = unknown, RespPayload = unknown>(
  type: IpcMessage['type'],
  payload?: ReqPayload
): Promise<IpcResponse<RespPayload>> {
  const msg: IpcMessage<ReqPayload> = {
    version: PROTOCOL_VERSION,
    request_id: nextRequestId(),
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
  payload: AddDownloadPayload
): Promise<IpcResponse<{ job_id?: string; pending_id?: string; confirm?: boolean; filename: string }>> {
  return sendNative<
    AddDownloadPayload,
    { job_id?: string; pending_id?: string; confirm?: boolean; filename: string }
  >('add_download', payload);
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
