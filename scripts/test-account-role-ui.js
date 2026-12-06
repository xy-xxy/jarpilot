// Run: node scripts/test-account-role-ui.js
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');

const setup = `<script>
window.accountTest = {
  users: [{ username: 'admin', role: 'admin', all_nodes: true }, { username: 'worker', role: 'operator', all_nodes: false, node_ids: [] }],
  nodes: [{id:'n1',name:'Agent one',online:true,services:[]},{id:'n2',name:'Agent two',online:false,services:[]}],
  calls: [],
  confirmations: []
};
const response = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
window.confirm = text => { accountTest.confirmations.push(text); return true; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = typeof options.body === 'string' ? JSON.parse(options.body) : null;
  accountTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return response(accountTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.42.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/users' && method === 'GET') return response({ users: accountTest.users });
  if (url === '/api/users' && method === 'POST') { accountTest.users.push({ username: body.username, role: body.role }); return response({ result: 'created' }); }
  if (url === '/api/users/worker/role' && method === 'POST') { accountTest.users[1].role = body.role; return response({ result: 'changed' }); }
  if (url === '/api/users/worker/nodes' && method === 'PUT') { accountTest.users[1].all_nodes = body.all_nodes; accountTest.users[1].node_ids = body.node_ids; return response({ result: 'ok' }); }
  if (url === '/api/users/yuliang/nodes' && method === 'PUT') {
    const u = accountTest.users.find(item => item.username === 'yuliang');
    u.all_nodes = body.all_nodes; u.node_ids = body.node_ids;
    return response({ result: 'ok' });
  }
  if (url === '/api/users/worker/reset' && method === 'POST') return response({ result: 'changed' });
  throw new Error('unexpected API ' + method + ' ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;
const run = `<script>
(async () => {
  const assert = (ok, msg) => { if (!ok) throw new Error(msg); };
  const sleep = () => new Promise(resolve => setTimeout(resolve, 0));
  await refresh(); await sleep(); openAccountDrawer(); await loadAccountUsers();
  assert(!document.getElementById('accountDrawer').contains(document.getElementById('changePasswordForm')) && !document.getElementById('accountDrawer').contains(document.getElementById('createAccountForm')), 'account forms are still inline');
  openOwnPasswordDialog();
  assert(document.getElementById('ownPasswordDialog').open && document.activeElement === document.getElementById('ownOldPassword'), 'own password dialog did not open');
  document.dispatchEvent(new KeyboardEvent('keydown', {key:'Escape',bubbles:true,cancelable:true}));
  assert(!document.getElementById('ownPasswordDialog').open && document.getElementById('accountDrawer').classList.contains('open'), 'closing password dialog closed account drawer');
  assert(document.getElementById('newAccountPassword').value === '123456789', 'new account default password missing');
  openAccountNodeAccess('worker');
  assert(!document.getElementById('accountNodeAccess').hidden && document.querySelectorAll('.account-node-choice').length === 2, 'machine access editor did not list both nodes');
  document.querySelector('.account-node-choice[value="n1"]').checked = true;
  await saveAccountNodeAccess();
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/nodes' && call.body.all_nodes === false && call.body.node_ids.join(',') === 'n1'), 'per-account machine scope was not saved');
  document.getElementById('openCreateAccountBtn').click();
  assert(document.getElementById('createAccountDialog').open && document.activeElement === document.getElementById('newAccountName'), 'create account dialog did not open');
  document.getElementById('newAccountName').value = 'starter';
  await createAccount();
  assert(!document.getElementById('createAccountDialog').open, 'create account dialog did not close after success');
  assert(accountTest.calls.some(call => call.url === '/api/users' && call.method === 'POST' && call.body.username === 'starter' && call.body.password === '123456789'), 'default password was not submitted for new account');
  assert(document.getElementById('newAccountPassword').value === '123456789', 'form reset lost default password');
  const select = document.getElementById('newAccountRole'), hint = document.getElementById('accountRoleHint');
  for (const [role, phrase] of [['developer', '数据库数据'], ['operator', '添加机器']]) {
    select.value = role; select.dispatchEvent(new Event('change', { bubbles: true }));
    assert(hint.textContent.includes(phrase), role + ' permission explanation missing');
  }
  const row = document.querySelector('.account-row[data-username="worker"]');
  row.querySelector('.account-role-select').value = 'developer';
  await saveAccountRole(row.querySelector('button'));
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/role' && call.body.role === 'developer'), 'role change request missing');
  assert(document.querySelector('.account-row[data-username="worker"]').dataset.role === 'developer', 'new role not displayed');
  assert(accountTest.confirmations[0].includes('登录会失效'), 'role change did not explain session revocation');
  assert(!document.getElementById('resetAccountName'), 'standalone password reset card is still visible');
  const resetRow = document.querySelector('.account-row[data-username="worker"]');
  const more = resetRow.querySelector('.account-more');
  assert(more && more.querySelectorAll('.account-more-menu button').length === 3, 'account actions were not grouped in More');
  more.open = true;
  more.querySelector('.account-more-menu button').click();
  assert(!resetRow.querySelector('.account-reset-inline').hidden, 'row reset button did not open inline editor');
  resetRow.querySelector('.account-reset-inline input').value = 'new-worker-password-123';
  await resetAccountPassword(resetRow.querySelector('.account-reset-inline button'));
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/reset' && call.body.password === 'new-worker-password-123'), 'password reset request missing');

  // Child controller machine grant + unsynced existing grant preservation/removal + Chinese audit labels
  accountTest.nodes.push({ id: 'd706c4c4~041af781e516', name: 'child-app-01', ip: '10.20.0.8', online: true, services: [], child: { id: 'd706c4c4', name: '华东下级', path: ['华东下级'], group: '核心组', server_online: true } });
  accountTest.users.push({ username: 'yuliang', role: 'operator', all_nodes: false, node_ids: ['offline99~deadbeef0001', 'offline99~deadbeef0001'] });
  await loadAccountUsers();
  openAccountNodeAccess('yuliang');
  assert(document.querySelectorAll('.account-node-choice').length === 4, 'expected 3 catalog nodes plus 1 deduplicated unsynced granted node');
  const childChoice = document.querySelector('.account-node-choice[value="d706c4c4~041af781e516"]');
  const unsyncedChoice = document.querySelector('.account-node-choice[value="offline99~deadbeef0001"]');
  assert(childChoice && childChoice.closest('label').textContent.includes('下级 · 华东下级 · 核心组'), 'child controller machine was not rendered');
  assert(unsyncedChoice && unsyncedChoice.checked && unsyncedChoice.closest('label').textContent.includes('已授权机器（下级暂未同步或已移除）'), 'unsynced granted machine was not rendered as checked');
  childChoice.checked = true;
  await saveAccountNodeAccess();
  const savedYuliang = accountTest.users.find(item => item.username === 'yuliang');
  assert(savedYuliang.node_ids.includes('d706c4c4~041af781e516') && savedYuliang.node_ids.includes('offline99~deadbeef0001'), 'saving child machine dropped unsynced existing machine grant');
  openAccountNodeAccess('yuliang');
  document.querySelector('.account-node-choice[value="offline99~deadbeef0001"]').checked = false;
  await saveAccountNodeAccess();
  assert(savedYuliang.node_ids.join(',') === 'd706c4c4~041af781e516', 'unchecking unsynced machine grant did not remove it');
  assert(auditLabel({ method: 'PUT', path: '/api/users/yuliang/nodes' }) === '修改账号机器权限 yuliang', 'node access audit label');
  assert(auditLabel({ method: 'PUT', path: '/api/users/foo%bar/nodes' }) === '修改账号机器权限 foo%bar', 'malformed percent sequence in audit path must not throw URIError');
  assert(auditLabel({ method: 'POST', path: '/api/users/password' }) === '修改本人密码', 'own password audit label');
  assert(auditLabel({ method: 'DELETE', path: '/api/users/password' }) === 'DELETE /api/users/password', 'DELETE /api/users/password must not be labeled as account deletion');
  assert(auditLabel({ method: 'POST', path: '/api/users' }) === '创建账号' && auditLabel({ method: 'DELETE', path: '/api/users/yuliang' }) === '删除账号 yuliang', 'user create/delete audit labels');
  assert(auditLabel({ method: 'POST', path: '/api/roles' }) === '创建角色' && auditLabel({ method: 'PUT', path: '/api/roles/ops_custom' }) === '修改角色权限 ops_custom' && auditLabel({ method: 'DELETE', path: '/api/roles/ops_custom' }) === '删除角色 ops_custom', 'role audit labels');

  accountTest.users.push({ username: 'manager1', role: 'manager' });
  myRole = 'manager'; myRoleID = 'manager'; myUsername = 'manager1';
  openAccountDrawer(); await loadAccountUsers();
  assert(!document.getElementById('accountAdminArea').hidden, 'manager account area is hidden');
  const adminOption = document.querySelector('#newAccountRole option[value="admin"]');
  assert(!adminOption || adminOption.hidden, 'super admin is still selectable for a new account');
  assert(!document.querySelector('#newAccountRole option[value="manager"]') && !document.querySelector('#newAccountRole option[value="viewer"]'), 'legacy roles are still selectable');
  assert(!document.querySelector('.account-row[data-username="admin"] .account-role-select'), 'manager can edit super admin row');
  assert(!document.querySelector('.account-row[data-username="admin"]'), 'super admin appears in editable account list');
  assert(document.querySelector('.account-row[data-username="worker"] .account-role-select'), 'manager cannot edit ordinary account');
  document.documentElement.setAttribute('data-account-role-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-account-role-test', 'FAIL'); const pre = document.createElement('pre'); pre.id = 'account-role-test-error'; pre.textContent = error.stack; document.body.appendChild(pre); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-account-role-ui-'));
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
    if (!result.stdout.includes('data-account-role-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="account-role-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'account role UI test did not finish');
    }
    console.log('PASS: default password, role explanations, super admin and manager account controls, role edit and password reset');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
