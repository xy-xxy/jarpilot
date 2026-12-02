// node scripts/test-transfer-limit-ui.js; BROWSER_BIN may select Chrome/Chromium.
// The "传输限速" tile of the Server card: the super administrator opens it and
// saves the limits, which take effect at once; other accounts only read them.
// An upload sends its slices no faster than the limit the Server gives, and
// distribution progress names the send limit.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const role = parent.transferTestScenario === 'operator' ? 'operator' : 'admin';
window.tl = { calls: [], chunkStarts: [], limits: { upload_bytes_per_second: 0, send_bytes_per_second: 0 }, rateLimit: 0, deployWait: 0 };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = typeof options.body === 'string' && options.body ? JSON.parse(options.body) : undefined;
  tl.calls.push({ url, method, body });
  if (url === '/api/server/transfer-limit' && method === 'GET') return response(tl.limits);
  if (url === '/api/server/transfer-limit' && method === 'PUT') { tl.limits = body; return response(tl.limits); }
  if (url.includes('upload_stage=init')) return response({ upload_id: '0123456789abcdef.bin', chunk_size: 65536, chunks: Math.ceil(body.size / 65536), rate_limit: tl.rateLimit }, 201);
  if (url.includes('upload_stage=chunk')) { tl.chunkStarts.push(performance.now()); tl.progressText = document.getElementById('progText').textContent; return response({}); }
  if (url.includes('upload_stage=cancel')) return response({ cancelled: true });
  if (url.startsWith('/api/operations/mine')) {
    const client = new URL(url, 'http://x').searchParams.get('client_id');
    return response({ active: client && tl.deployWait ? [{ id: 'op1', client_id: client, transfer_total: 4194304, transfer_bytes: 1048576, transfer_node: 'app-01', transfer_workers: 2 }] : [], send_limit: tl.limits.send_bytes_per_second });
  }
  if (url === '/api/nodes/n1/machine-files/upload' && method === 'POST') { await new Promise(resolve => setTimeout(resolve, tl.deployWait)); return response({ result: 'ok' }); }
  if (url === '/api/me') return response({ role, username: role, csrf: 'csrf', all_nodes: 'true' });
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/nodes') return response([]);
  if (url === '/api/children') return response({ children: [], server_id: 'f'.repeat(32) });
  if (url.startsWith('/api/server/info')) return response({ version: '0.67.3', sysinfo: {}, upgrade: { supported: false }, transfer_limit: tl.limits });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.startsWith('/api/events')) return response({ events: [], pending: 0 });
  if (url.startsWith('/api/operations')) return response({ active: [], recent: [] });
  if (url.startsWith('/api/audit')) return response({ entries: [] });
  if (url === '/api/mcp') return response({ enabled: false, lan_only: true, path: '/mcp', accounts: [], tokens: [] });
  if (url.startsWith('/api/releases')) return response({ releases: [] });
  throw new Error('Unexpected API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const until = async (check, message) => { for (let i = 0; i < 300; i++) { if (check()) return; await sleep(10); } throw new Error(typeof message === 'function' ? message() : message); };
  await until(() => typeof myRole === 'string' && myRole, 'identity never loaded');
  await refresh(); await loadServerInfo();
  await until(() => el('svTransferTile'), 'no transfer limit tile');
  assert(el('svTransferTile').innerText.includes('不限速') && el('svTransferTile').innerText.includes('上传 不限速') && el('svTransferTile').innerText.includes('发出 不限速'), 'tile without limits: ' + el('svTransferTile').innerText);
  assert(auditLabel({ path: '/api/server/transfer-limit', method: 'PUT' }) === '修改传输限速', 'operation record label');

  if (role !== 'admin') {
    // Other accounts see the limits but have nothing to open.
    tl.limits = { upload_bytes_per_second: 5242880, send_bytes_per_second: 0 }; await loadServerInfo();
    assert(el('svTransferTile').innerText.includes('已限速') && el('svTransferTile').innerText.includes('上传 5 MB/s'), 'operator tile: ' + el('svTransferTile').innerText);
    assert(!el('svTransferTile').classList.contains('sit-open') && !el('svTransferTile').getAttribute('onclick') && !el('svTransferTile').getAttribute('role'), 'operator tile opens something');
    openTransferDrawer(); await sleep(0);
    assert(!el('transferDrawer').classList.contains('open') && !tl.calls.some(call => call.url === '/api/server/transfer-limit'), 'operator opened the settings');
    applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
    parent.document.documentElement.setAttribute('data-transfer-test', 'PASS');
    return;
  }

  // The tile opens the drawer (by keyboard too), with empty fields for "no limit".
  assert(el('svTransferTile').classList.contains('sit-open') && el('svTransferTile').getAttribute('role') === 'button', 'admin tile is not a button');
  el('svTransferTile').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  await until(() => el('transferDrawer').classList.contains('open') && el('transferUpload'), 'drawer did not open');
  await until(() => tl.calls.some(call => call.url === '/api/server/transfer-limit' && call.method === 'GET'), 'drawer did not read the limits');
  assert(el('transferUpload').value === '' && el('transferSend').value === '' && el('transferUploadHint').textContent === '不限速', 'empty limits not shown as no limit');
  // A reading that comes back while the form is being filled in leaves it alone.
  el('transferUpload').value = '3'; el('transferUpload').dispatchEvent(new Event('input'));
  tl.limits = { upload_bytes_per_second: 1048576, send_bytes_per_second: 0 };
  openTransferDrawer(); el('transferUpload').value = '3'; el('transferUpload').dispatchEvent(new Event('input'));
  await sleep(50);
  assert(el('transferUpload').value === '3' && el('svTransferTile').innerText.includes('上传 1 MB/s'), 'a late reading wiped the form or was not shown on the tile: ' + el('transferUpload').value);
  tl.limits = { upload_bytes_per_second: 0, send_bytes_per_second: 0 };
  // Out of range: says so and sends nothing.
  el('transferUpload').value = '5'; el('transferUpload').dispatchEvent(new Event('input'));
  el('transferSend').value = '0.05'; el('transferSend').dispatchEvent(new Event('input'));
  assert(el('transferUploadHint').textContent === '约 42 Mbit/s' && el('transferSendHint').classList.contains('err-text'), 'hints: ' + el('transferUploadHint').textContent + ' / ' + el('transferSendHint').textContent);
  await saveTransferLimit();
  assert(!tl.calls.some(call => call.method === 'PUT') && el('transferNote').textContent.includes('0.1–10240'), 'an out-of-range limit was sent: ' + el('transferNote').textContent);
  el('transferSend').value = '1.5'; el('transferSend').dispatchEvent(new Event('input'));
  assert(el('transferSendHint').textContent === '约 13 Mbit/s' && !el('transferSendHint').classList.contains('err-text'), 'send hint: ' + el('transferSendHint').textContent);
  await saveTransferLimit();
  const put = tl.calls.find(call => call.method === 'PUT');
  assert(put && put.body.upload_bytes_per_second === 5242880 && put.body.send_bytes_per_second === 1572864, 'saved: ' + JSON.stringify(put && put.body));
  assert(el('transferNote').textContent === '已保存，立即生效' && el('transferUpload').value === '5' && el('transferSend').value === '1.5', 'after saving: ' + el('transferNote').textContent);
  assert(el('svTransferTile').innerText.includes('已限速') && el('svTransferTile').innerText.includes('上传 5 MB/s') && el('svTransferTile').innerText.includes('发出 1.5 MB/s'), 'tile after saving: ' + el('svTransferTile').innerText);
  // A refresh of the Server card keeps them; clearing a field removes that limit.
  await loadServerInfo();
  assert(el('svTransferTile').innerText.includes('发出 1.5 MB/s'), 'refresh lost the limits');
  el('transferSend').value = ''; await saveTransferLimit();
  assert(tl.calls.filter(call => call.method === 'PUT').pop().body.send_bytes_per_second === 0 && el('svTransferTile').innerText.includes('发出 不限速'), 'clearing the send limit');
  closeDrawers();

  // Uploading with a 256 KiB/s limit: 64 KiB slices start a quarter second apart.
  tl.rateLimit = 262144;
  const upload = chunks => { const fd = new FormData(); fd.append('path', '/opt/a.bin'); fd.append('file', new File([new Uint8Array(chunks * 65536)], 'a.bin')); return stagedUploadWithProgress('/api/nodes/n1/machine-files/upload', fd, '上传'); };
  await upload(8);
  const gaps = tl.chunkStarts.slice(1).map((time, i) => time - tl.chunkStarts[i]);
  assert(tl.chunkStarts.length === 8 && gaps.every(gap => gap >= 240), 'slices were not paced: ' + gaps.map(Math.round));
  assert(tl.chunkStarts[7] - tl.chunkStarts[0] >= 1700, 'eight slices went in ' + Math.round(tl.chunkStarts[7] - tl.chunkStarts[0]) + ' ms');
  assert(tl.progressText.includes('（限速 0.25 MB/s）'), 'progress does not name the limit: ' + tl.progressText);
  // Without a limit slices are not spaced out: two start together. (Not the
  // total time: the browser's virtual clock jumps ahead while a file read is
  // pending, so only the spacing the upload itself sets is reliable.)
  tl.rateLimit = 0; tl.chunkStarts = [];
  await upload(8);
  const unlimitedGaps = tl.chunkStarts.slice(1).map((time, i) => time - tl.chunkStarts[i]);
  assert(Math.min(...unlimitedGaps) < 100 && !tl.progressText.includes('限速'), 'unlimited slices were spaced out: ' + unlimitedGaps.map(Math.round));

  // Distribution progress names the Server's send limit.
  tl.limits.send_bytes_per_second = 2097152; tl.deployWait = 1600;
  let distribution = '';
  const watch = setInterval(() => { if (el('progText').textContent.includes('分发到')) distribution = el('progPct').textContent; }, 50);
  await upload(1);
  clearInterval(watch);
  assert(distribution.includes('1.0 MB / 4.0 MB · 限速 2 MB/s'), 'distribution progress: ' + distribution);
  assert(sendLimitNote({ send_limit: 0 }) === '' && sendLimitNote({}) === '', 'no limit is named');
  progHide();

  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  parent.document.documentElement.setAttribute('data-transfer-test', 'PASS');
})().catch(error => { parent.document.documentElement.setAttribute('data-transfer-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'transfer-test-error'; out.textContent = error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-transfer-ui-'));
function runBrowser(page, scenario) {
  return new Promise((resolve, reject) => {
    const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile-' + scenario), '--dump-dom', '--virtual-time-budget=30000', 'file://' + page + '?scenario=' + scenario], { detached: process.platform !== 'win32' });
    let stdout = '', stderr = '', done = false;
    const finish = error => {
      if (done) return; done = true; clearTimeout(timer);
      const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
      const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
      const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
      child.once('close', complete); kill('SIGTERM');
    };
    const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 45000);
    child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
    child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
    child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
  });
}
(async () => {
  try {
    const page = path.join(temp, 'test.html'), inner = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
    fs.writeFileSync(page, '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>window.transferTestScenario=new URLSearchParams(location.search).get("scenario");document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>');
    for (const scenario of ['admin', 'operator']) {
      const result = await runBrowser(page, scenario);
      if (!result.stdout.includes('data-transfer-test="PASS"')) { const failure = result.stdout.match(/<pre id="transfer-test-error">([\s\S]*?)<\/pre>/); throw new Error(scenario + ': ' + (failure ? failure[1] : result.stderr || 'Tests did not finish')); }
    }
    console.log('PASS: the transfer limit tile opens its settings for the super administrator only; limits are checked, saved and shown at once; uploads pace their slices to the limit and distribution progress names it');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
