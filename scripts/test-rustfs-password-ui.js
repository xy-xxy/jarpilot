// node scripts/test-rustfs-password-ui.js
// "修改 → 概览 → 重置管理员密码" sets a new RustFS password in the service's
// RUSTFS_SECRET_KEY (moving one given on the command line there), keeps the
// account, restarts RustFS when asked, and shows the password once.
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
window.rf = { calls: [], failRestart: false, specs: {
  store: { name:'store', kind:'rustfs', label:'RustFS', exec:['/agent/apps/store/bin/rustfs','server','--address','0.0.0.0:9000','--console-enable','--console-address','0.0.0.0:9001','/data/store'], workdir:'/agent/apps/store', env:{ RUSTFS_ACCESS_KEY:'JPADMIN', RUSTFS_SECRET_KEY:'OldSecret99' }, restart:{enabled:true} },
  adopted: { name:'adopted', kind:'rustfs', exec:['/usr/bin/rustfs','server','--access-key','cliuser','--secret-key','CliSecret1','/srv/rustfs'], workdir:'/srv', restart:{enabled:true} },
  filekey: { name:'filekey', kind:'rustfs', exec:['/usr/bin/rustfs','server','/srv/data'], env:{ RUSTFS_SECRET_KEY_FILE:'/etc/rustfs/secret' }, workdir:'/srv', restart:{enabled:true} },
  files: { name:'files', kind:'minio', exec:['/agent/apps/files/bin/minio','server','/data'], workdir:'/agent/apps/files', restart:{enabled:true} } } };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  const body = options.body ? JSON.parse(options.body) : undefined, method = options.method || 'GET';
  rf.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin', role_id: 'admin', username: 'admin', all_nodes: 'true' });
  if (url === '/api/nodes') return response([{ id:'n1', name:'Node', os:'linux', arch:'amd64', online:true, file_manage:true,
    services: Object.values(rf.specs).map(s => ({ name:s.name, kind:s.kind, label:s.label, state:s.name === 'store' ? 'running' : 'stopped' })) }]);
  if (url === '/api/server/info') return response({ version:'0.67.1', sysinfo:{}, upgrade:{ supported:false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/operations') return response({ active: [], recent: [], upgrade: { state:'idle' } });
  const m = url.match(/^\\/api\\/nodes\\/n1\\/services\\/([^/?]+)(.*)$/);
  if (m) {
    const name = decodeURIComponent(m[1]), rest = m[2];
    if (rest === '' && method === 'GET') return response({ spec: JSON.parse(JSON.stringify(rf.specs[name])), status: {} });
    if (rest === '' && method === 'PUT') { rf.specs[name] = body; return response({ result:'updated' }); }
    if (rest === '/restart') return rf.failRestart ? response({ error:'端口被占用' }, 502) : response({ result:'restarted' });
    if (rest.startsWith('/files')) return response({ tree:true, path:'', files:[] });
    if (rest.startsWith('/backups')) return response({ backups: [] });
    if (rest.startsWith('/remote-web')) return response({ links: [] });
  }
  return response({});
};
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)},tick=()=>new Promise(resolve=>setTimeout(resolve,0)),el=id=>document.getElementById(id);
  await refresh();await tick();selNode('n1');await tick();
  const open=async name=>{closeDrawers();await openUpdate(name);await tick();setUpdTab('overview');};
  const puts=name=>rf.calls.filter(c=>c.method==='PUT'&&c.url.endsWith('/services/'+name));
  const restarts=name=>rf.calls.filter(c=>c.url.endsWith('/services/'+name+'/restart'));

  // A deployed RustFS, running: the account stays, the password goes into RUSTFS_SECRET_KEY, RustFS restarts.
  await open('store');
  assert(el('rfsAdmin'),'no password section for RustFS');
  await rustfsPasswordForm();
  assert(el('rfsAdmin').textContent.includes('JPADMIN')&&el('rfs_restart').checked,'account or restart choice wrong: '+el('rfsAdmin').textContent);
  el('rfs_pw').value='short';await saveRustfsPassword();
  assert(puts('store').length===0&&el('toast').textContent.includes('12–128'),'short password accepted');
  for(const value of ['elevenchars','x'.repeat(129)]){el('rfs_pw').value=value;await saveRustfsPassword();}
  assert(puts('store').length===0,'password of 11 or 129 characters accepted');
  rustfsGeneratePassword();assert(/^[A-Za-z0-9]{24}$/.test(el('rfs_pw').value),'generated password: '+el('rfs_pw').value);
  el('rfs_pw').value='NewSecret-2026!';await saveRustfsPassword();
  const saved=puts('store')[0].body;
  assert(saved.env.RUSTFS_SECRET_KEY==='NewSecret-2026!'&&saved.env.RUSTFS_ACCESS_KEY==='JPADMIN','saved spec: '+JSON.stringify(saved));
  assert(JSON.stringify(saved.exec)===JSON.stringify(['/agent/apps/store/bin/rustfs','server','--address','0.0.0.0:9000','--console-enable','--console-address','0.0.0.0:9001','/data/store']),'command changed: '+JSON.stringify(saved.exec));
  assert(restarts('store').length===1,'not restarted');
  assert(el('rfs_new_pw').textContent==='NewSecret-2026!'&&el('rfsAdmin').textContent.includes('已重启'),'result: '+el('rfsAdmin').textContent);
  rustfsPasswordCancel();assert(!el('rfs_new_pw')&&el('rfsAdmin').textContent.includes('重置管理员密码'),'password still shown after 完成');

  // Taken over with the password on the command line, stopped: the option is moved into the environment, no restart.
  await open('adopted');await rustfsPasswordForm();
  assert(el('rfsAdmin').textContent.includes('cliuser')&&!el('rfs_restart').checked,'adopted: account or restart choice wrong');
  el('rfs_pw').value='Moved-Secret-9';await saveRustfsPassword();
  const moved=puts('adopted')[0].body;
  assert(!moved.exec.includes('--secret-key')&&!moved.exec.includes('CliSecret1')&&moved.exec.includes('--access-key')&&moved.env.RUSTFS_SECRET_KEY==='Moved-Secret-9','adopted spec: '+JSON.stringify(moved));
  assert(restarts('adopted').length===0&&el('rfsAdmin').textContent.includes('重启 RustFS 后生效'),'stopped RustFS restarted');

  // The password comes from a file: refused, nothing saved.
  await open('filekey');await rustfsPasswordForm();el('rfs_pw').value='FileSecret-77';await saveRustfsPassword();
  assert(puts('filekey').length===0&&el('toast').textContent.includes('/etc/rustfs/secret'),'file password: '+el('toast').textContent);

  // A failed restart is said; the password is saved.
  rf.failRestart=true;await open('store');await rustfsPasswordForm();el('rfs_pw').value='Again-Secret-88';await saveRustfsPassword();
  assert(rf.specs.store.env.RUSTFS_SECRET_KEY==='Again-Secret-88'&&el('rfsAdmin').textContent.includes('重启失败：端口被占用'),'restart failure: '+el('rfsAdmin').textContent);
  rf.failRestart=false;

  // MinIO has no such section; without editing services there is none; without restarting, the choice is off.
  await open('files');assert(!el('rfsAdmin'),'MinIO offered a RustFS password reset');
  myRole='viewer';myRoleID='v';myRoleActions=new Set(['service.control']);myRoleMenus=new Set(['services','files']);
  await open('store');assert(!el('rfsAdmin'),'reset offered without editing services');
  myRoleActions=new Set(['service.edit']);
  await open('store');await rustfsPasswordForm();
  assert(el('rfs_restart').disabled&&!el('rfs_restart').checked,'restart offered without the operation');
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  document.documentElement.dataset.rustfsPasswordTest='PASS';
})().catch(error=>{document.documentElement.dataset.rustfsPasswordTest='FAIL';const p=document.createElement('pre');p.id='rustfs-password-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-rustfs-password-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=10000', '--dump-dom', 'file://' + page], { timeout: 30000, maxBuffer: 12 << 20 }, (error, stdout, stderr) => {
  try {
    if (error || !stdout.includes('data-rustfs-password-test="PASS"')) throw Error((stdout.match(/<pre id="rustfs-password-error">([\s\S]*?)<\/pre>/) || [])[1] || error?.message || stderr || 'RustFS password test did not finish');
    console.log('PASS: RustFS password reset: environment, moved command-line password, file password refused, restart choice and failure, MinIO and roles');
  } catch (failure) { console.error(failure.message); process.exitCode = 1; }
  finally { fs.rmSync(dir, { recursive: true, force: true }); }
});
