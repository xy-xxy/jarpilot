// Run with node scripts/test-child-servers-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Exercises child-controller machines in the sidebar, the machine page and the
// home-page "下级控制端" card with a mock API, without npm packages.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const role = parent.childTestScenario === 'manager' ? 'manager' : 'admin';
const child = (id, name, extra = {}) => ({ id, name, path: [name], server_online: true, owner_version: '0.65.1', ...extra });
const node = (id, name, extra = {}) => ({ id, name, group_id: '', online: true, os: 'linux', arch: 'amd64', version: '0.66.0', ip: '10.0.0.1', services: [], preserve_upgrade: true, ...extra });
window.childTest = { calls: [], confirms: [], statusReads: 0,
  nodes: [
    node('local1', 'local-machine'),
    node('c1a2b3c4~n1', 'prod-app', { version: '0.65.1', ip: '10.8.0.5', child: child('c1a2b3c4', '生产二区', { group: '核心' }) }),
    node('c1a2b3c4~d5e6f7a8~n9', 'deep-app', { version: '0.64.0', child: child('c1a2b3c4', '生产二区', { path: ['生产二区', '三区'], chain: ['x', 'y'], owner_version: '0.64.0' }) }),
    node('aa11bb22~x', 'lost-app', { online: false, child: child('aa11bb22', '测试 <img src=x onerror="window.childInjected=1">', { server_online: false }) }),
  ],
  children: [
    { id: 'c1a2b3c4', name: '生产二区', url: 'http://10.8.0.2:7700', username: 'link', account_role: 'admin', has_ca: false, key_fingerprint: 'ab'.repeat(32), online: true, nodes: 2, online_nodes: 2, version: '0.66.0', latency_ms: 12 },
    { id: 'aa11bb22', name: '测试 <img src=x onerror="window.childInjected=1">', url: 'https://10.9.0.2:7700', username: 'link', has_ca: true, online: false, error: '下级控制端的加密公钥与添加时记录的不一致', key_changed: true, nodes: 1, online_nodes: 0 },
  ] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { childTest.confirms.push(text); return childTest.confirmAnswer !== false; };
// Reading a file slice is real I/O that virtual time does not wait for: on a
// busy machine it skips past the waits below. Slices are made up in memory.
Blob.prototype.arrayBuffer = async function () { return new ArrayBuffer(this.size); };
window.fetch = async (url, options = {}) => {
  const request = { url, method: options.method || 'GET', body: typeof options.body === 'string' && options.body ? JSON.parse(options.body) : undefined };
  childTest.calls.push(request);
  if (url === '/api/children/upgrade-info?id=c1a2b3c4') return response({ version: '0.66.0', os: 'linux', arch: 'amd64', supported: true, busy: false });
  if (url === '/api/children/upgrade?id=c1a2b3c4&upload_stage=init') return response({ upload_id: '0123456789abcdef.bin', chunk_size: 2 * 1024 * 1024, chunks: 1 }, 201);
  if (url === '/api/children/upgrade?id=c1a2b3c4&upload_stage=chunk' && childTest.holdChunk) {
    // A chunk on its way until the upload is paused or ended.
    childTest.heldChunks = (childTest.heldChunks || 0) + 1;
    await new Promise((resolve, reject) => options.signal.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true }));
  }
  if (url.startsWith('/api/children/upgrade?id=c1a2b3c4&upload_stage=')) return response({ result: 'ok' });
  // While the file goes on to the child the request stays open, and the page
  // follows it as an operation.
  if (url.startsWith('/api/operations/mine?client_id=')) return response({ active: childTest.transfer ? [Object.assign({ client_id: url.split('client_id=')[1] }, childTest.transfer)] : [] });
  if (url === '/api/operations/mine/pause') { childTest.transfer.paused = request.body.paused; return response({ message: 'ok' }); }
  if (url === '/api/children/upgrade?id=c1a2b3c4' && childTest.holdSubmit) await new Promise(resolve => { childTest.releaseSubmit = resolve; });
  if (url === '/api/children/upgrade?id=c1a2b3c4') return response({ result: 'updating', upgrade_id: 'up1', new_version: '0.67.0' }, 202);
  if (url === '/api/children/upgrade-status?id=c1a2b3c4') return ++childTest.statusReads === 1
    ? response({ error: '下级控制端「生产二区」不可达：connection refused' }, 502)
    : response({ id: 'up1', state: 'succeeded', previous_version: '0.66.0', new_version: '0.67.0' });
  if (request.method === 'POST' && url === '/api/children') {
    const saved = { id: request.body.id || 'ffee0011', name: request.body.name, url: request.body.url, username: request.body.username, online: true, nodes: 0, online_nodes: 0 };
    return response(saved);
  }
  if (request.method === 'POST' && /^\\/api\\/children\\/(remove|reconnect|retrust)$/.test(url)) return response({ result: 'ok' });
  if (url === '/api/me') return response({ role, username: role, csrf: 'csrf', all_nodes: 'true' });
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/nodes') return response(childTest.nodes);
  if (url === '/api/children') return response({ children: childTest.children, server_id: 'f'.repeat(32) });
  if (url.startsWith('/api/server/info')) return response({ version: '0.66.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.startsWith('/api/events')) return response({ events: [], pending: 0 });
  if (url.startsWith('/api/operations')) return response({ operations: [], recent: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (url.includes('/reboot')) return response({});
  if (url.includes('/metrics')) return response({ samples: [] });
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
  const nodeEl = id => [...document.querySelectorAll('#nodeList .node')].find(item => item.dataset.nodeId === id);
  const until = async (check, message) => { for (let i = 0; i < 200; i++) { if (check()) return; await sleep(10); } throw new Error(message); };
  const motion = document.createElement('style'); motion.textContent = '* { transition:none !important; animation:none !important; }'; document.head.appendChild(motion);
  await until(() => typeof myRole === 'string' && myRole, 'identity never loaded');
  svVersion = '0.66.0';
  await refresh(); await sleep(0);

  // Sidebar: child machines live in their own sections, not in local groups.
  assert(section('').querySelectorAll('.node').length === 1 && nodeEl('local1'), 'child machines leaked into the root group');
  assert(section('child:c1a2b3c4') && section('child:c1a2b3c4').querySelectorAll('.node').length === 2, 'child section missing its machines');
  assert(section('child:aa11bb22').textContent.includes('未连接'), 'unreachable child not marked');
  assert(!window.childInjected && !document.querySelector('#nodeList img'), 'child name became markup');
  assert(!nodeEl('c1a2b3c4~n1').querySelector('.node-move-btn') && !nodeEl('c1a2b3c4~n1').querySelector('.node-drag-handle'), 'child machine offers local grouping');
  assert(!nodeEl('aa11bb22~x').querySelector('.rmnode'), 'machine of an unreachable child can be removed');
  assert(nodeEl('c1a2b3c4~d5e6f7a8~n9').textContent.includes('三区'), 'nested child path not shown');
  assert(nodeEl('c1a2b3c4~n1').textContent.includes('核心'), 'child group not shown');
  assert(JSON.stringify(nodeOrderMembers('')) === JSON.stringify(['local1']), 'child machines counted for local ordering');
  el('nodeSearch').value = '核心'; el('nodeSearch').dispatchEvent(new Event('input', { bubbles: true })); await sleep(0);
  assert(nodeEl('c1a2b3c4~n1') && !nodeEl('local1') && !nodeEl('c1a2b3c4~d5e6f7a8~n9'), 'search by child group failed');
  el('nodeSearch').value = ''; el('nodeSearch').dispatchEvent(new Event('input', { bubbles: true })); await sleep(0);
  section('child:c1a2b3c4').querySelector('.node-group-toggle').click(); await sleep(0);
  assert(section('child:c1a2b3c4').querySelector('.node-group-body').hidden, 'child section does not collapse');
  await refresh(); await sleep(0);
  assert(section('child:c1a2b3c4').querySelector('.node-group-body').hidden, 'child section collapse lost on refresh');
  section('child:c1a2b3c4').querySelector('.node-group-toggle').click(); await sleep(0);

  // Home page: card, status and versions.
  await until(() => el('childCard'), 'child card missing');
  assert(el('childCount').textContent.includes('2 个') && el('childCount').textContent.includes('已连接 1 个'), 'child summary wrong: ' + el('childCount').textContent);
  openChildrenDrawer(); await until(() => el('childrenDrawer').classList.contains('open') && el('childrenDrawer').contains(el('childCard')) && el('childRows').querySelector('table'), 'child drawer does not open');
  const rows = el('childRows').textContent;
  assert(rows.includes('生产二区') && rows.includes('已连接') && rows.includes('2/2 在线') && rows.includes('12ms') && rows.includes('指纹 abababab'), 'child row incomplete: ' + rows);
  assert(!el('childRows').querySelector('img') && !window.childInjected, 'child row name became markup');
  const mismatch = [...document.querySelectorAll('#batchUpWrap .batch-node-version.mismatch')];
  if (role === 'admin') {
    assert(el('childForm'), 'admin lacks the add form');
    assert([...el('childRows').querySelectorAll('button')].some(button => button.textContent === '重新信任'), 'changed key offers no re-trust');
    // Add
    el('childName').value = '新区'; el('childURL').value = 'https://10.7.0.2:7700'; el('childUser').value = 'link'; el('childPassword').value = 'secret-password';
    el('childURL').dispatchEvent(new Event('input', { bubbles: true }));
    assert(!el('childCAWrap').hidden, 'CA input hidden for https');
    el('childCA').value = '-----BEGIN CERTIFICATE-----\\nX\\n-----END CERTIFICATE-----';
    el('childSave').click();
    await until(() => childTest.calls.some(call => call.method === 'POST' && call.url === '/api/children'), 'add request not sent');
    const add = childTest.calls.find(call => call.method === 'POST' && call.url === '/api/children');
    assert(!add.body.id && add.body.password === 'secret-password' && add.body.ca_pem.includes('BEGIN') && add.body.name === '新区', 'add body wrong: ' + JSON.stringify(add.body));
    await until(() => !childSaving && el('childName').value === '', 'form not cleared after add');
    // Edit keeps the password unless typed.
    [...el('childRows').querySelectorAll('button')].find(button => button.textContent === '修改' && button.dataset.id === 'c1a2b3c4').click();
    assert(el('childName').value === '生产二区' && el('childPassword').placeholder.includes('原密码') && el('childSave').textContent === '保存修改', 'edit did not fill the form');
    el('childSave').click();
    await until(() => childTest.calls.filter(call => call.method === 'POST' && call.url === '/api/children').length === 2, 'edit request not sent');
    const edit = childTest.calls.filter(call => call.method === 'POST' && call.url === '/api/children')[1];
    assert(edit.body.id === 'c1a2b3c4' && !('password' in edit.body) && !('ca_pem' in edit.body), 'edit body wrong: ' + JSON.stringify(edit.body));
    await until(() => !childSaving, 'edit stayed busy');
    // Remove and re-trust ask first.
    [...el('childRows').querySelectorAll('button')].find(button => button.textContent === '移除' && button.dataset.id === 'c1a2b3c4').click();
    await until(() => childTest.calls.some(call => call.url === '/api/children/remove'), 'remove not sent');
    assert(childTest.calls.find(call => call.url === '/api/children/remove').body.id === 'c1a2b3c4' && childTest.confirms.some(text => text.includes('不受影响')), 'remove request or warning wrong');
    [...el('childRows').querySelectorAll('button')].find(button => button.textContent === '重新信任').click();
    await until(() => childTest.calls.some(call => call.url === '/api/children/retrust'), 'retrust not sent');
    // Upgrade needs a connected child whose stored account is its super admin.
    const upgradeButton = id => [...el('childRows').querySelectorAll('.child-upgrade-btn')].find(button => button.dataset.id === id);
    await renderChildServers();
    assert(upgradeButton('aa11bb22').disabled && upgradeButton('aa11bb22').title.includes('未连接'), 'unreachable child offers upgrade');
    Object.assign(childTest.children[0], { account_role: 'operator', account_role_name: '运维' });
    await renderChildServers();
    assert(upgradeButton('c1a2b3c4').disabled && upgradeButton('c1a2b3c4').title.includes('超级管理员') && upgradeButton('c1a2b3c4').title.includes('运维'), 'non-admin child account offers upgrade: ' + upgradeButton('c1a2b3c4').title);
    upgradeButton('c1a2b3c4').click(); await sleep(0);
    assert(!childTest.calls.some(call => call.url.startsWith('/api/children/upgrade')), 'disabled upgrade still asked the child');
    Object.assign(childTest.children[0], { account_role: 'admin', account_role_name: '超级管理员' });
    await renderChildServers();
    assert(!upgradeButton('c1a2b3c4').disabled, 'child super admin account cannot upgrade');
    upgradeButton('c1a2b3c4').click();
    await until(() => el('childUpgradeFile'), 'upgrade panel has no file picker');
    assert(el('childRows').textContent.includes('下级平台 linux/amd64') && el('childRows').textContent.includes('当前版本 0.66.0'), 'upgrade panel lacks the platform');
    assert(el('childUpgradeFile').closest('label').textContent.includes('选择 jarpilot-server-linux-amd64'), 'picker does not name the release file');
    childTest.confirmAnswer = false;
    await pickChildUpgrade(new File([new Uint8Array(3000)], 'jarpilot-agent-linux-amd64'));
    assert(childTest.confirms.at(-1).includes('应选择：jarpilot-server-linux-amd64') && childTest.confirms.at(-1).includes('已选择：jarpilot-agent-linux-amd64') && childTest.confirms.at(-1).includes('文件名与应选的不同'), 'wrong file name not pointed out: ' + childTest.confirms.at(-1));
    assert(!childTest.calls.some(call => call.url.startsWith('/api/children/upgrade?')), 'declined upgrade was uploaded');
    childTest.confirmAnswer = true;
    // Pausing the upload shows in the panel; a paused upload is ended without continuing it.
    childTest.holdChunk = true;
    const pausedUpgrade = pickChildUpgrade(new File([new Uint8Array(3000)], 'jarpilot-server-linux-amd64'));
    await until(() => childTest.heldChunks === 1, 'chunk of the child upgrade did not start');
    assert(!el('progPause').hidden && el('progPause').textContent === '暂停上传', 'pause button missing while uploading for the child');
    el('progPause').click();
    assert(childUpgrade.message === '上传已暂停（0%）' && el('childUpgradeStatus').textContent.includes('上传已暂停（0%）') && upgradeButton('c1a2b3c4').textContent === '升级中…', 'panel does not show the paused upload: ' + childUpgrade.message);
    el('progPause').click();
    await until(() => childTest.heldChunks === 2, 'continued child upgrade did not send its chunk again');
    assert(childUpgrade.message === '正在上传到本控制端：0%', 'panel does not show the continued upload: ' + childUpgrade.message);
    el('progPause').click();
    el('progCancel').click();
    await pausedUpgrade;
    assert(childUpgrade.phase === 'failed' && childUpgrade.message.includes('上传已终止') && !childUpgrade.busy, 'ending the paused child upgrade: ' + childUpgrade.phase + ' ' + childUpgrade.message);
    assert(el('prog').style.display === 'none' && el('progPause').hidden && el('progCancel').hidden, 'progress bar left after ending the paused child upgrade');
    assert(childTest.calls.some(call => call.url === '/api/children/upgrade?id=c1a2b3c4&upload_stage=cancel') && !childTest.calls.some(call => call.url === '/api/children/upgrade?id=c1a2b3c4'), 'ended child upgrade was not cleaned up, or was submitted');
    childTest.holdChunk = false;
    // Forwarding to the child shows in the panel too, and can be paused.
    childTest.holdSubmit = true;
    childTest.transfer = { id: '7', phase: '正在转发到下级控制端「生产二区」', transfer_node: '下级控制端「生产二区」', transfer_bytes: 1200, transfer_total: 3000, total: 1, cancellable: true, pausable: true };
    const forwarded = pickChildUpgrade(new File([new Uint8Array(3000)], 'jarpilot-server-linux-amd64'));
    await until(() => childUpgrade.message === '正在转发到下级控制端「生产二区」：40%', 'panel does not show the forwarding');
    assert(!el('progPause').hidden && el('progPause').textContent === '暂停分发', 'pause button missing while forwarding to the child');
    el('progPause').click();
    await until(() => childUpgrade.message === '分发已暂停（40%）', 'panel does not show the paused forwarding');
    assert(el('childUpgradeStatus').textContent.includes('分发已暂停（40%）') && el('progPause').textContent === '继续分发' && el('progText').textContent.includes('分发已暂停'), 'paused forwarding: ' + el('progText').textContent);
    el('progPause').click();
    await until(() => childUpgrade.message === '正在转发到下级控制端「生产二区」：40%' && el('progPause').textContent === '暂停分发', 'panel does not show the continued forwarding');
    const forwardingPauses = childTest.calls.filter(call => call.url === '/api/operations/mine/pause');
    assert(forwardingPauses.map(call => call.method + call.body.operation_id + call.body.paused).join() === 'POST7true,POST7false' && forwardingPauses.every(call => call.body.client_id), 'pause requests while forwarding: ' + JSON.stringify(forwardingPauses));
    Object.assign(childTest.transfer, { transfer_bytes: 3000, pausable: false, cancellable: false });
    await until(() => childUpgrade.message.startsWith('已转发到下级控制端「生产二区」'), 'panel does not show the end of the forwarding');
    assert(el('progPause').hidden, 'pause button left after the file was forwarded');
    childTest.holdSubmit = false; childTest.transfer = null; childTest.releaseSubmit();
    await forwarded;
    assert(childTest.confirms.at(-1).includes('生产二区') && childTest.confirms.at(-1).includes('linux/amd64') && childTest.confirms.at(-1).includes('已选择：jarpilot-server-linux-amd64') && !childTest.confirms.at(-1).includes('文件名与应选的不同'), 'upgrade not confirmed with the platform');
    assert(childTest.calls.some(call => call.method === 'POST' && call.url === '/api/children/upgrade?id=c1a2b3c4'), 'upgrade not submitted');
    assert(upgradeButton('c1a2b3c4').textContent === '升级中…' && !el('childRows').textContent.includes('关闭'), 'busy upgrade can be closed');
    for (let i = 0; i < 800 && childUpgrade.phase !== 'succeeded'; i++) await sleep(10);
    assert(childUpgrade.phase === 'succeeded' && childTest.statusReads === 2 && el('childUpgradeStatus').textContent.includes('0.67.0'), 'upgrade result not shown: ' + childUpgrade.message);
    closeChildUpgrade();
    assert(!el('childUpgradeStatus'), 'upgrade panel does not close');
  } else {
    assert(!el('childForm') && el('childRows').textContent.includes('仅超级管理员可修改') && !el('childRows').querySelector('.child-upgrade-btn'), 'manager may edit or upgrade child controllers');
    assert(!childTest.calls.some(call => call.method === 'POST' && call.url.startsWith('/api/children')), 'manager sent child changes');
  }

  // Batch upgrade compares child machines with their own controller.
  if (!batchUpOpen) toggleBatchUp();
  await sleep(0);
  const names = [...document.querySelectorAll('#batchUpWrap .batch-node-name')].map(item => item.textContent);
  assert(names.includes('生产二区 / prod-app') && names.includes('生产二区 / 三区 / deep-app'), 'batch list lacks child paths: ' + names.join(','));
  const versions = [...document.querySelectorAll('#batchUpWrap .batch-node-version')];
  const prod = versions.find(item => item.closest('tr').textContent.includes('prod-app')), local = versions.find(item => item.closest('tr').textContent.includes('local-machine'));
  assert(prod && !prod.classList.contains('mismatch') && local && !local.classList.contains('mismatch'), 'child agent judged against this controller version');
  {
    const savedNodes = nodes;
    const winExtras = Array.from({ length: 20 }, (_, idx) => node('win-ok-' + idx, 'win-ok-' + idx, { os: 'windows', arch: 'amd64', version: '0.66.0' }));
    const localOld = node('win-local-old', 'win-local-old', { os: 'windows', arch: 'amd64', version: '0.65.0' });
    nodes = [
      ...savedNodes,
      node('arm1', 'arm-ok-1', { os: 'linux', arch: 'arm64', version: '0.66.0' }),
      node('arm2', 'arm-unknown', { os: 'linux', arch: 'arm64', version: '0.64.0', child: child('c1a2b3c4', '生产二区', { owner_version: '' }) }),
      node('win-ok', 'win-ok', { os: 'windows', arch: 'amd64', version: '0.66.0' }),
      node('win-child-ok', 'win-child-ok', { os: 'windows', arch: 'amd64', version: '0.65.1', child: child('c1a2b3c4', '生产二区') }),
      node('win-child-unknown', 'win-child-unknown', { os: 'windows', arch: 'amd64', version: '0.64.0', child: child('c1a2b3c4', '生产二区', { owner_version: '' }) }),
      localOld,
      node('win-child-old', 'win-child-old', { os: 'windows', arch: 'amd64', version: '0.64.0', child: child('c1a2b3c4', '生产二区') }),
      node('win-legacy', 'win-legacy', { os: 'windows', arch: 'amd64', version: '0.20.0', preserve_upgrade: false }),
      node('win-busy', 'win-busy', { os: 'windows', arch: 'amd64', version: '0.65.0', agent_upgrading: true }),
      ...winExtras,
    ];
    renderBatchUp();
    const cardOf = plat => [...document.querySelectorAll('#batchUpWrap .batch-platform')].find(card => card.querySelector('.batch-platform-head strong')?.textContent === plat);
    const linuxCard = cardOf('linux/amd64'), armCard = cardOf('linux/arm64'), winCard = cardOf('windows/amd64');
    assert(linuxCard && armCard && winCard, 'expected three platform cards');
    const armMismBtn = armCard.querySelector('.batch-select-mism'), linuxMismBtn = linuxCard.querySelector('.batch-select-mism'), winMismBtn = winCard.querySelector('.batch-select-mism');
    assert(linuxMismBtn.disabled && armMismBtn.disabled && armMismBtn.title === '该平台没有可升级的版本不一致机器', 'all-matching platform mismatch button should be disabled');
    assert(!winMismBtn.disabled && winMismBtn.textContent === '选不一致' && winMismBtn.title === '勾选该平台版本不一致的 2 台机器', 'windows mismatch button state/title wrong: ' + winMismBtn.title);
    assert([...winCard.querySelectorAll('.batch-platform-actions button')].map(b => b.textContent).join(',') === '选不一致,全选,清空', 'platform action buttons order wrong');
    const winHead = winCard.querySelector('.batch-platform-head');
    for (const forcedWidth of ['', '340px']) {
      winCard.style.width = forcedWidth;
      const cardRect = winCard.getBoundingClientRect(), strongRect = winHead.querySelector('strong').getBoundingClientRect(), actionsRect = winHead.querySelector('.batch-platform-actions').getBoundingClientRect();
      const btnRects = [...winHead.querySelectorAll('.batch-platform-actions button')].map(b => b.getBoundingClientRect());
      assert(cardRect.width >= 330 && cardRect.width <= 342 && winHead.scrollWidth <= winHead.clientWidth + 1 && Math.abs(strongRect.top - actionsRect.top) < 6 && btnRects.every(r => Math.abs(r.top - btnRects[0].top) < 2 && r.height < 28) && actionsRect.right <= winHead.getBoundingClientRect().right + 1, '340px windows/amd64 27 台 header overflowed or wrapped: cardW=' + cardRect.width + ' scrollW=' + winHead.scrollWidth + ' clientW=' + winHead.clientWidth + ' strongTop=' + strongRect.top + ' actionsTop=' + actionsRect.top);
    }
    winCard.style.width = '';
    const boxOf = id => [...document.querySelectorAll('#batchUpWrap .bu')].find(b => b.value === id);
    assert(boxOf('win-legacy').disabled && boxOf('win-busy').disabled, 'legacy or upgrading agent checkbox not disabled');
    // Select another platform first, verify disabled mismatch button does nothing, then verify active mismatch clears other platform.
    [...linuxCard.querySelectorAll('.batch-platform-actions button')].find(b => b.textContent === '全选').click();
    assert(el('batchSelectedCount').textContent === '已选 3 台 · linux/amd64', 'linux select-all count wrong');
    armMismBtn.click();
    assert(el('batchSelectedCount').textContent === '已选 3 台 · linux/amd64', 'disabled mismatch button altered selection');
    winMismBtn.click();
    assert([...document.querySelectorAll('#batchUpWrap .bu:checked')].map(b => b.value).join(',') === 'win-local-old,win-child-old' && el('batchSelectedCount').textContent === '已选 2 台 · windows/amd64', 'mismatch click did not clear other platform and select mismatched');
    // Select all on windows/amd64 first, then click 选不一致 to converge to only upgradeable mismatched machines.
    [...winCard.querySelectorAll('.batch-platform-actions button')].find(b => b.textContent === '全选').click();
    assert(el('batchSelectedCount').textContent === '已选 25 台 · windows/amd64' && !boxOf('win-legacy').checked && !boxOf('win-busy').checked, 'windows select-all count or disabled state wrong');
    winMismBtn.click();
    assert([...document.querySelectorAll('#batchUpWrap .bu:checked')].map(b => b.value).join(',') === 'win-local-old,win-child-old' && !boxOf('win-ok').checked && !boxOf('win-child-ok').checked && !boxOf('win-child-unknown').checked && el('batchSelectedCount').textContent === '已选 2 台 · windows/amd64', 'select-all followed by 选不一致 did not narrow to mismatched upgradeable nodes');
    // Entering agent_upgrading invalidates signature, disables checkbox, and updates mismatch button count.
    localOld.agent_upgrading = true;
    renderBatchUp();
    assert(boxOf('win-local-old').disabled && !boxOf('win-local-old').checked && cardOf('windows/amd64').querySelector('.batch-select-mism').title === '勾选该平台版本不一致的 1 台机器' && el('batchSelectedCount').textContent === '已选 1 台 · windows/amd64', 'agent_upgrading transition did not refresh batch upgrade card');
    nodes = savedNodes;
    renderBatchUp();
  }

  // Machine page of a child machine.
  selNode('c1a2b3c4~n1'); await sleep(0);
  assert(el('nodeHead').textContent.includes('下级 · 生产二区') && el('nodeMeta').textContent.includes('下级控制端') && el('nodeMeta').textContent.includes('核心'), 'child machine header lacks its controller');
  assert(!el('nodeHead').querySelector('.node-head-upgrade') && !el('nodeActions').querySelector('.node-head-upgrade'), 'upgrade offered although child agent matches its controller');
  assert(!dbCanProxy(), 'database port proxy offered for a child machine');
  selNode('aa11bb22~x'); await sleep(0);
  assert(el('nodeHead').textContent.includes('下级控制端未连接'), 'unreachable child not flagged on machine page');
  selNode('local1'); await sleep(0);
  assert(!el('nodeHead').textContent.includes('下级'), 'local machine marked as child');
  assert(myRole !== 'admin' || dbCanProxy(), 'database proxy lost for local machine');

  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  parent.document.documentElement.setAttribute('data-child-test', 'PASS');
})().catch(error => { parent.document.documentElement.setAttribute('data-child-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'child-test-error'; out.textContent = error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-child-ui-'));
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
    fs.writeFileSync(page, '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>window.childTestScenario=new URLSearchParams(location.search).get("scenario");document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>');
    for (const scenario of ['admin', 'manager']) {
      const result = await runBrowser(page, scenario);
      if (!result.stdout.includes('data-child-test="PASS"')) { const failure = result.stdout.match(/<pre id="child-test-error">([\s\S]*?)<\/pre>/); throw new Error(scenario + ': ' + (failure ? failure[1] : result.stderr || 'Tests did not finish')); }
    }
    console.log('PASS: child sections apart from local groups (collapse, search, nested path, group, no local grouping/ordering, no removal while unreachable); home card status/fingerprint/versions; add/edit/remove/re-trust requests; manager read-only; child upgrade only with a child super admin account; batch upgrade names, versions per owning controller, and select-mismatch button; machine page markers; no database port proxy for child machines; literal names.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
