// Run: node scripts/test-backup-note-ui.js
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');

const setup = `<script>
window.noteTest = { calls: [], uploads: [], promptValue: '人工标记', jar: [{ file: '20261019-120000.jar', size: 12, mod_time: '2026-10-19 12:00:00', note: '旧版 JAR' }],
  web: [{ file: '20261019-120000.000000000-0123456789abcdef.zip', path: '/backup/site.zip', size: 24, mod_time: '2026-10-19 12:00:00', note: '旧版前端' }] };
const node = { id: 'n1', name: 'node', online: true, os: 'linux', arch: 'amd64', version: '0.41.0', safe_deploy: true,
  backup_notes: true, web_backups: true, backup_delete: true, web_rollback: true,
  services: [{ name: 'app', jar: '/apps/app.jar', state: 'stopped', web_dirs: ['/web/dist'] }] };
const response = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
window.confirm = () => true;
window.prompt = () => noteTest.promptValue;
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body && typeof options.body === 'string' ? JSON.parse(options.body) : null;
  noteTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response([node]);
  if (url === '/api/server/info') return response({ version: '0.41.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/remote-web') && method === 'GET') return response({ links: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (method === 'POST' && url.endsWith('/backups/note')) {
    const list = url.includes('/webdir/') ? noteTest.web : noteTest.jar;
    const backup = list.find(item => item.file === body.file);
    backup.note = body.note;
    return response({ result: 'ok', note: body.note });
  }
  if (method === 'POST' && url.endsWith('/webdir/backup')) return response({ backup_id: 'receipt', backup: { path: '/backup/new.zip' }, skipped: false });
  if (url.includes('/webdir/backups?')) return response({ backups: noteTest.web, path: '/backup' });
  if (url.endsWith('/backups')) return response({ backups: noteTest.jar });
  if (url.includes('/files')) return response({ files: [] });
  throw new Error('unexpected API ' + method + ' ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;
const run = `<script>
(async () => {
  const assert = (ok, msg) => { if (!ok) throw new Error(msg); };
  const sleep = () => new Promise(resolve => setTimeout(resolve, 0));
  const motion=document.createElement('style');motion.textContent='.drawer{transition:none!important}';document.head.appendChild(motion);
  uploadWithProgress = async (url, data) => { noteTest.uploads.push({ url, data }); return { results: [{ ok: true }], extracted: 1 }; };
  await refresh(); await sleep(); selNode('n1'); await openUpdate('app');
  assert(document.getElementById('jarBackupTable').textContent.includes('旧版 JAR'), 'JAR note not shown');
  assert(document.getElementById('webBackupTable').textContent.includes('旧版前端'), 'web note not shown');
  assert(!document.getElementById('u_jar_note') && !document.getElementById('u_web_note'), 'update form still shows separate note fields');
  const jarButton = document.querySelector('.backup-note-btn[data-kind="jar"]');
  const webButton = document.querySelector('.backup-note-btn[data-kind="web"]');
  assert(jarButton.closest('td') === jarButton.closest('tr').lastElementChild && webButton.closest('td') === webButton.closest('tr').lastElementChild, 'note buttons are not in operation column');
  for (const button of [jarButton, webButton]) {
    const more = button.closest('details.backup-more');
    assert(more && more.querySelector('summary').textContent === '更多' && more.querySelector('.backup-delete-btn'), 'note/delete actions are not grouped under More');
    assert(button.closest('tr').lastElementChild.querySelector('button').textContent.trim() === '回滚', 'rollback is not the primary row action');
    more.open = true;
  }
  openDrawer('updDrawer');
  for (const kind of ['jar','web']) {
    setUpdTab(kind==='jar'?'deploy':'web');
    const more=document.querySelector((kind==='jar'?'#jarBackupTable':'#webBackupTable')+' .backup-more'),row=more.closest('tr'),height=row.getBoundingClientRect().height;
    more.scrollIntoView({block:'center'});await sleep();
    more.open=true;await sleep();
    const popup=more.querySelector('.backup-more-actions').getBoundingClientRect();
    assert(Math.abs(row.getBoundingClientRect().height-height)<2&&getComputedStyle(more.querySelector('.backup-more-actions')).position==='fixed'&&popup.width>=140&&popup.left>=0&&popup.right<=innerWidth+1&&popup.top>=0&&popup.bottom<=innerHeight+1,'backup More menu expanded its table row or escaped viewport: '+kind);
  }
  const transfer = new DataTransfer(); transfer.items.add(new File(['jar bytes'], 'app.jar'));
  const stableJarInput = document.getElementById('u_jar');
  let pickerClicks = 0; stableJarInput.click = () => { pickerClicks++; };
  pickUpdateJar();
  assert(pickerClicks === 1, 'first JAR picker click did not open the native input');
  renderUpd();
  assert(document.getElementById('u_jar') === stableJarInput, 'automatic refresh replaced JAR input while picker was open');
  stableJarInput.files = transfer.files; stableJarInput.dispatchEvent(new Event('change'));
  assert(document.getElementById('u_jar_text').textContent.includes('app.jar'), 'first selected JAR was lost after refresh');
  renderUpd();
  assert(document.getElementById('u_jar') === stableJarInput && stableJarInput.files[0].name === 'app.jar', 'selected JAR was lost on redraw');
  await deployJar();
  const jarUpload = noteTest.uploads.find(item => item.url.endsWith('/jar?restart=1&verify=0'));
  assert(jarUpload && !jarUpload.data.has('note'), 'JAR update still sends note from standalone field');
  webUploadSelections.files = { ...currentWebTarget(), zipMode: false };
  await webUploadFiles([new File(['new'], 'index.html')], false);
  assert(noteTest.calls.some(call => call.url.endsWith('/webdir/backup') && !('note' in call.body)), 'web update still sends note from standalone field');
  await editBackupNote(document.querySelector('.backup-note-btn[data-kind="jar"]'));
  assert(noteTest.jar[0].note === '人工标记' && document.getElementById('jarBackupTable').textContent.includes('人工标记'), 'JAR note edit not displayed');
  noteTest.promptValue = '';
  await editBackupNote(document.querySelector('.backup-note-btn[data-kind="web"]'));
  assert(noteTest.web[0].note === '' && document.getElementById('webBackupTable').textContent.includes('未填写'), 'web note clear not displayed');
  myRole = 'developer'; renderUpd();
  assert(document.querySelectorAll('.backup-note-btn').length === 2 && document.querySelectorAll('.backup-delete-btn').length === 2 && document.querySelector('.web-rollback-btn') && !document.getElementById('webUploadFilesBtn').disabled, 'developer cannot manage files and backups');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.setAttribute('data-backup-note-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-backup-note-test', 'FAIL'); const pre = document.createElement('pre'); pre.id = 'backup-note-test-error'; pre.textContent = error.stack; document.body.appendChild(pre); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-backup-note-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=5000', 'file://' + page]);
      let stdout = '', stderr = '';
      const timer = setTimeout(() => child.kill(), 15000);
      child.stdout.on('data', data => { stdout += data; }); child.stderr.on('data', data => { stderr += data; });
      child.on('error', reject); child.on('close', () => { clearTimeout(timer); resolve({ stdout, stderr }); });
    });
    if (!result.stdout.includes('data-backup-note-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="backup-note-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'backup note UI test did not finish');
    }
    console.log('PASS: notes only in backup history; rollback/More actions; edit and clear');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
