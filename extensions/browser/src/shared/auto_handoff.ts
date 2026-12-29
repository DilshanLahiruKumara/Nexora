import { AddDownloadPayload, HandoffStatusPayload, IpcResponse } from './protocol';

export interface SendDownloadResponse extends IpcResponse {
  not_sent?: boolean;
}

export interface AutoHandoffOps {
  requestId?: string;
  persist: (state: string) => Promise<void>;
  scheduleRecovery: () => Promise<void>;
  pause: () => Promise<void>;
  resume: () => Promise<void>;
  cancel: () => Promise<void>;
  erase: () => Promise<void>;
  clear: () => Promise<void>;
  report: (message: string) => Promise<void>;
  send: (payload: AddDownloadPayload, signal: AbortSignal) => Promise<SendDownloadResponse>;
  checkStatus?: (requestId: string) => Promise<IpcResponse<HandoffStatusPayload>>;
  timeoutMs?: number;
}

async function cancelWithRetry(cancel: () => Promise<void>, attempts = 3): Promise<boolean> {
  for (let i = 0; i < attempts; i++) {
    try {
      await cancel();
      return true;
    } catch {
      // retry immediately (up to attempts)
    }
  }
  return false;
}

// Golden Invariant:
//   - NEVER resume the browser download on timeout, lost ACK, SW restart, or cancel()
//     failure once Nexora may have accepted the handoff.
//   - Resume ONLY on explicit daemon rejection (`excluded` / `invalid_url`), confirmed
//     pre-send failure (`not_sent: true`), or reconciled `absent` / `rejected` status.
export async function runPausedHandoff(
  payload: AddDownloadPayload,
  ops: AutoHandoffOps
): Promise<'accepted' | 'resumed' | 'uncertain'> {
  let paused = false;
  let sent = false;
  let shouldClear = false;

  const finalizeAccepted = async (): Promise<'accepted'> => {
    await ops.persist('accepted');
    const canceled = await cancelWithRetry(ops.cancel, 3);
    if (!canceled) {
      shouldClear = true;
      await ops.report(
        'Nexora accepted the download, but the browser download could not be canceled automatically. Do not restart it in the browser.'
      );
      return 'accepted';
    }
    shouldClear = true;
    try {
      await ops.erase();
    } catch {
      await ops.report(
        'Nexora accepted the download, but the browser history entry could not be removed.'
      );
    }
    return 'accepted';
  };

  try {
    await ops.persist('pausing');
    await ops.scheduleRecovery();
    await ops.pause();
    paused = true;
    await ops.persist('paused');

    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timedOut = new Promise<SendDownloadResponse>((resolve) => {
      timer = setTimeout(() => {
        controller.abort();
        resolve({
          version: 1,
          ok: false,
          error_code: 'transport_disconnected',
          error: 'Nexora did not confirm the handoff in time.',
        });
      }, ops.timeoutMs ?? 25_000);
    });

    await ops.persist('sending');
    sent = true;

    let response: SendDownloadResponse;
    try {
      response = await Promise.race([ops.send(payload, controller.signal), timedOut]);
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }

    if (response.ok) {
      return await finalizeAccepted();
    }

    // Explicit pre-acceptance rejection from Nexora daemon or confirmed pre-send failure.
    if (
      response.not_sent === true ||
      response.error_code === 'excluded' ||
      response.error_code === 'invalid_url'
    ) {
      await ops.resume();
      shouldClear = true;
      return 'resumed';
    }

    // Lost ACK / timeout / disconnect AFTER sending -> reconcile via get_handoff_status.
    if (ops.requestId && ops.checkStatus) {
      const statusResp = await ops.checkStatus(ops.requestId);
      if (statusResp.ok && statusResp.payload) {
        if (statusResp.payload.state === 'accepted') {
          return await finalizeAccepted();
        }
        if (statusResp.payload.state === 'absent' || statusResp.payload.state === 'rejected') {
          await ops.resume();
          shouldClear = true;
          return 'resumed';
        }
      }
    }

    // Unreconciled after send: keep browser download paused (NEVER risk double-download!).
    await ops.persist('uncertain');
    await ops.report(
      'Nexora handoff confirmation is pending; the browser download stays paused to avoid downloading twice.'
    );
    return 'uncertain';
  } catch (error) {
    const reason = error instanceof Error ? error.message : 'The handoff could not be confirmed.';
    if (!paused) {
      shouldClear = true;
      await ops.report(`${reason} The browser download was left unchanged.`);
      return 'resumed';
    }
    if (!sent) {
      try {
        await ops.resume();
        shouldClear = true;
        return 'resumed';
      } catch {
        await ops.report(`${reason} The browser download could not be resumed.`);
        return 'uncertain';
      }
    }
    // Exception occurred after send attempt; never blindly resume.
    await ops.persist('uncertain');
    await ops.report(
      `${reason} The browser download stays paused until Nexora confirms handoff status.`
    );
    return 'uncertain';
  } finally {
    if (shouldClear) {
      try {
        await ops.clear();
      } catch {
        await ops.report('Handoff recovery state could not be cleared.');
      }
    }
  }
}
