import { AddDownloadPayload, IpcResponse } from './protocol';

export interface AutoHandoffOps {
  persist: (state: string) => Promise<void>;
  scheduleRecovery: () => Promise<void>;
  pause: () => Promise<void>;
  resume: () => Promise<void>;
  cancel: () => Promise<void>;
  erase: () => Promise<void>;
  clear: () => Promise<void>;
  report: (message: string) => Promise<void>;
  send: (payload: AddDownloadPayload, signal: AbortSignal) => Promise<IpcResponse>;
  timeoutMs?: number;
}

// Never cancel until the daemon acknowledges. A failed/uncertain handoff
// returns ownership to the original browser download rather than replaying its URL.
export async function runPausedHandoff(payload: AddDownloadPayload, ops: AutoHandoffOps): Promise<void> {
  let paused = false;
  let settled = false;
  try {
    await ops.persist('pausing');
    await ops.scheduleRecovery();
    await ops.pause();
    paused = true;
    await ops.persist('paused');

    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timedOut = new Promise<IpcResponse>((resolve) => {
      timer = setTimeout(() => {
        controller.abort();
        resolve({ version: 1, ok: false, error: 'Nexora did not confirm the handoff in time.' });
      }, ops.timeoutMs ?? 25_000);
    });
    let response: IpcResponse;
    try { response = await Promise.race([ops.send(payload, controller.signal), timedOut]); }
    finally { if (timer !== undefined) clearTimeout(timer); }

    if (!response.ok) throw new Error(response.error || 'Nexora did not confirm the handoff.');
    await ops.persist('accepted');
    await ops.cancel();
    settled = true;
    try { await ops.erase(); }
    catch { await ops.report('Nexora accepted the download, but the browser history entry could not be removed.'); }
  } catch (error) {
    const reason = error instanceof Error ? error.message : 'The handoff could not be confirmed.';
    if (paused) {
      try {
        await ops.resume();
        settled = true;
        await ops.report(`${reason} The browser download was resumed. Check Nexora before retrying; the handoff may have succeeded.`);
      } catch {
        await ops.report(`${reason} The browser download could not be resumed. Check your browser downloads and Nexora.`);
      }
    } else {
      // If pause itself failed, the browser retains the original transfer.
      settled = true;
      await ops.report(`${reason} The browser download was left unchanged.`);
    }
  } finally {
    if (settled) {
      try { await ops.clear(); }
      catch { await ops.report('Handoff recovery state could not be cleared. Check browser downloads and Nexora.'); }
    }
  }
}
