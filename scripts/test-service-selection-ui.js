// Run with node scripts/test-service-selection-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Uses the real page and DOM events with a mock API; no npm packages are required.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const makeService = (name, state) => ({ name, state, jar: '/apps/' + name + '.jar', pid: state === 'running' ? 1234 : 0, restarts: 0 });
window.selectionAPI = { reads: 0, calls: [], posts: [], pending: [], hold: false, confirm: true, prompts: [], nodes: [
  { id: 'n1', name: 'First node', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, existing_services: true, services: [makeService('alpha', 'stopped'), makeService('beta', 'running'), makeService('gamma', 'failed'), makeService('delta', 'starting'), makeService('epsilon', 'backoff'), makeService('zeta', 'stopped')] },
  { id: 'n2', name: 'Second node', os: 'windows', arch: 'amd64', version: '0.21.0', online: true, existing_services: true, services: [makeService('alpha', 'running'), makeService('omega', 'stopped')] },
  { id: 'empty', name: 'Empty node', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, existing_services: true, services: [] }
] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { selectionAPI.prompts.push(text); return selectionAPI.confirm; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET'; selectionAPI.calls.push({ url, method });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') { selectionAPI.reads++; return response(selectionAPI.nodes); }
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/nginx')) return response({ configured: true, bin_ok: true, conf_ok: true, running: true, pid: 5678, config: { type: 'nginx', bin: '/usr/sbin/nginx' } });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  const action = url.match(/^\\/api\\/nodes\\/([^/]+)\\/services\\/([^/]+)\\/(start|stop|restart)$/);
  if (method === 'POST' && action) {
    const request = { node: decodeURIComponent(action[1]), name: decodeURIComponent(action[2]), action: action[3] };
    selectionAPI.posts.push(request);
    if (selectionAPI.hold) return new Promise(resolve => selectionAPI.pending.push({ request, resolve }));
    return response({ result: 'ok' });
  }
  throw new Error('Unexpected API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const rows = () => [...document.querySelectorAll('#svcTbody tr[data-service]')];
  const box = name => [...document.querySelectorAll('#svcTbody input.svc-select')].find(item => item.dataset.service === name);
  const chosen = id => [...selectedServiceNames(id || selId)].sort();
  const expectChosen = (names, text, id) => assert(JSON.stringify(chosen(id)) === JSON.stringify(names.slice().sort()), text + ': ' + JSON.stringify(chosen(id)));
  const filter = value => { el('svcSearch').value = value; el('svcSearch').dispatchEvent(new Event('input', { bubbles: true })); };
  const clickNode = async id => {
    const item = [...document.querySelectorAll('#nodeList .node')].find(n => (n.getAttribute('onclick') || '').includes("'" + id + "'"));
    assert(item, 'node control missing: ' + id); item.click(); await sleep(0);
  };
  const select = async names => {
    filter(''); el('svcClearSelection').click();
    names.forEach(name => { assert(box(name), 'missing checkbox: ' + name); box(name).click(); });
    await sleep(0); expectChosen(names, 'checkbox selection differs from requested names');
  };
  const requests = (start, expected, text) => {
    const actual = selectionAPI.posts.slice(start).map(r => r.node + '/' + r.name + '/' + r.action).sort();
    assert(JSON.stringify(actual) === JSON.stringify(expected.slice().sort()), text + ': ' + JSON.stringify(actual));
  };
  const buttonFor = action => el('svcSelected' + action[0].toUpperCase() + action.slice(1));
  const clickBatch = async action => { buttonFor(action).click(); await sleep(0); };
  const drag = async (name, targetName) => {
    const source = rows().find(r => r.dataset.service === name).querySelector('.svc-drag-handle');
    const target = rows().find(r => r.dataset.service === targetName), rect = target.getBoundingClientRect(), dataTransfer = new DataTransfer();
    source.dispatchEvent(new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer }));
    const event = { bubbles: true, cancelable: true, dataTransfer, clientX: rect.left + 12, clientY: rect.top + rect.height * .2 };
    target.dispatchEvent(new DragEvent('dragover', event)); target.dispatchEvent(new DragEvent('drop', event));
    source.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer })); await sleep(0);
  };
  await refresh(); await sleep(0); await clickNode('n1');
  const actionLabels = name => [...rows().find(row => row.dataset.service === name).querySelectorAll('.svc-actions button')]
    .map(button => button.textContent.trim()).filter(label => ['启动', '停止', '重启'].includes(label));
  assert(JSON.stringify(actionLabels('alpha')) === JSON.stringify(['启动']) && JSON.stringify(actionLabels('gamma')) === JSON.stringify(['启动']), 'inactive services still show stop/restart');
  assert(rows().find(row => row.dataset.service === 'alpha').querySelector('.svc-action-start') && rows().find(row => row.dataset.service === 'alpha').querySelector('.svc-action-log') && rows().find(row => row.dataset.service === 'alpha').querySelector('.svc-action-edit') && rows().find(row => row.dataset.service === 'alpha').querySelector('.svc-action-delete'), 'service action colors are missing');
  for (const name of ['beta', 'delta', 'epsilon']) assert(JSON.stringify(actionLabels(name)) === JSON.stringify(['停止', '重启']), name + ' still shows start or hides active actions');
  assert(rows().find(row => row.dataset.service === 'beta').querySelector('.svc-action-stop') && rows().find(row => row.dataset.service === 'beta').querySelector('.svc-action-restart'), 'active service action colors are missing');
  const coloredActions = ['.svc-action-start','.svc-action-stop','.svc-action-restart','.svc-action-log','.svc-action-edit','.svc-action-delete'].map(selector => document.querySelector('#svcTbody ' + selector));
  assert(coloredActions.every(Boolean) && new Set(coloredActions.map(button => getComputedStyle(button).backgroundColor)).size === 6, 'service action backgrounds are not distinct');
  document.documentElement.dataset.theme = 'dark';
  assert(new Set(coloredActions.map(button => getComputedStyle(button).backgroundColor)).size === 6, 'dark theme service action backgrounds are not distinct');
  document.documentElement.dataset.theme = 'light';
  selectionAPI.nodes[0].services.find(service => service.name === 'alpha').state = 'running'; await refresh(); await sleep(0);
  assert(JSON.stringify(actionLabels('alpha')) === JSON.stringify(['停止', '重启']), 'status change did not switch visible buttons');
  selectionAPI.nodes[0].services.find(service => service.name === 'alpha').state = 'stopped'; await refresh(); await sleep(0);
  assert(el('svcSelectAll') && rows().length === 6 && document.querySelectorAll('#svcTbody input.svc-select').length === 6, 'managed service checkboxes are missing or include nginx');
  assert(document.querySelectorAll('#svcTbody tr').length === rows().length && el('nodePanelProxy').textContent.includes('反向代理') && el('nodePanelProxy').hidden, 'reverse proxy is mixed into the service list');
  assert(el('svcSelectionBar').hidden, 'batch buttons are shown without a selection');
  expectChosen([], 'initial selection is not empty');
  assert(!el('svcSelectAll').checked && !el('svcSelectAll').indeterminate, 'empty header selection is incorrect');
  box('alpha').click();
  expectChosen(['alpha'], 'row click did not select alpha');
  assert(el('svcSelectAll').indeterminate && !el('svcSelectAll').checked, 'partial selection lacks indeterminate header');
  el('svcSelectAll').click();
  expectChosen(['alpha', 'beta', 'gamma', 'delta', 'epsilon', 'zeta'], 'header select-all missed managed services');
  assert(el('svcSelectAll').checked && !el('svcSelectAll').indeterminate, 'full header selection is incorrect');
  el('svcSelectAll').click(); expectChosen([], 'header deselect-all failed');

  await select(['alpha', 'gamma']); filter('beta');
  assert(rows().length === 1 && !el('svcSelectAll').checked && !el('svcSelectAll').indeterminate, 'hidden selection incorrectly marks visible header');
  el('svcSelectAll').click(); expectChosen(['alpha', 'beta', 'gamma'], 'filtered select-all changed hidden selection');
  const count = el('svcSelectedCount').textContent;
  assert(count.includes('3') && count.includes('2') && /隐藏|筛选外|不可见|不在当前筛选/.test(count), 'selected count does not explain hidden selection: ' + count);
  el('svcSelectAll').click(); expectChosen(['alpha', 'gamma'], 'filtered deselect-all cleared hidden selection');
  el('svcClearSelection').click(); expectChosen([], 'clear-selection did not clear hidden entries');
  filter('no-service-matches');
  assert(el('svcSelectAll').disabled && !el('svcSelectAll').checked && !el('svcSelectAll').indeterminate, 'empty filter leaves header actionable');
  filter('');

  await select(['alpha', 'beta']); box('alpha').focus();
  const reads = selectionAPI.reads; await sleep(5200);
  assert(selectionAPI.reads > reads, 'real automatic refresh did not run');
  expectChosen(['alpha', 'beta'], 'automatic refresh lost selection');
  assert(document.activeElement === box('alpha'), 'automatic refresh lost checkbox focus');
  el('si_name').closest('th').click(); el('si_name').closest('th').click();
  expectChosen(['alpha', 'beta'], 'column sort lost selection');
  assert(box('alpha').checked && box('beta').checked, 'column sort unchecked selected rows');
  el('svcManualSort').click(); await drag('alpha', 'zeta');
  expectChosen(['alpha', 'beta'], 'manual drag lost selection');
  assert(box('alpha').checked && box('beta').checked, 'manual drag unchecked selected rows');
  await clickNode('n2'); expectChosen([], 'selection leaked into another node');
  box('alpha').click(); expectChosen(['alpha'], 'same-named service selection failed on another node');
  await clickNode('n1'); expectChosen(['alpha', 'beta'], 'switching nodes lost first-node selection');

  const removed = selectionAPI.nodes[0].services.find(s => s.name === 'alpha');
  selectionAPI.nodes[0].services = selectionAPI.nodes[0].services.filter(s => s.name !== 'alpha');
  selectionAPI.nodes[0].services.push(makeService('eta', 'stopped'));
  await refresh(); await sleep(0);
  expectChosen(['beta'], 'deleted service remains selected or new service was automatically selected');
  assert(!box('eta').checked, 'new service was automatically selected');
  selectionAPI.nodes[0].services.push(removed); await refresh(); await sleep(0);
  expectChosen(['beta'], 'recreated service inherited deleted selection');
  await clickNode('empty');
  expectChosen([], 'empty node has a selection');
  assert(el('svcSelectAll').disabled && !el('svcSelectAll').checked && !el('svcSelectAll').indeterminate && !document.querySelector('#svcTbody input.svc-select'), 'empty node/nginx row is selectable');
  const beforeEmpty = selectionAPI.posts.length; await clickBatch('start'); await clickBatch('stop'); await clickBatch('restart');
  requests(beforeEmpty, [], 'empty node batch dispatched requests');

  await clickNode('n1'); await select(['alpha', 'beta', 'gamma']);
  selectionAPI.confirm = false;
  let start = selectionAPI.posts.length;
  await clickBatch('start'); requests(start, [], 'cancelled selection batch dispatched requests');
  const cancelled = selectionAPI.prompts[selectionAPI.prompts.length - 1];
  assert(cancelled.includes('alpha') && cancelled.includes('gamma') && !cancelled.includes('beta'), 'confirmation includes unqualified service names');
  selectionAPI.confirm = true; selectionAPI.hold = true;
  await clickBatch('start');
  assert(selectionAPI.pending.length === 1 && selectionAPI.posts.length === start + 1, 'batch did not wait for its first operation');
  const first = selectionAPI.pending.shift();
  assert(first.request.node === 'n1' && ['alpha', 'gamma'].includes(first.request.name), 'first selected start targeted the wrong service');
  buttonFor('start').click(); await batchAct('start', true); await sleep(0);
  assert(selectionAPI.posts.length === start + 1 && selectionAPI.pending.length === 0, 'repeated batch click dispatched duplicate work');
  await clickNode('n2'); await select(['omega']);
  selectionAPI.hold = false; first.resolve(response({ error: 'simulated first-operation failure' }, 500)); await sleep(0);
  requests(start, ['n1/alpha/start', 'n1/gamma/start'], 'selection snapshot was lost after node switch or first failure');
  assert(el('toast').textContent.includes('成功') && el('toast').textContent.includes('失败') && el('toast').textContent.includes(first.request.name), 'partial failure summary omitted counts or failed service');
  expectChosen(['omega'], 'completion of old-node batch changed new-node selection');

  await clickNode('n1'); await select(['alpha']);
  selectionAPI.hold = true; start = selectionAPI.posts.length;
  await clickBatch('start');
  assert(selectionAPI.pending.length === 1, 'first concurrent batch did not remain pending');
  const firstBatch = selectionAPI.pending.shift();
  await clickNode('n2'); await select(['alpha']); await clickBatch('stop');
  assert(selectionAPI.pending.length === 1, 'same-named service on another node was blocked by the first batch');
  const secondBatch = selectionAPI.pending.shift();
  requests(start, ['n1/alpha/start', 'n2/alpha/stop'], 'concurrent node batches targeted the wrong node or action');
  assert(el('prog').style.display !== 'none' && buttonFor('stop').disabled, 'pending concurrent batch has no progress or busy feedback');
  firstBatch.resolve(response({ result: 'ok' })); await sleep(0);
  assert(el('prog').style.display !== 'none' && el('progText').textContent.includes('其余 1 个节点') && buttonFor('stop').disabled, 'first finished batch hid the remaining node batch progress or cleared its busy state');
  secondBatch.resolve(response({ result: 'ok' })); await sleep(0);
  assert(el('prog').style.display === 'none' && !buttonFor('stop').disabled, 'last finished batch did not clear shared progress and its busy state');
  selectionAPI.hold = false;

  await clickNode('n1'); await select(['alpha', 'beta', 'delta', 'epsilon']);
  start = selectionAPI.posts.length; await clickBatch('stop');
  requests(start, ['n1/beta/stop', 'n1/delta/stop', 'n1/epsilon/stop'], 'selected stop ignored states or selection');
  await select(['beta', 'epsilon', 'zeta']);
  start = selectionAPI.posts.length; await clickBatch('restart');
  requests(start, ['n1/beta/restart', 'n1/epsilon/restart'], 'selected restart ignored states or selection');
  await select(['beta']); start = selectionAPI.posts.length;
  await clickBatch('start'); requests(start, [], 'start attempted an already active selected service');
  el('svcClearSelection').click(); await clickBatch('restart');
  requests(start, [], 'empty selection dispatched restart requests');

  await select(['alpha']); start = selectionAPI.posts.length;
  nodes.find(n => n.id === 'n1').online = false; renderMain();
  await clickBatch('start'); await batchAct('start', true);
  requests(start, [], 'offline node accepted batch requests');
  nodes.find(n => n.id === 'n1').online = true; renderMain();
  myRole = 'viewer'; renderMain();
  if (buttonFor('start')) await clickBatch('start');
  await batchAct('start', true); requests(start, [], 'viewer accepted batch requests');
  myRole = 'admin'; renderMain();

  assert(![...document.querySelectorAll('button')].some(button => ["batchAct('start')", "batchAct('stop')", "batchAct('restart')"].includes(button.getAttribute('onclick'))), 'obsolete all-service actions remain visible');
  assert(el('svcSearch').nextElementSibling === el('svcStateFilter'), 'state filter is not beside the service search');
  assert(selectionAPI.posts.every(request => request.name !== 'nginx'), 'selection actions targeted nginx');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  document.documentElement.setAttribute('data-selection-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-selection-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'selection-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-selection-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=15000', 'file://' + page], { detached: process.platform !== 'win32' });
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
    if (!result.stdout.includes('data-selection-test="PASS"')) { const failure = result.stdout.match(/<pre id="selection-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: real checkbox/header clicks; partial/filtered/hidden selections; refresh focus; sorting/dragging; per-node isolation; selected start/stop/restart and state eligibility; confirmation cancellation; duplicate suppression; original-node batch snapshot across navigation; offline/viewer guards; obsolete all-service actions removed.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
