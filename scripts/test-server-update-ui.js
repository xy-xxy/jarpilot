// Run: node scripts/test-server-update-ui.js. BROWSER_BIN may point to Chrome/Chromium.
// Real browser DOM and timers, mocked upgrade API; no server binaries are replaced.
const fs = require('fs');
const os = require('os');
const path = require('path');
const vm = require('vm');
const { spawn } = require('child_process');

const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.updateTest = { confirm: true, prompts: [], uploads: [], inits: [], chunks: [], cancels: 0, reloads: 0, statusReads: 0, aborts: 0, holdChunk: false, heldChunks: 0, droppedChunks: 0,
  status: { id: 'job', state: 'preparing' }, statusMode: 'normal',
  info: { version: '1.0', sysinfo: { os: 'linux', arch: 'amd64' }, upgrade: { supported: true, busy: false, mode: 'service' } } };
const mockResponse = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });
window.confirm = text => { updateTest.prompts.push(text); return updateTest.confirm; };
window.fetch = async (url, options = {}) => {
  if (url === '/api/me') return mockResponse({ role: 'admin' });
  if (url === '/api/nodes') return mockResponse([]);
  if (url === '/api/dial') return mockResponse({ endpoints: [] });
  if (url === '/api/operations') return mockResponse({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url === '/api/server/info') return mockResponse(updateTest.info);
  if (url.startsWith('/api/operations/mine')) return mockResponse({ active: [] });
  if (url === '/api/server/upgrade?upload_stage=init') {
    updateTest.inits.push(JSON.parse(options.body));
    return mockResponse({ upload_id: '0123456789abcdef.bin', chunk_size: 2097152, chunks: 1 }, 201);
  }
  if (url === '/api/server/upgrade?upload_stage=chunk') {
    updateTest.chunks.push(options.headers);
    // A chunk on its way until the upload is paused or ended.
    if (updateTest.holdChunk) {
      updateTest.heldChunks++;
      await new Promise((resolve, reject) => options.signal.addEventListener('abort', () => { updateTest.droppedChunks++; reject(new DOMException('Aborted', 'AbortError')); }, { once: true }));
    }
    return mockResponse({ index: 0 });
  }
  if (url === '/api/server/upgrade?upload_stage=cancel') { updateTest.cancels++; return mockResponse({ cancelled: true }); }
  if (url === '/api/server/upgrade') return new Promise(resolve => updateTest.uploads.push({
    headers: options.headers, finish: (data, status) => resolve(mockResponse(data, status)) }));
  if (url === '/api/server/upgrade/status') {
    updateTest.statusReads++;
    if (updateTest.statusMode === 'disconnect') throw new Error('connection refused');
    if (updateTest.statusMode === 'hang') return new Promise((resolve, reject) => {
      options.signal.addEventListener('abort', () => { updateTest.aborts++; reject(new DOMException('Aborted', 'AbortError')); });
    });
    return mockResponse(updateTest.status);
  }
  throw new Error('Unexpected API: ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const button = () => document.getElementById('serverUpgradeBtn');
  const buttonDisabled = () => button().querySelector('input').disabled;
  const message = () => document.getElementById('serverUpgradeStatus').textContent;
  const file = new File(['binary'], 'jarpilot-server-linux-amd64');
  const finishUpload = (upload, data, status = 202) => upload.finish(data, status);
  const until = async (condition, label) => {
    for (let i = 0; i < 200 && !condition(); i++) await sleep(10);
    assert(condition(), label);
  };
  const accepted = () => ({ result: 'updating', upgrade_id: 'job', new_version: '2.0', sha256: 'abc' });
  reloadServerUI = () => { updateTest.reloads++; };
  await refresh();
  await loadServerInfo();
  await sleep(0);
  assert(button() && !buttonDisabled(), 'admin upgrade entry missing');
  assert(document.getElementById('serverUpgradeReason').textContent.includes('linux/amd64'), 'platform missing');
  myRole = 'viewer'; renderServerUpgrade();
  assert(document.getElementById('serverUpgradeButtonSlot').hidden && button().querySelector('input').disabled, 'viewer can use upgrade entry');
  await uploadServerUpgrade(file);
  assert(updateTest.uploads.length === 0, 'viewer started upload');
  myRole = 'admin';
  updateTest.info.upgrade = { supported: false, reason: 'foreground helper unavailable', busy: false, mode: 'foreground' };
  await loadServerInfo();
  assert(button().querySelector('input').disabled && document.getElementById('serverUpgradeReason').textContent.includes('foreground helper unavailable'), 'unsupported reason missing: ' + document.getElementById('serverUpgradeReason').textContent);
  updateTest.info.upgrade = { supported: true, busy: false, mode: 'service' };
  await loadServerInfo();

  updateTest.confirm = false;
  await uploadServerUpgrade(file);
  assert(updateTest.uploads.length === 0 && !buttonDisabled(), 'cancel started upload');
  updateTest.confirm = true;
  const rejected = uploadServerUpgrade(file);
  await uploadServerUpgrade(file);
  await until(() => updateTest.uploads.length === 1, 'staged upload did not reach the final request');
  await sleep(50);
  assert(updateTest.uploads.length === 1 && updateTest.inits.length === 1, 'duplicate upload allowed: ' + updateTest.uploads.length);
  const upload = updateTest.uploads[0];
  assert(updateTest.inits[0].size === file.size && updateTest.inits[0].filename === file.name, 'wrong staged upload init');
  assert(updateTest.chunks.length === 1 && updateTest.chunks[0]['X-JarPilot-Upload-ID'] === '0123456789abcdef.bin', 'chunk sent without upload id');
  assert(upload.headers['X-JarPilot-Staged-Upload'] === '0123456789abcdef.bin', 'final request missing staged upload id');
  const prompt = updateTest.prompts[updateTest.prompts.length - 1];
  assert(prompt.includes('短暂中断') && prompt.includes('业务服务不会') && prompt.includes('linux/amd64'), 'confirmation omitted operational impact/platform');
  assert(message().includes('分片上传控制端文件'), 'upload progress missing: ' + message());
  await sleep(5200);
  assert(svUpgrade.busy && buttonDisabled(), 'five-second page refresh reset upload busy');
  builtFor = null; renderMain();
  assert(buttonDisabled(), 'home remount reset busy');
  finishUpload(upload, { error: 'wrong platform' }, 400);
  await rejected;
  assert(!buttonDisabled() && message().includes('wrong platform'), 'upload failure did not restore entry/report error');
  assert(document.getElementById('prog').style.display === 'none', 'progress bar left after the failed upload');

  // Pausing shows in the card; a paused upload is ended without continuing it.
  updateTest.holdChunk = true;
  const paused = uploadServerUpgrade(file);
  await until(() => updateTest.heldChunks === 1, 'chunk of the upload to pause did not start');
  assert(!document.getElementById('progPause').hidden && document.getElementById('progPause').textContent === '暂停上传', 'pause button missing while uploading the Server');
  document.getElementById('progPause').click();
  assert(message() === '上传已暂停（0%）' && svUpgrade.busy && buttonDisabled(), 'card does not show the paused upload: ' + message());
  await sleep(50);
  assert(updateTest.droppedChunks === 1 && updateTest.heldChunks === 1 && message() === '上传已暂停（0%）', 'paused upload kept sending');
  document.getElementById('progPause').click();
  await until(() => updateTest.heldChunks === 2, 'continued upload did not send its chunk again');
  assert(message() === '分片上传控制端文件：0%', 'card does not show the continued upload: ' + message());
  document.getElementById('progPause').click();
  const cancelsBefore = updateTest.cancels;
  document.getElementById('progCancel').click();
  await paused;
  assert(!buttonDisabled() && message().includes('上传已终止') && updateTest.cancels === cancelsBefore + 1 && updateTest.uploads.length === 1, 'ending the paused upload: ' + message());
  assert(document.getElementById('prog').style.display === 'none' && document.getElementById('progPause').hidden && document.getElementById('progCancel').hidden, 'progress bar left after ending the paused upload');
  updateTest.holdChunk = false;

  const waiting = uploadServerUpgrade(file);
  await until(() => updateTest.uploads.length === 2, 'second staged upload did not reach the final request');
  finishUpload(updateTest.uploads[1], accepted());
  await waiting;
  await sleep(0);
  assert(svUpgrade.busy && buttonDisabled() && updateTest.reloads === 0, '202 incorrectly treated as success');
  assert(sessionStorage.getItem('jp_server_upgrade').includes('job'), 'accepted task not persisted');
  updateTest.status = { id: 'older-job', state: 'succeeded', new_version: 'old' };
  await sleep(2100);
  assert(updateTest.reloads === 0 && svUpgrade.busy, 'wrong task result accepted');
  updateTest.statusMode = 'disconnect';
  await sleep(2100);
  assert(message().includes('等待恢复') && svUpgrade.busy, 'restart disconnect not handled');
  updateTest.statusMode = 'normal';
  updateTest.status = { id: 'job', state: 'restarting', message: 'helper starting' };
  await sleep(2100);
  assert(svUpgrade.phase === 'restarting' && message().includes('helper starting'), 'restarting status not shown');
  updateTest.status = { id: 'job', state: 'rolling_back', message: 'restoring previous binary' };
  await sleep(2100);
  assert(svUpgrade.phase === 'rolling_back' && message().includes('正在回滚并恢复旧版本') && message().includes('restoring previous binary'), 'rolling-back status not shown');
  assert(svUpgrade.busy && buttonDisabled() && updateTest.reloads === 0, 'rolling back was treated as a terminal result');
  updateTest.status = { id: 'job', state: 'rolled_back', previous_version: '1.0', message: 'startup check failed' };
  await sleep(2100);
  assert(!buttonDisabled() && message().includes('已回滚到 1.0') && message().includes('startup check failed'), 'rollback not reported/unlocked');
  assert(updateTest.reloads === 0 && !sessionStorage.getItem('jp_server_upgrade'), 'rollback caused reload or left persisted busy');

  updateTest.status = { id: 'job', state: 'failed', message: 'disk full' };
  startServerUpgradeWatch('job');
  await sleep(0);
  assert(!buttonDisabled() && message().includes('disk full'), 'failed state did not restore entry');
  updateTest.status = { id: 'job', state: 'preparing' };
  svUpgrade.message = '';
  sessionStorage.setItem('jp_server_upgrade', JSON.stringify({ id: 'job', deadline: Date.now() + 120000 }));
  restoreServerUpgradeWatch();
  await sleep(0);
  assert(svUpgrade.busy && buttonDisabled(), 'accepted task was not restored after page reload');
  updateTest.status = { id: 'job', state: 'succeeded', new_version: '2.0' };
  await sleep(3000);
  assert(updateTest.reloads === 1 && message().includes('升级成功') && !sessionStorage.getItem('jp_server_upgrade'), 'success did not load new UI exactly once');

  updateTest.statusMode = 'hang';
  startServerUpgradeWatch('job');
  await sleep(121000);
  assert(updateTest.aborts > 0, 'hung status query was not aborted');
  assert(!svUpgrade.busy && svUpgrade.phase === 'unknown' && message().includes('尚未确认升级结果'), 'two-minute polling limit missing');
  const statusReads = updateTest.statusReads;
  await sleep(3000);
  assert(updateTest.statusReads === statusReads, 'polling continued after two-minute limit');
  assert(updateTest.reloads === 1, 'timeout claimed success/reloaded');
  applyPageRefresh(0);
  if (svTimer) clearInterval(svTimer);
  document.documentElement.setAttribute('data-server-update-test', 'PASS');
})().catch(error => {
  document.documentElement.setAttribute('data-server-update-test', 'FAIL');
  const result = document.createElement('pre');
  result.id = 'server-update-test-error'; result.textContent = error.stack; document.body.appendChild(result);
});
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-server-update-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, [
        '--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking',
        '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage',
        '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=160000', 'file://' + page,
      ], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return;
        done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser test timed out: ' + stderr)), 30000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; });
      child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-server-update-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="server-update-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'Browser tests did not complete');
    }
    console.log('PASS: syntax; admin/viewer/support; confirmation; staged upload/progress; pause/continue/end shown in the card; refresh-safe busy; 202/polling; task identity; disconnect/restart/rollback/failure/success; reload recovery; request and two-minute timeout.');
  } finally {
    fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
