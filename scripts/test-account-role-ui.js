// Run: node scripts/test-account-role-ui.js
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');

const setup = `<script>
window.accountTest = { users: [{ username: 'admin', role: 'admin', all_nodes: true }, { username: 'worker', role: 'operator', all_nodes: false, node_ids: [] }], calls: [], confirmations: [] };
const response = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
window.confirm = text => { accountTest.confirmations.push(text); return true; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = typeof options.body === 'string' ? JSON.parse(options.body) : null;
  accountTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return response([{id:'n1',name:'Agent one',online:true,services:[]},{id:'n2',name:'Agent two',online:false,services:[]}]);
  if (url === '/api/server/info') return response({ version: '0.42.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/users' && method === 'GET') return response({ users: accountTest.users });
  if (url === '/api/users' && method === 'POST') { accountTest.users.push({ username: body.username, role: body.role }); return response({ result: 'created' }); }
  if (url === '/api/users/worker/role' && method === 'POST') { accountTest.users[1].role = body.role; return response({ result: 'changed' }); }
  if (url === '/api/users/worker/nodes' && method === 'PUT') { accountTest.users[1].all_nodes = body.all_nodes; accountTest.users[1].node_ids = body.node_ids; return response({ result: 'ok' }); }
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
  assert(document.getElementById('newAccountPassword').value === '123456789', 'new account default password missing');
  openAccountNodeAccess('worker');
  assert(!document.getElementById('accountNodeAccess').hidden && document.querySelectorAll('.account-node-choice').length === 2, 'machine access editor did not list both nodes');
  document.querySelector('.account-node-choice[value="n1"]').checked = true;
  await saveAccountNodeAccess();
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/nodes' && call.body.all_nodes === false && call.body.node_ids.join(',') === 'n1'), 'per-account machine scope was not saved');
  document.getElementById('newAccountName').value = 'starter';
  await createAccount();
  assert(accountTest.calls.some(call => call.url === '/api/users' && call.method === 'POST' && call.body.username === 'starter' && call.body.password === '123456789'), 'default password was not submitted for new account');
  assert(document.getElementById('newAccountPassword').value === '123456789', 'form reset lost default password');
  const select = document.getElementById('newAccountRole'), hint = document.getElementById('accountRoleHint');
  for (const [role, phrase] of [['developer', '数据库数据'], ['operator', '添加机器'], ['manager', 'Agent 升级'], ['admin', '控制端升级']]) {
    select.value = role; select.dispatchEvent(new Event('change', { bubbles: true }));
    assert(hint.textContent.includes(phrase), role + ' permission explanation missing');
  }
  const row = document.querySelector('.account-row[data-username="worker"]');
  row.querySelector('.account-role-select').value = 'manager';
  await saveAccountRole(row.querySelector('button'));
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/role' && call.body.role === 'manager'), 'role change request missing');
  assert(document.querySelector('.account-row[data-username="worker"]').dataset.role === 'manager', 'new role not displayed');
  assert(accountTest.confirmations[0].includes('登录会失效'), 'role change did not explain session revocation');
  focusResetAccount(document.querySelector('.account-row[data-username="worker"] button:nth-of-type(2)'));
  assert(document.getElementById('resetAccountName').value === 'worker', 'row reset button did not select user');
  document.getElementById('resetAccountPassword').value = 'new-worker-password-123';
  await resetAccountPassword();
  assert(accountTest.calls.some(call => call.url === '/api/users/worker/reset' && call.body.password === 'new-worker-password-123'), 'password reset request missing');
  accountTest.users.push({ username: 'manager1', role: 'manager' });
  myRole = 'manager'; myUsername = 'manager1';
  openAccountDrawer(); await loadAccountUsers();
  assert(!document.getElementById('accountAdminArea').hidden, 'manager account area is hidden');
  assert(document.querySelector('#newAccountRole option[value="admin"]').hidden, 'manager can choose super admin for new account');
  assert(!document.querySelector('.account-row[data-username="admin"] .account-role-select'), 'manager can edit super admin row');
  assert(![...document.getElementById('resetAccountName').options].some(option => option.value === 'admin'), 'manager can reset super admin password');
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
