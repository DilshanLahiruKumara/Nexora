import { AddDownloadPayload, HandoffStatusPayload, IpcResponse } from './protocol';

export interface SendDownloadResponse extends IpcResponse {
  not_sent?: boolean;
}

export interface AutoHandoffOps {
  requestId?: string;
  persist: (state: string) => Promise<void>;
  scheduleRecovery: () => Promise<void>;
  pause: () => Promise<void>;
  prepare?: () => Promise<boolean>;
  dispatched?: () => boolean;
  releaseGate?: () => void;
  resume: () => Promise<void>;
  cancel: () => Promise<void>;
  erase: () => Promise<void>;
  clear: () => Promise<void>;
  report: (message: string) => Promise<void>;
  send: (payload: AddDownloadPayload, signal: AbortSignal) => Promise<SendDownloadResponse>;
  checkStatus?: (requestId: string) => Promise<IpcResponse<HandoffStatusPayload>>;
  timeoutMs?: number;
}

export async function cancelWithRetry(cancel: () => Promise<void>, attempts = 3): Promise<boolean> {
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

// Keep in sync with the daemon's 24-hour browser_handoffs retention.
// Missing or future timestamps cannot establish that an absent ID is fresh.
export function withinRetention(startedAt?: number): boolean {
  const age = Date.now() - (startedAt ?? 0);
  return age >= 0 && age < 24 * 60 * 60 * 1000;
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
  const startedAt = Date.now();
  let paused = false;
  let sent = false;
  let shouldClear = false;

  const finalizeAccepted = async (): Promise<'accepted'> => {
    // An accepted response is authoritative even if the local write fails.
    // The existing sending record still lets recovery query this ID.
    await ops.persist('accepted').catch(() => {});
    const canceled = await cancelWithRetry(ops.cancel);
    ops.releaseGate?.();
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
    if (ops.prepare) {
      // A stalled settings or cookie read must not keep a live worker
      // rescheduling its recovery alarm indefinitely. Only this owner sends.
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        const timeout = new Promise<boolean>(resolve => {
          timer = setTimeout(() => resolve(false), ops.timeoutMs ?? 12_000);
        });
        if (!(await Promise.race([ops.prepare(), timeout]))) {
          await ops.resume();
          shouldClear = true;
          return 'resumed';
        }
      } finally {
        if (timer !== undefined) clearTimeout(timer);
      }
    }
    await ops.persist('sending');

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
          not_sent: ops.dispatched?.() === false,
        });
      }, ops.timeoutMs ?? 25_000);
    });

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
      if (statusResp.ok && statusResp.payload?.request_id === ops.requestId) {
        if (statusResp.payload.state === 'accepted') {
          return await finalizeAccepted();
        }
        if (statusResp.payload.state === 'rejected' ||
            (statusResp.payload.state === 'absent' && withinRetention(startedAt))) {
          await ops.resume();
          shouldClear = true;
          return 'resumed';
        }
      }
    }

    // Unreconciled after send: keep browser download paused (NEVER risk double-download!).
    await ops.persist('uncertain').catch(() => {});
    await ops.report(
      'Nexora handoff confirmation is pending; the browser download stays paused to avoid downloading twice.'
    );
    return 'uncertain';
  } catch {
    const reason = 'The handoff could not be confirmed.';
    if (!paused) {
      shouldClear = true;
      await ops.report(`${reason} The browser download was left unchanged.`);
      return 'resumed';
    }
    if (!sent || ops.dispatched?.() === false) {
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
    await ops.persist('uncertain').catch(() => {});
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
