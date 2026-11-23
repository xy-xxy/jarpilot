// Run with node scripts/test-node-groups-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Exercises the real sidebar in a resizable frame with a mock API, without npm packages.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const makeNode = (id, group, name, label, ip, online = true) => ({ id, group_id: group, name, label, ip, online, os: 'linux', arch: 'amd64', services: [] });
window.groupTest = { calls: [], prompts: [], confirm: true, holdGroups: false, holdWrites: false, failWrites: false,
  failGroups: parent.groupTestScenario === 'unavailable', reads: [], writes: [], groups: [{ id: 'g1', name: 'Production' }, { id: 'g2', name: 'Empty <img src=x onerror="window.groupInjected=1">' }],
  nodes: [makeNode('root', '', 'root-machine', 'Root service', '10.0.0.1'), makeNode('n1', 'g1', 'api-machine', '业务 <img src=x onerror="window.groupInjected=1">', '10.0.0.2'), makeNode('n2', 'g1', 'offline-machine', 'Batch worker', '10.0.0.3', false), makeNode('unknown', 'not-loaded', 'unknown-group-machine', '', '10.0.0.4')] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const mutate = request => {
  if (request.url === '/api/node-groups') { const group = { id: 'created-' + groupTest.calls.filter(call => call.method === 'POST').length, name: request.body.name }; groupTest.groups.push(group); return { group }; }
  const groupMatch = request.url.match(/^\\/api\\/node-groups\\/([^/]+)\\/(rename|delete)$/);
  if (groupMatch) {
    const id = decodeURIComponent(groupMatch[1]);
    if (groupMatch[2] === 'rename') groupTest.groups.find(group => group.id === id).name = request.body.name;
    else { groupTest.groups = groupTest.groups.filter(group => group.id !== id); groupTest.nodes.forEach(node => { if (node.group_id === id) node.group_id = ''; }); }
    return { result: 'ok' };
  }
  const node = request.url.match(/^\\/api\\/nodes\\/([^/]+)\\/group$/);
  if (node) { groupTest.nodes.find(item => item.id === decodeURIComponent(node[1])).group_id = request.body.group_id; return { result: 'ok' }; }
  throw new Error('Unexpected mutation: ' + request.url);
};
window.confirm = text => { groupTest.prompts.push(text); return groupTest.confirm; };
window.fetch = async (url, options = {}) => {
  const request = { url, method: options.method || 'GET', body: options.body ? JSON.parse(options.body) : undefined }; groupTest.calls.push(request);
  if (request.method === 'POST') {
    if (groupTest.failWrites) return response({ error: 'group write failed' }, 400);
    if (groupTest.holdWrites) return new Promise(resolve => groupTest.writes.push({ ...request, resolve }));
    return response(mutate(request));
  }
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/node-groups') {
    if (groupTest.failGroups) return response({ error: 'group service unavailable' }, 503);
    if (groupTest.holdGroups) return new Promise(resolve => groupTest.reads.push(resolve));
    return response({ groups: groupTest.groups });
  }
  if (url === '/api/nodes') return response(groupTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  throw new Error('Unexpected API: ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const section = id => [...document.querySelectorAll('.node-group')].find(item => item.dataset.groupId === id);
  const node = id => [...document.querySelectorAll('#nodeList .node')].find(item => item.dataset.nodeId === id);
  const groupAction = (id, action) => [...section(id).querySelectorAll('[data-group-action]')].find(button => button.dataset.groupAction === action);
  const search = value => { el('nodeSearch').value = value; el('nodeSearch').dispatchEvent(new Event('input', { bubbles: true })); };
  const typeName = value => { el('nodeGroupNameInput').value = value; el('nodeGroupNameInput').dispatchEvent(new Event('input', { bubbles: true })); };
  const save = async () => { el('nodeGroupSaveBtn').click(); await sleep(0); };
  const postCount = () => groupTest.calls.filter(call => call.method === 'POST').length;
  const settled = async () => { for (let i = 0; i < 100; i++) { if (!nodeGroupWriteBusy && !nodeGroupsLoading) return; await sleep(10); } throw new Error('group operation stayed busy'); };
  const noInjection = () => assert(!window.groupInjected && !document.querySelector('#nodeList img') && !document.querySelector('#nodeGroupEditor img'), 'group/node text became executable markup');
  const motion = document.createElement('style'); motion.textContent = '* { transition:none !important; animation:none !important; }'; document.head.appendChild(motion);
  await refresh(); await sleep(0); await settled();
  assert(getComputedStyle(el('nodeSidebar')).scrollbarWidth === 'thin', 'machine sidebar scrollbar is not thin');
  if (parent.groupTestScenario === 'unavailable') {
    assert(document.querySelectorAll('#nodeList .node').length === 4 && section('').querySelectorAll('.node').length === 4, 'initial group API failure hid grouped machines');
    assert(!el('nodeGroupError').hidden && el('summary').textContent.includes('在线'), 'group API failure replaced node connectivity status');
    node('n1').click(); assert(selId === 'n1', 'nodes cannot be selected when group API is unavailable');
    search('10.0.0.3'); assert(node('n2') && !node('n1'), 'fallback root list cannot search IPs');
  } else {
    assert(!el('newNodeGroupBtn').hidden && section('g1') && section('g2'), 'admin group controls or empty groups missing');
    assert(section('').querySelectorAll('.node').length === 2 && section('g1').querySelectorAll('.node').length === 2, 'root/group membership was rendered incorrectly');
    assert(!groupAction('', 'rename') && !groupAction('', 'delete'), 'implicit root can be renamed/deleted');
    assert(section('g2').textContent.includes(groupTest.groups[1].name), 'group name was not rendered as literal text'); noInjection();
    const groupHead = section('g2').querySelector('.node-group-head').getBoundingClientRect(), groupToggle = section('g2').querySelector('.node-group-toggle').getBoundingClientRect(), groupActions = section('g2').querySelector('.node-group-actions').getBoundingClientRect();
    assert(groupHead.height < 50 && groupToggle.height < 45 && groupActions.right <= groupHead.right + 1 && getComputedStyle(section('g2').querySelector('.node-group-name')).whiteSpace === 'nowrap', 'group header wrapped or squeezed its title');
    node('n1').click();
    groupAction('g1', 'toggle').click();
    assert(section('g1').querySelector('.node-group-body').hidden && selId === 'n1', 'folding group changed selected node');
    const collapsed = localStorage.getItem('jp_node_groups_collapsed');
    await refresh(); await sleep(0);
    assert(section('g1').querySelector('.node-group-body').hidden && node('n1').classList.contains('sel'), 'refresh lost folded group or selection');
    for (const query of ['api-machine', '业务', '10.0.0.3', 'Production']) {
      search(query); assert(section('g1') && !section('g1').querySelector('.node-group-body').hidden, 'search did not reveal collapsed matching group: ' + query);
      groupAction('g1', 'toggle').click();
      assert(localStorage.getItem('jp_node_groups_collapsed') === collapsed, 'search changed saved collapse preference');
    }
    search(''); assert(section('g1').querySelector('.node-group-body').hidden, 'clearing search did not restore collapse state');
    groupAction('g1', 'toggle').click();

    // CRUD forms stay mounted across periodic refresh, including focus and unsaved selections.
    el('newNodeGroupBtn').click();
    typeName('new group draft'); const nameInput = el('nodeGroupNameInput'); nameInput.focus(); nameInput.setSelectionRange(2, 7);
    const reads = groupTest.calls.length; await sleep(5200);
    assert(groupTest.calls.length > reads && el('nodeGroupNameInput') === nameInput && nameInput.value === 'new group draft' && document.activeElement === nameInput && nameInput.selectionStart === 2, 'periodic refresh lost group draft/focus');
    typeName(''); const beforeEmpty = postCount(); await save(); assert(postCount() === beforeEmpty && el('nodeGroupMessage').textContent.includes('名称'), 'empty group name was submitted');
    const createdName = 'Test "quoted" <img src=x onerror="window.groupInjected=1">';
    typeName(createdName); await save(); await settled();
    const created = groupTest.groups.find(group => group.name === createdName);
    assert(created && section(created.id) && section(created.id).querySelectorAll('.node').length === 0 && el('nodeGroupEditor').hidden, 'empty named group was not created'); noInjection();
    groupAction(created.id, 'rename').click(); assert(nameInput.value === createdName, 'rename form lost literal group name');
    typeName('Renamed group'); groupTest.failWrites = true; await save(); groupTest.failWrites = false;
    assert(!el('nodeGroupEditor').hidden && nameInput.value === 'Renamed group' && section(created.id).textContent.includes(createdName), 'failed rename discarded draft or optimistically changed group');
    await save(); await settled(); assert(section(created.id).textContent.includes('Renamed group'), 'rename did not refresh group title');

    const selected = selId;
    node('n2').querySelector('[data-node-action="move"]').click();
    assert(selId === selected && !el('nodeGroupEditor').hidden && el('nodeGroupEditorTitle').textContent.includes('Batch worker'), 'move control changed node selection or lost offline target');
    const moveSelect = el('nodeMoveGroupSelect');
    assert([...moveSelect.options].some(option => option.value === '') && [...moveSelect.options].some(option => option.value === created.id), 'move selector lacks root or custom group');
    moveSelect.value = created.id; moveSelect.dispatchEvent(new Event('change', { bubbles: true })); moveSelect.focus();
    await refresh(); await sleep(0);
    assert(el('nodeMoveGroupSelect') === moveSelect && moveSelect.value === created.id && document.activeElement === moveSelect, 'refresh reset move selection/focus');
    groupTest.holdWrites = true; await save();
    const moveRequest = groupTest.writes.shift();
    assert(moveRequest.url === '/api/nodes/n2/group' && moveRequest.body.group_id === created.id, 'move request used wrong target/group');
    el('nodeGroupSaveBtn').click(); await saveNodeGroupEditor(); assert(groupTest.writes.length === 0, 'busy move dispatched duplicate mutation');
    node('root').click(); groupTest.holdWrites = false; moveRequest.resolve(response(mutate(moveRequest))); await sleep(0); await settled();
    assert(selId === 'root' && node('n2').closest('.node-group').dataset.groupId === created.id && node('root').closest('.node-group').dataset.groupId === '', 'pending move followed selected node instead of captured target');
    node('n2').querySelector('[data-node-action="move"]').click(); moveSelect.value = ''; await save(); await settled();
    assert(node('n2').closest('.node-group').dataset.groupId === '', 'moving back to implicit root failed');
    node('n2').querySelector('[data-node-action="move"]').click(); moveSelect.value = created.id; await save(); await settled();

    groupTest.confirm = false; const beforeDelete = postCount(); groupAction(created.id, 'delete').click(); await sleep(0);
    assert(postCount() === beforeDelete && groupTest.prompts.at(-1).includes('未分组') && groupTest.prompts.at(-1).includes('不会删除机器') && groupTest.prompts.at(-1).includes('运行'), 'delete confirmation omitted root/runtime guarantees or cancel dispatched');
    groupTest.confirm = true; groupAction(created.id, 'delete').click(); await sleep(0); await settled();
    assert(!section(created.id) && node('n2').closest('.node-group').dataset.groupId === '' && groupTest.nodes.length === 4, 'deleting group deleted machine or did not return it to root');

    // Definitions may be stale or temporarily unavailable; nodes must remain usable.
    groupTest.failGroups = true; await refresh(); await sleep(0);
    assert(section('g1') && node('n1') && node('unknown') && !el('nodeGroupError').hidden && el('summary').textContent.includes('在线'), 'group read failure lost cached grouping/nodes');
    groupTest.failGroups = false; groupTest.holdGroups = true;
    groupTest.nodes.push(makeNode('new-node', '', 'arrived-while-loading', '', '10.0.0.5'));
    await refresh(); await sleep(0);
    assert(groupTest.reads.length && node('new-node'), 'slow group request blocked independent node refresh');
    groupTest.holdGroups = false; groupTest.reads.splice(0).forEach(resolve => resolve(response({ groups: groupTest.groups }))); await sleep(0);

    // An externally removed selected destination must not silently become root.
    node('n1').querySelector('[data-node-action="move"]').click(); moveSelect.value = 'g2';
    const priorGroups = groupTest.groups.slice(); groupTest.groups = groupTest.groups.filter(group => group.id !== 'g2');
    await refresh(); await sleep(0);
    assert(moveSelect.value === 'g2' && moveSelect.selectedOptions[0].disabled, 'deleted move destination silently changed selection');
    const invalidMove = postCount(); await save(); assert(postCount() === invalidMove, 'invalidated move destination was submitted');
    el('nodeGroupCancelBtn').click(); groupTest.groups = priorGroups; await refresh(); await sleep(0);

    // Viewer may fold and search, but neither visible controls nor direct handlers mutate groups.
    const writesBeforeViewer = postCount(); myRole = 'viewer'; renderNodes();
    assert(el('newNodeGroupBtn').hidden && !document.querySelector('[data-node-action="move"], [data-group-action="rename"], [data-group-action="delete"]'), 'viewer sees group mutation controls');
    groupAction('g1', 'toggle').click(); search('Production'); assert(section('g1') && node('n1'), 'viewer cannot fold/search groups');
    openNodeGroupEditor('create'); await saveNodeGroupEditor(); await deleteNodeGroup('g1');
    assert(postCount() === writesBeforeViewer, 'viewer handler bypass mutated groups');
    myRole = 'admin'; search(''); renderNodes();

    // Sidebar/editor remain usable at a real 390 CSS-pixel viewport.
    parent.resizeGroupFrame(390); await sleep(80); window.dispatchEvent(new Event('resize'));
    el('sidebarToggle').click(); el('newNodeGroupBtn').click(); typeName('分组名称'.repeat(30));
    const sidebar = el('nodeSidebar'), bounds = sidebar.getBoundingClientRect();
    assert(innerWidth === 390 && bounds.left >= -1 && bounds.right <= innerWidth + 1 && sidebar.scrollWidth <= sidebar.clientWidth + 1, 'group sidebar horizontally overflows mobile viewport');
    [...el('nodeGroupEditor').querySelectorAll('input,select,button')].filter(item => item.getClientRects().length).forEach(item => { const r = item.getBoundingClientRect(); assert(r.left >= bounds.left && r.right <= bounds.right, 'mobile group editor control is clipped'); });
    el('nodeGroupCancelBtn').click();

    groupTest.nodes = []; groupTest.groups = []; await Promise.all([refreshNodeGroups(true), refresh()]); await sleep(0);
    assert(!el('newNodeGroupBtn').hidden && !document.querySelector('#nodeList .node'), 'no-node server cannot create empty groups');
    el('newNodeGroupBtn').click(); typeName('First empty group'); await save(); await settled();
    assert(groupTest.groups.length === 1 && section(groupTest.groups[0].id), 'creating a group without Agents failed');
    noInjection();
    assert(groupTest.calls.filter(call => call.method === 'POST').every(call => /^\\/api\\/node-groups(?:\\/[^/]+\\/(?:rename|delete))?$/.test(call.url) || /^\\/api\\/nodes\\/[^/]+\\/group$/.test(call.url)), 'group actions performed service or machine lifecycle mutations');
  }
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  parent.document.documentElement.setAttribute('data-node-groups-test', 'PASS');
})().catch(error => { parent.document.documentElement.setAttribute('data-node-groups-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'node-groups-test-error'; out.textContent = error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-node-groups-ui-'));
async function runBrowser(page, scenario) {
  return new Promise((resolve, reject) => {
    const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile-' + scenario), '--dump-dom', '--virtual-time-budget=18000', 'file://' + page + '?scenario=' + scenario], { detached: process.platform !== 'win32' });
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
}
(async () => {
  try {
    const page = path.join(temp, 'test.html'), inner = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
    fs.writeFileSync(page, '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>window.groupTestScenario=new URLSearchParams(location.search).get("scenario");window.resizeGroupFrame=width=>document.getElementById("app").style.width=width+"px";document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>');
    for (const scenario of ['normal', 'unavailable']) {
      const result = await runBrowser(page, scenario);
      if (!result.stdout.includes('data-node-groups-test="PASS"')) { const failure = result.stdout.match(/<pre id="node-groups-test-error">([\s\S]*?)<\/pre>/); throw new Error(scenario + ': ' + (failure ? failure[1] : result.stderr || 'Tests did not finish')); }
    }
    console.log('PASS: group/root/empty-group rendering; create/rename/delete/move real clicks and payloads; offline moves and original-node binding; refresh preserves collapse/selection/editor drafts; group/name/label/IP search; viewer guards; first-load/read-failure fallback; slow group reads do not block nodes; invalid move destination; literal names/XSS; 390px sidebar; no service lifecycle effects.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
