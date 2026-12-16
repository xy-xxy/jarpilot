// Run with node scripts/test-dial-ui.js. Set BROWSER_BIN when Chrome/Chromium is not in a standard location.
// Uses the real page in headless Chrome with a mock HTTP API; no npm packages are needed.
const fs = require('fs');
const os = require('os');
const path = require('path');
const vm = require('vm');
const { spawn } = require('child_process');

const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);

const browser = process.env.BROWSER_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.dialTestAPI = { nodeReads: 0, dialReads: 0, posts: [], postedEndpoints: [], certUploads: [], reconnects: [], rebootChanges: [], legacyChanges: [], removes: [], reads: [], holdReads: false, holdPosts: false, tlsEndpoint: '', dial: null, edits: [], heldEdits: [], holdEdits: false };
window.confirm = () => true;
const testResponse = (data, ok = true) => ({ ok, status: ok ? 200 : 500, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  const mock = window.dialTestAPI;
  if (url === '/api/me') return testResponse({ role: 'admin' });
  if (url === '/api/nodes') { mock.nodeReads++; return testResponse([]); }
  if (url === '/api/server/info') return testResponse({ sysinfo: {}, nodes: 0, online: 0 });
  if (url === '/api/dial/cert' && options.method === 'POST') {
    mock.certUploads.push({ endpoint: options.body.get('endpoint'), file: options.body.get('file').name });
    mock.tlsEndpoint = options.body.get('endpoint');
    return testResponse({ result: 'ok' });
  }
  if (url === '/api/dial/reconnect' && options.method === 'POST') { mock.reconnects.push(JSON.parse(options.body).endpoint); return testResponse({result:'reconnecting'}); }
  if (url === '/api/dial/reboot' && options.method === 'POST') { mock.rebootChanges.push(JSON.parse(options.body)); return testResponse({result:'ok'}); }
  if (url === '/api/dial/legacy' && options.method === 'POST') { mock.legacyChanges.push(JSON.parse(options.body).endpoint); return testResponse({result:'ok'}); }
  if (url === '/api/dial/remove' && options.method === 'POST') { mock.removes.push(JSON.parse(options.body).endpoint); return testResponse({result:'ok'}); }
  if (url === '/api/dial/edit' && options.method === 'POST') {
    const form = options.body instanceof FormData;
    const edit = form
      ? { form: true, old_endpoint: options.body.get('old_endpoint'), endpoint: options.body.get('endpoint'), clear_cert: options.body.has('clear_cert'), file: options.body.get('file') ? options.body.get('file').name : '' }
      : { form: false, file: '', ...JSON.parse(options.body) };
    mock.edits.push(edit);
    const apply = () => {
      const d = mock.dial, had = d.tls_certificates[edit.old_endpoint], tls = edit.endpoint.replace('legacy://', '').startsWith('tls://') || edit.endpoint.includes('wss://');
      d.endpoints = d.endpoints.filter(e => e !== edit.old_endpoint).concat(edit.endpoint).sort();
      if (d.reboot_allowed[edit.old_endpoint]) { delete d.reboot_allowed[edit.old_endpoint]; d.reboot_allowed[edit.endpoint] = true; }
      delete d.tls_certificates[edit.old_endpoint];
      if (edit.file || (had && tls && !edit.clear_cert)) d.tls_certificates[edit.endpoint] = true;
      return testResponse({ result: 'ok', endpoint: edit.endpoint });
    };
    if (mock.holdEdits) return new Promise(resolve => mock.heldEdits.push(error => resolve(error ? testResponse({ error }, false) : apply())));
    return apply();
  }
  if (url === '/api/dial' && options.method === 'POST') {
    mock.postedEndpoints.push(JSON.parse(options.body).endpoint);
    if (mock.holdPosts) return new Promise(resolve => mock.posts.push(resolve));
    return testResponse({ result: 'ok' });
  }
  if (url === '/api/dial') {
    mock.dialReads++;
    if (mock.holdReads) return new Promise(resolve => mock.reads.push(resolve));
    if (mock.dial) return testResponse(JSON.parse(JSON.stringify(mock.dial)));
    return testResponse({ endpoints: ['127.0.0.1:7720', ...(mock.tlsEndpoint ? [mock.tlsEndpoint] : [])], tls_certificates: mock.tlsEndpoint ? { [mock.tlsEndpoint]: true } : {} });
  }
  throw new Error('Unexpected API call: ' + url);
};
try { localStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const mock = window.dialTestAPI;
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const input = () => document.getElementById('dialEp');
  const type = value => { input().value = value; input().dispatchEvent(new Event('input', { bubbles: true })); };
  await refresh();
  dialOpen = true;
  await renderDial();
  assert(dialHasPath('via://jump/172.163.12.22:7777/jarpilot') && !dialHasPath('172.163.12.22:7720'), 'path-based forward dial was not distinguished from raw TCP');
  dialEndpoints.push('via://jump/172.163.12.22:7777/jarpilot'); drawDial(document.getElementById('dialWrap'));
  const pathRow=[...document.querySelectorAll('#dialRows tr')].find(row=>row.textContent.includes('/jarpilot'));
  assert(pathRow && !pathRow.querySelector('[onclick*="toggleLegacyDial"]'), 'path-based WebSocket dial exposed legacy handshake');
  const original = input();
  type('192.168.1.50:7720');
  original.focus();
  original.setSelectionRange(4, 10, 'backward');
  const reads = mock.nodeReads;
  await sleep(5200);
  assert(mock.nodeReads > reads, 'the real five-second refresh timer did not run');
  assert(input() === original, 'automatic refresh replaced the input');
  assert(input().value === '192.168.1.50:7720', 'automatic refresh lost the draft');
  assert(document.activeElement === original, 'automatic refresh lost focus');
  assert(input().selectionStart === 4 && input().selectionEnd === 10 && input().selectionDirection === 'backward', 'automatic refresh lost the selection');

  mock.holdReads = true;
  const older = renderDial(), newer = renderDial();
  mock.reads.pop()(testResponse({ endpoints: ['newer:7720'] }));
  await newer;
  mock.reads.pop()(testResponse({ endpoints: ['older:7720'] }));
  await older;
  assert(dialEndpoints[0] === 'newer:7720', 'an old response overwrote newer data');
  assert(input() === original && document.activeElement === original, 'async response replaced the focused input');

  const detached = renderDial();
  const oldResponse = mock.reads.pop();
  builtFor = null;
  renderMain();
  assert(input() !== original && input().value === '192.168.1.50:7720', 'remount lost the draft');
  mock.reads.pop()(testResponse({ endpoints: ['remounted:7720'] }));
  await sleep(0);
  oldResponse(testResponse({ endpoints: ['detached:7720'] }));
  await detached;
  assert(dialEndpoints[0] === 'remounted:7720', 'detached card response changed current data');

  const failedRead = renderDial();
  mock.reads.pop()(testResponse({ error: 'temporary failure' }, false));
  await failedRead;
  assert(dialEndpoints[0] === 'remounted:7720', 'failed refresh erased the previous list');
  mock.holdReads = false;

  toggleDial();
  assert(document.getElementById('dialBody').hidden, 'collapse did not apply immediately');
  toggleDial();
  assert(!document.getElementById('dialBody').hidden && input().value === '192.168.1.50:7720', 'reopen lost the draft');
  mock.holdPosts = true;
  const failedAdd = addDial();
  await addDial();
  assert(mock.posts.length === 1 && document.getElementById('dialAdd').disabled, 'duplicate add was not suppressed');
  mock.posts.pop()(testResponse({ error: 'add rejected' }, false));
  await failedAdd;
  assert(input().value === '192.168.1.50:7720' && dialDraft === input().value, 'failed add cleared the draft');
  assert(!document.getElementById('dialAdd').disabled, 'failed add left the button disabled');

  const successfulAdd = addDial();
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await successfulAdd;
  assert(input().value === '' && dialDraft === '', 'successful add did not clear its draft');
  type('first:7720');
  const concurrentEdit = addDial();
  type('second:7720');
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await concurrentEdit;
  assert(input().value === 'second:7720' && dialDraft === 'second:7720', 'successful add erased a newer draft');
  const tlsCheck = document.getElementById('dialUseTLS');
  tlsCheck.click();
  type('secure.example.com:7720');
  const tlsAdd = addDial();
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await tlsAdd;
  assert(mock.postedEndpoints[mock.postedEndpoints.length - 1] === 'tls://secure.example.com:7720', 'TLS checkbox did not set the endpoint mode');
  mock.holdPosts = false;
  type('pinned.example.com:7720');
  assert(!document.getElementById('dialCertWrap').hidden, 'TLS certificate chooser is hidden');
  const certificate = new File(['test-crt'], 'agent.crt', { type: 'application/x-x509-ca-cert' });
  const chosen = new DataTransfer(); chosen.items.add(certificate);
  document.getElementById('dialCertFile').files = chosen.files;
  await addDial();
  assert(mock.certUploads.length === 1 && mock.certUploads[0].endpoint === 'tls://pinned.example.com:7720' && mock.certUploads[0].file === 'agent.crt', 'adding a TLS node did not upload its certificate');
  await renderDial();
  const row = [...document.querySelectorAll('#dialRows tr')].find(r => r.textContent.includes('pinned.example.com'));
  assert(row && row.cells[0].textContent.includes('CRT 已上传'), 'uploaded certificate status missing');
  assert(row.cells[1].textContent.includes('更新证书'), 'certificate update action is not in the operation column');
  const menu = row.querySelector('.dial-more-select');
  assert(menu && menu.tagName === 'SELECT' && [...menu.options].some(option => option.value === 'cert') && [...menu.options].some(option => option.value === 'reboot') && [...menu.options].some(option => option.value === 'remove') && [...menu.options].some(option => option.value === 'legacy'), 'dial row action choices missing');
  assert(row.querySelector('.dial-row-actions > button')?.textContent === '刷新连接' && menu.options[0].textContent === '更多', 'refresh and more are not always-visible peer actions');
  drawDial(document.getElementById('dialWrap'));
  assert(row.querySelector('.dial-more-select') === menu, 'unchanged status refresh replaced an open action select');
  const updateInput = document.getElementById('dialCertUpdateFile');
  let pickerOpens = 0; updateInput.click = () => { pickerOpens++; };
  menu.value = 'cert'; dialMoreChanged(menu);
  assert(pickerOpens === 1 && dialCertTarget === mock.tlsEndpoint && menu.value === '', 'certificate choice did not open the stable file input or reset selection');
  menu.value = 'reboot'; dialMoreChanged(menu); await sleep(0);
  assert(mock.rebootChanges.at(-1)?.endpoint === mock.tlsEndpoint && mock.rebootChanges.at(-1)?.allowed === true, 'reboot permission choice did not submit');
  menu.value = 'legacy'; dialMoreChanged(menu); await sleep(0);
  assert(mock.legacyChanges.at(-1) === mock.tlsEndpoint, 'legacy protocol choice did not submit');
  menu.value = 'remove'; dialMoreChanged(menu); await sleep(0);
  assert(mock.removes.at(-1) === mock.tlsEndpoint, 'remove choice did not submit');
  await reconnectDial(mock.tlsEndpoint);
  assert(mock.reconnects.at(-1) === mock.tlsEndpoint, 'refresh connection did not call the saved address');
  dialCertTarget = 'tls://pinned.example.com:7720';
  const replacement = new DataTransfer(); replacement.items.add(new File(['new-crt'], 'replacement.crt'));
  updateInput.files = replacement.files;
  await updateDialCertificate(updateInput.files[0]);
  assert(mock.certUploads.length === 2 && mock.certUploads[1].file === 'replacement.crt', 'certificate update was not uploaded');
  assert(document.getElementById('dialCertUpdateFile') === updateInput, 'refresh replaced the stable certificate file input');

  // ---- 行内修改拨号地址：入口在每行的“更多”里 ----
  const wrap = () => document.getElementById('dialWrap');
  const rowsOf = () => [...document.querySelectorAll('#dialRows tbody > tr')];
  const rowOf = endpoint => rowsOf().find(r => r.dataset.endpoint === endpoint);
  const more = endpoint => rowOf(endpoint).querySelector('.dial-more-select');
  // 没有任何可选项的行不画“更多”。
  const hasEdit = endpoint => { const select = more(endpoint); return !!select && [...select.options].some(option => option.value === 'edit'); };
  const choose = (endpoint, value) => { const select = more(endpoint); select.value = value; select.dispatchEvent(new Event('change', { bubbles: true })); };
  const editing = () => document.querySelector('#dialRows tr.dial-edit-row');
  const part = name => editing().querySelector('.dial-edit-' + name);
  const draft = value => { part('input').value = value; part('input').dispatchEvent(new Event('input', { bubbles: true })); };
  const key = (element, name) => element.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
  const pick = name => { const files = new DataTransfer(); files.items.add(new File(['crt'], name)); part('cert').files = files.files; part('cert').dispatchEvent(new Event('change', { bubbles: true })); };
  const saved = async () => { for (let i = 0; i < 20 && editing(); i++) await sleep(0); await sleep(0); };
  const lastEdit = () => mock.edits[mock.edits.length - 1];
  const toastText = () => document.getElementById('toast').textContent;
  const plain = '10.0.0.5:7720', legacy = 'legacy://10.0.0.7:7720', pinned = 'tls://10.0.0.9:7720', relay = 'tls://via://jump/10.0.0.8:7777/jarpilot', web = 'wss://agent.example.com:7777/jarpilot';
  mock.dial = { endpoints: [plain, legacy, pinned, relay, web], reboot_allowed: { [pinned]: true }, tls_certificates: { [pinned]: true } };
  await renderDial();
  assert(rowsOf().length === 5 && rowsOf().every(r => r.dataset.endpoint), 'dial rows are not keyed by their address');

  // 外层仍只有“刷新连接”和“更多”；“修改地址”是“更多”里的第一项。
  for (const r of rowsOf()) {
    const actions = [...r.querySelector('.dial-row-actions').children];
    assert(actions.length === 2 && actions[0].tagName === 'BUTTON' && actions[0].textContent === '刷新连接' && actions[1].matches('select.dial-more-select'), 'row actions are not exactly refresh + more: ' + r.dataset.endpoint);
    assert(!r.querySelector('button[onclick*="editDial"]'), 'a separate edit button was added to the row');
    const options = [...actions[1].options];
    assert(options[0].textContent === '更多' && options[1].value === 'edit' && options[1].textContent === '修改地址', 'edit is not the first choice of the more menu: ' + r.dataset.endpoint);
  }
  assert(dialUsesTLS(web) && dialUsesTLS('via://jump/wss://10.0.0.8:7777/p') && !dialUsesTLS('ws://10.0.0.8:7777/p') && rowOf(web).textContent.includes('TLS'), 'wss targets are not shown as TLS');

  // 权限：需要“移除机器与拨号”；旧协议地址只有超级管理员能改。
  const as = (role, actions) => { myRole = role; myRoleID = role; myRoleActions = actions ? new Set(actions) : null; delete document.getElementById('dialRows').dataset.renderSignature; drawDial(wrap()); };
  as('developer', ['machine.add']);
  assert(rowsOf().length === 5 && rowsOf().every(r => !hasEdit(r.dataset.endpoint)), 'edit offered to a role that may only add machines');
  assert(!more(plain) && !more(legacy) && [...more(pinned).options].map(option => option.value).join() === ',cert' && rowsOf().every(r => r.querySelector('button[onclick*="reconnectDial"]')), 'a role that may only add machines got an empty more menu, or lost refresh or the CRT update');
  editDial(plain);
  assert(!editing(), 'a role without the operation opened the editor');
  as('operator', ['machine.add', 'machine.remove']);
  assert(hasEdit(plain) && hasEdit(pinned) && !hasEdit(legacy), 'operator edit choices wrong');
  editDial(legacy);
  assert(!editing(), 'operator opened the editor of a legacy address');
  as('viewer', ['machine.add', 'machine.remove']);
  assert(hasEdit(plain) && !hasEdit(legacy), 'custom role with the operation lost the edit choice');
  as('admin', null);
  assert(rowsOf().every(r => hasEdit(r.dataset.endpoint)), 'admin lost an edit choice');
  const box = document.createElement('div');
  box.innerHTML = '<button onclick="saveDialEdit()">保存</button><button onclick="cancelDialEdit()">取消</button>';
  assert(roleControlAction(box.children[0]) === 'machine.remove' && roleControlAction(box.children[1]) === '', 'save is not tied to its operation, or cancel is');

  // 选“修改地址”后该行原地变成编辑行。
  const pinnedIndex = rowsOf().indexOf(rowOf(pinned));
  choose(pinned, 'edit');
  const editRow = editing(), editInput = part('input');
  assert(editRow && editRow.dataset.endpoint === pinned && rowsOf().indexOf(editRow) === pinnedIndex && rowsOf().length === 5, 'the row was not switched to editing in place');
  assert(document.activeElement === editInput && editInput.value === '10.0.0.9:7720' && editInput.selectionStart === editInput.value.length, 'editor not focused or not prefilled without tls://');
  assert(part('tls').checked && !part('cert-wrap').hidden && !part('clear-wrap').hidden && !part('clear').checked, 'TLS, CRT chooser or clear choice not shown for a pinned TLS address');
  assert(part('note').textContent.includes('保留原 CRT') && part('note').textContent.includes('允许重启机器'), 'editor does not say the CRT and reboot setting are kept');
  assert(!editRow.querySelector('.dial-more-select') && part('save').textContent === '保存' && part('cancel').textContent === '取消', 'editor controls wrong');

  // 数据没变的刷新：其他行和编辑行都不重画。
  const neighbour = more(plain);
  await renderDial();
  assert(more(plain) === neighbour && editing() === editRow && part('input') === editInput, 'an unchanged refresh redrew the rows');

  // 真实的 5 秒定时刷新，期间列表在后台变了：其他行重画，编辑行原封不动。
  draft('10.0.0.9:7721');
  pick('new-agent.crt');
  assert(part('clear-wrap').hidden && part('note').textContent.includes('替换原 CRT'), 'choosing a CRT did not replace the clear choice');
  editInput.focus();
  editInput.setSelectionRange(3, 8, 'backward');
  const chosenFile = part('cert').files[0], readsBefore = mock.nodeReads;
  mock.dial.endpoints = ['10.0.0.1:7720', plain, pinned, relay, web];
  mock.dial.reboot_allowed = { [pinned]: true, [plain]: true };
  await sleep(5200);
  assert(mock.nodeReads > readsBefore, 'the five-second refresh timer did not run while editing');
  assert(rowOf('10.0.0.1:7720') && !rowOf(legacy) && more(plain) !== neighbour && [...more(plain).options].some(option => option.textContent === '禁止重启机器'), 'other rows were not refreshed while editing');
  assert(rowsOf().map(r => r.dataset.endpoint).join() === ['10.0.0.1:7720', plain, pinned, relay, web].join(), 'rows are out of order around the editor');
  assert(editing() === editRow && part('input') === editInput, 'automatic refresh rebuilt the editor');
  assert(document.activeElement === editInput, 'automatic refresh took focus from the editor');
  assert(editInput.value === '10.0.0.9:7721' && editInput.selectionStart === 3 && editInput.selectionEnd === 8 && editInput.selectionDirection === 'backward', 'automatic refresh lost the draft or the selection');
  assert(part('tls').checked && part('cert').files[0] === chosenFile && part('cert').files[0].name === 'new-agent.crt', 'automatic refresh lost the TLS choice or the chosen CRT');

  // 被别人移除的地址：编辑行仍保留，并提示。
  mock.dial.endpoints = ['10.0.0.1:7720', plain, relay, web];
  await renderDial();
  assert(editing() === editRow && document.activeElement === editInput && part('note').textContent.includes('已不在列表里') && rowsOf().indexOf(editRow) === 2, 'editor of a vanished address was dropped or misplaced');
  mock.dial.endpoints = ['10.0.0.1:7720', plain, pinned, relay, web];
  await renderDial();
  assert(!part('note').textContent.includes('已不在列表里'), 'vanished note stayed');

  // 离开主页再回来：编辑行连同草稿和已选文件接回新卡片。
  builtFor = null;
  renderMain();
  await sleep(0);
  assert(editing() === editRow && part('input') === editInput && editInput.value === '10.0.0.9:7721' && part('cert').files[0] === chosenFile && wrap().contains(editRow), 'remount lost the editor');

  // Esc 取消，不提交。
  const editsBefore = mock.edits.length;
  key(part('tls'), 'Escape');
  assert(!editing() && rowOf(pinned) && hasEdit(pinned) && mock.edits.length === editsBefore, 'Escape did not leave editing, or it submitted');

  // Enter 保存：只改端口，TLS 与 CRT 保留；提交中不能重复提交。
  choose(pinned, 'edit');
  assert(part('input').value === '10.0.0.9:7720' && !part('cert').files.length, 'a reopened editor kept the abandoned draft');
  draft('10.0.0.9:7721');
  mock.holdEdits = true;
  key(part('input'), 'Enter');
  key(part('input'), 'Enter');
  part('save').click();
  await sleep(0);
  assert(mock.edits.length === editsBefore + 1 && mock.heldEdits.length === 1 && part('save').disabled && part('cancel').disabled, 'saving twice was not suppressed');
  key(part('input'), 'Escape');
  assert(editing() && editing().dataset.endpoint === pinned, 'Escape dropped an edit that is being saved');
  const busyRow = editing(), busyInput = part('input');
  await renderDial();
  assert(editing() === busyRow && part('input') === busyInput && part('save').disabled, 'refresh rebuilt the editor while saving');
  mock.heldEdits.pop()('目标拨号地址已存在');
  await sleep(0); await sleep(0);
  assert(editing() === busyRow && part('input').value === '10.0.0.9:7721' && !part('save').disabled && !part('cancel').disabled && toastText().includes('目标拨号地址已存在'), 'a failed save left editing, lost the draft or hid the reason');
  part('save').click();
  await sleep(0);
  mock.heldEdits.pop()();
  await saved();
  mock.holdEdits = false;
  let moved = 'tls://10.0.0.9:7721';
  assert(!lastEdit().form && lastEdit().old_endpoint === pinned && lastEdit().endpoint === moved && lastEdit().clear_cert === false, 'port change sent ' + JSON.stringify(lastEdit()));
  assert(!editing() && !rowOf(pinned) && rowOf(moved).textContent.includes('CRT 已上传') && [...more(moved).options].some(option => option.textContent === '禁止重启机器') && toastText().includes(moved), 'saved address, its CRT or its reboot setting not shown');

  // 没改动：不提交，直接退出。
  choose(moved, 'edit');
  part('save').click();
  await sleep(0);
  assert(!editing() && mock.edits.length === editsBefore + 2, 'an unchanged save was submitted');
  // 空地址：提示，不提交。
  choose(moved, 'edit');
  draft('  ');
  part('save').click();
  await sleep(0);
  assert(editing() && mock.edits.length === editsBefore + 2, 'an empty address was submitted');

  // 换新 CRT：multipart，带文件。
  draft('10.0.0.9:7721');
  pick('replacement.crt');
  part('save').click();
  await saved();
  assert(lastEdit().form && lastEdit().old_endpoint === moved && lastEdit().endpoint === moved && lastEdit().file === 'replacement.crt' && !lastEdit().clear_cert, 'CRT replacement sent ' + JSON.stringify(lastEdit()));
  // 清除 CRT：JSON clear_cert。
  choose(moved, 'edit');
  part('clear').click();
  assert(part('note').textContent.includes('清除已上传的 CRT'), 'clear choice not explained');
  part('save').click();
  await saved();
  assert(!lastEdit().form && lastEdit().endpoint === moved && lastEdit().clear_cert === true && !rowOf(moved).textContent.includes('CRT 已上传'), 'clearing the CRT sent ' + JSON.stringify(lastEdit()));
  // 关掉 TLS：去掉 tls://，CRT 选择框收起。
  mock.dial.tls_certificates[moved] = true;
  await renderDial();
  choose(moved, 'edit');
  part('tls').click();
  assert(part('cert-wrap').hidden && part('clear-wrap').hidden && part('note').textContent.includes('同时清除已上传的 CRT'), 'turning TLS off left the CRT controls');
  part('save').click();
  await saved();
  assert(lastEdit().endpoint === '10.0.0.9:7721' && lastEdit().clear_cert === false && rowOf('10.0.0.9:7721') && !rowOf('10.0.0.9:7721').textContent.includes('TLS'), 'turning TLS off sent ' + JSON.stringify(lastEdit()));
  // 打开 TLS：加 tls://；手写 tls:// 也算启用。
  choose(plain, 'edit');
  assert(!part('tls').checked && part('cert-wrap').hidden, 'plain address shown as TLS');
  draft('tls://10.0.0.5:7720');
  assert(!part('cert-wrap').hidden, 'typed tls:// did not offer the CRT chooser');
  draft('10.0.0.5:7720');
  part('tls').click();
  assert(!part('cert-wrap').hidden && part('clear-wrap').hidden, 'TLS choice did not offer the CRT chooser');
  part('save').click();
  await saved();
  assert(lastEdit().old_endpoint === plain && lastEdit().endpoint === 'tls://10.0.0.5:7720', 'turning TLS on sent ' + JSON.stringify(lastEdit()));

  // wss:// 地址：输入框不带 scheme；保持勾选仍是 wss://，取消勾选变成不加密的路径地址。
  choose(web, 'edit');
  assert(part('input').value === 'agent.example.com:7777/jarpilot' && part('tls').checked, 'wss address not prefilled without its scheme');
  draft('agent.example.com:7778/jarpilot');
  part('save').click();
  await saved();
  assert(lastEdit().endpoint === 'wss://agent.example.com:7778/jarpilot', 'wss address sent ' + JSON.stringify(lastEdit()));
  choose('wss://agent.example.com:7778/jarpilot', 'edit');
  part('tls').click();
  part('save').click();
  await saved();
  assert(lastEdit().endpoint === 'agent.example.com:7778/jarpilot' && !rowOf('agent.example.com:7778/jarpilot').textContent.includes('TLS'), 'unchecking TLS on a wss address sent ' + JSON.stringify(lastEdit()));
  assert(dialEditedEndpoint('ws://h:1/p', true, 'ws://h:1/p') === 'wss://h:1/p' && dialEditedEndpoint('ws://h:1/p', false, 'ws://h:1/p') === 'ws://h:1/p' && dialEditedEndpoint('via://j/h:1/p', true, 'via://j/wss://h:1/p') === 'via://j/wss://h:1/p', 'ws/wss forms are not kept');
  // 跳板：改跳板 ID，tls:// 保留在最外层。
  choose(relay, 'edit');
  assert(part('input').value === 'via://jump/10.0.0.8:7777/jarpilot' && part('tls').checked, 'relay address not prefilled');
  draft('via://jump2/10.0.0.8:7777/jarpilot');
  part('save').click();
  await saved();
  assert(lastEdit().old_endpoint === relay && lastEdit().endpoint === 'tls://via://jump2/10.0.0.8:7777/jarpilot', 'relay edit sent ' + JSON.stringify(lastEdit()));

  // 旧协议地址（超级管理员）：无路径时保留 legacy://，改成带路径的 WebSocket 地址时去掉。
  mock.dial.endpoints.push(legacy);
  await renderDial();
  choose(legacy, 'edit');
  assert(part('input').value === '10.0.0.7:7720' && part('note').textContent.includes('旧握手协议'), 'legacy address not prefilled without legacy://');
  draft('10.0.0.7:7721');
  part('save').click();
  await saved();
  assert(lastEdit().old_endpoint === legacy && lastEdit().endpoint === 'legacy://10.0.0.7:7721' && rowOf('legacy://10.0.0.7:7721').textContent.includes('旧协议'), 'legacy edit sent ' + JSON.stringify(lastEdit()));
  choose('legacy://10.0.0.7:7721', 'edit');
  draft('10.0.0.7:7777/jarpilot');
  part('save').click();
  await saved();
  assert(lastEdit().endpoint === '10.0.0.7:7777/jarpilot', 'a path address kept legacy://: ' + JSON.stringify(lastEdit()));
  assert(dialEditedEndpoint('10.0.0.7:7721', true, legacy) === 'legacy://tls://10.0.0.7:7721', 'legacy TLS prefixes are in the wrong order');

  // 打开另一行即退出当前行，未保存的内容丢弃。
  choose('tls://10.0.0.5:7720', 'edit');
  draft('abandoned:1');
  const firstEditor = editing();
  choose('10.0.0.1:7720', 'edit');
  assert(editing() !== firstEditor && editing().dataset.endpoint === '10.0.0.1:7720' && document.querySelectorAll('#dialRows tr.dial-edit-row').length === 1 && rowOf('tls://10.0.0.5:7720') !== firstEditor && hasEdit('tls://10.0.0.5:7720'), 'opening another row did not leave the first');
  assert(document.activeElement === part('input') && part('input').value === '10.0.0.1:7720', 'second editor not focused');
  part('cancel').click();
  assert(!editing(), 'cancel did not leave editing');

  // 70 条地址：在列表中部打开修改，列表不跳走；上方的行增减后编辑行仍在原处。
  const kept = mock.dial, many = Array.from({ length: 70 }, (_, i) => '10.1.0.' + (i + 10) + ':7720').sort();
  mock.dial = { endpoints: many.slice(), reboot_allowed: {}, tls_certificates: {} };
  await renderDial();
  const scroller = document.getElementById('dialRows'), middle = many[50];
  scroller.scrollTop = rowOf(middle).offsetTop - 120;
  const scrolled = scroller.scrollTop, placed = rowOf(middle).getBoundingClientRect().top, view = scroller.getBoundingClientRect();
  assert(scrolled > 1000 && placed > view.top && placed < view.bottom, 'test row is not in the scrolled view: ' + scrolled);
  choose(middle, 'edit');
  const middleInput = part('input'), at = () => editing().getBoundingClientRect().top;
  assert(Math.abs(scroller.scrollTop - scrolled) <= 1 && Math.abs(at() - placed) <= 1 && rowsOf().length === 70 && rowsOf().indexOf(editing()) === 50, 'opening the editor moved the list: ' + scroller.scrollTop + ' from ' + scrolled);
  assert(document.activeElement === middleInput && middleInput.getBoundingClientRect().top >= view.top && middleInput.getBoundingClientRect().bottom <= view.bottom, 'the editor opened outside the visible part of the list');
  mock.dial.endpoints = many.slice(8).concat('10.0.0.1:7720', '10.9.0.1:7720').sort();
  await renderDial();
  assert(rowsOf().length === 64 && rowsOf().indexOf(editing()) === 43 && part('input') === middleInput && document.activeElement === middleInput, 'refresh with rows removed above disturbed the editor');
  assert(Math.abs(at() - placed) <= 1, 'the editor jumped when rows above it changed: ' + at() + ' from ' + placed);
  mock.dial.endpoints = many.slice();
  await renderDial();
  assert(rowsOf().length === 70 && Math.abs(at() - placed) <= 1 && document.activeElement === middleInput, 'the editor jumped when rows above it came back');
  part('cancel').click();
  assert(!editing() && Math.abs(rowOf(middle).getBoundingClientRect().top - placed) <= 1, 'cancelling moved the list');
  mock.dial = kept;
  await renderDial();

  // 390px 窄屏：行内按钮和编辑控件换行，不把卡片横向撑破。
  const narrowPinned = 'tls://10.0.0.5:7720', long = 'tls://via://8c709e69d3d6/agent-with-a-long-name.example.com:7777/jarpilot';
  mock.dial.endpoints.push(long); mock.dial.tls_certificates[narrowPinned] = true;
  await renderDial();
  parent.resizeDialFrame(390); await sleep(80); window.dispatchEvent(new Event('resize'));
  choose(narrowPinned, 'edit');
  const inside = (element, outer) => { const a = element.getBoundingClientRect(), b = outer.getBoundingClientRect(); return a.width > 0 && a.left >= b.left - 1 && a.right <= b.right + 1; };
  const card = document.getElementById('dialCard'), list = document.getElementById('dialRows');
  assert(innerWidth === 390 && card.getBoundingClientRect().left >= -1 && card.getBoundingClientRect().right <= 391 && document.documentElement.scrollWidth <= 391, 'dial card overflows a 390px viewport');
  assert(list.scrollWidth <= list.clientWidth + 1, 'dial rows scroll sideways at 390px: ' + list.scrollWidth + ' > ' + list.clientWidth);
  for (const name of ['input', 'tls', 'cert', 'clear', 'save', 'cancel', 'note']) assert(inside(part(name), card), 'editor control outside the card at 390px: ' + name);
  assert(part('cancel').getBoundingClientRect().top > part('input').getBoundingClientRect().top, 'editor controls did not wrap at 390px');
  const listView = list.getBoundingClientRect(), headBottom = list.querySelector('thead').getBoundingClientRect().bottom;
  assert(list.scrollTop > 0 && editing().getBoundingClientRect().top >= headBottom - 1 && part('input').getBoundingClientRect().top >= headBottom - 1, 'the taller editor was not scrolled into the list view at 390px, or its top was scrolled away');
  for (const name of ['tls', 'cert', 'clear', 'save', 'cancel']) assert(part(name).getBoundingClientRect().bottom <= listView.bottom + 1, 'editor control below the visible part of the list at 390px: ' + name);
  for (const r of rowsOf().filter(r => r !== editing())) for (const control of r.querySelector('.dial-row-actions').children) assert(inside(control, card), 'row action outside the card at 390px: ' + r.dataset.endpoint);
  const narrowInput = part('input');
  narrowInput.focus();
  await renderDial();
  assert(part('input') === narrowInput && document.activeElement === narrowInput, 'refresh at 390px disturbed the editor');
  key(narrowInput, 'Escape');
  assert(!editing(), 'Escape on the address did not leave editing');
  parent.resizeDialFrame(1366); await sleep(80);
  assert(auditLabel({ method: 'POST', path: '/api/dial/edit' }) === '修改拨号地址', 'edit is not named in the operation record');

  // ---- 没有“添加机器与拨号”的角色：控制端允许它读列表、修改和移除，页面给出同样的入口 ----
  {
    const become = (role, id, actions, menus) => { myRole = role; myRoleID = id; myRoleActions = actions ? new Set(actions) : null; myRoleMenus = menus ? new Set(menus) : null; applyRoleControlVisibility(); };
    const shown = element => !!element && element.getClientRects().length > 0;
    const el = id => document.getElementById(id);
    const values = endpoint => { const select = more(endpoint); return select ? [...select.options].map(option => option.value).join() : null; };
    const refreshOf = endpoint => rowOf(endpoint).querySelector('button[onclick*="reconnectDial"]');
    const first = '10.2.0.1:7720', old = 'legacy://10.2.0.3:7720', secure = 'tls://10.2.0.2:7720';
    mock.dial = { endpoints: [first, old, secure], reboot_allowed: {}, tls_certificates: { [secure]: true } };
    dialOpen = true;
    await renderDial();
    type('draft.example:7720');
    const addInput = input();
    assert(shown(el('dialAddBar')) && shown(addInput) && shown(el('dialAdd')) && shown(refreshOf(first)) && values(secure) === ',edit,reboot,cert,legacy,remove', 'admin dial card is incomplete: ' + values(secure));

    // 自定义角色：menus ['dashboard','machines']，actions 只有 ['machine.remove']。
    let readsAt = mock.dialReads;
    become('viewer', 'editor', ['machine.remove'], ['dashboard', 'machines']);
    assert(canSeeDialCard() && !canAddMachine() && !canRebootMachine() && dialCanRemove(), 'gates of a role holding only machine.remove are wrong');
    // 地址没变、也不清签名：换角色后各行仍要按新权限重画。
    await renderDial();
    assert(mock.dialReads > readsAt, 'a role holding only machine.remove did not read the dial list');
    assert(shown(el('dialCard')) && el('dialCard').querySelector('h2').textContent.includes('主动连接节点') && !el('dialWrap').dataset.roleHidden && !el('dialBody').hidden, 'dial card hidden from a role that may edit and remove dial addresses');
    assert(rowsOf().length === 3 && rowsOf().every(shown) && rowsOf().map(r => r.dataset.endpoint).join() === [first, old, secure].join(), 'dial list not shown to a role that may edit and remove dial addresses');
    assert(el('dialAddBar').hidden && !shown(el('dialAddBar')) && !shown(input()) && !shown(el('dialUseTLS')) && !shown(el('dialCertWrap')) && !shown(el('dialAdd')), 'add toolbar shown without machine.add');
    for (const endpoint of [first, old, secure]) {
      const text = rowOf(endpoint).textContent;
      assert(!refreshOf(endpoint) && !text.includes('刷新连接'), 'refresh connection shown without machine.add: ' + endpoint);
      assert(!text.includes('更新证书') && !text.includes('重启机器') && !text.includes('旧 Agent') && !text.includes('HMAC'), 'an action the role may not use is offered: ' + endpoint + ' ' + values(endpoint));
      assert(shown(more(endpoint)) && rowOf(endpoint).querySelector('.dial-row-actions').children.length === 1, 'more menu missing or not alone: ' + endpoint);
    }
    assert(values(first) === ',edit,remove' && values(secure) === ',edit,remove' && values(old) === ',remove', 'choices of a role holding only machine.remove: ' + [values(first), values(secure), values(old)].join(' | '));
    assert([...more(secure).options].map(option => option.textContent).join() === '更多,修改地址,移除拨号' && rowOf(secure).textContent.includes('TLS') && rowOf(secure).textContent.includes('CRT 已上传'), 'more menu labels or address tags wrong');

    // “更多 → 修改地址”能打开并提交。
    const editsAt = mock.edits.length, renamed = '10.2.0.1:7721';
    choose(first, 'edit');
    assert(editing() && editing().dataset.endpoint === first && document.activeElement === part('input') && shown(part('save')) && !part('save').dataset.roleHidden && shown(part('cancel')), 'a role holding only machine.remove cannot open the in-row editor');
    draft(renamed);
    part('save').click();
    await saved();
    assert(mock.edits.length === editsAt + 1 && !lastEdit().form && lastEdit().old_endpoint === first && lastEdit().endpoint === renamed && lastEdit().clear_cert === false, 'edit by a role holding only machine.remove sent ' + JSON.stringify(lastEdit()));
    await renderDial();
    assert(!editing() && !rowOf(first) && values(renamed) === ',edit,remove' && !refreshOf(renamed) && el('dialAddBar').hidden && toastText().includes(renamed), 'the saved row is missing, or regained actions the role may not use');
    // 已上传 CRT 的 TLS 地址：修改时可换 CRT（修改接口自己接收），外层仍没有“更新证书”。
    choose(secure, 'edit');
    assert(part('tls').checked && shown(part('cert')) && shown(part('clear')), 'CRT controls missing from the editor of a pinned TLS address');
    pick('editor.crt');
    part('save').click();
    await saved();
    assert(lastEdit().form && lastEdit().old_endpoint === secure && lastEdit().endpoint === secure && lastEdit().file === 'editor.crt', 'CRT replacement by a role holding only machine.remove sent ' + JSON.stringify(lastEdit()));
    // “更多 → 移除拨号”能提交。
    const removesAt = mock.removes.length;
    choose(old, 'remove');
    await sleep(0);
    assert(mock.removes.length === removesAt + 1 && mock.removes.at(-1) === old, 'remove by a role holding only machine.remove was not submitted');
    await renderDial();

    // 换回超级管理员（地址没变、不清签名）：行重画，输入栏回来，草稿还在原来的输入框里。
    become('admin', 'admin', null, null);
    drawDial(wrap());
    assert(shown(el('dialAddBar')) && input() === addInput && addInput.value === 'draft.example:7720' && shown(refreshOf(secure)) && values(secure) === ',edit,reboot,cert,legacy,remove', 'switching the role back did not redraw the rows or restore the add toolbar');

    // 只有“重启机器”：只有重启开关。
    become('viewer', 'rebooter', ['machine.reboot'], ['dashboard', 'machines']);
    await renderDial();
    assert(canSeeDialCard() && shown(el('dialCard')) && el('dialAddBar').hidden && rowsOf().length === 3 && rowsOf().every(r => !refreshOf(r.dataset.endpoint) && values(r.dataset.endpoint) === ',reboot'), 'choices of a role holding only machine.reboot are wrong');
    const rebootsAt = mock.rebootChanges.length;
    choose(renamed, 'reboot');
    await sleep(0);
    assert(mock.rebootChanges.length === rebootsAt + 1 && mock.rebootChanges.at(-1).endpoint === renamed && mock.rebootChanges.at(-1).allowed === true, 'reboot switch by a role holding only machine.reboot was not submitted');
    await renderDial();
    // 只有“添加机器与拨号”：输入栏和刷新连接；没有可选项的行不画空的“更多”。
    become('viewer', 'adder', ['machine.add'], ['dashboard', 'machines']);
    await renderDial();
    assert(shown(el('dialAddBar')) && shown(input()) && shown(el('dialAdd')) && rowsOf().every(r => shown(refreshOf(r.dataset.endpoint))), 'a role holding only machine.add lost the add toolbar or refresh connection');
    assert(more(renamed) === null && more(old) === null && values(secure) === ',cert' && rowOf(renamed).querySelector('.dial-row-actions').children.length === 1 && !rowOf(renamed).textContent.includes('更多'), 'a role holding only machine.add got an empty more menu, or lost the CRT update');
    // 内置角色（不带 actions）：开发只添加；运维添加、修改、移除。
    become('developer', 'developer', null, null);
    await renderDial();
    assert(shown(el('dialAddBar')) && shown(refreshOf(renamed)) && more(renamed) === null && values(secure) === ',cert', 'built-in developer dial actions wrong: ' + values(secure));
    become('operator', 'operator', null, null);
    await renderDial();
    assert(shown(el('dialAddBar')) && shown(refreshOf(renamed)) && values(renamed) === ',edit,remove' && values(secure) === ',edit,cert,remove' && values(old) === ',remove', 'built-in operator dial actions wrong: ' + values(secure));

    // 不能改动任何拨号的账号：不显示卡片，也不读取拨号列表。
    for (const [name, role, actions, menus] of [
      ['built-in viewer', 'viewer', null, null],
      ['custom role without dial operations', 'viewer', [], ['dashboard', 'machines']],
      ['custom role with unrelated operations', 'viewer', ['service.logs', 'monitoring.ack', 'machine.env'], ['dashboard', 'machines', 'monitoring']],
      ['machine.remove without the machines menu', 'viewer', ['machine.remove'], ['dashboard']],
      ['every dial operation without the machines menu', 'viewer', ['machine.add', 'machine.remove', 'machine.reboot'], ['dashboard', 'services']],
    ]) {
      become(role, 'custom', actions, menus);
      readsAt = mock.dialReads;
      await renderDial();
      assert(!canSeeDialCard() && !el('dialCard') && el('dialWrap').innerHTML === '' && mock.dialReads === readsAt, 'dial card shown or dial list read for: ' + name);
    }
    // 读取途中失去权限：迟到的列表不再画出来。
    become('viewer', 'editor', ['machine.remove'], ['dashboard', 'machines']);
    await renderDial();
    assert(shown(el('dialCard')) && rowsOf().length === 3, 'dial card did not come back with the role');
    mock.holdReads = true;
    const late = renderDial();
    become('viewer', 'viewer', [], ['dashboard', 'machines']);
    mock.reads.pop()(testResponse({ endpoints: ['late.example:7720'] }));
    await late;
    mock.holdReads = false;
    assert(!dialEndpoints.includes('late.example:7720'), 'a dial list that arrived after the role lost the card was kept');
    await renderDial();
    assert(!el('dialCard'), 'dial card left on the page after the role lost it');

    become('admin', 'admin', null, null);
    await renderDial();
    assert(shown(el('dialCard')) && shown(input()) && input().value === 'draft.example:7720' && values(secure) === ',edit,reboot,cert,legacy,remove', 'admin dial card did not come back with its draft');
  }

  applyPageRefresh(0);
  if (svTimer) clearInterval(svTimer);
  parent.document.documentElement.setAttribute('data-dial-test', 'PASS');
})().catch(error => {
  parent.document.documentElement.setAttribute('data-dial-test', 'FAIL');
  const result = parent.document.createElement('pre');
  result.id = 'dial-test-error';
  result.textContent = error.stack;
  parent.document.body.appendChild(result);
});
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-dial-ui-'));
(async () => {
try {
  const page = path.join(temp, 'test.html');
  // The console runs in an iframe so that a real 390px viewport can be tested.
  const inner = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
  fs.writeFileSync(page, '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>window.resizeDialFrame=width=>document.getElementById("app").style.width=width+"px";document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>');
  const args = [
    '--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking',
    '--use-mock-keychain', '--password-store=basic', '--allow-file-access-from-files', '--window-size=1366,900',
    '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'),
    '--dump-dom', '--virtual-time-budget=20000', 'file://' + page,
  ];
  const result = await new Promise((resolve, reject) => {
    const child = spawn(browser, args, { detached: process.platform !== 'win32' });
    let stdout = '', stderr = '', done = false;
    const finish = error => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      const complete = () => {
        clearTimeout(shutdown);
        if (error) reject(error);
        else resolve({ stdout, stderr });
      };
      const shutdown = setTimeout(() => {
        try {
          if (process.platform === 'win32') child.kill('SIGKILL');
          else process.kill(-child.pid, 'SIGKILL');
        } catch (e) {}
        complete();
      }, 2000);
      child.once('close', complete);
      // Some macOS Chrome helpers retain their pipes after --dump-dom has finished.
      // Stop only this test's isolated browser process group once the document arrives.
      try {
        if (process.platform === 'win32') child.kill();
        else process.kill(-child.pid, 'SIGTERM');
      } catch (e) {}
    };
    const timer = setTimeout(() => finish(new Error('Browser test timed out: ' + stderr)), 45000);
    child.stdout.on('data', data => {
      stdout += data;
      if (stdout.includes('</html>')) finish();
    });
    child.stderr.on('data', data => { stderr += data; });
    child.on('error', finish);
    child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
  });
  if (!result.stdout.includes('data-dial-test="PASS"')) {
    const failure = result.stdout.match(/<pre id="dial-test-error">([\s\S]*?)<\/pre>/);
    throw new Error(failure ? failure[1] : result.stderr || 'Browser tests did not complete');
  }
  console.log('PASS: dial refresh and draft; TLS CRT upload, operation-column update and stable file input; in-row address editing from the more menu (permissions, TLS/wss/relay/legacy forms, CRT keep/replace/clear, Enter/Escape, re-entry, timer refresh keeps editor, focus, selection, draft and file, remount, 390px); dial card follows the role (remove-only, reboot-only and add-only roles, hidden and unread without a dial operation or the machines menu).');
} finally {
  fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}
})().catch(error => { console.error(error); process.exitCode = 1; });
