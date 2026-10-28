// node scripts/test-existing-service-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.exTest = { calls: [], inspect: [], saves: [], uploads: [], prompts: [], confirm: true, nodeReads: 0,
  nodes: [{ id: 'n1', name: 'Linux', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, services: [], existing_services: true, start_dependencies: true, preserve_upgrade: true, jar_preflight: true },
    { id: 'n2', name: 'Windows', os: 'windows', arch: 'amd64', version: '0.21.0', online: true, services: [], existing_services: true, preserve_upgrade: true, jar_preflight: true },
    { id: 'old', name: 'Old', os: 'linux', arch: 'amd64', version: '0.20.0', online: true, services: [] }] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { exTest.prompts.push(text); return exTest.confirm; };
window.fetch = async (url, options = {}) => {
  const body = options.body ? JSON.parse(options.body) : undefined;
  exTest.calls.push({ url, method: options.method || 'GET', body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') { exTest.nodeReads++; return response(exTest.nodes); }
  if (url === '/api/server/info') return response({ version: '0.22.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/jar-preflight')) return response({ compatible: true, required_java: 17, selected_java: 17 });
  if (url.endsWith('/existing-service/inspect')) return new Promise(resolve => exTest.inspect.push({ url, body, resolve }));
  if (url.endsWith('/existing-service')) return new Promise(resolve => exTest.saves.push({ url, body, resolve }));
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
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById('ex_' + id);
  const input = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('input', { bubbles: true })); };
  const mode = value => { el('mode').value = value; el('mode').dispatchEvent(new Event('change', { bubbles: true })); };
  const pidKey = (key, options = {}) => {
    const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...options });
    el('pid').dispatchEvent(event); return event;
  };
  const clickSave = async () => { el('save').click(); await sleep(0); };
  const feedback = (text, field) => {
    assert(el('message').textContent.includes(text), 'inline save feedback missing: ' + text);
    assert(document.getElementById('toast').style.display !== 'none' && document.getElementById('toast').textContent.includes(text), 'visible save toast missing: ' + text);
    if (field) assert(document.activeElement === el(field), 'invalid field was not focused: ' + field);
  };
  const info = (pid, extra = {}) => ({ pid, identity: 'secret-process-identity-' + pid, jar: '/apps/existing service.jar', workdir: '/apps', java_home: '/jdk', jvm_opts: ['-Dlabel=two words'], args: ['first argument', '', 'last'], ...extra });
  const inspect = async (pid, data) => {
    input('pid', String(pid)); const task = inspectExistingService();
    const pending = exTest.inspect.pop(); assert(pending.body.pid === pid, 'wrong inspect PID');
    pending.resolve(response(data || info(pid))); await task;
  };
  uploadWithProgress = async (url, data) => { exTest.uploads.push({ url, data }); return { new_version: '0.22.0', results: [] }; };
  document.getElementById('agentUpFile').click = () => {};
  document.getElementById('batchUpFile').click = () => {};
  await refresh(); await sleep(0);
  selNode('n1'); await sleep(0);
  assert(document.getElementById('existingServiceBtn'), 'supported admin entry missing');
  document.getElementById('existingServiceBtn').click();
  document.getElementById('serviceTabAdd').click();
  const drawer = document.getElementById('serviceDrawer');
  assert(drawer && drawer.classList.contains('open') && drawer.contains(document.getElementById('addWrap')), 'new-service entry did not open the service drawer');
  assert(!document.getElementById('main').contains(document.getElementById('addWrap')), 'new-service form is still embedded below the table');
  const newName = document.getElementById('f_name'), newFile = document.getElementById('f_file');
  newName.value = 'new-service-draft'; newName.dispatchEvent(new Event('input', { bubbles: true }));
  const newFiles = new DataTransfer(); newFiles.items.add(new File(['test jar'], 'draft.jar'));
  newFile.files = newFiles.files; newFile.dispatchEvent(new Event('change', { bubbles: true }));
  newName.focus(); newName.setSelectionRange(2, 5);
  const newReads = exTest.nodeReads;
  await sleep(5200);
  assert(exTest.nodeReads > newReads && document.getElementById('f_name') === newName && newName.value === 'new-service-draft' && document.activeElement === newName && newName.selectionStart === 2, 'new-service drawer refresh replaced draft or focus');
  assert(document.getElementById('f_file') === newFile && newFile.files.length === 1 && newFile.files[0].name === 'draft.jar', 'new-service drawer refresh lost selected file');
  [...drawer.querySelectorAll('.d-head button')].find(button => button.textContent === '关闭').click();
  assert(!drawer.classList.contains('open'), 'service drawer close button failed');
  document.getElementById('existingServiceBtn').click();
  document.getElementById('serviceTabAdd').click();
  assert(drawer.classList.contains('open') && document.getElementById('f_name') === newName && newFile.files.length === 1, 'reopening new-service drawer lost draft/files');
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  assert(!drawer.classList.contains('open'), 'Escape did not close service drawer');
  document.getElementById('existingServiceBtn').click();
  assert(drawer.classList.contains('open') && drawer.contains(document.getElementById('existingForm')) && !document.getElementById('main').contains(document.getElementById('existingForm')), 'existing-service entry did not open the shared drawer');
  assert(el('mode').value === 'file' && !el('auto').checked && !el('restart').checked, 'registration defaults are unsafe');
  await clickSave();
  feedback('服务名', 'name');
  assert(el('message').compareDocumentPosition(el('save')) & Node.DOCUMENT_POSITION_FOLLOWING, 'save feedback is below the button and can be hidden outside the viewport');
  assert(exTest.saves.length === 0, 'empty registration was submitted');
  input('name', '服务名称');
  await clickSave();
  feedback('服务名', 'name');
  assert(exTest.saves.length === 0, 'invalid service name was submitted');
  input('name', 'existing-app');
  await clickSave();
  feedback('JAR', 'jar');
  assert(exTest.saves.length === 0, 'registration without JAR was submitted');
  input('name', 'existing-app'); input('label', 'draft label'); input('jar', '/apps/existing service.jar'); input('depends', 'database'); input('jvm', '-Dlabel=two words');
  input('args', 'one argument\\n\\nthree');
  [...drawer.querySelectorAll('.d-head button')].find(button => button.textContent === '关闭').click();
  assert(!drawer.classList.contains('open'), 'existing-service drawer close button failed');
  document.getElementById('existingServiceBtn').click();
  assert(el('name').value === 'existing-app' && el('label').value === 'draft label', 'reopening existing-service drawer lost its draft');
  document.getElementById('serviceTabAdd').click();
  assert(document.getElementById('f_name') === newName && newName.value === 'new-service-draft' && newFile.files.length === 1, 'drawer tab switch lost new-service draft/files');
  document.getElementById('serviceTabExisting').click();
  assert(el('name').value === 'existing-app' && el('args').value === 'one argument\\n\\nthree', 'drawer tab switch lost existing-service draft');
  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
  assert(!drawer.classList.contains('open'), 'Escape did not close existing-service drawer');
  document.getElementById('existingServiceBtn').click();
  const field = el('label'); field.focus(); field.setSelectionRange(2, 6);
  const reads = exTest.nodeReads;
  await sleep(5200);
  assert(exTest.nodeReads > reads, 'five-second refresh did not run');
  assert(el('label') === field && field.value === 'draft label' && document.activeElement === field && field.selectionStart === 2, 'refresh lost input/focus');
  el('save').click(); el('save').click(); await sleep(0);
  assert(exTest.saves.length === 1, 'duplicate save was sent: count=' + exTest.saves.length + ' message=' + el('message').textContent);
  assert(el('save').disabled && el('save').textContent.includes('正在保存'), 'pending save has no busy feedback');
  let save = exTest.saves.pop();
  assert(save.body.pid === 0 && save.body.identity === '' && !save.body.spec.auto_start, 'registration tried to adopt/start');
  assert(JSON.stringify(save.body.spec.depends_on) === JSON.stringify(['database']), 'existing-service dependency was not submitted');
  assert(save.body.spec.jvm_opts[0] === '-Dlabel=two words', 'JVM value split at spaces');
  assert(save.body.spec.args.length === 3 && save.body.spec.args[1] === '', 'argument lines/empty arg lost');
  save.resolve(response({ error: 'path missing' }, 400)); await sleep(0);
  assert(el('name').value === 'existing-app' && el('message').textContent.includes('path missing') && !el('save').disabled, 'save failure lost form or busy remained');
  feedback('path missing');

  mode('process');
  assert(!el('save').disabled && !el('pidrow').hidden, 'process mode cannot explain why inspection is required');
  await clickSave();
  feedback('读取', 'pid');
  assert(exTest.saves.length === 0, 'adoption submitted without inspected identity');

  input('pid', '100');
  const inspectCount = () => exTest.calls.filter(call => call.url.endsWith('/existing-service/inspect')).length;
  const beforeKeys = inspectCount();
  const ordinaryKey = pidKey('1');
  const composingEnter = pidKey('Enter', { isComposing: true });
  const legacyIMEEnter = pidKey('Enter', { keyCode: 229 });
  assert(composingEnter.isComposing && legacyIMEEnter.keyCode === 229, 'IME keyboard fixtures did not preserve composition flags');
  assert(!ordinaryKey.defaultPrevented && !composingEnter.defaultPrevented && !legacyIMEEnter.defaultPrevented, 'ordinary typing or IME confirmation was intercepted');
  assert(inspectCount() === beforeKeys && exTest.inspect.length === 0, 'ordinary typing or IME confirmation inspected a PID');
  for (const invalidPID of ['', '0', '-1', '1.5', '1e2', 'abc', '9007199254740992']) {
    input('pid', invalidPID);
    assert(pidKey('Enter').defaultPrevented, 'PID Enter did not prevent its default action');
    await sleep(0);
    feedback('有效的正整数 PID', 'pid');
    assert(inspectCount() === beforeKeys && exTest.inspect.length === 0 && exTest.saves.length === 0, 'invalid PID Enter sent a request: ' + invalidPID);
  }
  input('pid', '100');
  const enter = pidKey('Enter');
  assert(enter.defaultPrevented && exTest.inspect.length === 1 && inspectCount() === beforeKeys + 1, 'PID Enter did not send exactly one inspection');
  assert(el('inspect').disabled && el('inspect').textContent.includes('正在读取') && el('save').disabled, 'PID Enter has no pending inspection feedback');
  pidKey('Enter'); pidKey('Enter', { repeat: true });
  assert(exTest.inspect.length === 1 && inspectCount() === beforeKeys + 1 && exTest.saves.length === 0, 'repeated PID Enter duplicated inspection or submitted adoption');
  const enterRequest = exTest.inspect.pop();
  assert(enterRequest.url === '/api/nodes/n1/existing-service/inspect' && enterRequest.body.pid === 100, 'PID Enter inspected the wrong node or PID');
  enterRequest.resolve(response(info(100))); await sleep(0);
  assert(existingDraft('n1').inspected.pid === 100 && el('jar').value === '/apps/existing service.jar' && el('message').textContent.includes('已读取 PID 100'), 'PID Enter did not populate inspection results');
  assert(!el('inspect').disabled && !el('save').disabled && exTest.saves.length === 0, 'PID Enter left inspection busy or saved without confirmation');

  input('pid', '101');
  const stale = inspectExistingService(), staleRequest = exTest.inspect.pop();
  input('pid', '102');
  staleRequest.resolve(response(info(101))); await stale;
  assert(!existingDraft('n1').inspected && !el('save').disabled, 'edited PID accepted an old inspection or prevented validation feedback');
  await clickSave();
  feedback('读取', 'pid');
  assert(exTest.saves.length === 0, 'edited PID submitted an old inspected identity');
  await inspect(102);
  assert(!el('save').disabled && el('jar').value === '/apps/existing service.jar', 'inspection did not fill form');
  assert(!document.getElementById('existingForm').textContent.includes('secret-process-identity'), 'identity leaked into form');
  input('env', 'invalid env');
  await clickSave();
  feedback('环境变量', 'env');
  assert(exTest.saves.length === 0, 'invalid environment was submitted');
  input('env', 'LABEL=two words');
  exTest.confirm = false;
  await clickSave();
  assert(exTest.saves.length === 0 && el('message').textContent.includes('已取消接管，尚未保存。'), 'cancelled adoption submitted or had no feedback');
  assert(!el('save').disabled && existingDraft('n1').inspected, 'cancelled adoption lost inspection or left button busy');
  exTest.confirm = true;
  el('save').click(); el('save').click(); await sleep(0);
  assert(exTest.saves.length === 1, 'adoption button dispatched duplicate saves');
  save = exTest.saves.pop();
  assert(save.body.pid === 102 && save.body.identity === 'secret-process-identity-102', 'adoption did not use inspected identity');
  assert(JSON.stringify(save.body.spec.args) === JSON.stringify(['first argument', '', 'last']), 'original inspected args changed');
  assert(save.body.spec.env.LABEL === 'two words' && !save.body.spec.auto_start, 'restart config was changed');
  assert(exTest.prompts.at(-1).includes('日志输出') && exTest.prompts.at(-1).includes('原启动方式'), 'adoption confirmation missing constraints');
  save.resolve(response({ error: 'process identity changed' }, 400)); await sleep(0);
  assert(el('name').value === 'existing-app' && !el('save').disabled && !existingDraft('n1').inspected, 'stale identity failure did not preserve form/revoke inspection');
  feedback('process identity changed');
  await clickSave();
  feedback('读取', 'pid');
  assert(exTest.saves.length === 0, 'failed adoption reused revoked identity');

  input('pid', '103'); const switching = inspectExistingService(), pending = exTest.inspect.pop();
  selNode('n2'); await sleep(0);
  assert(!drawer.classList.contains('open'), 'node switch left an old-node service drawer open');
  assert(!document.getElementById('f_name'), 'old-node new-service form remained available after node switch');
  const beforeClosedActions = exTest.calls.filter(call => call.method === 'POST').length;
  await addSvc(false); await addTomcat(false);
  assert(exTest.calls.filter(call => call.method === 'POST').length === beforeClosedActions, 'closed service drawer dispatched an old-node form');
  toggleExistingService(true); input('name', 'windows-app');
  pending.resolve(response(info(103))); await switching;
  assert(el('name').value === 'windows-app' && el('jar').value === '', 'old-node inspection populated new node');
  mode('process');
  await inspect(201, info(201, { jar: 'C:\\\\apps\\\\live.jar', workdir: '', args: [''], jvm_opts: [] }));
  assert(el('name').value === 'windows-app' && el('workdir').value === 'C:\\\\apps', 'inspection replaced a custom name or failed to default the JAR directory');
  input('workdir', '');
  await clickSave();
  assert(exTest.saves.length === 0 && el('message').textContent.includes('工作目录'), 'unknown Windows cwd was accepted');
  feedback('工作目录', 'workdir');
  input('workdir', 'relative\\\\apps');
  await clickSave();
  feedback('工作目录', 'workdir');
  assert(exTest.saves.length === 0, 'relative Windows cwd was submitted');
  input('workdir', 'C:\\\\apps');
  await clickSave(); save = exTest.saves.pop();
  assert(save.url === '/api/nodes/n2/existing-service' && save.body.spec.args.length === 1 && save.body.spec.args[0] === '', 'Windows save path/original empty arg wrong');
  selNode('n1'); await sleep(0); toggleExistingService(true);
  const keptMessage = el('message').textContent;
  save.resolve(response({ result: 'created', adopted: true })); await sleep(0);
  assert(el('message').textContent === keptMessage && el('name').value === 'existing-app', 'old save completion changed selected node form');
  assert(!existingDraft('n1').inspected, 'returning to node restored stale identity');
  mode('file'); await clickSave(); save = exTest.saves.pop();
  assert(save.body.pid === 0 && save.body.identity === '', 'mode change retained adoption identity');
  save.resolve(response({ result: 'created', adopted: false })); await sleep(0);
  assert(el('message').textContent.includes('已登记服务') && document.getElementById('toast').textContent.includes('已登记服务'), 'successful registration has no feedback');
  assert(!exTest.calls.some(c => c.url.endsWith('/start')), 'registration started a process');

  const node = nodes.find(n => n.id === 'n1');
  node.online = false;
  await clickSave();
  assert(exTest.saves.length === 0 && document.getElementById('toast').textContent.includes('离线'), 'offline save silently returned or dispatched a request');
  node.online = true;
  renderMain();
  myRole = 'viewer';
  await clickSave();
  assert(exTest.saves.length === 0 && /权限|管理/.test(document.getElementById('toast').textContent), 'save without permission silently returned or dispatched a request: ' + document.getElementById('toast').textContent);

  renderMain();
  assert(!document.getElementById('existingServiceBtn') && !document.getElementById('existingForm'), 'viewer has existing-service controls');
  const callCount = exTest.calls.filter(c => c.method === 'POST').length;
  await inspectExistingService(); await saveExistingService(); pickAgentUp();
  assert(exTest.calls.filter(c => c.method === 'POST').length === callCount, 'viewer action dispatched mutation calls');
  myRole = 'admin'; selNode('old'); await sleep(0);
  assert(document.getElementById('existingServiceBtn'), 'old Agent has no supported new-service entry');
  document.getElementById('existingServiceBtn').click();
  assert(drawer.classList.contains('open') && document.getElementById('f_name') && !document.getElementById('addWrap').hidden, 'old Agent entry did not open new JAR service form');
  assert(document.getElementById('serviceTabExisting').disabled && document.getElementById('serviceTabExisting').title.includes('0.21.0'), 'old Agent existing-service capability warning missing');
  document.getElementById('serviceTabExisting').click(); assert(!document.getElementById('existingForm'), 'old Agent form opened');
  pickAgentUp(); assert(document.getElementById('toast').textContent.includes('维护'), 'old Agent upgrade was not rejected');
  goHome(); batchUpOpen = true; renderBatchUp();
  const oldCheck = [...document.querySelectorAll('.bu')].find(x => x.value === 'old');
  assert(oldCheck.disabled, 'old Agent batch checkbox enabled');
  buSelectPlat('linux/amd64', true); assert(!oldCheck.checked, 'select all selected old Agent');

  selNode('n1'); await sleep(0); pickAgentUp();
  const files = new DataTransfer(); files.items.add(new File(['binary'], 'jarpilot-agent'));
  document.getElementById('agentUpFile').files = files.files;
  document.getElementById('agentUpFile').dispatchEvent(new Event('change')); await sleep(0);
  assert(exTest.uploads.at(-1).url === '/api/nodes/n1/agent', 'Agent upgrade used wrong node');
  const upgradePrompt = exTest.prompts.at(-1);
  assert(upgradePrompt.includes('保留受管 JAR 进程与 PID') && upgradePrompt.includes('失败后请检查') && !upgradePrompt.includes('停止本机全部受管服务'), 'Agent upgrade copy still promises restart/zero impact');
  pickAgentUp(); selNode('n2'); await sleep(0);
  const uploadCount = exTest.uploads.length;
  document.getElementById('agentUpFile').files = files.files;
  document.getElementById('agentUpFile').dispatchEvent(new Event('change')); await sleep(0);
  assert(exTest.uploads.length === uploadCount, 'file chosen for another node was uploaded');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  document.documentElement.setAttribute('data-existing-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-existing-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'existing-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-existing-ui-'));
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
    if (!result.stdout.includes('data-existing-test="PASS"')) { const failure = result.stdout.match(/<pre id="existing-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: shared service drawer entries/tabs/close/Escape/node isolation; new-service draft/FileList preservation; real save-button clicks; PID Enter inspection/duplicate suppression/IME and ordinary-key isolation/invalid PID validation; validation toast/focus; file/process modes; cancellation; raw argument arrays; refresh/focus; duplicate/save failure; PID/node identity races; Windows cwd; authorization/capabilities; register without start; Agent upgrade warnings/target binding.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
