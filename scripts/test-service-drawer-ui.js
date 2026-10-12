// node scripts/test-service-drawer-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.drawerTest = { calls: [], creates: [], tomcats: [], uploads: [], nodes: [
  { id: 'n1', name: 'First node', os: 'windows', arch: 'amd64', data_dir: 'D:/agent', online: true, services: [], existing_services: true },
  { id: 'n2', name: 'Second node', os: 'linux', arch: 'amd64', data_dir: '/agent', online: true, services: [], existing_services: true }
] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = () => true;
window.fetch = async (url, options = {}) => {
  const body = options.body ? JSON.parse(options.body) : undefined;
  const request = { url, method: options.method || 'GET', body };
  drawerTest.calls.push(request);
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(drawerTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (request.method === 'POST' && url.endsWith('/services')) return new Promise(resolve => drawerTest.creates.push({ ...request, resolve }));
  if (request.method === 'POST' && url.endsWith('/tomcat')) return new Promise(resolve => drawerTest.tomcats.push({ ...request, resolve }));
  if (request.method === 'POST' && url.endsWith('/start')) return response({ result: 'started' });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  throw new Error('Unexpected API: ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const tick = () => new Promise(resolve => setTimeout(resolve, 0));
  const el = id => document.getElementById(id);
  const opened = mode => el('serviceDrawer').classList.contains('open') && serviceDrawerMode === mode;
  const openAdd = () => { el('existingServiceBtn').click(); el('serviceTabAdd').click(); };
  const fileList = (id, name, contents) => { const transfer = new DataTransfer(); transfer.items.add(new File([contents], name)); el(id).files = transfer.files; el(id).dispatchEvent(new Event('change')); };
  uploadWithProgress = async (url, data) => new Promise(resolve => drawerTest.uploads.push({ url, data, resolve }));
  await refresh(); await tick();
  selNode('n1'); await tick();
  openAdd();
  assert(opened('add'), 'new service entry did not open drawer');
  assert(el('serviceDrawerTitle').textContent.includes('First node'), 'drawer target is not visible');
  assert(!el('main').querySelector('#addWrap, #existingWrap, #tcWrap'), 'inline creation forms remain in main');
  for (const id of ['addWrap', 'existingWrap', 'tcWrap']) assert(document.querySelectorAll('#' + id).length === 1, 'duplicate form container: ' + id);
  el('f_name').value = 'jar-service';
  el('f_jar').value = 'D:/apps/service.jar';
  fileList('f_file', 'service.jar', 'jar'); fileList('f_cfgs', 'app.yml', 'key: value');
  const nameField = el('f_name'), jarField = el('f_file'), configField = el('f_cfgs');
  nameField.focus(); nameField.setSelectionRange(1, 5);
  await refresh(); await tick();
  assert(el('f_name') === nameField && document.activeElement === nameField && nameField.selectionStart === 1, 'refresh replaced creation input/focus');
  closeDrawers(); openAdd();
  assert(el('f_file') === jarField && el('f_cfgs') === configField && jarField.files[0].name === 'service.jar' && configField.files[0].name === 'app.yml', 'close/reopen lost file selections');
  el('serviceTabTomcat').click();
  assert(opened('tomcat') && el('addWrap').hidden && !el('tcWrap').hidden, 'Tomcat tab did not switch drawer content');
  el('tc_name').value = 'remember-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tcField = el('tc_name');
  el('serviceTabAdd').click(); el('serviceTabTomcat').click();
  assert(el('tc_name') === tcField && tcField.value === 'remember-tomcat', 'tab switch lost Tomcat draft');
  el('serviceTabAdd').click();

  // Every stage after asynchronous creation must stay on the opening node.
  const creating = addSvc(true);
  assert(drawerTest.creates.length === 1 && el('addFields').disabled, 'creation did not become busy');
  await addSvc(true);
  assert(drawerTest.creates.length === 1, 'duplicate creation was submitted');
  const create = drawerTest.creates.shift();
  selNode('n2'); await tick();
  assert(!el('serviceDrawer').classList.contains('open') && !el('f_name'), 'node switch retained the old creation target');
  openAdd(); el('f_name').value = 'second-node-draft'; el('f_jar').value = '/apps/second.jar';
  const secondDraft = el('f_name');
  create.resolve(response({ result: 'created' })); await tick();
  const configUpload = drawerTest.uploads.shift();
  assert(configUpload && configUpload.url === '/api/nodes/n1/services/jar-service/file', 'config upload changed node after navigation');
  assert(configUpload.data.get('file').name === 'app.yml', 'captured config file was lost');
  configUpload.resolve({ result: 'uploaded' }); await tick();
  const jarUpload = drawerTest.uploads.shift();
  assert(jarUpload && jarUpload.url === '/api/nodes/n1/services/jar-service/jar?restart=1', 'JAR deploy/start changed node after navigation');
  assert(jarUpload.data.get('file').name === 'service.jar', 'captured JAR file was lost');
  jarUpload.resolve({ result: 'uploaded' }); await creating; await tick();
  assert(opened('add') && el('f_name') === secondDraft && secondDraft.value === 'second-node-draft', 'old creation completion closed or cleared the current node draft');

  // Returning to a node during an operation creates a disabled form that must unlock.
  selNode('n1'); await tick(); toggleTomcat(true);
  el('tc_name').value = 'busy-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tomcatFailure = addTomcat(false), originalTomcat = el('tomcatFields');
  const failedTomcat = drawerTest.tomcats.shift();
  assert(failedTomcat && originalTomcat.disabled, 'Tomcat save is not busy');
  selNode('n2'); await tick(); selNode('n1'); await tick(); toggleTomcat(true);
  const replacementTomcat = el('tomcatFields');
  assert(replacementTomcat !== originalTomcat && replacementTomcat.disabled, 'returning node did not reflect in-flight Tomcat operation');
  el('tc_name').value = 'retry-draft';
  failedTomcat.resolve(response({ error: 'test creation failure' }, 400)); await tomcatFailure;
  assert(!replacementTomcat.disabled && el('tc_name').value === 'retry-draft', 'detached Tomcat completion left current form disabled or cleared');

  el('tc_name').value = 'bound-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tomcatSuccess = addTomcat(true), tomcatRequest = drawerTest.tomcats.shift();
  selNode('n2'); await tick(); toggleTomcat(true); el('tc_name').value = 'new-target-tomcat';
  tomcatRequest.resolve(response({ result: 'created' })); await tomcatSuccess; await tick();
  assert(drawerTest.calls.some(call => call.url === '/api/nodes/n1/services/bound-tomcat/start'), 'Tomcat post-create start lost its captured node');
  assert(!drawerTest.calls.some(call => call.url === '/api/nodes/n2/services/bound-tomcat/start'), 'Tomcat start reached current rather than original node');
  assert(opened('tomcat') && el('tc_name').value === 'new-target-tomcat', 'old Tomcat success cleared a different node form');

  selNode('n1'); await tick(); openAdd(); el('f_name').value = 'failing-jar'; el('f_jar').value = 'D:/apps/failing.jar';
  const failing = addSvc(false), failRequest = drawerTest.creates.shift();
  selNode('n2'); await tick(); openAdd(); el('f_name').value = 'keep-after-error';
  failRequest.resolve(response({ error: 'test node failure' }, 400)); await failing;
  assert(opened('add') && el('f_name').value === 'keep-after-error' && !el('addFields').disabled, 'old creation error changed current node form');

  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert(!el('serviceDrawer').classList.contains('open'), 'Escape did not close creation drawer');
  openAdd(); openDrawer('jdkDrawer');
  assert(document.querySelectorAll('.drawer.open').length === 1 && el('jdkDrawer').classList.contains('open'), 'creation drawer overlaps another drawer');
  openAdd(); goHome();
  assert(!el('serviceDrawer').classList.contains('open'), 'home navigation left creation drawer active');
  selNode('n1'); await tick(); myRole = 'viewer';
  toggleAdd(true); toggleTomcat(true);
  assert(!el('serviceDrawer').classList.contains('open'), 'viewer opened creation drawer');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  document.documentElement.setAttribute('data-service-drawer-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-service-drawer-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'service-drawer-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-service-drawer-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=12000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 30000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-service-drawer-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="service-drawer-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish');
    }
    console.log('PASS: service creation drawer tabs; refresh/focus/FileList retention; close/Escape/home/node binding; multi-stage upload targets; duplicate prevention; returning-node busy recovery; asynchronous success/error isolation; viewer guard.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
