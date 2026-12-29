// Run after npm run build. A temporary Chrome profile and mock transport keep
// this smoke test independent of the user's queue, downloads and clipboard.
import { createServer } from 'node:http';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';

function fixture() {
  const jobs = ['active', 'failed', 'completed', 'waiting_network'].map((status, i) => ({
    id: String(i), status, filename: 'test-' + i + '.mp4', category: 'Video',
    url: 'https://example.com/' + i + '.mp4', final_path: 'test-' + i + '.mp4',
    total_size: 1000, downloaded_bytes: 10, created_at: 10 - i, next_retry_at: Date.now() / 1000 + 60,
  }));
  let settings = { polite: { enabled: false }, budget: {}, schedule: {}, routing_mode: 'auto' };
  window.addEventListener('error', e => document.body.dataset.error = e.message);
  window.calls = [];
  window.fetch = async (path, init) => {
    calls.push(path);
    if (path.endsWith('/settings') && init?.method === 'PUT') {
      settings = JSON.parse(init.body);
      window.saved = settings;
    }
    const data = path.endsWith('/settings') ? settings : { jobs, files: [], report: {}, interfaces: [], tools: [], browsers: [], registered_origins: {} };
    return new Response(JSON.stringify(data));
  };
  window.WebSocket = class { close() {} };
  window.reads = 0;
  Object.defineProperty(navigator, 'clipboard', { value: {
    readText: async () => { reads++; return 'https://example.com/new.zip'; },
  } });
}

async function exercise() {
  const q = (s) => document.querySelector(s);
  const tick = () => new Promise((done) => setTimeout(done, 45));
  const key = async (key, options = {}) => {
    document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...options }));
    await tick();
  };
  const drop = async (item) => {
    const dataTransfer = new DataTransfer();
    if (typeof item === 'string') dataTransfer.setData('text/plain', item);
    else dataTransfer.items.add(item);
    for (const type of ['dragenter', 'dragover', 'drop']) {
      document.body.dispatchEvent(new DragEvent(type, { dataTransfer, bubbles: true, cancelable: true }));
    }
    await tick();
  };
  let passed = 0;
  const check = (ok, label) => {
    if (!ok) throw Error(label);
    passed++;
  };
  const dialog = () => q('[role="dialog"]');
  const selected = () => document.querySelectorAll('[data-job-id][aria-selected="true"]').length;
  const click = async (s) => {
    check(q(s), 'Missing ' + s);
    q(s).click();
    await tick();
  };
  try {
    await tick();
    for (let i = 0; i < 16 && !q('[data-job-id]'); i++) await tick();
    window.dispatchEvent(new Event('focus'));
    check(reads === 0, 'clipboard must default off');
    await key('ArrowDown');
    await key('ArrowDown', { shiftKey: true });
    check(selected() === 2, 'keyboard range');
    await key('ArrowUp', { shiftKey: true });
    check(selected() === 1, 'shrink selection');
    await key(' ');
    check(calls.some(p => p.endsWith('/0/pause')), 'Space pauses the selected download');
    await key('Enter', { altKey: true });
    check(q('[aria-label="Download details"]'), 'details');
    await key('Escape');
    await key('Delete', { shiftKey: true });
    check(q('[role="alertdialog"]') && !calls.some(p => p.includes('delete_file')), 'confirm before delete');
    await key('Escape');
    await key('f', {ctrlKey: true});
    const input = q('#download-search');
    check(document.activeElement === input, 'Ctrl+F');
    await key('Delete');
    await key('n', {ctrlKey: true});
    check(!dialog() && !calls.some(p => p.includes('delete_file')), 'typing guard');
    const search = async (v) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(input, v);
      input.dispatchEvent(new Event('input', { bubbles: true }));
      await tick();
    };
    await search('test status:failed type:mp4 host:example.com');
    input.blur();
    await key('a', {ctrlKey: true});
    check(selected() === 1 && q('[data-job-id="1"]'), 'visible selection and search');
    await search('');
    for (const view of ['Table', 'Cards']) {
      await click('[title="' + view + ' view"]');
      q('[data-job-id="2"]').dispatchEvent(new MouseEvent('contextmenu', {clientX: innerWidth - 1, clientY: innerHeight - 1, bubbles: true}));
      await tick();
      const box = q('[role="menu"]').getBoundingClientRect();
      check(box.right <= innerWidth && box.bottom <= innerHeight && box.top >= 0 && box.left >= 0, 'menu bounds');
      check(document.querySelectorAll('[role="menuitem"]').length === 12, 'menu actions');
      await key('Escape');
      check(!q('[role="menu"]'), 'close menu');
    }
    await key('Enter');
    check(calls.some(p => p.endsWith('/2/open-file')), 'open file');
    await key('o', { ctrlKey: true, shiftKey: true });
    check(calls.some(p => p.endsWith('/2/open-folder')), 'show in folder');
    await key('Delete');
    check(calls.some(p => p.endsWith('/2?delete_file=false')), 'Delete preserves the file');
    await key('n', { ctrlKey:true, isComposing:true });
    check(!dialog(), 'IME guard');
    await key('n', { ctrlKey:true });
    check(dialog(), 'Ctrl+N');
    await key('Escape');
    await drop('https://example.com/2.mp4');
    check(dialog()?.innerText.includes('Download Another Copy'), 'duplicate detected');
    await key('Escape');
    await drop('magnet:?xt=urn:btih:0123456789012345678901234567890123456789');
    check(dialog()?.innerText.includes('Add torrent'), 'magnet');
    await key('Escape');
    await drop(new File(['test'], 'demo.torrent'));
    check(dialog()?.innerText.includes('Add torrent'), 'torrent file');
    await key('Escape');
    await drop(new File(['https://example.com/a.zip\nhttps://example.com/b.zip'], 'urls.txt'));
    check(dialog()?.innerText.includes('Add 2 links'), 'batch');
    await key('Escape');
    for (const title of ['Throughput and latency', 'Speed cap and Adaptive Limit', 'Route']) {
      await click('footer button[title^="' + title + '"]');
      check(dialog(), title);
      if (title.startsWith('Speed cap')) {
        await click('footer [role="dialog"] button:nth-of-type(3)');
        check(window.saved?.global_limit_bps === 5 * 1024 * 1024, 'apply speed cap');
        await click('footer [role="dialog"] div button');
        check(window.saved?.polite.enabled, 'enable adaptive limit');
      }
      if (title === 'Route') {
        await click('footer [role="dialog"] button:nth-of-type(2)');
        check(window.saved?.routing_mode === 'direct_multi_nic' && window.saved.polite.enabled,
          'change route without losing adaptive limit');
      }
      await key('Escape');
    }
    await click('[title="Toggle theme"]');
    check(!document.documentElement.classList.contains('dark'), 'light theme');
    for (const title of ['Media','Torrents','Scheduler','Network','Settings']) {
      await click('[title="' + title + '"]');
      check(q('.tool-view')?.innerText.trim(), title);
    }
    const opt = [...document.querySelectorAll('label')].find(el => el.textContent.includes('Detect download links'));
    check(opt, 'clipboard option');
    opt.querySelector('input').click();
    await tick();
    Object.defineProperty(document, 'hasFocus', { value: () => true });
    window.dispatchEvent(new Event('focus'));
    await tick();
    check(reads === 1 && q('[role="status"]')?.innerText.includes('new.zip') && !dialog(), 'clipboard offer');
    opt.querySelector('input').click();
    await tick();
    check(!q('[role="status"]'), 'opt-out dismisses offer');
    document.body.dataset.result = 'PASS ' + passed;
  } catch (e) {
    document.body.dataset.result = 'FAIL ' + passed + ' ' + e.message + " " + selected() + " selected, " + document.body.innerText.slice(0,140) + " " + document.body.dataset.error;
  }
}

const ui = fileURLToPath(new URL('../../internal/daemon/webui/', import.meta.url));
const browser = process.env.CHROME_PATH || [
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
].find(existsSync);
assert(browser, 'Set CHROME_PATH to a Chromium executable');
const html = readFileSync(join(ui, 'index.html'), 'utf8')
  .replace('<head>', '<head><script>(' + fixture + ')()</script>')
  .replace('</body>', '<script>window.addEventListener("load",' + exercise + ')</script></body>');
const server = createServer((req, res) => {
  if (req.url === '/') return res.end(html);
  if (!/^\/assets\/[\w-]+\.(js|css)$/.test(req.url)) return res.writeHead(404).end();
  res.setHeader('Content-Type', req.url.endsWith('.css') ? 'text/css' : 'text/javascript');
  res.end(readFileSync(join(ui, req.url)));
});
server.listen(0, '127.0.0.1');
await once(server, 'listening');
const profile = mkdtempSync(resolve('.nexora-ui-test-'));
try {
  const child = spawn(browser, ['--headless', '--disable-background-networking', '--disable-extensions',
    '--no-first-run', '--user-data-dir=' + profile, '--window-size=1050,660', '--virtual-time-budget=6500',
    '--dump-dom', 'http://127.0.0.1:' + server.address().port + '/'], { windowsHide: true, timeout: 30000 });
  let output = '';
  let errors = '';
  child.stdout.on('data', data => { output += data; });
  child.stderr.on('data', data => { errors += data; });
  const [code] = await once(child, 'close');
  assert.equal(code, 0, errors.slice(-500));
  const result = /<body[^>]+data-result="([^"]+)"/.exec(output)?.[1];
  assert(result?.startsWith('PASS'), result || errors.slice(-500) || 'UI did not finish');
  console.log(result + ' desktop checks');
} finally {
  server.close();
  if (profile.startsWith(resolve('.nexora-ui-test-'))) rmSync(profile, {recursive:true, force:true, maxRetries:5});
}
