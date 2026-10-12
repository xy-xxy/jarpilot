// Run with node scripts/test-node-order-ui.js; BROWSER_BIN may select Chrome/Chromium.
// JARPILOT_NODE_ORDER_PREVIEW optionally exports a narrow-sidebar preview HTML.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const makeNode = (id, group, name, online = true) => ({ id, group_id: group, name, label: '机器备注与运行环境说明', online, ip: '10.0.0.1', os: 'linux', arch: 'amd64', services: [] });
window.orderTest = parent.nodeOrderFixture || (parent.nodeOrderFixture = {
  groups: [{ id: 'g1', name: 'A - 生产环境分组名称较长时也应换行显示' }, { id: 'g2', name: 'B - Second group' }, { id: 'g3', name: 'C - Empty group' }],
  nodes: [makeNode('r1', '', 'Root-1-long-machine-name-with-lots-of-details'), makeNode('r2', '', 'Root-2'), makeNode('r3', '', 'Root-3', false), makeNode('a', 'g1', 'Alpha'), makeNode('b', 'g1', 'Bravo', false), makeNode('c', 'g1', 'Charlie'), makeNode('d', 'g2', 'Delta'), makeNode('e', 'g2', 'Echo')],
  orders: {}, groupOrder: [], calls: [], writes: [], groupWrites: [], reads: [], groupReads: [], holdOrder: false, failOrder: false, holdNextNodes: false, holdNodes: false, failNodes: false, delayNodes: 0,
  holdGroupOrder: false, failGroupOrder: false, holdNextGroups: false, failGroupReads: false
});
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const serverGroups = () => orderTest.groups.slice().sort((a, b) => {
  const ai = orderTest.groupOrder.indexOf(a.id), bi = orderTest.groupOrder.indexOf(b.id), ar = ai < 0 ? Infinity : ai, br = bi < 0 ? Infinity : bi;
  return ar !== br ? ar - br : a.name.localeCompare(b.name);
});
const serverNodes = () => {
  const groupIds = [...new Set(['', ...serverGroups().map(group => group.id), ...orderTest.nodes.map(node => node.group_id || '')])];
  return groupIds.flatMap(group => {
    const saved = orderTest.orders[group] || [];
    return orderTest.nodes.filter(node => (node.group_id || '') === group).slice().sort((a, b) => {
      const ai = saved.indexOf(a.id), bi = saved.indexOf(b.id), ar = ai < 0 ? Infinity : ai, br = bi < 0 ? Infinity : bi;
      return ar !== br ? ar - br : a.name.localeCompare(b.name);
    });
  });
};
const applyOrder = request => {
  const { group_id: group, node_ids: ids } = request.body;
  const members = orderTest.nodes.filter(node => (node.group_id || '') === group).map(node => node.id);
  if (ids.length && (new Set(ids).size !== members.length || ids.length !== members.length || ids.some(id => !members.includes(id)))) return response({ error: '节点列表已变化，请刷新后重试' }, 409);
  if (ids.length) orderTest.orders[group] = ids.slice(); else delete orderTest.orders[group];
  return response({ result: 'ok' });
};
const applyGroupOrder = request => {
  const ids = request.body.group_ids, members = orderTest.groups.map(group => group.id);
  if (ids.length && (new Set(ids).size !== members.length || ids.length !== members.length || ids.some(id => !members.includes(id)))) return response({ error: '分组列表已变化，请刷新后重试' }, 409);
  orderTest.groupOrder = ids.slice(); return response({ result: 'ok' });
};
window.fetch = async (url, options = {}) => {
  const request = { url, method: options.method || 'GET', body: options.body ? JSON.parse(options.body) : undefined }; orderTest.calls.push(request);
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/node-groups' && request.method === 'GET') {
    if (orderTest.failGroupReads) return response({ error: 'group read failed' }, 503);
    const snapshot = JSON.parse(JSON.stringify(serverGroups()));
    if (orderTest.holdNextGroups) { orderTest.holdNextGroups = false; return new Promise(resolve => orderTest.groupReads.push({ snapshot, resolve })); }
    return response({ groups: snapshot });
  }
  if (url === '/api/node-groups/group-order' && request.method === 'POST') {
    if (orderTest.failGroupOrder) return response({ error: '保存分组顺序失败：磁盘不可写' }, 400);
    if (orderTest.holdGroupOrder) return new Promise(resolve => orderTest.groupWrites.push({ ...request, resolve }));
    return applyGroupOrder(request);
  }
  if (url === '/api/node-groups/order' && request.method === 'POST') {
    if (orderTest.failOrder) return response({ error: '保存顺序失败：磁盘不可写' }, 400);
    if (orderTest.holdOrder) return new Promise(resolve => orderTest.writes.push({ ...request, resolve }));
    return applyOrder(request);
  }
  if (request.method === 'POST' && /^\\/api\\/node-groups\\/[^/]+\\/delete$/.test(url)) {
    const id = decodeURIComponent(url.split('/')[3]); orderTest.groups = orderTest.groups.filter(group => group.id !== id);
    orderTest.groupOrder = orderTest.groupOrder.filter(group => group !== id); orderTest.nodes.forEach(node => { if (node.group_id === id) node.group_id = ''; });
    return response({ result: 'ok' });
  }
  if (request.method === 'POST' && /^\\/api\\/nodes\\/[^/]+\\/group$/.test(url)) {
    const id = decodeURIComponent(url.split('/')[3]); orderTest.nodes.find(node => node.id === id).group_id = request.body.group_id;
    return response({ result: 'ok' });
  }
  if (url === '/api/nodes') {
    if (orderTest.failNodes) return response({ error: 'node read failed' }, 503);
    const snapshot = JSON.parse(JSON.stringify(serverNodes()));
    if (orderTest.holdNodes || orderTest.holdNextNodes) { orderTest.holdNextNodes = false; return new Promise(resolve => orderTest.reads.push({ snapshot, resolve })); }
    if (orderTest.delayNodes) return new Promise(resolve => setTimeout(() => resolve(response(snapshot)), orderTest.delayNodes));
    return response(snapshot);
  }
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  throw new Error('Unexpected API: ' + request.method + ' ' + url);
};
window.confirm = () => true;
if (!parent.nodeOrderStage) { localStorage.clear(); sessionStorage.clear(); }
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const row = id => [...document.querySelectorAll('#nodeList .node')].find(item => item.dataset.nodeId === id);
  const handle = id => row(id).querySelector('.node-drag-handle');
  const section = group => [...document.querySelectorAll('.node-group')].find(item => item.dataset.groupId === group);
  const groupHandle = id => section(id).querySelector('.node-group-drag-handle');
  const groupOrder = () => [...document.querySelectorAll('.node-group')].map(group => group.dataset.groupId);
  const expectedGroups = (ids, text) => assert(JSON.stringify(groupOrder()) === JSON.stringify(['', ...ids]), text + ': ' + JSON.stringify(groupOrder()));
  const order = group => [...section(group).querySelectorAll('.node')].map(item => item.dataset.nodeId);
  const expected = (group, ids, text) => assert(JSON.stringify(order(group)) === JSON.stringify(ids), text + ': ' + JSON.stringify(order(group)));
  const posts = () => orderTest.calls.filter(call => call.method === 'POST');
  const reset = group => section(group).querySelector('[data-group-action="reset-order"]');
  const idle = async () => { for (let i = 0; i < 300; i++) { if (!nodeOrderSaving && !nodeGroupWriteBusy) { await sleep(0); return; } await sleep(10); } throw new Error('order save stayed busy'); };
  const search = value => { el('nodeSearch').value = value; el('nodeSearch').dispatchEvent(new Event('input', { bubbles: true })); };
  const drag = id => {
    const source = handle(id), transfer = new DataTransfer(), event = new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: transfer });
    source.dispatchEvent(event); return { source, transfer, event };
  };
  const drop = async (active, target, after = false) => {
    const targetRow = row(target), bounds = targetRow.getBoundingClientRect();
    const event = { bubbles: true, cancelable: true, dataTransfer: active.transfer, clientX: bounds.left + 15, clientY: bounds.top + bounds.height * (after ? .8 : .2) };
    targetRow.dispatchEvent(new DragEvent('dragover', event)); targetRow.dispatchEvent(new DragEvent('drop', event));
    active.source.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer: active.transfer })); await sleep(0);
  };
  const key = async (id, direction) => { handle(id).focus(); handle(id).dispatchEvent(new KeyboardEvent('keydown', { key: direction, altKey: true, bubbles: true, cancelable: true })); await sleep(0); };
  const groupKey = async (id, direction) => { groupHandle(id).focus(); groupHandle(id).dispatchEvent(new KeyboardEvent('keydown', { key: direction, altKey: true, bubbles: true, cancelable: true })); await sleep(0); };
  const groupDrag = id => {
    const source = groupHandle(id), transfer = new DataTransfer(), event = new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: transfer });
    source.dispatchEvent(event); return { source, transfer, event };
  };
  const groupDrop = async (active, target, after = false) => {
    const head = section(target).querySelector('.node-group-head'), bounds = head.getBoundingClientRect();
    const event = { bubbles: true, cancelable: true, dataTransfer: active.transfer, clientX: bounds.left + 15, clientY: bounds.top + bounds.height * (after ? .8 : .2) };
    head.dispatchEvent(new DragEvent('dragover', event)); head.dispatchEvent(new DragEvent('drop', event));
    active.source.dispatchEvent(new DragEvent('dragend', { bubbles: true, dataTransfer: active.transfer })); await sleep(0);
  };
  const motion = document.createElement('style'); motion.textContent = '* { transition:none !important; animation:none !important; }'; document.head.appendChild(motion);
  await refresh(); await sleep(0);
  if (parent.nodeOrderStage === 1) {
    expected('g1', parent.persistedOrder, 'page reload did not read controller-saved ordering');
    expectedGroups(parent.persistedGroupOrder, 'page reload did not read controller-saved group ordering');
    assert(posts().length === parent.persistedPosts, 'page reload rewrote manual ordering');
    applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
    parent.document.documentElement.setAttribute('data-node-order-test', 'PASS'); return;
  }
  row('b').click(); await sleep(0); const selected = selId;
  expected('', ['r1', 'r2', 'r3'], 'default root order'); expected('g1', ['a', 'b', 'c'], 'default custom group order');
  assert(reset('') && reset('g1') && handle('b').draggable, 'root reset or offline-node drag handle missing');
  await drop(drag('r3'), 'r1'); await idle();
  expected('', ['r3', 'r1', 'r2'], 'root drag did not persist requested order');
  assert(posts().at(-1).url === '/api/node-groups/order' && posts().at(-1).body.group_id === '' && JSON.stringify(posts().at(-1).body.node_ids) === JSON.stringify(['r3', 'r1', 'r2']) && selId === selected, 'root drag omitted complete root membership or changed selection');
  await drop(drag('c'), 'a', true); await idle(); expected('g1', ['a', 'c', 'b'], 'lower-half drop did not insert after target');
  await key('c', 'ArrowUp'); await idle(); expected('g1', ['c', 'a', 'b'], 'Alt+ArrowUp did not save node order');
  assert(document.activeElement === handle('c') && selId === selected, 'keyboard reorder lost focus or selected another machine');
  await refresh(); await sleep(0);
  assert(document.activeElement === handle('c'), 'status refresh lost keyboard drag-handle focus');
  document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', altKey: true, bubbles: true, cancelable: true })); await idle();
  expected('g1', ['a', 'c', 'b'], 'keyboard move after refresh failed');

  const active = drag('b'), calls = orderTest.calls.length; await sleep(5200);
  assert(orderTest.calls.length > calls && active.source.isConnected && active.source === handle('b'), 'polling replaced a live drag source');
  await drop(active, 'a'); await idle(); expected('g1', ['b', 'a', 'c'], 'drop after polling lost its source/target');
  let count = posts().length;
  await drop(drag('r1'), 'a'); await idle();
  assert(posts().length === count && el('toast').textContent.includes('同一分组'), 'cross-group drag submitted or lacked explanation');

  search('Root-1');
  assert(handle('r1').disabled && !handle('r1').draggable && reset('').disabled && el('nodeOrderHint').textContent.includes('搜索'), 'filtered list permits partial reorder/reset');
  const filtered = drag('r1'); assert(filtered.event.defaultPrevented, 'filtered drag was not cancelled');
  await submitNodeOrder('', ['r3', 'r1', 'r2']); assert(posts().length === count, 'filtered handler bypass submitted an order');
  search('');
  const changing = drag('a'); orderTest.nodes.push(makeNode('new', 'g1', 'New member')); await refresh();
  await drop(changing, 'b'); await idle();
  assert(posts().length === count && row('new') && el('toast').textContent.includes('已变化'), 'membership changed during drag but old full-list snapshot was sent');
  orderTest.nodes = orderTest.nodes.filter(node => node.id !== 'new'); await refresh();
  const changedOrder = drag('a'); orderTest.orders.g1 = ['a', 'b', 'c']; await refresh();
  await drop(changedOrder, 'b', true); await idle();
  assert(posts().length === count, 'server order changed during drag but stale ordering overwrote it');
  expected('g1', ['a', 'b', 'c'], 'changed server order was not recovered after rejected drop');

  orderTest.failOrder = true; orderTest.orders.g1 = ['c', 'b', 'a'];
  await key('b', 'ArrowDown'); await idle(); orderTest.failOrder = false;
  expected('g1', ['c', 'b', 'a'], 'failed write left an optimistic order instead of authoritative server order');
  assert(el('toast').textContent.includes('失败') && el('toast').textContent.includes('已刷新'), 'failed order save lacks recovery feedback');

  orderTest.holdOrder = true; await key('a', 'ArrowUp');
  const pending = orderTest.writes.shift(); count = posts().length;
  assert(pending.body.group_id === 'g1' && handle('a').disabled && el('newNodeGroupBtn').disabled, 'sort did not share group mutation busy state');
  await submitNodeOrder('g2', ['e', 'd']); openNodeGroupEditor('create'); await deleteNodeGroup('g1');
  assert(posts().length === count && el('nodeGroupEditor').hidden, 'concurrent group mutation bypassed order busy guard');
  row('r1').click(); orderTest.holdOrder = false; pending.resolve(applyOrder(pending)); await idle();
  expected('g1', ['c', 'a', 'b'], 'pending save changed group target');
  expected('g2', ['d', 'e'], 'pending save affected another group');
  assert(selId === 'r1', 'order completion changed newly selected machine');

  // An old pre-write response must not overwrite the authoritative post-write read.
  orderTest.holdNextNodes = true; const stale = refresh(); await sleep(0); const staleRead = orderTest.reads.shift();
  await key('b', 'ArrowUp'); await idle(); expected('g1', ['c', 'b', 'a'], 'new saved ordering was not applied');
  staleRead.resolve(response(staleRead.snapshot)); await stale;
  expected('g1', ['c', 'b', 'a'], 'late pre-write polling overwrote saved order');

  // Reads slower than the polling interval must still apply, without starving forever.
  orderTest.nodes.find(node => node.id === 'r1').label = 'slow network update'; orderTest.delayNodes = 6000;
  applyPageRefresh(5000); const slow = refresh(); await sleep(6100);
  assert(row('r1').textContent.includes('slow network update'), '6000ms reads starved behind 5000ms polling');
  applyPageRefresh(0); orderTest.delayNodes = 0;
  orderTest.nodes.find(node => node.id === 'r1').label = 'latest fast response'; await refresh(); await slow;
  await sleep(5100);
  assert(row('r1').textContent.includes('latest fast response'), 'older slow response replaced a newer applied response');

  count = posts().length; myRole = 'viewer'; renderNodes();
  assert(!document.querySelector('.node-drag-handle,.node-group-drag-handle,[data-group-action="reset-order"]') && el('resetNodeGroupOrderBtn').hidden, 'viewer has machine/group-order controls');
  await submitNodeOrder('g1', ['a', 'b', 'c']); assert(posts().length === count, 'viewer handler bypass saved ordering');
  await submitNodeGroupOrder(['g3', 'g2', 'g1']); assert(posts().length === count, 'viewer handler bypass saved group ordering');
  myRole = 'admin'; renderNodes();
  orderTest.nodes.push(makeNode('unknown', 'missing-group', 'Unknown group node')); await refresh();
  assert(handle('r1').disabled && handle('unknown').disabled && reset('').disabled, 'unknown group fallback could submit grouped machines as root');
  await submitNodeOrder('', []); assert(posts().length === count, 'unknown group root reset was allowed');
  orderTest.nodes = orderTest.nodes.filter(node => node.id !== 'unknown'); await refresh();
  reset('').click(); await idle(); expected('', ['r1', 'r2', 'r3'], 'root reset did not restore server name ordering');
  assert(posts().at(-1).body.group_id === '' && posts().at(-1).body.node_ids.length === 0, 'root reset did not submit empty order');
  reset('g1').click(); await idle(); expected('g1', ['a', 'b', 'c'], 'group reset did not restore default ordering');

  expectedGroups(['g1', 'g2', 'g3'], 'default custom group ordering');
  assert(!groupHandle(''), 'implicit root has a group drag handle');
  const selectedBeforeGroups = selId;
  await groupDrop(groupDrag('g3'), 'g1'); await idle(); expectedGroups(['g3', 'g1', 'g2'], 'custom group drag failed');
  assert(JSON.stringify(posts().at(-1).body) === JSON.stringify({ group_ids: ['g3', 'g1', 'g2'] }) && selId === selectedBeforeGroups, 'group reorder included root or changed selected machine');
  expected('g1', ['a', 'b', 'c'], 'group reorder changed machines inside group');
  await groupKey('g3', 'ArrowDown'); await idle(); expectedGroups(['g1', 'g3', 'g2'], 'group Alt+Down failed');
  await refreshNodeGroups(true); await sleep(0); assert(document.activeElement === groupHandle('g3'), 'metadata refresh lost group drag-handle focus');
  document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', altKey: true, bubbles: true, cancelable: true })); await idle();
  expectedGroups(['g1', 'g2', 'g3'], 'keyboard move after metadata refresh failed');
  const groupActive = groupDrag('g2'); applyPageRefresh(5000); await sleep(5200); applyPageRefresh(0);
  assert(groupActive.source.isConnected && groupActive.source === groupHandle('g2'), 'polling replaced live group drag source');
  await groupDrop(groupActive, 'g1'); await idle(); expectedGroups(['g2', 'g1', 'g3'], 'group drop after polling failed');
  count = posts().length; await groupDrop(groupDrag('g1'), ''); await idle();
  assert(posts().length === count && el('toast').textContent.includes('根目录固定'), 'root participated in custom group ordering');
  search('Alpha');
  assert(groupHandle('g1').disabled && !groupHandle('g1').draggable && el('resetNodeGroupOrderBtn').disabled, 'search permits partial group ordering');
  assert(groupDrag('g1').event.defaultPrevented, 'filtered group drag was not rejected');
  await submitNodeGroupOrder(['g1', 'g2', 'g3']); assert(posts().length === count, 'filtered group handler bypass submitted'); search('');
  const groupChanging = groupDrag('g1'); orderTest.groups.push({ id: 'g4', name: 'D - Added elsewhere' }); await refreshNodeGroups(true);
  await groupDrop(groupChanging, 'g2'); await idle();
  assert(posts().length === count && section('g4') && el('toast').textContent.includes('已变化'), 'changed group membership accepted stale snapshot');
  orderTest.groups = orderTest.groups.filter(group => group.id !== 'g4'); await refreshNodeGroups(true);
  const groupSequenceChanged = groupDrag('g1'); orderTest.groupOrder = ['g3', 'g1', 'g2']; await refreshNodeGroups(true);
  await groupDrop(groupSequenceChanged, 'g2'); await idle();
  assert(posts().length === count, 'changed group sequence was overwritten by stale drag'); expectedGroups(['g3', 'g1', 'g2'], 'latest group ordering not recovered');
  orderTest.failGroupOrder = true; orderTest.groupOrder = ['g2', 'g3', 'g1']; await groupKey('g1', 'ArrowUp'); await idle(); orderTest.failGroupOrder = false;
  expectedGroups(['g2', 'g3', 'g1'], 'failed group order did not reload authoritative order');
  orderTest.holdGroupOrder = true; await groupKey('g1', 'ArrowUp'); const pendingGroup = orderTest.groupWrites.shift(); count = posts().length;
  await submitNodeOrder('g1', ['c', 'b', 'a']); await submitNodeGroupOrder(['g1', 'g2', 'g3']); await deleteNodeGroup('g2');
  assert(posts().length === count && el('newNodeGroupBtn').disabled && reset('g1').disabled, 'group sorting did not share mutation busy state');
  row('b').click(); orderTest.holdGroupOrder = false; pendingGroup.resolve(applyGroupOrder(pendingGroup)); await idle();
  expectedGroups(['g2', 'g1', 'g3'], 'pending group operation lost its captured target order'); assert(selId === 'b', 'group completion changed new machine selection');
  orderTest.holdNextGroups = true; const staleGroups = refreshNodeGroups(true); await sleep(0); const oldGroupRead = orderTest.groupReads.shift();
  await groupKey('g3', 'ArrowUp'); await idle(); expectedGroups(['g2', 'g3', 'g1'], 'saved group order not applied');
  oldGroupRead.resolve(response({ groups: oldGroupRead.snapshot })); await staleGroups;
  expectedGroups(['g2', 'g3', 'g1'], 'pre-write metadata response overwrote saved groups');
  orderTest.failGroupReads = true; await refreshNodeGroups(true); count = posts().length;
  assert(groupHandle('g1').disabled && el('resetNodeGroupOrderBtn').disabled, 'metadata failure permits incomplete group ordering');
  await submitNodeGroupOrder([]); assert(posts().length === count, 'metadata failure bypass submitted group reset');
  orderTest.failGroupReads = false; await refreshNodeGroups(true);
  el('resetNodeGroupOrderBtn').click(); await idle(); expectedGroups(['g1', 'g2', 'g3'], 'group-order reset did not restore default');
  assert(posts().at(-1).body.group_ids.length === 0, 'group-order reset did not send empty array'); expected('g1', ['a', 'b', 'c'], 'group-order reset changed node ordering');

  // Group order only depends on its own authoritative read, not an unrelated hung node request.
  orderTest.holdNodes = true; const hungNodes = refresh(); await sleep(0); orderTest.failGroupReads = true;
  await groupKey('g3', 'ArrowUp'); await idle();
  assert(orderTest.reads.length && !nodeGroupWriteBusy && el('toast').textContent.includes('读取最新分组失败'), 'failed group refresh waited forever for unrelated node reads');
  orderTest.holdNodes = false; orderTest.failGroupReads = false; orderTest.reads.splice(0).forEach(read => read.resolve(response(read.snapshot))); await hungNodes; await refreshNodeGroups(true);
  expectedGroups(['g1', 'g3', 'g2'], 'saved group order was not recovered after group-read failure');
  orderTest.holdNodes = true; const hungAgain = refresh(); await sleep(0);
  await groupKey('g3', 'ArrowDown'); await idle();
  assert(orderTest.reads.length && !nodeGroupWriteBusy, 'successful group refresh waited for unrelated node reads');
  expectedGroups(['g1', 'g2', 'g3'], 'successful group order did not render while node reads were pending');
  orderTest.holdNodes = false; orderTest.reads.splice(0).forEach(read => read.resolve(response(read.snapshot))); await hungAgain;

  // CRUD operations use the same generation barriers even if their fresh reads fail.
  const deletedGroup = orderTest.groups.find(group => group.id === 'g3');
  orderTest.holdNextGroups = true; const beforeDeleteRead = refreshNodeGroups(true); await sleep(0); const preDelete = orderTest.groupReads.shift();
  orderTest.failGroupReads = true; await deleteNodeGroup('g3');
  assert(!section('g3') && !el('nodeGroupError').hidden, 'successful delete with failed group read lost its error/state');
  preDelete.resolve(response({ groups: preDelete.snapshot })); await beforeDeleteRead;
  assert(!section('g3') && !el('nodeGroupError').hidden, 'late pre-delete metadata resurrected deleted group or cleared read error');
  orderTest.failGroupReads = false; orderTest.groups.push(deletedGroup); await refreshNodeGroups(true);
  orderTest.holdNextNodes = true; const beforeMoveRead = refresh(); await sleep(0); const preMove = orderTest.reads.shift();
  openNodeGroupEditor('move', 'a'); el('nodeMoveGroupSelect').value = 'g2'; orderTest.failNodes = true; await saveNodeGroupEditor();
  assert(el('summary').textContent.includes('连接失败'), 'post-move node read failure was not visible');
  preMove.resolve(response(preMove.snapshot)); await beforeMoveRead;
  assert(el('summary').textContent.includes('连接失败'), 'late pre-move nodes restored stale membership and cleared read failure');
  orderTest.failNodes = false; await refresh(); assert(row('a').dataset.groupId === 'g2', 'fresh node read did not recover committed move');
  orderTest.nodes.find(node => node.id === 'a').group_id = 'g1'; await refresh();

  parent.resizeNodeOrderFrame(390); await sleep(80); window.dispatchEvent(new Event('resize')); el('sidebarToggle').click();
  const sidebar = el('nodeSidebar'), bounds = sidebar.getBoundingClientRect();
  assert(innerWidth === 390 && bounds.left >= -1 && bounds.right <= innerWidth + 1 && sidebar.scrollWidth <= sidebar.clientWidth + 1, 'node ordering controls overflow 390px sidebar');
  [...sidebar.querySelectorAll('.node-drag-handle,.node-group-drag-handle,.node-group-actions button,#resetNodeGroupOrderBtn')].filter(item => item.getClientRects().length).forEach(item => { const rect = item.getBoundingClientRect(); assert(rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1, 'long node/group names clip order control'); });
  await key('c', 'ArrowUp'); await idle(); await groupKey('g3', 'ArrowUp'); await idle();
  parent.persistedOrder = order('g1'); parent.persistedGroupOrder = groupOrder().slice(1); parent.persistedPosts = posts().length;
  assert(posts().every(call => call.url === '/api/node-groups/order' || call.url === '/api/node-groups/group-order' || call.url === '/api/node-groups/g3/delete' || call.url === '/api/nodes/a/group'), 'ordering performed unexpected assignment or lifecycle operations');
  if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); applyPageRefresh(0);
  parent.advanceNodeOrderStage();
})().catch(error => { parent.document.documentElement.setAttribute('data-node-order-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'node-order-test-error'; out.textContent = error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-node-order-ui-'));
const outerPage = inner => `<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>
window.nodeOrderStage=0;const frame=document.getElementById('app');window.resizeNodeOrderFrame=width=>frame.style.width=width+'px';
window.advanceNodeOrderStage=()=>{nodeOrderStage++;setTimeout(()=>{frame.srcdoc=${JSON.stringify(inner).replace(/</g, '\\u003c')};},0);};frame.srcdoc=${JSON.stringify(inner).replace(/</g, '\\u003c')};
</script></body></html>`;
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, outerPage(html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>')));
    if (process.env.JARPILOT_NODE_ORDER_PREVIEW) {
      const previewRun = `<script>(async()=>{await refresh();await new Promise(resolve=>setTimeout(resolve,0));selNode('r2');parent.resizeNodeOrderFrame(390);await new Promise(resolve=>setTimeout(resolve,80));toggleSidebar(true);document.querySelector('.node-group[data-group-id=""] [data-group-action="toggle"]').click();applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);})();</script>`;
      fs.writeFileSync(process.env.JARPILOT_NODE_ORDER_PREVIEW, outerPage(html.replace('<script>', setup + '<script>').replace('</body>', previewRun + '</body>')));
      console.log('Preview: ' + process.env.JARPILOT_NODE_ORDER_PREVIEW);
    }
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=26000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 40000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-node-order-test="PASS"')) { const failure = result.stdout.match(/<pre id="node-order-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: machine and custom-group drag/Alt-arrow ordering; fixed root; separate controller payloads/resets/reload; unchanged machine selection and intra-group order; focus/drag survive polling; filter/viewer/incomplete-metadata guards; membership/order races; shared mutation busy; authoritative recovery; node/group stale-response barriers; 6000ms reads with 5000ms polling; 390px long-name layout.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
