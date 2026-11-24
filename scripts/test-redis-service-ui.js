// node scripts/test-redis-service-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
const fs = require('fs'), os = require('os'), path = require('path');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const redisConf = 'bind 127.0.0.1\\nport 6379\\ndaemonize no\\ndir "/agent/cache/cache-main"\\nappendonly yes\\n# 注释保留\\nrequirepass OldSecret99\\n';
window.rt = { calls: [], confirms: [], confirmAnswer: true, files: {}, failPut: false, denyRead: false, specs: {
  'cache-main': { name:'cache-main', kind:'redis', label:'Redis', exec:['/agent/apps/cache-main/bin/redis','/agent/apps/cache-main/redis.conf'], workdir:'/agent/apps/cache-main', auto_start:true, restart:{enabled:true,max_retries:10,backoff_seconds:5}, health_check:{type:'tcp',target:'127.0.0.1:6379',startup_grace_seconds:20} },
  cdm: { name:'cdm', kind:'redis', label:'达梦新云 CDM', exec:['/agent/apps/cdm/cdm/bin/cdm_server','/agent/apps/cdm/cdm_server.ini'], workdir:'/agent/apps/cdm', restart:{enabled:true} },
  adopted: { name:'adopted', kind:'redis', exec:['/usr/bin/redis-server','/etc/redis.conf','--port','7000','--requirepass','CmdSecret1'], workdir:'/var/lib/redis', restart:{enabled:true} },
  plain: { name:'plain', kind:'redis', exec:['/usr/bin/redis-server'], workdir:'/var/lib/redis', restart:{enabled:true} },
  app: { name:'app', jar:'/agent/apps/app/app.jar', restart:{enabled:true} },
  files: { name:'files', kind:'minio', exec:['/agent/apps/files/bin/minio','server','/data'], workdir:'/agent/apps/files', restart:{enabled:true} } } };
rt.files = { 'cache-main|redis.conf': redisConf, 'cdm|cdm_server.ini': 'bind 0.0.0.0\\r\\nport 6380\\r\\nappendonly no\\r\\n', 'adopted|/etc/redis.conf': 'bind 0.0.0.0\\nport 6379\\nrequirepass FileSecret1\\n' };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { rt.confirms.push(text); return rt.confirmAnswer; };
window.fetch = async (url, options = {}) => {
  const body = options.body ? JSON.parse(options.body) : undefined, method = options.method || 'GET';
  rt.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return response([{ id:'n1', name:'Node', ip:'192.0.2.11', os:'linux', arch:'arm64', data_dir:'/agent', online:true, file_manage:true, start_dependencies:true,
    services: Object.values(rt.specs).map(s => ({ name:s.name, kind:s.kind, label:s.label, state:s.name === 'cdm' ? 'backoff' : 'running', last_error:s.name === 'cdm' ? '启动失败: permission denied' : '', pid:s.name === 'cdm' ? 0 : 100, uptime_sec:60, mem_rss:5242880, restarts:0, web_dirs:[] })) }]);
  if (url === '/api/server/info') return response({ version:'0.64.0', sysinfo:{}, upgrade:{ supported:false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/operations') return response({ active: [], recent: [], upgrade: { state:'idle' } });
  const m = url.match(/^\\/api\\/nodes\\/n1\\/services\\/([^/?]+)(.*)$/);
  if (m) {
    const name = decodeURIComponent(m[1]), rest = m[2];
    if (rest === '' && method === 'GET') return response({ spec: JSON.parse(JSON.stringify(rt.specs[name])), status: {} });
    if (rest === '' && method === 'PUT') { if (rt.failPut) return response({ error:'Agent 忙' }, 502); rt.specs[name] = body; return response({ result:'updated' }); }
    if (rest.startsWith('/files/read')) { if (rt.denyRead) return response({ error:'无权限' }, 403); const c = rt.files[name + '|' + body.path]; return c === undefined ? response({ error:'文件不存在' }, 502) : response({ path:body.path, content:c }); }
    if (rest.startsWith('/files/write')) { rt.files[name + '|' + body.path] = body.content; return response({ result:'ok', backed_up:true }); }
    if (rest.startsWith('/files')) return response({ tree:true, path:'', files:[{ name:'bin', is_dir:true }, { name:'redis.conf', size:10, editable:true, is_regular:true }] });
    if (rest === '/restart') return response({ result:'restarted' });
    if (rest.startsWith('/backups')) return response({ backups: [] });
    if (rest.startsWith('/remote-web')) return response({ links: [] });
  }
  if (url.endsWith('/nginx')) return response({ configured:true, config:{ type:'nginx' } });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  return response({});
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const tick = (n = 6) => new Promise(resolve => { let i = 0; const step = () => ++i >= n ? resolve() : setTimeout(step, 0); step(); });
  const el = id => document.getElementById(id), body = () => el('updBody').textContent;
  const reads = () => rt.calls.filter(c => c.url.endsWith('/files/read')).length, writes = () => rt.calls.filter(c => c.url.endsWith('/files/write')).length;
  const set = (id, value) => { el(id).value = value; };
  const open = async name => { closeDrawers(); await openUpdate(name); await tick(); };
  await refresh(); await tick(); selNode('n1'); await tick();

  await open('cache-main');
  assert(body().includes('产品Redis') && body().includes('127.0.0.1:6379') && body().includes('仅本机可连接') && body().includes('AOF 开启（everysec）') && body().includes('/agent/cache/cache-main'), 'Redis summary is incomplete: ' + body());
  assert(body().includes('访问密码已设置') && !el('updBody').innerHTML.includes('OldSecret99'), 'password state is wrong or the password is displayed');
  for (const other of ['前端', '反向代理', 'JVM', 'JDK', 'jar', 'Nacos']) assert(!body().includes(other), 'Redis page still shows ' + other);
  assert([...document.querySelectorAll('#updTabs button')].map(b => b.textContent).join() === '概览,文件' && el('serviceFileTreeBody').textContent.includes('redis.conf'), 'program file tree is missing');
  const readsAfterOpen = reads(); assert(readsAfterOpen === 1, 'configuration was read ' + readsAfterOpen + ' times on open');
  await loadUpdData(); await loadUpdData(); await tick();
  assert(reads() === 1, 'timed refresh re-read the audited configuration file');
  await reloadUpdDrawer(); assert(reads() === 2, 'manual refresh did not read the file');

  assert(el('updReleaseBtn').hidden, 'JAR release history is offered for Redis');
  await editSpec(); await tick();
  for (const id of ['r_bind','r_port','r_pass','r_maxmemory','r_policy','r_aof','r_fsync','r_save','r_maxclients','r_timeout','e_label','e_check','e_auto','e_restart','e_retries','e_depends','e_daily','e_workdir']) assert(el(id), 'missing field ' + id);
  assert(!el('e_jar') && !el('e_jvm') && !el('e_java') && !el('e_web') && !body().includes('Nacos') && !body().includes('JDK'), 'Redis editor shows Java fields');
  assert(el('r_port').value === '6379' && el('r_aof').value === 'yes' && el('r_pass').value === '' && el('r_policy').value === '', 'loaded values are wrong');
  await saveSpec(); await tick();
  assert(writes() === 0 && rt.files['cache-main|redis.conf'] === redisConf, 'saving without changes rewrote the file');
  assert(rt.calls.some(c => c.method === 'PUT') && body().includes('产品Redis'), 'supervision settings were not saved');

  await editSpec();
  for (const [id, value, hint] of [['r_port','70000','端口'],['r_bind','not a host','监听地址'],['r_pass','short','密码'],['r_pass','has space 1','密码'],['r_maxmemory','lots','内存'],['r_save','every minute','RDB'],['r_timeout','-1','空闲']]) {
    const old = el(id).value, puts = rt.calls.filter(c => c.method === 'PUT').length; set(id, value); await saveSpec(); await tick();
    assert(writes() === 0 && rt.calls.filter(c => c.method === 'PUT').length === puts && el('toast').textContent.includes(hint), 'invalid ' + id + ' was accepted: ' + el('toast').textContent); set(id, old);
  }
  set('r_port', '6390'); set('r_pass', 'NewSecret_88'); set('r_maxmemory', '512mb'); set('r_policy', 'allkeys-lru'); set('r_save', '3600 1; 60 1000'); set('e_label', '主缓存');
  await saveSpec(true); await tick(12);
  const saved = rt.files['cache-main|redis.conf'];
  assert(saved === 'bind 127.0.0.1\\nport 6390\\ndaemonize no\\ndir "/agent/cache/cache-main"\\nappendonly yes\\n# 注释保留\\nrequirepass NewSecret_88\\nmaxmemory 512mb\\nmaxmemory-policy allkeys-lru\\nsave 3600 1\\nsave 60 1000\\n', 'file was rewritten incorrectly: ' + saved);
  const spec = rt.specs['cache-main'];
  assert(spec.label === '主缓存' && spec.health_check.target === '127.0.0.1:6390' && spec.workdir === '/agent/apps/cache-main' && spec.exec.length === 2 && spec.kind === 'redis', 'service definition is wrong: ' + JSON.stringify(spec));
  assert(rt.calls.at(-1) && rt.calls.some(c => c.url.endsWith('/cache-main/restart')), 'save and restart did not restart');
  const order = rt.calls.map(c => c.url.endsWith('/files/write') ? 'write' : c.method === 'PUT' && c.body.label === '主缓存' ? 'put' : c.url.endsWith('/restart') ? 'restart' : '').filter(Boolean);
  assert(order.join() === 'write,put,restart', 'steps ran out of order: ' + order);
  assert(body().includes('127.0.0.1:6390') && body().includes('512mb') && !el('updBody').innerHTML.includes('NewSecret_88'), 'page shows stale values or the new password');

  // A manually chosen health check is kept; a file changed meanwhile is not overwritten.
  await editSpec(); set('r_port', '6391'); set('e_check', '127.0.0.1:9999'); await saveSpec(); await tick();
  assert(rt.specs['cache-main'].health_check.target === '127.0.0.1:9999', 'explicit health check was replaced');
  await editSpec(); rt.files['cache-main|redis.conf'] += 'timeout 5\\n'; const before = writes(); set('r_port', '6392'); await saveSpec(); await tick();
  assert(writes() === before && el('toast').textContent.includes('被改过') && editingSpec && !document.querySelector('#updBody .redis-save').disabled, 'concurrent change was overwritten');
  editingSpec = false; await reloadUpdDrawer();
  await editSpec(); rt.failPut = true; set('r_timeout', '9'); await saveSpec(); await tick();
  assert(el('toast').textContent.includes('配置文件已保存，但运行设置保存失败') && editingSpec, 'partial failure was not reported'); rt.failPut = false;
  const writesNow = writes(); await saveSpec(); await tick();
  assert(writes() === writesNow && !editingSpec, 'retry after a partial failure rewrote the file');

  // CDM: own name, start failure visible, AOF and remote-without-password are confirmed.
  await open('cdm');
  assert(body().includes('产品达梦新云 CDM') && body().includes('permission denied') && body().includes('192.0.2.11:6380') && body().includes('未设置，建议设置密码'), 'CDM page is incomplete: ' + body());
  await editSpec(); set('r_aof', 'yes'); rt.confirmAnswer = false; rt.confirms = []; let count = writes(); await saveSpec(); await tick();
  assert(rt.confirms.some(text => text.includes('CONFIG SET appendonly yes')) && writes() === count, 'switching AOF on was not guarded');
  set('r_aof', 'no'); set('r_port', '6381'); rt.confirms = []; await saveSpec(); await tick();
  assert(rt.confirms.some(text => text.includes('没有访问密码')) && writes() === count, 'open port without a password was not confirmed');
  rt.confirmAnswer = true; await saveSpec(); await tick();
  assert(rt.files['cdm|cdm_server.ini'] === 'bind 0.0.0.0\\r\\nport 6381\\r\\nappendonly no\\r\\n', 'CDM file or its line endings changed: ' + JSON.stringify(rt.files['cdm|cdm_server.ini']));

  // Adopted Redis: file outside the work directory, command-line overrides, masked secrets.
  await open('adopted');
  assert(body().includes('/etc/redis.conf') && body().includes(':7000') && !el('updBody').innerHTML.includes('CmdSecret1') && body().includes('--requirepass ******'), 'adopted Redis page is wrong: ' + body());
  await editSpec();
  assert(el('r_port').disabled && el('r_pass').disabled && !el('r_bind').disabled && body().includes('--port 指定') && !el('updBody').innerHTML.includes('CmdSecret1'), 'command-line overrides can be edited or leak');
  set('r_maxclients', '50'); await saveSpec(); await tick();
  assert(rt.files['adopted|/etc/redis.conf'].endsWith('maxclients 50\\n') && rt.files['adopted|/etc/redis.conf'].includes('port 6379'), 'adopted file was not updated');
  await open('plain'); assert(body().includes('无，参数由启动命令指定'), 'Redis without a file is unclear');
  await editSpec(); assert(!el('r_port') && el('e_label') && body().includes('没有配置文件'), 'Redis without a file shows parameters');
  set('e_label', '无配置'); await saveSpec(); await tick(); assert(rt.specs.plain.label === '无配置', 'supervision settings without a file were not saved');

  rt.denyRead = true; await open('cache-main');
  assert(body().includes('读取配置文件失败') && body().includes('未读取到') && !body().includes('密码未设置'), 'unreadable file is presented as settings');
  await editSpec(); assert(!el('r_port') && el('e_label'), 'unreadable file can be edited'); rt.denyRead = false;
  // Switching services while editing must not save into the other one.
  await open('cache-main'); await editSpec(); set('r_port', '7777'); const stale = redisEdit; await open('cdm'); redisEdit = stale; specCache = rt.specs['cache-main']; editingSpec = true;
  count = writes(); await saveRedisSpec(false); assert(writes() === count, 'a stale editor saved after the target changed'); editingSpec = false;
  await open('files'); assert(el('updReleaseBtn').hidden, 'JAR release history is offered for MinIO');
  assert(body().includes('由 Agent 直接监管前台进程') && !body().includes('产品Redis'), 'MinIO page changed');
  await editSpec(); assert(el('e_workdir') && el('e_check') && !el('r_port'), 'MinIO editor changed');
  editingSpec = false; await open('app'); assert(!el('updReleaseBtn').hidden, 'release history button stayed hidden');
  document.title = 'PASS'; document.body.innerHTML = '<pre id="result">PASS</pre>';
})().catch(error => { document.title = 'FAIL'; document.body.innerHTML = '<pre id="result"></pre>'; document.getElementById('result').textContent = 'FAIL ' + (error && error.stack || error); });
</script>`;

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-redis-ui-'));
const file = path.join(dir, 'index.html');
fs.writeFileSync(file, html.replace('<head>', '<head>' + setup).replace('</body>', run + '</body>'));
const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=20000', '--dump-dom', 'file://' + file], { stdio: ['ignore', 'pipe', 'ignore'] });
let out = '';
const timer = setTimeout(() => child.kill('SIGKILL'), 60000);
child.stdout.on('data', data => { out += data; });
child.on('exit', () => {
  clearTimeout(timer); fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
  const result = (out.match(/<pre id="result">([\s\S]*?)<\/pre>/) || [])[1];
  if (result === 'PASS') console.log('PASS: Redis service page and configuration editor.');
  else { console.error(result || 'no result\n' + out.slice(-1500)); process.exit(1); }
});
