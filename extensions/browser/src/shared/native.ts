import {
  AddDownloadPayload,
  IpcMessage,
  IpcResponse,
  MediaDetectedPayload,
  NATIVE_HOST_NAME,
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
): Promise<IpcResponse<{ job_id: string; filename: string }>> {
  return sendNative<AddDownloadPayload, { job_id: string; filename: string }>(
    'add_download',
    payload
  );
}

export function sendMediaDetected(payload: MediaDetectedPayload): Promise<IpcResponse> {
  return sendNative<MediaDetectedPayload>('media_detected', payload);
}

export function sendOpenUI(): Promise<IpcResponse<{ ok: boolean }>> {
  return sendNative<undefined, { ok: boolean }>('open_ui');
}
