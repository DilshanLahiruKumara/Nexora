import test from 'node:test';
import assert from 'node:assert/strict';
import vm from 'node:vm';
import { build } from 'esbuild';

async function bundle(file) {
  const result = await build({ entryPoints: [file], bundle: true, write: false, format: 'cjs', platform: 'browser', target: 'es2022' });
  return result.outputFiles[0].text;
}

test('uncertain response retains request ID for an idempotent retry without saving credentials', async () => {
  const records = {};
  const sent = [];
  let attempt = 0;
  const chrome = {
    storage: { local: { set: async (values) => Object.assign(records, values) } },
    runtime: { sendNativeMessage: async (_host, msg) => {
      sent.push(msg);
      if (++attempt === 1) throw new Error('response lost');
      return { version: 1, request_id: msg.request_id, ok: true, payload: { job_id: 'job-1' } };
    } },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/native.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => 'fixed' }, Date, Error });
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
  const chrome = { storage: { local: { set: async () => { throw new Error('storage unavailable'); } } }, runtime: { sendNativeMessage: async () => { sent = true; } } };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/native.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => 'fixed' }, Date, Error });
  await assert.rejects(module.exports.sendAddDownload({ url: 'https://example.test/' }));
  assert.equal(sent, false);
});

test('worker fails open before settings hydration or when method is unknown', async () => {
  const event = () => ({ addListener() {} });
  let onCreated;
  let pauseCalls = 0;
  const chrome = {
    storage: { local: { get: async () => ({}) }, onChanged: event() },
    runtime: { onInstalled: event(), onStartup: event(), onMessage: event() },
    tabs: { onRemoved: event(), onUpdated: event() },
    webRequest: { onBeforeRequest: event(), onHeadersReceived: event() },
    contextMenus: { onClicked: event() },
    alarms: { onAlarm: event() },
    downloads: { onCreated: { addListener(fn) { onCreated = fn; } }, pause() { pauseCalls++; } },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => 'fixed' }, Date, URL, setTimeout, clearTimeout, AbortController, navigator: {} });
  onCreated({ id: 1, url: 'https://example.test/file.zip', fileSize: 1234, filename: 'file.zip' });
  await Promise.resolve();
  onCreated({ id: 2, url: 'https://example.test/other.zip', fileSize: 1234, filename: 'other.zip' });
  assert.equal(pauseCalls, 0);
});

test('method tracking rejects unknown, expired, ambiguous and POST-redirected downloads', async () => {
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/request_methods.ts'), { module, exports: module.exports, Date });
  const methods = new module.exports.RecentRequestMethods(100);
  assert.equal(methods.isUnambiguousGet('https://x/a', 'https://x/a', 1), false);
  methods.record('https://x/a', 'GET', 'r1', 10);
  methods.record('https://x/b', 'GET', 'r1', 11);
  assert.equal(methods.isUnambiguousGet('https://x/a', 'https://x/b', 12), true);
  methods.record('https://x/a', 'POST', 'r1', 13);
  assert.equal(methods.isUnambiguousGet('https://x/a', 'https://x/b', 14), false);
  methods.record('https://x/c', 'GET', 'r2', 15);
  methods.record('https://x/c', 'GET', 'r3', 16);
  assert.equal(methods.isUnambiguousGet('https://x/c', 'https://x/c', 17), false);
  assert.equal(methods.isUnambiguousGet('https://x/b', 'https://x/b', 200), false);
});

async function autoHandoffModule() {
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/auto_handoff.ts'), { module, exports: module.exports, Date, Error, AbortController, setTimeout, clearTimeout });
  return module.exports;
}

function makeOps(response) {
  const calls = [];
  const ops = {
    persist: async (state) => { calls.push(`persist:${state}`); },
    scheduleRecovery: async () => { calls.push('schedule'); },
    pause: async () => { calls.push('pause'); },
    resume: async () => { calls.push('resume'); },
    cancel: async () => { calls.push('cancel'); },
    erase: async () => { calls.push('erase'); },
    clear: async () => { calls.push('clear'); },
    report: async (message) => { calls.push(`report:${message}`); },
    send: async () => { calls.push('send'); return response; },
    timeoutMs: 10,
  };
  return { calls, ops };
}

test('automatic handoff pauses before sending and cancels only on acceptance', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: true, version: 1 });
  await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.deepEqual(calls, ['persist:pausing', 'schedule', 'pause', 'persist:paused', 'send', 'persist:accepted', 'cancel', 'erase', 'clear']);
});

test('rejected and timed out handoffs resume rather than cancel', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  for (const timeout of [false, true]) {
    const { calls, ops } = makeOps({ ok: false, version: 1, error: 'offline' });
    if (timeout) ops.send = () => new Promise(() => {});
    await runPausedHandoff({ url: 'https://example.test/' }, ops);
    assert.equal(calls.includes('resume'), true);
    assert.equal(calls.includes('cancel'), false);
    assert.equal(calls.some((call) => call.startsWith('report:')), true);
  }
});

test('pause failure does not send; resume failure remains recoverable and visible', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const first = makeOps({ ok: true, version: 1 });
  first.ops.pause = async () => { throw new Error('not pausable'); };
  await runPausedHandoff({ url: 'https://example.test/' }, first.ops);
  assert.equal(first.calls.includes('send'), false);
  assert.equal(first.calls.includes('cancel'), false);
  const second = makeOps({ ok: false, version: 1, error: 'offline' });
  second.ops.resume = async () => { throw new Error('cannot resume'); };
  await runPausedHandoff({ url: 'https://example.test/' }, second.ops);
  assert.equal(second.calls.includes('clear'), false);
  assert.equal(second.calls.some((call) => call.includes('could not be resumed')), true);
});

test('accepted GET follows pause, durable send, cancel, erase; POST and excluded sites fail open', async () => {
  const callbacks = {};
  const event = (name) => ({ addListener(fn) { callbacks[name] = fn; } });
  const records = { interceptionSettings: { enabled: true, excludedSites: ['blocked.test'] } };
  const calls = [];
  const chrome = {
    storage: {
      local: {
        get: async (key) => key === null ? { ...records } : { [key]: records[key] },
        set: async (values) => Object.assign(records, values),
        remove: async (key) => { delete records[key]; },
      },
      onChanged: event('storage'),
    },
    runtime: {
      onInstalled: event('installed'), onStartup: event('startup'), onMessage: event('message'),
      sendNativeMessage: async (_host, msg) => { calls.push(msg.type); return { version: 1, request_id: msg.request_id, ok: true, payload: msg.type === 'add_download' ? { job_id: 'job-1' } : {} }; },
    },
    tabs: { onRemoved: event('removed'), onUpdated: event('updated') },
    webRequest: { onBeforeRequest: event('before'), onHeadersReceived: event('headers') },
    contextMenus: { onClicked: event('clicked') },
    alarms: { onAlarm: event('alarm'), create: async () => { calls.push('alarm'); }, clear: async () => true },
    downloads: {
      onCreated: event('created'),
      pause: async () => { calls.push('pause'); },
      cancel: async () => { calls.push('cancel'); },
      erase: async () => { calls.push('erase'); },
      resume: async () => { calls.push('resume'); },
    },
    action: { setBadgeText: async () => {} },
    cookies: { getAll: async () => [] },
  };
  const module = { exports: {} };
  let serial = 0;
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => `id-${++serial}` }, Date, URL, setTimeout, clearTimeout, AbortController, navigator: {} });
  await new Promise((resolve) => setTimeout(resolve, 0));
  callbacks.before({ url: 'https://example.test/a.zip', method: 'POST', requestId: 'post' });
  callbacks.created({ id: 1, url: 'https://example.test/a.zip', fileSize: 100, filename: 'a.zip' });
  callbacks.before({ url: 'https://blocked.test/a.zip', method: 'GET', requestId: 'blocked' });
  callbacks.created({ id: 2, url: 'https://blocked.test/a.zip', fileSize: 100, filename: 'a.zip' });
  callbacks.before({ url: 'https://example.test/update.crx', method: 'GET', requestId: 'extension' });
  callbacks.created({ id: 4, url: 'https://example.test/update.crx', fileSize: 100, filename: 'update.crx' });
  callbacks.created({ id: 5, url: 'blob:https://example.test/a', fileSize: 100, filename: 'blob.zip' });
  callbacks.storage({ interceptionSettings: { newValue: { enabled: false } } }, 'local');
  callbacks.before({ url: 'https://example.test/off.zip', method: 'GET', requestId: 'off' });
  callbacks.created({ id: 6, url: 'https://example.test/off.zip', fileSize: 100, filename: 'off.zip' });
  callbacks.storage({ interceptionSettings: { newValue: { enabled: true, excludedSites: ['blocked.test'] } } }, 'local');
  callbacks.before({ url: 'https://example.test/b.zip', method: 'GET', requestId: 'get' });
  callbacks.created({ id: 3, url: 'https://example.test/b.zip', fileSize: 100, filename: 'b.zip' });
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.deepEqual(calls, ['ping', 'alarm', 'pause', 'add_download', 'cancel', 'erase']);
});

test('timeout aborts a late handoff before it is sent', async () => {
  const records = {};
  let sent = false;
  const chrome = { storage: { local: { set: async (values) => Object.assign(records, values) } }, runtime: { sendNativeMessage: async () => { sent = true; } } };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/shared/native.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => 'fixed' }, Date, Error });
  const controller = new AbortController();
  controller.abort();
  const result = await module.exports.sendAddDownload({ url: 'https://example.test/' }, 'id', controller.signal);
  assert.equal(result.ok, false);
  assert.equal(sent, false);
});

test('failed cancellation resumes the original and warns about a possible duplicate', async () => {
  const { runPausedHandoff } = await autoHandoffModule();
  const { calls, ops } = makeOps({ ok: true, version: 1 });
  ops.cancel = async () => { calls.push('cancel'); throw new Error('cancel failed'); };
  await runPausedHandoff({ url: 'https://example.test/' }, ops);
  assert.equal(calls.includes('resume'), true);
  assert.equal(calls.includes('erase'), false);
  assert.equal(calls.some((call) => call.includes('may have succeeded')), true);
});

test('worker restart resumes a previously paused original', async () => {
  const event = () => ({ addListener() {} });
  const records = { 'auto-handoff:55': { id: 55, state: 'paused' } };
  const calls = [];
  const chrome = {
    storage: { local: {
      get: async (key) => key === null ? { ...records } : { [key]: records[key] },
      set: async (values) => Object.assign(records, values),
      remove: async (key) => { delete records[key]; },
    }, onChanged: event() },
    runtime: { onInstalled: event(), onStartup: event(), onMessage: event() },
    tabs: { onRemoved: event(), onUpdated: event() },
    webRequest: { onBeforeRequest: event(), onHeadersReceived: event() },
    contextMenus: { onClicked: event() },
    alarms: { onAlarm: event(), clear: async () => true },
    downloads: { onCreated: event(), resume: async (id) => { calls.push(id); } },
    action: { setBadgeText: async () => {} },
  };
  const module = { exports: {} };
  vm.runInNewContext(await bundle('src/background/service_worker.ts'), { module, exports: module.exports, chrome, crypto: { randomUUID: () => 'fixed' }, Date, URL, setTimeout, clearTimeout, AbortController, navigator: {} });
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.deepEqual(calls, [55]);
  assert.equal(records['auto-handoff:55'], undefined);
  assert.equal(records.lastHandoff.state, 'uncertain');
});
