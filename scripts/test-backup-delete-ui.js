// Run with node scripts/test-backup-delete-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Real backup-row buttons run against a mock API; no npm packages are required.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const makeNode = (id, backupDelete, dirs) => ({ id, name: id === 'n1' ? 'First node' : id === 'n2' ? 'Second node' : 'Older same-version Agent', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, web_backups: true, backup_delete: backupDelete, preserve_upgrade: true,
  services: [{ name: 'app', jar: '/apps/app.jar', state: 'stopped', restarts: 0, web_dirs: dirs }] });
window.deleteTest = { calls: [], deletes: [], pending: [], prepares: [], prompts: [], choices: [], confirm: true, records: new Map(),
  nodes: [makeNode('n1', true, ['/web/dist', '/web/admin']), makeNode('n2', true, ['/srv/site']), makeNode('old', false, [])] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const records = key => {
  if (!deleteTest.records.has(key)) {
    const web = key.includes('/web:'), node = key.split('/')[3], scope = web ? key.split('/').pop().replace(':', '') : 'jar';
    deleteTest.records.set(key, [1, 2, 3].map(i => ({ file: (web ? 'frontend-' : 'app-') + i + (web ? '.zip' : '.jar'), path: '/backups/' + node + '/' + scope + '/' + (web ? 'frontend-' : 'app-') + i + (web ? '.zip' : '.jar'), size: 1024 * i, mod_time: '2026-10-10 12:00:0' + (4 - i) })));
  }
  return deleteTest.records.get(key);
};
window.confirm = text => { deleteTest.prompts.push(text); return deleteTest.confirm; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined;
  deleteTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(deleteTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/remote-web') && method === 'GET') return response({ links: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (method === 'POST' && url.endsWith('/backups/delete')) {
    const web = url.includes('/webdir/'), base = url.replace(web ? '/webdir/backups/delete' : '/backups/delete', '');
    const request = { url, body, key: base + (web ? '/' + body.scope : '/jar') }; deleteTest.deletes.push(request);
    return new Promise(resolve => deleteTest.pending.push({ ...request, resolve }));
  }
  if (method === 'POST' && url.endsWith('/webdir/backup')) return new Promise(resolve => deleteTest.prepares.push({ url, body, resolve }));
  if (url.includes('/webdir/backups?')) {
    const parsed = new URL(url, 'https://test.invalid'), base = parsed.pathname.replace('/webdir/backups', '');
    return response({ backups: records(base + '/' + parsed.searchParams.get('scope')), path: '/backups' });
  }
  if (url.endsWith('/backups')) return response({ backups: records(url.replace('/backups', '/jar')) });
  if (url.includes('/files')) return response({ files: [] });
  throw new Error('Unexpected API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const buttons = kind => [...document.querySelectorAll('.backup-delete-btn')].filter(button => button.dataset.kind === kind);
  const open = async id => { selNode(id); await sleep(0); await openUpdate('app'); await sleep(0); };
  const directory = async index => { el('webDirSelect').value = String(index); el('webDirSelect').dispatchEvent(new Event('change', { bubbles: true })); await sleep(0); };
  const complete = async (request, success = true) => {
    if (success) deleteTest.records.set(request.key, records(request.key).filter(item => item.file !== request.body.file));
    request.resolve(response(success ? { deleted: true } : { error: 'backup is locked' }, success ? 200 : 400)); await sleep(0);
  };
  const confirmTarget = (message, name, path) => assert(message.includes(name) && message.includes('app') && message.includes(path) && message.includes('删除后不能使用该备份恢复'), 'confirmation omitted captured target or irreversible deletion notice: ' + message);
  el('agentUpFile').click = () => deleteTest.choices.push('upgrade');
  el('webUpFiles').click = () => deleteTest.choices.push('web');
  uploadWithProgress = async () => ({ result: 'uploaded' });
  await refresh(); await sleep(0); await open('n1');
  assert(buttons('jar').length === 3 && buttons('web').length === 3, 'backup rows have no individual delete buttons');

  deleteTest.confirm = false;
  const firstJar = buttons('jar')[0]; firstJar.click(); await sleep(0);
  confirmTarget(deleteTest.prompts.at(-1), 'First node', firstJar.dataset.path);
  assert(deleteTest.deletes.length === 0 && buttons('jar').length === 3, 'cancelled JAR deletion dispatched or changed list');
  deleteTest.confirm = true;
  firstJar.click(); await sleep(0);
  const jarRequest = deleteTest.pending.shift();
  assert(jarRequest.url === '/api/nodes/n1/services/app/backups/delete' && JSON.stringify(jarRequest.body) === JSON.stringify({ file: firstJar.dataset.file }), 'JAR deletion used the wrong endpoint/payload');
  assert(firstJar.disabled && firstJar.textContent.includes('正在删除') && buttons('web').every(button => button.disabled), 'deletion did not become busy');
  firstJar.click(); await deleteBackup(firstJar);
  assert(deleteTest.deletes.length === 1 && deleteTest.pending.length === 0, 'duplicate JAR deletion was sent');
  await complete(jarRequest);
  assert(buttons('jar').length === 2 && !buttons('jar').some(button => button.dataset.file === firstJar.dataset.file), 'successful JAR deletion did not refresh list');
  const failedJar = buttons('jar')[0], jarTable = el('jarBackupTable');
  failedJar.click(); await sleep(0); const jarFailure = deleteTest.pending.shift(); await complete(jarFailure, false);
  assert(el('jarBackupTable') === jarTable && buttons('jar').length === 2 && !failedJar.disabled && el('toast').textContent.includes('backup is locked'), 'failed JAR deletion cleared/replaced list or remained busy');

  deleteTest.confirm = false;
  const firstWeb = buttons('web')[0]; firstWeb.click(); await sleep(0);
  confirmTarget(deleteTest.prompts.at(-1), 'First node', firstWeb.dataset.path);
  assert(deleteTest.deletes.length === 2, 'cancelled ZIP deletion dispatched');
  deleteTest.confirm = true; firstWeb.click(); await sleep(0);
  const webRequest = deleteTest.pending.shift();
  assert(webRequest.url === '/api/nodes/n1/services/app/webdir/backups/delete' && JSON.stringify(webRequest.body) === JSON.stringify({ scope: 'web:0', file: firstWeb.dataset.file, expected_path: firstWeb.dataset.path }), 'ZIP deletion omitted captured scope/file/expected path');
  firstWeb.click(); await deleteBackup(firstWeb);
  assert(deleteTest.deletes.length === 3, 'duplicate ZIP deletion was sent');
  await complete(webRequest);
  assert(buttons('web').length === 2 && !buttons('web').some(button => button.dataset.file === firstWeb.dataset.file), 'successful ZIP deletion did not refresh target list');
  const failedWeb = buttons('web')[0], webTable = el('webBackupTable');
  failedWeb.click(); await sleep(0); const webFailure = deleteTest.pending.shift(); await complete(webFailure, false);
  assert(el('webBackupTable') === webTable && buttons('web').length === 2 && !failedWeb.disabled, 'failed ZIP deletion changed original list');

  // A pending deletion may not refresh or clear another directory's visible list.
  failedWeb.click(); await sleep(0); const oldScopeDelete = deleteTest.pending.shift();
  await directory(1);
  const newScopeTable = el('webBackupTable'), newScopeText = newScopeTable.textContent, scopeReads = deleteTest.calls.length;
  await complete(oldScopeDelete);
  assert(el('webBackupTable') === newScopeTable && newScopeTable.textContent === newScopeText && deleteTest.calls.length === scopeReads, 'old-scope deletion refreshed or changed the new directory list');
  assert(buttons('web').every(button => !button.disabled), 'old-scope completion left new directory buttons disabled');
  await deleteBackup(failedWeb);
  assert(deleteTest.pending.length === 0, 'detached old-directory button could delete after navigation');

  const oldNodeButton = buttons('jar')[0]; oldNodeButton.click(); await sleep(0);
  const oldNodeDelete = deleteTest.pending.shift();
  await open('n2');
  const newNodeJar = el('jarBackupTable'), newNodeWeb = el('webBackupTable'), nodeReads = deleteTest.calls.length;
  await complete(oldNodeDelete);
  assert(oldNodeDelete.url === '/api/nodes/n1/services/app/backups/delete' && el('jarBackupTable') === newNodeJar && el('webBackupTable') === newNodeWeb && deleteTest.calls.length === nodeReads, 'old-node deletion affected current node lists or target');
  assert(buttons('jar').every(button => !button.disabled), 'old-node completion left current deletion controls disabled');

  // ZIP archives involved in an active frontend update cannot be manually removed.
  await open('n1'); await directory(0);
  el('webUploadFilesBtn').click();
  const transfer = new DataTransfer(); transfer.items.add(new File(['new page'], 'index.html')); el('webUpFiles').files = transfer.files;
  el('webUpFiles').dispatchEvent(new Event('change', { bubbles: true })); await sleep(0);
  assert(deleteTest.prepares.length === 1 && buttons('web').every(button => button.disabled), 'active frontend preparation permits deleting ZIP backups');
  const beforeActive = deleteTest.deletes.length;
  await deleteBackup(buttons('web')[0]); assert(deleteTest.deletes.length === beforeActive, 'handler bypass deleted ZIP during frontend update');
  deleteTest.prepares.shift().resolve(response({ backup_id: 'receipt', skipped: true, backup: null })); await sleep(0);
  assert(buttons('web').every(button => !button.disabled), 'finished frontend update left ZIP deletion disabled');

  let blocked = deleteTest.deletes.length;
  const offlineButton = buttons('jar')[0];
  nodes.find(node => node.id === 'n1').online = false; renderUpd();
  assert(buttons('jar').every(button => button.disabled) && buttons('web').every(button => button.disabled), 'offline backup deletion remains enabled');
  await deleteBackup(offlineButton); assert(deleteTest.deletes.length === blocked, 'offline backup deletion dispatched');
  nodes.find(node => node.id === 'n1').online = true; myRole = 'viewer'; renderUpd();
  assert(!document.querySelector('.backup-delete-btn'), 'viewer sees active delete-backup buttons');
  await deleteBackup(offlineButton); assert(deleteTest.deletes.length === blocked, 'viewer handler bypass deleted a backup');
  myRole = 'admin'; await open('old');
  assert(!document.querySelector('.backup-delete-btn') && el('updBody').textContent.includes('尚不支持删除备份'), 'old Agent lacks explicit upgrade gating');
  assert(!el('webDirSelect'), 'old Agent no-web-directory fixture is invalid');
  const upgrade = document.querySelector('.backup-delete-upgrade');
  assert(upgrade, 'same-version old Agent has no generic upgrade entry for JAR backups');
  upgrade.click(); assert(deleteTest.choices.at(-1) === 'upgrade', 'generic backup upgrade needs a frontend directory');
  assert(deleteTest.calls.filter(call => call.method !== 'GET').every(call => /\\/(webdir\\/)?backups\\/delete$/.test(call.url) || call.url.endsWith('/webdir/backup')), 'backup deletion started/stopped/restarted/rolled back business service');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.setAttribute('data-backup-delete-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-backup-delete-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'backup-delete-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-backup-delete-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=10000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 35000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-backup-delete-test="PASS"')) { const failure = result.stdout.match(/<pre id="backup-delete-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: real JAR/ZIP backup delete buttons; explicit target confirmation/cancellation; captured payloads; duplicate suppression; success refresh; failure retains list; cross-node/scope completion isolation; ZIP update exclusion; offline/viewer/old-capability guards; same-version generic upgrade without web directories; no business lifecycle mutations.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
