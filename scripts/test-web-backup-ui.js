// Run with node scripts/test-web-backup-ui.js; BROWSER_BIN may select Chrome/Chromium.
// The real page, file input events and ZIP builder run against a mock API.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const service = (name, dirs) => ({ name, jar: '/apps/' + name + '.jar', state: 'stopped', web_dirs: dirs, restarts: 0 });
window.webTest = { calls: [], prepares: [], pendingBackups: [], uploads: [], pendingUploads: [], choices: [], prompts: [], confirm: true,
  holdBackup: false, failBackup: false, malformedBackup: false, skipBackup: false, holdUpload: false, failUpload: false, records: new Map(), nodes: [
    { id: 'n1', name: 'First node', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, web_backups: true, web_directory_sync: true, web_dir_notes: true, preserve_upgrade: true, services: [service('app', ['/web/dist', '/web/admin']), service('other', ['/web/other'])] },
    { id: 'n2', name: 'Second node', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, web_backups: true, web_directory_sync: true, web_dir_notes: true, preserve_upgrade: true, services: [service('app', ['/srv/site'])] },
    { id: 'old', name: 'Same-version older Agent', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, web_backups: false, preserve_upgrade: true, services: [service('app', ['/old/site'])] }
  ] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const storedBackups = key => {
  if (!webTest.records.has(key)) webTest.records.set(key, Array.from({ length: 7 }, (_, i) => ({ file: 'old-' + i + '.zip', path: '/backup/' + key.split('/')[3] + '/old-' + i + '.zip', size: 1024 + i, mod_time: '2026-10-10 12:00:0' + (6 - i) })));
  return webTest.records.get(key);
};
window.confirm = text => { webTest.prompts.push(text); return webTest.confirm; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined;
  webTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(webTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/remote-web') && method === 'GET') return response({ links: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (url.includes('/logs?')) return response({ lines: ['original node log'] });
  const serviceRoute = url.startsWith('/api/nodes/') && url.split('/').length === 6 ? url.split('/') : null;
  if (serviceRoute) {
    const node = webTest.nodes.find(item => item.id === serviceRoute[3]);
    const service = node.services.find(item => item.name === serviceRoute[5]);
    if (method === 'GET') return response({ spec: { name: service.name, jar: service.jar, web_dirs: service.web_dirs.slice(), web_dir_notes: { ...(service.web_dir_notes || {}) } } });
    if (method === 'PUT') { service.web_dirs = body.web_dirs || []; service.web_dir_notes = body.web_dir_notes || {}; return response({ result: 'ok' }); }
  }
  if (method === 'POST' && url.endsWith('/webdir/rename')) {
    const parts = url.split('/'), node = webTest.nodes.find(item => item.id === parts[3]);
    const service = node.services.find(item => item.name === parts[5]);
    const index = Number(body.scope.split(':')[1]), old = service.web_dirs[index];
    const renamed = old.slice(0, old.lastIndexOf('/') + 1) + body.new_name;
    service.web_dirs[index] = renamed;
    if (service.web_dir_notes && service.web_dir_notes[old]) {
      service.web_dir_notes[renamed] = service.web_dir_notes[old]; delete service.web_dir_notes[old];
    }
    return response({ result: 'ok', from: old, to: renamed });
  }
  if (url.includes('/webdir/backups?')) {
    const parsed = new URL(url, 'https://test.invalid'), key = parsed.pathname.replace('/webdir/backups', '') + '/' + parsed.searchParams.get('scope');
    return response({ backups: storedBackups(key), path: '/backup/' + parsed.pathname.split('/')[3] });
  }
  if (method === 'POST' && url.endsWith('/webdir/backup')) {
    const sequence = webTest.prepares.length + 1, base = url.replace('/webdir/backup', ''), key = base + '/' + body.scope;
    const backup = webTest.skipBackup ? null : { file: 'release-' + sequence + '.zip', path: '/backup/' + base.split('/')[3] + '/release-' + sequence + '.zip', size: 4096, mod_time: '2026-10-10 14:00:' + String(sequence).padStart(2, '0') };
    const result = webTest.malformedBackup ? {} : { backup_id: 'receipt-' + sequence, backup, skipped: webTest.skipBackup };
    const request = { url, body, result }; webTest.prepares.push(request);
    if (webTest.failBackup) return response({ error: 'backup disk full' }, 400);
    if (backup && !webTest.malformedBackup) storedBackups(key).unshift(backup);
    if (webTest.holdBackup) return new Promise(resolve => webTest.pendingBackups.push({ ...request, resolve }));
    return response(result);
  }
  if (url.endsWith('/backups')) return response({ backups: [] });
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
  const waitFor = async (predicate, label) => { for (let i = 0; i < 300; i++) { if (predicate()) return; await sleep(10); } throw new Error('Timed out: ' + label); };
  const idle = async () => { try { await waitFor(() => !webUploadActive, 'web upload completion'); } catch (e) { throw new Error(e.message + '; active=' + JSON.stringify(webUploadActive) + '; current=' + JSON.stringify(currentWebTarget()) + '; selected=' + JSON.stringify({selId,updNodeId,updSvc,open:el('updDrawer').classList.contains('open')}) + '; toast=' + el('toast').textContent + '; last=' + JSON.stringify(webTest.calls.slice(-3))); } await sleep(0); };
  const open = async (id, name = 'app') => { selNode(id); await sleep(0); await openUpdate(name); await sleep(0); };
  const directory = async index => { el('webDirSelect').value = String(index); el('webDirSelect').dispatchEvent(new Event('change', { bubbles: true })); await sleep(0); };
  const files = () => [new File(['<html>new version</html>'], 'index.html'), new File(['console.log("new")'], 'app.js')];
  const pick = isDir => { el(isDir ? 'webUploadDirBtn' : 'webUploadFilesBtn').click(); };
  const deliver = (items, isDir) => {
    const picker = el(isDir ? 'webUpDir' : 'webUpFiles'), transfer = new DataTransfer();
    items.forEach(file => transfer.items.add(file)); picker.files = transfer.files;
    if (isDir) [...picker.files].forEach((file, index) => Object.defineProperty(file, 'webkitRelativePath', { value: 'dist/' + (index ? 'assets/' : '') + file.name, configurable: true }));
    picker.dispatchEvent(new Event('change', { bubbles: true }));
  };
  el('webUpFiles').click = () => webTest.choices.push('files');
  el('webUpDir').click = () => webTest.choices.push('dir');
  el('agentUpFile').click = () => webTest.choices.push('upgrade');
  uploadWithProgress = async (url, data, label) => {
    const upload = { url, data, label }; webTest.uploads.push(upload);
    if (webTest.failUpload) throw new Error('transfer interrupted');
    if (webTest.holdUpload) return new Promise(resolve => webTest.pendingUploads.push({ ...upload, resolve }));
    return { extracted: 2, result: 'uploaded' };
  };
  await refresh(); await sleep(0); await open('n1');
  assert(el('webBackupTable').querySelectorAll('tbody tr').length === 5, 'backup list does not limit output to five newest records');
  assert(el('webBackupTable').textContent.includes('/backup/n1/old-0.zip') && !el('webBackupTable').textContent.includes('old-5.zip'), 'backup list did not show paths/newest records');
  selNode('n2'); await sleep(0);
  assert(!el('updDrawer').classList.contains('open'), 'node switch kept the original node modification drawer open');
  const closedChoices = webTest.choices.length;
  pickWebUp(false); await loadUpdData();
  assert(!el('updDrawer').classList.contains('open') && webTest.choices.length === closedChoices, 'closed old-node drawer reopened or allowed choosing upload files');
  await openUpdate('app');
  assert(el('updDrawer').classList.contains('open') && updNodeId === 'n2' && el('updBody').textContent.includes('/srv/site'), 'new node modification drawer did not require/use an explicit open');
  nodes.find(node => node.id === 'n2').web_directory_sync = false; renderUpd();
  assert(el('webUploadDirBtn').disabled && !el('webUploadFilesBtn').disabled && el('updBody').textContent.includes('尚不支持完整替换'), 'old Agent was offered unsafe folder overlay');
  nodes.find(node => node.id === 'n2').web_directory_sync = true; renderUpd();
  await open('n1'); await openLogs('app'); selNode('n2'); await sleep(0);
  assert(el('logDrawer').classList.contains('open') && logNodeId === 'n1', 'node switch changed the existing log drawer behavior or target');
  closeDrawers(); await open('n1');
  const listReads = () => webTest.calls.filter(call => call.url.includes('/webdir/backups?')).length;
  const beforePoll = listReads(); await sleep(10200);
  assert(listReads() > beforePoll && webTest.prepares.length === 0 && webTest.uploads.length === 0, 'routine polling created an archive or failed to list backups');

  // Keep the real ZIP builder: its multipart body must carry the preparation receipt.
  setUpMode('zip'); pick(true); deliver(files(), true); await idle();
  assert(webTest.prepares.length === 1 && webTest.uploads.length === 1, 'ZIP update did not create exactly one backup and one upload');
  const zip = webTest.uploads[0], firstBackup = webTest.prepares[0];
  assert(firstBackup.url === '/api/nodes/n1/services/app/webdir/backup' && firstBackup.body.scope === 'web:0', 'backup targeted the wrong service/directory');
  assert(zip.url === '/api/nodes/n1/services/app/file' && zip.data.get('scope') === 'web:0' && zip.data.get('web_backup_id') === firstBackup.result.backup_id && zip.data.get('extract') === '1' && zip.data.get('sync_directory') === '1', 'ZIP upload omitted full-directory replacement or changed receipt/scope');
  const zipBytes = new Uint8Array(await zip.data.get('file').arrayBuffer());
  assert(zipBytes[0] === 80 && zipBytes[1] === 75 && new TextDecoder().decode(zipBytes).includes('assets/app.js'), 'directory update did not build a real ZIP with relative paths');
  assert(el('webUploadResult').textContent.includes(firstBackup.result.backup.path), 'successful update did not retain backup path');
  assert(!el('updBody').textContent.includes(firstBackup.result.backup_id), 'opaque backup receipt leaked into UI');

  setUpMode('files'); const beforeFiles = webTest.uploads.length;
  pick(false); deliver(files(), false); await idle();
  assert(webTest.prepares.length === 2 && webTest.uploads.length === beforeFiles + 2, 'individual-file update created backups per file or skipped files');
  const receipt = webTest.prepares[1].result.backup_id;
  assert(receipt !== firstBackup.result.backup_id && webTest.uploads.slice(beforeFiles).every(upload => upload.data.get('web_backup_id') === receipt && upload.data.get('scope') === 'web:0'), 'individual files did not share one fresh receipt');
  assert(webTest.uploads[beforeFiles + 1].data.get('path') === 'app.js', 'individual-file update changed selected filename');

  const beforeFail = webTest.uploads.length;
  webTest.failBackup = true; pick(false); deliver([files()[0]], false); await idle(); webTest.failBackup = false;
  assert(webTest.uploads.length === beforeFail && el('webUploadResult').textContent.includes('backup disk full'), 'failed backup allowed an upload or hid error');
  webTest.malformedBackup = true; pick(false); deliver([files()[0]], false); await idle(); webTest.malformedBackup = false;
  assert(webTest.uploads.length === beforeFail, 'missing backup receipt allowed an upload');
  webTest.confirm = false; const cancelled = webTest.prepares.length;
  pick(false); deliver([files()[0]], false); await idle(); webTest.confirm = true;
  assert(webTest.prepares.length === cancelled && webTest.uploads.length === beforeFail, 'cancelled update created a backup or uploaded');

  // A chooser opened for an old node/service/directory may never silently retarget.
  let count = webTest.prepares.length;
  pick(false); await directory(1); deliver([files()[0]], false); await idle();
  assert(webTest.prepares.length === count && webTest.uploads.length === beforeFail, 'changed directory retargeted an open file chooser');
  pick(false); await open('n1', 'other'); deliver([files()[0]], false); await idle();
  assert(webTest.prepares.length === count, 'changed service retargeted an open file chooser');
  pick(false); await open('n2'); deliver([files()[0]], false); await idle();
  assert(webTest.prepares.length === count, 'changed node retargeted an open file chooser');

  await open('n1'); await directory(1); webTest.holdBackup = true;
  pick(true); deliver(files(), true); await waitFor(() => webTest.pendingBackups.length === 1, 'held backup');
  const held = webTest.pendingBackups.shift(), heldUploads = webTest.uploads.length;
  assert(el('webUploadFilesBtn').disabled && el('webUploadDirBtn').disabled, 'busy update buttons remain active');
  pick(false); pickWebUp(false); await webUploadFiles(files(), false);
  assert(webTest.prepares.length === count + 1 && webTest.uploads.length === heldUploads, 'busy update created duplicate backup/upload');
  selNode('n2'); await sleep(0);
  assert(!el('updDrawer').classList.contains('open') && webUploadActive, 'node switch failed to close modification drawer or cancelled an already prepared upload');
  await openUpdate('app'); webTest.holdBackup = false; held.resolve(response(held.result)); await idle();
  const boundUploads = webTest.uploads.slice(heldUploads);
  assert(boundUploads.length === 1 && boundUploads.every(upload => upload.url === '/api/nodes/n1/services/app/file' && upload.data.get('scope') === 'web:1' && upload.data.get('web_backup_id') === held.result.backup_id && upload.data.get('sync_directory') === '1'), 'prepared update switched node/directory after navigation');
  assert(!el('updBody').textContent.includes(held.result.backup.path), 'old update completion displayed its backup in another node');
  assert(!el('webUploadDirBtn').disabled && !el('webUploadFilesBtn').disabled, 'old upload completion left current node upload controls busy');

  await open('n1'); await directory(0); webTest.holdUpload = true;
  const midStart = webTest.uploads.length;
  pick(true); deliver(files(), true); await waitFor(() => webTest.pendingUploads.length === 1, 'held first file');
  const pendingUpload = webTest.pendingUploads.shift(), midReceipt = pendingUpload.data.get('web_backup_id');
  await directory(1); webTest.holdUpload = false; pendingUpload.resolve({ result: 'uploaded' }); await idle();
  assert(webTest.uploads.slice(midStart).length === 1 && webTest.uploads.slice(midStart).every(upload => upload.data.get('scope') === 'web:0' && upload.data.get('web_backup_id') === midReceipt && upload.data.get('sync_directory') === '1'), 'mid-upload directory change retargeted frontend archive');

  await directory(0); webTest.failUpload = true;
  pick(false); deliver([files()[0]], false); await idle(); webTest.failUpload = false;
  const failedBackup = webTest.prepares[webTest.prepares.length - 1];
  assert(el('webUploadResult').textContent.includes('transfer interrupted') && el('webUploadResult').textContent.includes(failedBackup.result.backup.path), 'upload failure discarded the saved backup path');
  webTest.skipBackup = true;
  const skipUploads = webTest.uploads.length;
  pick(false); deliver([files()[0]], false); await idle(); webTest.skipBackup = false;
  const skipped = webTest.prepares[webTest.prepares.length - 1];
  assert(webTest.uploads.length === skipUploads + 1 && webTest.uploads[skipUploads].data.get('web_backup_id') === skipped.result.backup_id && el('webUploadResult').textContent.includes('首次发布'), 'empty first deployment did not use valid skipped-backup receipt');

  await open('old'); count = webTest.prepares.length;
  const oldUploads = webTest.uploads.length, oldChoices = webTest.choices.length;
  assert(el('webUploadFilesBtn').disabled && el('webUploadDirBtn').disabled && el('updBody').textContent.includes('升级 Agent'), 'old Agent permits uploading without automatic backups');
  pick(false); pickWebUp(false); await webUploadFiles(files(), false);
  assert(webTest.prepares.length === count && webTest.uploads.length === oldUploads && webTest.choices.length === oldChoices, 'old Agent opened chooser or attempted unsafe update');
  assert(el('webUpgradeAgentBtn'), 'same-version Agent has no capability-upgrade entry');
  el('webUpgradeAgentBtn').click(); assert(webTest.choices[webTest.choices.length - 1] === 'upgrade', 'capability-upgrade button did not open Agent upgrade chooser');
  await open('n1'); myRole = 'viewer'; renderUpd();
  pickWebUp(false); await webUploadFiles(files(), false);
  assert(webTest.prepares.length === count && webTest.uploads.length === oldUploads, 'viewer prepared or uploaded frontend files');
  myRole = 'admin'; await open('n1');
  window.prompt = () => '官网首页';
  await editWebDirNote();
  assert(el('webDirSelect').selectedOptions[0].textContent === '官网首页（dist）' && updSvcStatus().web_dir_notes['/web/dist'] === '官网首页', 'web directory note did not appear alongside real folder name');
  window.prompt = () => 'dist-renamed';
  await renameWebDir();
  assert(el('webDirSelect').selectedOptions[0].textContent === '官网首页（dist-renamed）' && updSvcStatus().web_dirs[0] === '/web/dist-renamed' && updSvcStatus().web_dir_notes['/web/dist-renamed'] === '官网首页', 'rename did not preserve note and refresh displayed directory');
  window.prompt = () => '';
  await editWebDirNote();
  assert(el('webDirSelect').selectedOptions[0].textContent === 'dist-renamed' && updSvcStatus().web_dirs[0] === '/web/dist-renamed', 'clearing display note changed real directory');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.setAttribute('data-web-backup-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-web-backup-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'web-backup-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-web-backup-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=22000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 40000);
      child.stdout.on('data', data => { stdout += data; });
      child.on('close', () => finish());
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-web-backup-test="PASS"')) { const failure = result.stdout.match(/<pre id="web-backup-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: read-only backup polling/latest-five paths; real ZIP and per-file shared receipts; fresh backup per update; backup failure blocks uploads; cancellation; chooser and in-flight node/service/scope binding; busy suppression; failure retains backup path; first-deploy skip receipt; old-Agent and viewer guards; same-version capability upgrade.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
