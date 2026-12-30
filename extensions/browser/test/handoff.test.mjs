import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import { build } from 'esbuild';

async function bundle(file) {
  const result = await build({
    entryPoints: [file],
    bundle: true,
    write: false,
    format: 'cjs',
    platform: 'browser',
    target: 'es2022',
  });
  return result.outputFiles[0].text;
}

function makeMockPort(handler) {
  const msgListeners = [];
  const disconnectListeners = [];
  let disconnected = false;
  const port = {
    onMessage: { addListener: (fn) => msgListeners.push(fn) },
    onDisconnect: { addListener: (fn) => disconnectListeners.push(fn) },
    postMessage: (msg) => {
      if (disconnected) throw new Error('port disconnected');
      queueMicrotask(() => {
        const reply = handler(msg, port);
        if (reply === undefined) return;
        for (const fn of msgListeners) fn(reply);
      });
    },
    disconnect: () => {
      if (disconnected) return;
      disconnected = true;
      for (const fn of disconnectListeners) fn();
    },
    triggerDisconnect: () => {
      disconnected = true;
      for (const fn of disconnectListeners) fn();
    },
    emitMessage: (reply) => {
      for (const fn of msgListeners) fn(reply);
    },
  };
  return port;
}

async function autoHandoffModule() {
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/auto_handoff.ts'), {
    module,
    exports: module.exports,
    Date,
    Error,
    AbortController,
    setTimeout,
    clearTimeout,
  });
  return module.exports;
}

function makeOps(response) {
  const calls = [];
  const ops = {
    requestId: 'req-1',
    persist: async (state) => { calls.push(`persist:${state}`); },
    scheduleRecovery: async () => { calls.push('schedule'); },
    pause: async () => { calls.push('pause'); },
    resume: async () => { calls.push('resume'); },
    cancel: async () => { calls.push('cancel'); },
    erase: async () => { calls.push('erase'); },
    clear: async () => { calls.push('clear'); },
    report: async (message) => { calls.push(`report:${message}`); },
    send: async () => { calls.push('send'); return response; },
    checkStatus: async () => {
      calls.push('checkStatus');
      return { version: 1, ok: false, error_code: 'daemon_unavailable' };
    },
    timeoutMs: 20,
  };
  return { calls, ops };
}

test('persistent connectNative port reuses one connection, transitions states, and prunes terminal handoffs', async () => {
  const records = {};
  const sessionRecords = {};
  let connectCount = 0;
  let activePort;
  const chrome = {
    storage: {
      local: {
        get: async (key) => (key === null ? { ...records } : { [key]: records[key] }),
        set: async (values) => Object.assign(records, values),
        remove: async (keys) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) delete records[k];
        },
      },
      session: {
        set: async (values) => Object.assign(sessionRecords, values),
      },
    },
    runtime: {
      lastError: undefined,
      connectNative: () => {
        connectCount++;
        activePort = makeMockPort((msg) => ({
          version: 1,
          request_id: msg.request_id,
          ok: true,
          payload: msg.type === 'add_download' ? { job_id: 'job-1' } : { status: 'ok' },
        }));
        return activePort;
      },
    },
  };
  const module = { exports: {} };
  let seq = 0;
  vm.runInNewContext(await bundle('src/shared/native.ts'), {
    module,
    exports: module.exports,
    chrome,
    crypto: { randomUUID: () => `u-${++seq}` },
    Date,
    Error,
    setTimeout,
    clearTimeout,
  });

  const ok = await module.exports.ensureNativeReady(500);
  assert.equal(ok, true);
  assert.equal(connectCount, 1);
  assert.equal(module.exports.getNativeConnectionState(), 'READY');

  // Reuses same persistent port for status and add_download.
  const st = await module.exports.sendStatus();
  assert.equal(st.ok, true);
  assert.equal(connectCount, 1);

  const add = await module.exports.sendAddDownload(
    { url: 'https://example.test/file.zip', headers: { Cookie: 'super-secret' } },
    'stable-id'
  );
  assert.equal(add.ok, true);
  assert.equal(connectCount, 1);
  assert.equal(JSON.stringify(records).includes('super-secret'), false);

  // Seed 40 stale terminal handoff records and verify pruning caps at <= 32.
  for (let i = 0; i < 40; i++) {
    records[`handoff:old-${i}`] = { request_id: `old-${i}`, state: 'accepted', updated_at: Date.now() - 20 * 60_000 };
  }
  await module.exports.pruneTerminalHandoffRecords();
  const remaining = Object.keys(records).filter((k) => k.startsWith('handoff:old-'));
  assert.equal(remaining.length, 0);

  // Disabling disconnects cleanly and sets DISABLED state.
  module.exports.setNativeEnabled(false);
  assert.equal(module.exports.getNativeConnectionState(), 'DISABLED');
  assert.equal(await module.exports.ensureNativeReady(100), false);
});

test('uncertain response retains request ID without saving credentials (stateless fallback)', async () => {
  const records = {};
  const sent = [];
  let attempt = 0;
  const chrome = {
    storage: {
      local: {
        get: async (key) => (key === null ? { ...records } : { [key]: records[key] }),
        set: async (values) => Object.assign(records, values),
        remove: async (keys) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) delete records[k];
        },
      },
    },
    runtime: {
      sendNativeMessage: async (_host, msg) => {
        sent.push(msg);
        if (++attempt === 1) throw new Error('response lost');
        return { version: 1, request_id: msg.request_id, ok: true, payload: { job_id: 'job-1' } };
      },
    },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/native.ts'), {
    module,
    exports: module.exports,
    chrome,
    crypto: { randomUUID: () => 'fixed' },
    Date,
    Error,
    setTimeout,
    clearTimeout,
  });
  const payload = { url: 'https://example.test/file', headers: { Cookie: 'secret' } };
  const first = await module.exports.sendAddDownload(payload, 'stable-id');
  assert.equal(first.ok, false);
  assert.equal(records['handoff:stable-id'].state, 'uncertain');
  const second = await module.exports.sendAddDownload(payload, 'stable-id');
  assert.equal(second.ok, true);
  assert.equal(sent[0].request_id, sent[1].request_id);
  assert.equal(records['handoff:stable-id'].state, 'accepted');
  assert.equal(JSON.stringify(records).includes('secret'), false);
});

test('storage failure prevents native handoff', async () => {
  let sent = false;
  const chrome = {
    storage: { local: { set: async () => { throw new Error('storage unavailable'); } } },
    runtime: { sendNativeMessage: async () => { sent = true; } },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/native.ts'), {
    module,
    exports: module.exports,
    chrome,
    crypto: { randomUUID: () => 'fixed' },
    Date,
    Error,
    setTimeout,
    clearTimeout,
  });
  await assert.rejects(module.exports.sendAddDownload({ url: 'https://example.test/' }));
  assert.equal(sent, false);
});

test('method tracking rejects only explicit non-safe methods and preserves across redirects', async () => {
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/request_methods.ts'), {
    module,
    exports: module.exports,
    Date,
  });
  const methods = new module.exports.RecentRequestMethods(100);
  // Unknown / cold-start / expired entries MUST allow capture.
  assert.equal(methods.isAllowedDownloadMethod('https://x/cold', 'https://x/cold', 1), true);
  // Multiple GETs on same URL are allowed.
  methods.record('https://x/a', 'GET', 'r1', 10);
  methods.record('https://x/a', 'GET', 'r2', 11);
  assert.equal(methods.isAllowedDownloadMethod('https://x/a', 'https://x/a', 12), true);
  // POST -> 302 -> GET redirect is rejected.
  methods.record('https://x/submit', 'POST', 'r3', 15);
  methods.recordRedirect('https://x/submit', 'https://x/dl/file.zip', 'r3', 16);
  assert.equal(methods.isAllowedDownloadMethod('https://x/submit', 'https://x/dl/file.zip', 17), false);
  assert.equal(methods.isAllowedDownloadMethod('https://x/dl/file.zip', 'https://x/dl/file.zip', 17), false);
  // Once expired (slow 4G or stale entry), does not permanently block.
  assert.equal(methods.isAllowedDownloadMethod('https://x/dl/file.zip', 'https://x/dl/file.zip', 500), true);
});

test('automatic handoff pauses, sends, cancels, and erases on acceptance', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: true, version: 1 });
  const outcome = await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.equal(outcome, 'accepted');
  assert.deepEqual(calls, [
    'persist:pausing',
    'schedule',
    'pause',
    'persist:paused',
    'persist:sending',
    'send',
    'persist:accepted',
    'cancel',
    'erase',
    'clear',
  ]);
});

test('lost ACK reconciled as accepted cancels and erases WITHOUT resuming', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: false, version: 1, error_code: 'transport_disconnected' });
  ops.checkStatus = async () => {
    calls.push('checkStatus:accepted');
    return { version: 1, ok: true, payload: { request_id: 'req-1', state: 'accepted', job_id: 'j1' } };
  };
  const outcome = await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.equal(outcome, 'accepted');
  assert.equal(calls.includes('cancel'), true);
  assert.equal(calls.includes('erase'), true);
  assert.equal(calls.includes('resume'), false);
});

test('stalled preparation resumes the unsent browser item and cannot dispatch later', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: true, version: 1 });
  const preparation = deferred();
  ops.prepare = () => preparation.promise;
  assert.equal(await runPausedHandoff({ url: 'https://example.test/' }, ops), 'resumed');
  preparation.resolve(true);
  await tick();
  assert.deepEqual(calls.slice(-2), ['resume', 'clear']);
  assert.ok(!calls.includes('send'));
});

test('timeout with unreachable status check stays paused and NEVER resumes', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: false, version: 1 });
  ops.send = () => new Promise(() => {});
  const outcome = await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.equal(outcome, 'uncertain');
  assert.equal(calls.includes('resume'), false);
  assert.equal(calls.includes('cancel'), false);
  assert.equal(calls.includes('clear'), false);
  assert.equal(calls.includes('persist:uncertain'), true);
});

test('explicit excluded or pre-send daemon_unavailable or reconciled absent resumes browser', async () => {
  const { runPausedHandoff } = await autoHandoffModule();

  const excluded = makeOps({ ok: false, version: 1, error_code: 'excluded', error: 'excluded' });
  assert.equal(await runPausedHandoff({ url: 'https://example.test/' }, excluded.ops), 'resumed');
  assert.equal(excluded.calls.includes('resume'), true);
  assert.equal(excluded.calls.includes('cancel'), false);

  const notSent = makeOps({ ok: false, version: 1, error_code: 'daemon_unavailable', not_sent: true });
  assert.equal(await runPausedHandoff({ url: 'https://example.test/' }, notSent.ops), 'resumed');
  assert.equal(notSent.calls.includes('resume'), true);

  const absent = makeOps({ ok: false, version: 1, error_code: 'transport_disconnected' });
  absent.ops.checkStatus = async () => ({
    version: 1,
    ok: true,
    payload: { request_id: 'req-1', state: 'absent' },
  });
  assert.equal(await runPausedHandoff({ url: 'https://example.test/' }, absent.ops), 'resumed');
  assert.equal(absent.calls.includes('resume'), true);
});

test('browser cancel failure after acceptance retries cancel and NEVER resumes', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: true, version: 1 });
  let cancelAttempts = 0;
  ops.cancel = async () => {
    cancelAttempts++;
    calls.push(`cancel:${cancelAttempts}`);
    throw new Error('cancel failed');
  };
  const outcome = await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.equal(outcome, 'accepted');
  assert.equal(cancelAttempts, 3);
  assert.equal(calls.includes('resume'), false);
  assert.equal(calls.includes('erase'), false);
  assert.equal(calls.some((call) => call.includes('could not be canceled')), true);
});

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

const tick = () => new Promise(resolve => setImmediate(resolve));

async function coldWorker({ fail, uncertain = false } = {}) {
  const callbacks = {};
  const event = name => ({ addListener(fn) { callbacks[name] = fn; } });
  const records = { interceptionSettings: { enabled: true, excludedSites: [] } };
  const calls = [];
  const settings = deferred();
  const cancellation = deferred();
  const item = { id: 77, url: 'https://example.test/archive.zip', fileSize: 500, filename: 'archive.zip' };
  const key = 'auto-handoff:77';
  let reply = 'unknown';
  let guard;
  const native = msg => {
    calls.push('native:' + msg.type);
    const response = { version: 1, request_id: msg.request_id, ok: true };
    if (msg.type === 'get_handoff_status') {
      if (reply === 'unknown') return { ...response, ok: false };
      return { ...response, payload: { request_id: msg.payload.request_id, state: reply, job_id: 'recovered' } };
    }
    if (msg.type === 'add_download') {
      assert.equal(records[key].request_id, msg.request_id);
      return uncertain ? { ...response, ok: false } : { ...response, payload: { job_id: 'job-cold' } };
    }
    return { ...response, payload: { status: 'ok' } };
  };
  const chrome = {
    storage: {
      local: {
        get: async name => {
          if (name === 'interceptionSettings') {
            await settings.promise;
            if (fail === 'hydrate') throw Error('read failed');
          }
          return name === null ? { ...records } : { [name]: records[name] };
        },
        set: async values => {
          const state = values[key]?.state;
          if (state) calls.push('persist:' + state);
          if ((state && state === fail) ||
              (fail === 'pending' && Object.keys(values).some(k => k.startsWith('handoff:')))) throw Error('storage failed');
          Object.assign(records, values);
        },
        remove: async keys => {
          for (const k of Array.isArray(keys) ? keys : [keys]) delete records[k];
        },
      },
      onChanged: event('storage'),
    },
    runtime: {
      onInstalled: event('installed'), onStartup: event('startup'), onMessage: event('message'),
      connectNative: () => makeMockPort(native),
      sendNativeMessage: async (_, msg) => native(msg),
    },
    tabs: { onRemoved: event('removed'), onUpdated: event('updated') },
    webRequest: {
      onBeforeRequest: event('before'), onBeforeRedirect: event('redirect'), onHeadersReceived: event('headers'),
    },
    contextMenus: { onClicked: event('clicked') },
    alarms: {
      onAlarm: event('alarm'),
      create: async () => {
        calls.push('alarm');
        if (fail === 'alarm') throw Error('alarm unavailable');
      },
      clear: async () => true,
    },
    downloads: {
      onCreated: event('created'), onDeterminingFilename: event('determine'),
      pause: async () => { calls.push('pause'); },
      cancel: async () => { calls.push('cancel'); await cancellation.promise; calls.push('settled'); },
      erase: async () => { calls.push('erase'); },
      resume: async () => { calls.push('resume'); },
      search: async () => [],
    },
    action: { setBadgeText: async ({text}) => { calls.push('badge:' + text); } },
    cookies: { getAll: async () => [] },
  };
  const module = { exports: {} };
  let serial = 0;
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), {
    module, exports: module.exports, chrome,
    crypto: { randomUUID: () => 'id-' + ++serial },
    Date, URL, clearTimeout, AbortController, navigator: {},
    setTimeout: (fn, delay) => {
      if (delay === 90_000) guard = fn;
      return setTimeout(fn, delay).unref();
    },
  });
  return {
    calls, records, callbacks, item, settings, cancellation, expireGate: () => guard(),
    determine: () => callbacks.determine(item, () => calls.push('suggest')),
    reconcile(state) { reply = state; callbacks.alarm({ name: 'nexora-auto-recovery:77' }); },
  };
}

for (const first of ['created', 'determine']) {
  test('cold start with ' + first + ' first owns one pause and awaits cancel before suggest', async () => {
    const w = await coldWorker();
    if (first === 'created') w.callbacks.created(w.item);
    assert.equal(w.determine(), true);
    if (first === 'determine') w.callbacks.created(w.item);
    await tick();
    assert.deepEqual(w.calls, ['persist:pausing', 'alarm', 'pause', 'persist:paused']);
    assert.ok(w.records['auto-handoff:77'].request_id);
    w.settings.resolve();
    await tick();
    assert.ok(w.calls.includes('cancel'));
    assert.ok(!w.calls.includes('suggest'));
    w.cancellation.resolve();
    await tick();
    w.callbacks.created(w.item);
    await tick();
    assert.deepEqual(w.calls.filter(c => ['pause', 'native:add_download', 'cancel', 'settled', 'suggest', 'erase', 'resume'].includes(c)),
      ['pause', 'native:add_download', 'cancel', 'settled', 'suggest', 'erase']);
    assert.equal(w.records['auto-handoff:77'], undefined);
  });
}

test('uncertain handoff holds suggest until accepted recovery even while disabled', async () => {
  const w = await coldWorker({ uncertain: true });
  w.determine();
  w.settings.resolve();
  await tick();
  assert.equal(w.records['auto-handoff:77'].state, 'uncertain');
  assert.ok(w.calls.includes('badge:!'));
  assert.ok(!w.calls.includes('suggest'));
  w.callbacks.storage({ interceptionSettings: { newValue: { enabled: false } } }, 'local');
  w.reconcile('accepted');
  await tick();
  assert.ok(w.calls.includes('cancel'));
  assert.ok(!w.calls.includes('suggest'));
  w.cancellation.resolve();
  await tick();
  assert.deepEqual(w.calls.slice(-4), ['settled', 'suggest', 'erase', 'badge:']);
  assert.equal(w.records.lastHandoff.state, 'resolved');
  assert.ok(!w.calls.includes('resume'));
});

test('a late filename event stays held until a fresh absent lookup releases it before resume', async () => {
  const w = await coldWorker({ uncertain: true });
  w.callbacks.created(w.item);
  w.settings.resolve();
  await tick();
  assert.equal(w.records['auto-handoff:77'].state, 'uncertain');
  assert.equal(w.determine(), true);
  assert.ok(!w.calls.includes('suggest'));
  w.reconcile('absent');
  await tick();
  assert.deepEqual(w.calls.slice(-3), ['suggest', 'resume', 'badge:']);
  assert.equal(w.calls.filter(c => c === 'native:add_download').length, 1);
});

test('filename cleanup releases once without resuming an unresolved download', async () => {
  const w = await coldWorker({ uncertain: true });
  w.determine();
  w.settings.resolve();
  await tick();
  assert.ok(!w.calls.includes('suggest'));
  w.expireGate();
  w.expireGate();
  assert.equal(w.calls.filter(c => c === 'suggest').length, 1);
  assert.ok(!w.calls.includes('resume'));
  assert.equal(w.records['auto-handoff:77'].state, 'uncertain');
});

test('expired or undated absent results require manual resolution', async () => {
  for (const timestamp of [undefined, Date.now() - 86400001]) {
    const w = await coldWorker({ uncertain: true });
    w.determine();
    w.settings.resolve();
    await tick();
    Object.assign(w.records['auto-handoff:77'], {started_at: timestamp, updated_at: timestamp});
    w.reconcile('absent');
    await tick();
    assert.equal(w.records['auto-handoff:77'].state, 'manual');
    assert.ok(!w.calls.includes('resume') && !w.calls.includes('cancel'));
    assert.match(w.records.lastHandoff.error, /expired/);
  }
});

test('cold start cannot pause without a journal and a scheduled recovery', async () => {
  for (const fail of ['pausing', 'alarm']) {
    const w = await coldWorker({ fail });
    w.determine();
    await tick();
    assert.ok(!w.calls.includes('pause') && !w.calls.includes('native:add_download'), fail);
    assert.ok(w.calls.includes('suggest'));
  }
});

test('cold storage and hydration failures after pause release suggest before resuming unsent downloads', async () => {
  for (const fail of ['paused', 'hydrate', 'sending', 'pending']) {
    const w = await coldWorker({ fail });
    w.determine();
    await tick();
    w.settings.resolve();
    await tick();
    assert.deepEqual(w.calls.filter(c => ['pause','suggest','resume','native:add_download'].includes(c)),
      ['pause','suggest','resume'], fail);
    assert.equal(w.records['auto-handoff:77'], undefined);
  }
});

test('a port with an outstanding startup ping cannot send add_download', async () => {
  const module = { exports: {} };
  let ping, port;
  const sent = [];
  const delays = [];
  const chrome = {
    runtime: { connectNative: () => port = makeMockPort(msg => {
      sent.push(msg.type);
      if (msg.type === 'ping') { ping = msg; return; }
      return { version: 1, request_id: msg.request_id, ok: true, payload: { job_id: 'j' } };
    }) },
    storage: { local: { set: async () => {}, get: async () => ({}) } },
  };
  vm.runInNewContext(await bundle('src/shared/native.ts'), {
    module, exports: module.exports, chrome, crypto: { randomUUID: () => 'ping' }, Date,
    setTimeout: (fn, ms) => { delays.push(ms); return setTimeout(fn, ms); }, clearTimeout,
  });
  const ready = module.exports.ensureNativeReady();
  const add = module.exports.sendAddDownload({url:'https://example.test/a.zip'}, 'req');
  await tick();
  port.emitMessage({ version: 1, request_id: 'unrelated', ok: true });
  await tick();
  assert.equal(delays[0], 12000);
  assert.equal(module.exports.getNativeConnectionState(), 'CONNECTING');
  assert.deepEqual(sent, ['ping']);
  port.emitMessage({ version: 1, request_id: ping.request_id, ok: true, payload: {status:'ok'} });
  assert.equal(await ready, true);
  assert.equal((await add).ok, true);
  assert.deepEqual(sent, ['ping','add_download']);
});

test('Alt+Click intentional bypass skips capture and POST redirects are ignored', async () => {
  const callbacks = {};
  const event = (name) => ({ addListener(fn) { callbacks[name] = fn; } });
  const records = { interceptionSettings: { enabled: true, excludedSites: [] } };
  const calls = [];

  const chrome = {
    storage: {
      local: {
        get: async (key) => (key === null ? { ...records } : { [key]: records[key] }),
        set: async (values) => Object.assign(records, values),
        remove: async (keys) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) delete records[k];
        },
      },
      onChanged: event('storage'),
    },
    runtime: {
      onInstalled: event('installed'),
      onStartup: event('startup'),
      onMessage: event('message'),
      connectNative: () =>
        makeMockPort((msg) => {
          calls.push(`native:${msg.type}`);
          return {
            version: 1,
            request_id: msg.request_id,
            ok: true,
            payload: msg.type === 'add_download' ? { job_id: 'job-ok' } : { status: 'ok' },
          };
        }),
    },
    tabs: { onRemoved: event('removed'), onUpdated: event('updated') },
    webRequest: {
      onBeforeRequest: event('before'),
      onBeforeRedirect: event('redirect'),
      onHeadersReceived: event('headers'),
    },
    contextMenus: { onClicked: event('clicked') },
    alarms: { onAlarm: event('alarm'), create: async () => {}, clear: async () => true },
    downloads: {
      onCreated: event('created'),
      onDeterminingFilename: event('determine'),
      pause: async (id) => { calls.push(`pause:${id}`); },
      cancel: async (id) => { calls.push(`cancel:${id}`); },
      erase: async () => {},
      resume: async (id) => { calls.push(`resume:${id}`); },
    },
    action: { setBadgeText: async () => {} },
    cookies: { getAll: async () => [] },
  };

  const module = { exports: {} };
  let serial = 0;
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), {
    module,
    exports: module.exports,
    chrome,
    crypto: { randomUUID: () => `id-${++serial}` },
    Date,
    URL,
    setTimeout,
    clearTimeout,
    AbortController,
    navigator: {},
  });
  await new Promise((resolve) => setTimeout(resolve, 20));
  calls.length = 0;

  // Register Alt+Click intentional bypass.
  await new Promise((resolve) => {
    callbacks.message(
      { action: 'registerIntentionalBypass', url: 'https://example.test/skip.zip', pageUrl: 'https://example.test/' },
      {},
      resolve
    );
  });
  const bypass = { id: 10, url: 'https://example.test/skip.zip', fileSize: 100, filename: 'skip.zip' };
  assert.equal(callbacks.determine(bypass, () => assert.fail('unexpected gate')), false);
  callbacks.created(bypass);
  // POST -> redirect -> GET must also be ignored.
  callbacks.before({ url: 'https://example.test/post', method: 'POST', requestId: 'p1' });
  callbacks.redirect({ url: 'https://example.test/post', redirectUrl: 'https://cdn.example.test/out.zip', requestId: 'p1' });
  callbacks.created({ id: 11, url: 'https://cdn.example.test/out.zip', fileSize: 100, filename: 'out.zip' });
  await new Promise((resolve) => setTimeout(resolve, 30));
  assert.deepEqual(calls, []);
});

test('worker restart reconciles sending handoffs via get_handoff_status', async () => {
  const event = () => ({ addListener() {} });
  const records = {
    'auto-handoff:55': { id: 55, request_id: 'req-accepted', state: 'sending' },
    'auto-handoff:56': { id: 56, request_id: 'req-absent', state: 'uncertain', updated_at: Date.now() },
    'auto-handoff:57': { id: 57, state: 'paused' },
  };
  const calls = [];
  const chrome = {
    storage: {
      local: {
        get: async (key) => (key === null ? { ...records } : { [key]: records[key] }),
        set: async (values) => Object.assign(records, values),
        remove: async (keys) => {
          for (const k of Array.isArray(keys) ? keys : [keys]) delete records[k];
        },
      },
      onChanged: event(),
    },
    runtime: {
      onInstalled: event(),
      onStartup: event(),
      onMessage: event(),
      connectNative: () =>
        makeMockPort((msg) => {
          if (msg.type === 'get_handoff_status') {
            calls.push(`status:${msg.payload.request_id}`);
            if (msg.payload.request_id === 'req-accepted') {
              return { version: 1, request_id: msg.request_id, ok: true, payload: { request_id: 'req-accepted', state: 'accepted', job_id: 'j55' } };
            }
            return { version: 1, request_id: msg.request_id, ok: true, payload: { request_id: 'req-absent', state: 'absent' } };
          }
          return { version: 1, request_id: msg.request_id, ok: true, payload: { status: 'ok' } };
        }),
    },
    tabs: { onRemoved: event(), onUpdated: event() },
    webRequest: { onBeforeRequest: event(), onBeforeRedirect: event(), onHeadersReceived: event() },
    contextMenus: { onClicked: event() },
    alarms: { onAlarm: event(), clear: async () => true, create: async () => {} },
    downloads: {
      onCreated: event(),
      cancel: async (id) => { calls.push(`cancel:${id}`); },
      erase: async ({ id }) => { calls.push(`erase:${id}`); },
      resume: async (id) => { calls.push(`resume:${id}`); },
      search: async () => [],
    },
    action: { setBadgeText: async () => {} },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), {
    module,
    exports: module.exports,
    chrome,
    crypto: { randomUUID: () => 'fixed' },
    Date,
    URL,
    setTimeout,
    clearTimeout,
    AbortController,
    navigator: {},
  });
  await new Promise((resolve) => setTimeout(resolve, 60));
  assert.equal(calls.includes('status:req-accepted'), true);
  assert.equal(calls.includes('cancel:55'), true);
  assert.equal(calls.includes('erase:55'), true);
  assert.equal(calls.includes('resume:55'), false);

  assert.equal(calls.includes('status:req-absent'), true);
  assert.equal(calls.includes('resume:56'), true);

  assert.equal(calls.includes('resume:57'), true);
});

test('media routing sends HLS/DASH playlists to add_media_download and filters segment spam', async () => {
  const callbacks = {};
  const event = (name) => ({ addListener(fn) { callbacks[name] = fn; } });
  const sentTypes = [];
  const chrome = {
    storage: {
      local: {
        get: async () => ({ interceptionSettings: { enabled: true } }),
        set: async () => {},
        remove: async () => {},
      },
      onChanged: event('storage'),
    },
    runtime: {
      onInstalled: event('installed'),
      onStartup: event('startup'),
      onMessage: event('message'),
      connectNative: () =>
        makeMockPort((msg) => {
          sentTypes.push(msg.type);
          return { version: 1, request_id: msg.request_id, ok: true, payload: { job_id: 'mj1', status: 'ok' } };
        }),
    },
    tabs: { onRemoved: event('removed'), onUpdated: event('updated') },
    webRequest: {
      onBeforeRequest: event('before'),
      onBeforeRedirect: event('redirect'),
      onHeadersReceived: event('headers'),
    },
    contextMenus: { onClicked: event('clicked') },
    alarms: { onAlarm: event('alarm'), create: async () => {}, clear: async () => true },
    downloads: { onCreated: event('created'), onDeterminingFilename: event('determine') },
    action: { setBadgeText: async () => {} },
    cookies: { getAll: async () => [] },
  };
  const swModule = { exports: {} };
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), {
    module: swModule,
    exports: swModule.exports,
    chrome,
    crypto: { randomUUID: () => 'm1' },
    Date,
    URL,
    setTimeout,
    clearTimeout,
    AbortController,
    navigator: {},
  });
  await new Promise((resolve) => setTimeout(resolve, 20));
  sentTypes.length = 0;

  await new Promise((resolve) => {
    callbacks.message(
      {
        action: 'downloadMediaItem',
        item: {
          id: '1:hls',
          tab_id: 1,
          url: 'https://cdn.example.test/stream/master.m3u8',
          mime_type: 'application/vnd.apple.mpegurl',
          filename: 'master.m3u8',
          detected_at: Date.now(),
        },
      },
      { tab: { id: 1 } },
      resolve
    );
  });
  assert.deepEqual(sentTypes, ['media_detected', 'add_media_download']);

  sentTypes.length = 0;
  await new Promise((resolve) => {
    callbacks.message(
      {
        action: 'downloadMediaItem',
        item: {
          id: '1:mp4',
          tab_id: 1,
          url: 'https://cdn.example.test/clip.mp4',
          mime_type: 'video/mp4',
          filename: 'clip.mp4',
          detected_at: Date.now(),
        },
      },
      { tab: { id: 1 } },
      resolve
    );
  });
  assert.deepEqual(sentTypes, ['media_detected', 'add_download']);

  // Verify media.ts Content-Range parsing, segment suppression, and synced default excluded sites.
  const mediaMod = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/media.ts'), {
    module: mediaMod,
    exports: mediaMod.exports,
    Date,
    URL,
  });
  const ranged = mediaMod.exports.parseMediaCandidate({
    tabId: 1,
    url: 'https://cdn.example.test/movie.mp4',
    responseHeaders: [
      { name: 'Content-Type', value: 'video/mp4' },
      { name: 'Content-Range', value: 'bytes 0-1023/10485760' },
    ],
  });
  assert.equal(ranged.content_length, 10485760);
  const seg = mediaMod.exports.parseMediaCandidate({
    tabId: 1,
    url: 'https://cdn.example.test/seg-001.ts',
    responseHeaders: [{ name: 'Content-Type', value: 'video/mp2t' }],
  });
  assert.equal(seg, null);

  const prioritized = mediaMod.exports.prioritizeMediaItems([
    { id: 'ts', tab_id: 1, url: 'https://cdn.example.test/full.ts', mime_type: 'video/mp2t', detected_at: 2 },
    { id: 'pl', tab_id: 1, url: 'https://cdn.example.test/index.m3u8', mime_type: 'application/vnd.apple.mpegurl', detected_at: 1 },
  ]);
  assert.equal(prioritized.length, 1);
  assert.equal(prioritized[0].id, 'pl');

  const interceptMod = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/interception.ts'), {
    module: interceptMod,
    exports: interceptMod.exports,
    URL,
  });
  assert.equal(interceptMod.exports.DEFAULT_EXCLUDED_SITES.length, 11);
  assert.equal(interceptMod.exports.DEFAULT_EXCLUDED_SITES.includes('*.delivery.mp.microsoft.com'), true);
  assert.equal(interceptMod.exports.DEFAULT_EXCLUDED_SITES.includes('addons.mozilla.org'), true);
});

test('floating video controls exclude restricted hostnames and embeds, without matching lookalikes', async () => {
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/content/overlay.ts'), {
    module, exports: module.exports, window: { self: {}, top: {} }, document: { querySelectorAll: () => [] },
  });
  const { isRestrictedVideoHost } = module.exports;
  for (const host of ['youtube.com', 'WWW.YouTube.com.', 'music.youtube.com', 'youtu.be', 'www.youtube-nocookie.com']) {
    assert.equal(isRestrictedVideoHost(host), true, host);
  }
  for (const host of ['notyoutube.com', 'youtube.com.example.org', 'example.test']) {
    assert.equal(isRestrictedVideoHost(host), false, host);
  }
});
