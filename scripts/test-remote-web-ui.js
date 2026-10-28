// Run with node scripts/test-remote-web-ui.js; requires Chrome/Chromium.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawnSync } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(file => fs.existsSync(file));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const preview = !!process.env.JARPILOT_REMOTE_WEB_PREVIEW;

const setup = `<script>
window.remoteWebPreview = ${JSON.stringify(preview)};
window.remoteTest = { calls: [], uploads: [], downloads: [], links: [], nodes: [
  { id: 'a', name: 'Backend A', ip: '192.0.2.10', os: 'linux', arch: 'amd64', version: '0.44.0', data_dir: '/opt/jarpilot-agent', online: true, latency_probe: true, latency_ms: 12, file_manage: true, file_download: true, backup_delete: true, preserve_upgrade: true, services: [{ name: 'api', state: 'running', jar: '/apps/api.jar', restarts: 0, web_dirs: [] }] },
  { id: 'b', name: 'Frontend B', ip: '192.0.2.20', os: 'linux', arch: 'amd64', version: '0.44.0', data_dir: '/opt/jarpilot-agent', online: true, latency_probe: true, latency_ms: 9, frontend_only: true, web_backups: true, web_rollback: true, backup_delete: true, backup_notes: true, web_dir_notes: true, file_download: true, services: [] }
] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = () => true;
window.prompt = () => '官网 B';
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = typeof options.body === 'string' ? JSON.parse(options.body) : null;
  remoteTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return response(remoteTest.nodes);
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/server/info') return response({ version: '0.44.0', sysinfo: { hostname: 'demo-server', os: 'linux', arch: 'amd64', cpu_percent: 10, num_cpu: 8, mem_total: 17179869184, mem_used: 4294967296, disk_total: 214748364800, disk_used: 75161927680, uptime_sec: 86400 }, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({ cpu_percent: 19.2, num_cpu: 8, mem_total: 17179869184, mem_used: 5368709120, disk_total: 214748364800, disk_used: 80530636800, uptime_sec: 86400 });
  const base = '/api/nodes/a/services/api/remote-web';
  if (url === base && method === 'GET') return response({ links: remoteTest.links });
  if (url === base && method === 'POST') {
    const link = { id: 'remote-1', source_node: 'a', source_service: 'api', target_node: 'b', target_service: 'jp-web-1', scope: 'web:0', path: body.path, managed: true };
    remoteTest.links = [link];
    remoteTest.nodes[1].services = [{ name: link.target_service, label: 'api 前端资源', state: 'stopped', web_dirs: [body.path], frontend_only: true }];
    return response(link);
  }
  if (url === base + '/remote-1' && method === 'DELETE') { remoteTest.links = []; remoteTest.nodes[1].services = []; return response({ result: 'ok' }); }
  if (url.includes('/services/api/backups')) return response({ backups: [] });
  if (url.includes('/services/api/files')) return response({ tree: true, path: '', files: [] });
  if (url.includes('/services/jp-web-1/files?')) return response({ tree: true, path: '', files: [{ name: 'index.html', is_regular: true, editable: true, size: 12 }] });
  if (url.includes('/services/jp-web-1/webdir/backups?')) return response({ backups: [{ file: '20261020-120000.000000000-0123456789abcdef.zip', path: '/backups/site.zip', size: 12, mod_time: '2026-10-20 12:00:00' }] });
  if (url.includes('/services/jp-web-1/webdir/backup') && method === 'POST') return response({ backup_id: 'receipt-1', backup: { path: '/backups/pre.zip' } });
  if (url.includes('/services/jp-web-1/webdir/rollback') && method === 'POST') return response({ result: 'ok' });
  if (url.includes('/services/jp-web-1/files/read') && method === 'POST') return response({ content: '<h1>B</h1>' });
  if (url.includes('/services/jp-web-1/files/delete') && method === 'POST') return response({ result: 'ok' });
  if (url === '/api/nodes/b/services/jp-web-1' && method === 'GET') return response({ spec: { name: 'jp-web-1', web_dirs: remoteTest.nodes[1].services[0].web_dirs, web_dir_notes: remoteTest.nodes[1].services[0].web_dir_notes || {} } });
  if (url === '/api/nodes/b/services/jp-web-1' && method === 'PUT') { remoteTest.nodes[1].services[0].web_dir_notes = body.web_dir_notes || {}; return response({ result: 'ok' }); }
  throw new Error('Unexpected API ' + method + ' ' + url);
};
document.addEventListener('click', event => { const link = event.target.closest('a[download]'); if (link) { remoteTest.downloads.push(link.href); event.preventDefault(); } }, true);
try { localStorage.clear(); sessionStorage.clear(); } catch (_) {}
</script>`;
const run = `<script>
(async () => {
  const assert = (condition, message) => { if (!condition) throw new Error(message); };
  const tick = () => new Promise(resolve => setTimeout(resolve, 0));
  uploadWithProgress = async (url, data) => { remoteTest.uploads.push({ url, data }); return { result: 'ok' }; };
  await refresh(); await tick(); selNode('a'); await tick(); await openUpdate('api');
  assert(!document.getElementById('webDirSelect'), 'A unexpectedly has a local web directory');
  toggleRemoteWebEditor();
  assert(document.getElementById('remoteWebNode').value === 'b', 'B is not selectable');
  document.getElementById('remoteWebPath').value = '/srv/site/dist'; remoteWebDraft.path = '/srv/site/dist';
  await saveRemoteWebLink(); await tick();
  assert(remoteTest.links.length === 1 && remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1/files?scope=web%3A0&tree=1'), 'A drawer did not read B frontend');
  assert(document.getElementById('webDirSelect').selectedOptions[0].textContent.includes('Frontend B'), 'remote directory is not labeled with B');
  document.getElementById('webTreeToggle').click(); await tick();
  const download = document.querySelector('#webFileTreeBody [data-tree-action="download"]');
  if (remoteWebPreview) { document.documentElement.setAttribute('data-remote-web-test', 'PASS'); return; }
  assert(download, 'B file is missing in A drawer'); download.click();
  const url = new URL(remoteTest.downloads.at(-1));
  assert(url.pathname.endsWith('/api/nodes/b/services/jp-web-1/files/download') && url.searchParams.get('path') === 'index.html', 'remote file download targeted A');
  const edit = document.querySelector('#webFileTreeBody [data-tree-action="edit"]');
  await webTreeAction(edit);
  assert(remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1/files/read'), 'remote file edit read targeted A');
  editPath = null; renderUpd();
  const removeFile = document.querySelector('#webFileTreeBody [data-tree-action="delete"]');
  await webTreeAction(removeFile);
  assert(remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1/files/delete'), 'remote file delete targeted A');
  await editWebDirNote();
  assert(remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1' && call.method === 'PUT'), 'remote directory note targeted A');
  const file = new File(['new'], 'index.html');
  document.getElementById('webUpFiles').click = () => {};
  pickWebUp(false);
  await webUploadFiles([file], false);
  assert(remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1/webdir/backup' && call.body.scope === 'web:0'), 'remote backup targeted A');
  assert(remoteTest.uploads.some(upload => upload.url === '/api/nodes/b/services/jp-web-1/file' && upload.data.get('scope') === 'web:0'), 'remote file upload targeted A');
  const rollback = document.querySelector('#webBackupTable .web-rollback-btn');
  assert(rollback, 'B backup not listed in A drawer'); await rollbackWebBackup(rollback);
  assert(remoteTest.calls.some(call => call.url === '/api/nodes/b/services/jp-web-1/webdir/rollback'), 'remote rollback targeted A');
  await removeWebDir();
  assert(!remoteTest.links.length && !document.getElementById('webDirSelect'), 'unlink did not remove remote entry');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.setAttribute('data-remote-web-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-remote-web-test', 'FAIL'); const pre = document.createElement('pre'); pre.id = 'remote-web-test-error'; pre.textContent = error.stack; document.body.appendChild(pre); });
</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-remote-web-ui-'));
try {
  const file = path.join(dir, 'test.html');
  fs.writeFileSync(file, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
  const screenshot = path.join(__dirname, '../docs/images/roles/remote-frontend.png');
  const args = ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1800,900', '--user-data-dir=' + path.join(dir, 'profile'), '--dump-dom', '--virtual-time-budget=10000'];
  if (preview) args.push('--screenshot=' + screenshot);
  args.push('file://' + file);
  const result = spawnSync(browser, args, { encoding: 'utf8', timeout: 25000, maxBuffer: 20 * 1024 * 1024 });
  if (result.error || !result.stdout.includes('data-remote-web-test="PASS"')) {
    const failure = result.stdout.match(/<pre id="remote-web-test-error">([\s\S]*?)<\/pre>/);
    throw new Error(failure ? failure[1] : result.error || result.stderr || 'browser test did not finish');
  }
  console.log(preview ? screenshot : 'PASS: A service links B directory; list, download, backup, upload, rollback and unlink stay on B.');
} finally { fs.rmSync(dir, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
