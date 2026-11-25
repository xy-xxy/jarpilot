// node scripts/test-service-drawer-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.drawerTest = { calls: [], creates: [], tomcats: [], uploads: [], copied: [], nodes: [
  { id: 'n1', name: 'First node', os: 'windows', arch: 'amd64', data_dir: 'D:/agent', online: true, services: [], existing_services: true, managed_processes: true, start_dependencies: true, safe_deploy: true, jar_preflight: true, nacos_install: true, nacos_manage: true, binary_service_install: true },
  { id: 'n2', name: 'Second node', os: 'linux', arch: 'amd64', data_dir: '/agent', online: true, services: [], existing_services: true, managed_processes: true, safe_deploy: true, jar_preflight: true, nacos_install: true, nacos_manage: true, binary_service_install: true }
] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = () => true;
Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async value=>drawerTest.copied.push(value)}});
window.fetch = async (url, options = {}) => {
  const body = options.body ? JSON.parse(options.body) : undefined;
  const request = { url, method: options.method || 'GET', body };
  drawerTest.calls.push(request);
  if (url === '/api/me') return response({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return response(drawerTest.nodes);
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/operations') return response({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url.endsWith('/existing-service/processes')) return response([{ pid: 111, name: 'java.exe', kind: 'java', jar: 'D:/apps/live.jar' }, { pid: 222, name: 'python.exe' }, { pid: 333, name: 'redis-server.exe', kind: 'redis' }, { pid: 444, name: 'minio.exe', kind: 'minio' }, { pid: 555, name: 'rustfs.exe', kind: 'rustfs' }, { pid: 666, name: 'java.exe', kind: 'nacos', jar: 'D:/nacos/target/nacos-server.jar' }]);
  if (url.endsWith('/existing-service/inspect')) {
    if (body.pid === 333) return response({ pid: 333, identity: 'process-333', kind: 'redis', executable: 'D:/redis/redis-server.exe', workdir: 'D:/redis', jar: '', java_home: '', jvm_opts: [], args: [], args_recovered: false });
    if (body.pid === 444 || body.pid === 555) { const kind = body.pid === 444 ? 'minio' : 'rustfs'; return response({ pid: body.pid, identity: 'process-' + body.pid, kind, executable: 'D:/' + kind + '/' + kind + '.exe', workdir: 'D:/' + kind, jar: '', java_home: '', jvm_opts: [], args: ['server', '--console-address', '127.0.0.1:9001', 'D:/data/' + kind] }); }
    if (body.pid === 666) return response({ pid: 666, identity: 'process-666', kind: 'nacos', jar: 'D:/nacos/target/nacos-server.jar', workdir: 'D:/nacos', nacos_home: 'D:/nacos', nacos_major: 3, nacos_port: 8848, java_home: 'D:/jdk17', jvm_opts: ['-Xmx512m'], args: ['nacos.nacos'] });
    return response({ pid: body.pid, identity: 'process-111', kind: 'java', jar: 'D:/apps/live.jar', workdir: '', java_home: 'D:/jdk', jvm_opts: ['-Xmx512m'], args: ['--spring.profiles.active=prod'] });
  }
  if (url.endsWith('/services/registry/nacos') && request.method === 'POST') return response({ result: 'ok', username: 'nacos' });
  if (url.endsWith('/terminal') && request.method === 'POST') return response({ output: '<scr' + 'ipt>alert(1)</scr' + 'ipt>', exit_code: 0, duration_ms: 12 });
  if (request.method === 'POST' && url.endsWith('/existing-service')) return response({ result: 'created', adopted: true });
  if (url.endsWith('/jar-preflight')) return response({ checked: true, compatible: true, required_java: 17, selected_java: 17 });
  if (request.method === 'POST' && url.endsWith('/services')) return new Promise(resolve => drawerTest.creates.push({ ...request, resolve }));
  if (request.method === 'POST' && url.endsWith('/tomcat')) return new Promise(resolve => drawerTest.tomcats.push({ ...request, resolve }));
  if (request.method === 'POST' && url.endsWith('/start')) return response({ result: 'started' });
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
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const tick = () => new Promise(resolve => setTimeout(resolve, 0));
  const el = id => document.getElementById(id);
  const opened = mode => el('serviceDrawer').classList.contains('open') && serviceDrawerMode === mode;
  const openAdd = () => { el('existingServiceBtn').click(); el('serviceTabAdd').click(); };
  const fileList = (id, name, contents) => { const transfer = new DataTransfer(); transfer.items.add(new File([contents], name)); el(id).files = transfer.files; el(id).dispatchEvent(new Event('change')); };
  uploadWithProgress = async (url, data) => new Promise((resolve, reject) => drawerTest.uploads.push({ url, data, resolve, reject }));
  await refresh(); await tick();
  selNode('n1'); await tick();
  openAdd();
  await tick();
  assert([...el('serviceDrawer').querySelectorAll('button')].some(button => button.textContent.trim() === '关闭' && button.dataset.icon === '×') && [...el('serviceDrawer').querySelectorAll('button')].some(button => button.textContent.trim() === '添加并启动' && button.dataset.icon === '＋'), 'drawer action buttons were not given consistent icons');
  assert(el('serviceDrawerTabs').querySelectorAll('.kind-group').length === 2 && [...el('serviceDrawerTabs').querySelectorAll('button b')].map(b => b.textContent).join() === 'JAR 服务,Nacos,缓存服务,文件服务,容器,Tomcat,JAR 或进程,中间件', 'service kinds are not grouped');
  assert(opened('add'), 'new service entry did not open drawer');
  assert(el('serviceDrawerTitle').textContent.includes('First node'), 'drawer target is not visible');
  assert(!el('main').querySelector('#addWrap, #existingWrap, #tcWrap, #nacosWrap'), 'inline creation forms remain in main');
  for (const id of ['addWrap', 'existingWrap', 'tcWrap', 'nacosWrap']) assert(document.querySelectorAll('#' + id).length === 1, 'duplicate form container: ' + id);
  el('f_name').value = 'jar-service';
  el('f_depends').value = 'database, cache';
  el('f_jar').value = '';
  fileList('f_file', 'service.jar', 'jar'); fileList('f_cfgs', 'app.yml', 'key: value');
  const nameField = el('f_name'), jarField = el('f_file'), configField = el('f_cfgs');
  nameField.focus(); nameField.setSelectionRange(1, 5);
  await refresh(); await tick();
  assert(el('f_name') === nameField && document.activeElement === nameField && nameField.selectionStart === 1, 'refresh replaced creation input/focus');
  closeDrawers(); openAdd();
  assert(el('f_file') === jarField && el('f_cfgs') === configField && jarField.files[0].name === 'service.jar' && configField.files[0].name === 'app.yml', 'close/reopen lost file selections');
  el('serviceTabTomcat').click();
  assert(opened('tomcat') && el('addWrap').hidden && !el('tcWrap').hidden, 'Tomcat tab did not switch drawer content');
  el('tc_name').value = 'remember-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tcField = el('tc_name');
  el('serviceTabAdd').click(); el('serviceTabTomcat').click();
  assert(el('tc_name') === tcField && tcField.value === 'remember-tomcat', 'tab switch lost Tomcat draft');
  el('serviceTabAdd').click();

  // Every stage after asynchronous creation must stay on the opening node.
  const creating = addSvc(true);
  assert(drawerTest.creates.length === 1 && el('addFields').disabled, 'creation did not become busy');
  await addSvc(true);
  assert(drawerTest.creates.length === 1, 'duplicate creation was submitted');
  const create = drawerTest.creates.shift();
  assert(JSON.stringify(create.body.depends_on) === JSON.stringify(['database', 'cache']), 'new-service dependencies were not submitted');
  assert(JSON.stringify(create.body.jvm_opts) === JSON.stringify(['-Dfile.encoding=UTF-8','-Xms256m','-Xmx512m']), 'new JAR service did not submit the default JVM options');
  assert(create.body.jar.replace(/\\\\/g, '/') === 'D:/agent/apps/jar-service/jar-service.jar', 'Windows default JAR path does not isolate the service: ' + create.body.jar);
  selNode('n2'); await tick();
  assert(!el('serviceDrawer').classList.contains('open') && !el('f_name'), 'node switch retained the old creation target');
  openAdd(); el('f_name').value = 'second-node-draft'; el('f_jar').value = '/apps/second.jar';
  const secondDraft = el('f_name');
  create.resolve(response({ result: 'created' })); await tick();
  const configUpload = drawerTest.uploads.shift();
  assert(configUpload && configUpload.url === '/api/nodes/n1/services/jar-service/file', 'config upload changed node after navigation');
  assert(configUpload.data.get('file').name === 'app.yml', 'captured config file was lost');
  configUpload.resolve({ result: 'uploaded' }); await tick();
  const jarUpload = drawerTest.uploads.shift();
  assert(jarUpload && jarUpload.url === '/api/nodes/n1/services/jar-service/jar?restart=1', 'JAR deploy/start changed node after navigation');
  assert(jarUpload.data.get('file').name === 'service.jar', 'captured JAR file was lost');
  jarUpload.resolve({ result: 'uploaded' }); await creating; await tick();
  assert(opened('add') && el('f_name') === secondDraft && secondDraft.value === 'second-node-draft', 'old creation completion closed or cleared the current node draft');

  el('f_name').value = 'linux-app'; el('f_jar').value = ''; fileList('f_file', 'linux-app.jar', 'jar');
  const linuxCreating = addSvc(false), linuxCreate = drawerTest.creates.shift();
  assert(linuxCreate && linuxCreate.body.jar === '/agent/apps/linux-app/linux-app.jar', 'Linux default JAR path does not isolate the service');
  linuxCreate.resolve(response({ result: 'created' })); await tick();
  const linuxUpload = drawerTest.uploads.shift();
  assert(linuxUpload && linuxUpload.url === '/api/nodes/n2/services/linux-app/jar?restart=0', 'Linux JAR upload target changed');
  linuxUpload.resolve({ result: 'uploaded' }); await linuxCreating; await tick();

  // Returning to a node during an operation creates a disabled form that must unlock.
  selNode('n1'); await tick(); toggleTomcat(true);
  el('tc_name').value = 'busy-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tomcatFailure = addTomcat(false), originalTomcat = el('tomcatFields');
  const failedTomcat = drawerTest.tomcats.shift();
  assert(failedTomcat && originalTomcat.disabled, 'Tomcat save is not busy');
  selNode('n2'); await tick(); selNode('n1'); await tick(); toggleTomcat(true);
  const replacementTomcat = el('tomcatFields');
  assert(replacementTomcat !== originalTomcat && replacementTomcat.disabled, 'returning node did not reflect in-flight Tomcat operation');
  el('tc_name').value = 'retry-draft';
  failedTomcat.resolve(response({ error: 'test creation failure' }, 400)); await tomcatFailure;
  assert(!replacementTomcat.disabled && el('tc_name').value === 'retry-draft', 'detached Tomcat completion left current form disabled or cleared');

  el('tc_name').value = 'bound-tomcat'; el('tc_home').value = 'D:/tomcat';
  const tomcatSuccess = addTomcat(true), tomcatRequest = drawerTest.tomcats.shift();
  selNode('n2'); await tick(); toggleTomcat(true); el('tc_name').value = 'new-target-tomcat';
  tomcatRequest.resolve(response({ result: 'created' })); await tomcatSuccess; await tick();
  assert(drawerTest.calls.some(call => call.url === '/api/nodes/n1/services/bound-tomcat/start'), 'Tomcat post-create start lost its captured node');
  assert(!drawerTest.calls.some(call => call.url === '/api/nodes/n2/services/bound-tomcat/start'), 'Tomcat start reached current rather than original node');
  assert(opened('tomcat') && el('tc_name').value === 'new-target-tomcat', 'old Tomcat success cleared a different node form');

  selNode('n1'); await tick(); openAdd(); el('f_name').value = 'failing-jar'; el('f_jar').value = 'D:/apps/failing.jar';
  const failing = addSvc(false);
  await tick();
  const failRequest = drawerTest.creates.shift();
  assert(failRequest, 'JAR preflight did not reach service creation');
  selNode('n2'); await tick(); openAdd(); el('f_name').value = 'keep-after-error';
  failRequest.resolve(response({ error: 'test node failure' }, 400)); await failing;
  assert(opened('add') && el('f_name').value === 'keep-after-error' && !el('addFields').disabled, 'old creation error changed current node form');

  document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
  assert(!el('serviceDrawer').classList.contains('open'), 'Escape did not close creation drawer');
  openAdd(); openDrawer('jdkDrawer');
  assert(document.querySelectorAll('.drawer.open').length === 1 && el('jdkDrawer').classList.contains('open'), 'creation drawer overlaps another drawer');
  openAdd(); goHome();
  assert(!el('serviceDrawer').classList.contains('open'), 'home navigation left creation drawer active');
  selNode('n1'); await tick(); toggleExistingService(true);
  el('ex_mode').value = 'process'; existingModeChanged(); await tick();
  assert(el('ex_processes').options.length === 6 && el('ex_processes').options[1].value === '111' && el('ex_processes').options[1].textContent.includes('live.jar') && ![...el('ex_processes').options].some(option => option.value === '222'), 'process picker missed supported products or included an unrelated process');
  el('ex_processes').value = '111'; el('ex_processes').dispatchEvent(new Event('change')); await tick();
  assert(el('ex_pid').value === '111' && el('ex_jar').value === 'D:/apps/live.jar' && el('ex_name').value === 'live' && el('ex_workdir').value === 'D:/apps' && existingDraft('n1').inspected?.pid === 111, 'selecting Java PID did not fill JAR-derived defaults');
  el('ex_processes').value = '333'; el('ex_processes').dispatchEvent(new Event('change')); await tick();
  assert(el('ex_pid').value === '333' && el('ex_jar').value === 'D:/redis/redis-server.exe' && existingDraft('n1').inspected?.kind === 'redis' && el('ex_java_wrap').hidden && el('ex_args').value === '' && el('ex_note').textContent.includes('无法可靠还原'), 'rewritten Redis PID was treated as a config path');
  const priorRedisSaves = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').length;
  await saveExistingService();
  assert(drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').length === priorRedisSaves && el('ex_message').textContent.includes('redis.conf'), 'Redis without a recovered config was silently adopted');
  el('ex_args').value = 'D:/redis/redis.conf'; await saveExistingService();
  const redisAdoption = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').at(-1);
  assert(redisAdoption && redisAdoption.body.pid === 333 && redisAdoption.body.spec.kind === 'redis' && redisAdoption.body.spec.jar === '' && redisAdoption.body.spec.exec[0] === 'D:/redis/redis-server.exe' && redisAdoption.body.spec.exec[1] === 'D:/redis/redis.conf', 'Redis PID adoption did not preserve the explicitly confirmed config path');
  el('serviceTabMiddleware').click(); await tick();
  assert(opened('existing') && existingDraft('n1').middlewareOnly && el('ex_mode').parentElement.hidden && ![...el('ex_processes').options].some(option => option.value === '111'), 'middleware takeover did not filter ordinary Java PIDs');
  el('ex_processes').value = '666'; el('ex_processes').dispatchEvent(new Event('change')); await tick();
  assert(el('ex_jar').value === 'D:/nacos/target/nacos-server.jar' && el('ex_workdir').value === 'D:/nacos' && el('ex_nacosMajor').value === '3' && el('ex_nacosPort').value === '8848' && !el('ex_nacos_wrap').hidden, 'Nacos PID did not populate version, home and port');
  await saveExistingService();
  const nacosAdoption = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').at(-1);
  assert(nacosAdoption.body.pid === 666 && nacosAdoption.body.spec.kind === 'nacos' && nacosAdoption.body.spec.nacos_major === 3 && nacosAdoption.body.spec.health_check.target === '8848', 'Nacos PID takeover omitted the version or main port');
  el('ex_processes').value = '444'; el('ex_processes').dispatchEvent(new Event('change')); await tick();
  assert(existingDraft('n1').inspected?.kind === 'minio' && el('ex_jar').value === 'D:/minio/minio.exe' && el('ex_env').placeholder.includes('MINIO_ROOT_USER'), 'MinIO PID details were not loaded');
  await saveExistingService();
  assert(!drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service' && call.body.pid === 444).length, 'MinIO without original credentials was adopted');
  el('ex_env').value = 'MINIO_ROOT_USER=admin\\nMINIO_ROOT_PASSWORD=secret'; await saveExistingService();
  const minioAdoption = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').at(-1);
  assert(minioAdoption.body.pid === 444 && minioAdoption.body.spec.kind === 'minio' && minioAdoption.body.spec.exec[0] === 'D:/minio/minio.exe' && minioAdoption.body.spec.env.MINIO_ROOT_USER === 'admin', 'MinIO PID takeover lost command or original credentials');
  el('ex_processes').value = '555'; el('ex_processes').dispatchEvent(new Event('change')); await tick();
  assert(existingDraft('n1').inspected?.kind === 'rustfs' && el('ex_env').value === '' && el('ex_env').placeholder.includes('RUSTFS_ACCESS_KEY'), 'RustFS PID did not clear credentials from previous product');
  el('ex_env').value = 'RUSTFS_ACCESS_KEY=admin\\nRUSTFS_SECRET_KEY=secret'; await saveExistingService();
  const rustfsAdoption = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/existing-service').at(-1);
  assert(rustfsAdoption.body.pid === 555 && rustfsAdoption.body.spec.kind === 'rustfs' && rustfsAdoption.body.spec.env.RUSTFS_ACCESS_KEY === 'admin', 'RustFS PID takeover lost the selected process or credentials');
  el('serviceTabNacos').click();
  assert(opened('nacos'), 'Nacos deployment tab did not open');
  el('nacos_name').value = 'registry'; el('nacos_admin_password').value = 'chosen-password-123'; el('nacos_admin_password').dispatchEvent(new Event('input')); fileList('nacos_file', 'nacos-server-3.2.3.zip', 'archive');
  el('nacos_major').value = '3'; el('nacos_major').dispatchEvent(new Event('change')); el('nacos_major').value = '2'; el('nacos_major').dispatchEvent(new Event('change'));
  assert(el('nacos_auth').checked && el('nacosDeployBtn').hidden && [...el('nacosFields').querySelectorAll('button.primary')].filter(button => !button.hidden && button.textContent === '部署并启动').length === 1, 'Nacos version switch cleared auth or displayed duplicate deploy actions');
  el('nacos_admin_password').value = ''; el('nacos_admin_password').dispatchEvent(new Event('input'));
  assert(!el('nacosDeployBtn').hidden && el('nacosDeployBtn').textContent === '只部署', 'clear password did not restore deploy-only action');
  el('nacos_admin_password').value = 'chosen-password-123'; el('nacos_admin_password').dispatchEvent(new Event('input'));
  el('nacos_auth').checked = false; await addNacos(false);
  assert(drawerTest.uploads.length === 0, 'admin password was submitted with authentication disabled');
  el('nacos_auth').checked = true; el('nacos_major').value = '3';
  const nacosCreating = addNacos(false), nacosUpload = drawerTest.uploads.shift();
  assert(nacosUpload && nacosUpload.url === '/api/nodes/n1/nacos' && nacosUpload.data.get('name') === 'registry' && nacosUpload.data.get('major') === '3' && nacosUpload.data.get('start') === '1' && nacosUpload.data.get('auth_enabled') === '1' && nacosUpload.data.get('auth_configured') === '1' && nacosUpload.data.get('token_secret') && [...nacosUpload.data.keys()].at(-1) === 'file', 'Nacos deployment with an admin password did not start and send auth settings');
  nacosUpload.resolve({ result: 'installed', started: true }); await nacosCreating;
  assert(drawerTest.calls.some(call => call.url === '/api/nodes/n1/services/registry/nacos' && call.body.op === 'admin_init' && call.body.new_password === 'chosen-password-123'), 'Nacos admin initialization was not requested after startup');
  el('serviceTabCache').click(); assert(opened('cache'), 'cache service tab did not open');
  el('cache_name').value = 'redis-main'; fileList('cache_file', 'redis-server.exe', 'binary');
  const cacheCreating = addBinaryService('cache', true), cacheUpload = drawerTest.uploads.shift();
  assert(cacheUpload && cacheUpload.url === '/api/nodes/n1/binary-service' && cacheUpload.data.get('kind') === 'redis' && cacheUpload.data.get('port') === '6379' && [...cacheUpload.data.keys()].at(-1) === 'file', 'Redis deployment payload is wrong');
  cacheUpload.resolve({ result: 'installed', password: 'sample-redis-secret', data_dir: 'D:/agent/cache/redis-main' }); await cacheCreating;
  assert(el('cacheResultPassword').value === 'sample-redis-secret', 'generated Redis credential was not shown');
  // The upload field explains what to send, per product, system and Agent version.
  const cacheNode = drawerTest.nodes.find(n => n.id === 'n1'), cdmOption = () => [...el('cache_kind').options].find(o => o.value === 'cdm');
  assert(el('cache_file_label').textContent.includes('redis-server.exe') && el('cache_file_hint').textContent.includes('源码') && el('cache_file_hint').textContent.includes('只收程序文件') && !el('cache_file_hint').textContent.includes('试运行'), 'old Agent upload help is unclear');
  assert(cdmOption().disabled && cdmOption().textContent.includes('仅 Linux') && el('cache_license_row').hidden, 'CDM was offered on Windows');
  const noUpload = async (mode, message) => { await addBinaryService(mode, false); assert(drawerTest.uploads.length === 0, message); };
  el('cache_name').value = 'redis-zip'; fileList('cache_file', 'Redis-x64.zip', 'zip');
  await noUpload('cache', 'package was sent to an Agent that only accepts programs');
  closeDrawers(); selNode('n2'); await tick(); el('existingServiceBtn').click(); el('serviceTabCache').click();
  assert(cdmOption().disabled && cdmOption().textContent.includes('需升级 Agent'), 'CDM was offered on an old Agent');
  closeDrawers(); drawerTest.nodes.find(n => n.id === 'n2').binary_packages = true; await refresh(); selNode('n1'); await tick();
  el('existingServiceBtn').click(); el('serviceTabCache').click(); closeDrawers(); selNode('n2'); await tick(); el('existingServiceBtn').click(); el('serviceTabCache').click();
  assert(!cdmOption().disabled && el('cache_file_hint').textContent.includes('.rpm') && el('cache_file_hint').textContent.includes('linux / amd64') && el('cache_file_hint').textContent.includes('试运行'), 'package help missing for a current Agent');
  el('cache_kind').value = 'cdm'; el('cache_kind').dispatchEvent(new Event('change'));
  assert(!el('cache_license_row').hidden && el('cache_file_label').textContent.includes('CDM 安装包') && el('cache_file_hint').textContent.includes('试运行'), 'CDM fields were not shown');
  el('cache_name').value = 'cdm-main'; el('cache_port').value = '6380'; fileList('cache_file', 'cdm_server', 'binary');
  await noUpload('cache', 'bare program was accepted as a CDM package');
  fileList('cache_file', 'cdm-V1.0-20241213.x86_64.rpm', 'rpm'); fileList('cache_license', 'cdm_server.key', new Uint8Array(40000));
  await noUpload('cache', 'oversized license was sent');
  fileList('cache_license', 'cdm_server.key', new Uint8Array([0, 255, 10, 128]));
  const cdmCreating = addBinaryService('cache', true); for (let i = 0; i < 50 && !drawerTest.uploads.length; i++) await tick();
  const cdmUpload = drawerTest.uploads.shift();
  assert(cdmUpload && cdmUpload.url === '/api/nodes/n2/binary-service' && cdmUpload.data.get('kind') === 'cdm' && cdmUpload.data.get('port') === '6380' && cdmUpload.data.get('license') === 'AP8KgA==' && cdmUpload.data.get('start') === '1' && [...cdmUpload.data.keys()].at(-1) === 'file', 'CDM deployment payload is wrong');
  cdmUpload.resolve({ result: 'installed', password: 'Jp_sample', data_dir: '/agent/cache/cdm-main' }); await cdmCreating;
  assert(el('cacheResultPassword').value === 'Jp_sample', 'generated CDM credential was not shown');
  el('cache_kind').value = 'redis'; el('cache_kind').dispatchEvent(new Event('change'));
  el('cache_name').value = 'redis-rpm'; fileList('cache_file', 'redis-8.0.6-1.x86_64.rpm', 'rpm');
  const rpmCreating = addBinaryService('cache', false), rpmUpload = drawerTest.uploads.shift();
  assert(rpmUpload && rpmUpload.data.get('kind') === 'redis' && rpmUpload.data.get('license') === '', 'license leaked into a Redis deployment');
  rpmUpload.resolve({ result: 'installed', password: 'x', data_dir: '/d' }); await rpmCreating;
  // A failure stays readable without wiping the credentials shown before it.
  el('cache_name').value = 'redis-bad'; fileList('cache_file', 'redis-8.0.6-1.aarch64.rpm', 'rpm');
  const badCreating = addBinaryService('cache', false); drawerTest.uploads.shift().reject(new Error('缺少动态库 <libssl>')); await badCreating;
  assert(el('cacheError').textContent === '部署失败：缺少动态库 <libssl>' && el('cacheResultPassword').value === 'x', 'deployment failure is not kept in the form');
  const retryCreating = addBinaryService('cache', false); assert(el('cacheError').textContent === '', 'old failure is still shown while deploying');
  drawerTest.uploads.shift().resolve({ result: 'installed', password: 'y', data_dir: '/d' }); await retryCreating;
  assert(el('cacheError').textContent === '' && el('cacheResultPassword').value === 'y', 'retry result is not shown');
  closeDrawers(); selNode('n1'); await tick(); openAdd();
  el('serviceTabStorage').click(); assert(opened('storage'), 'file service tab did not open');
  el('storage_kind').value = 'rustfs'; el('storage_name').value = 'rustfs-main'; fileList('storage_file', 'rustfs.exe', 'binary');
  const storageCreating = addBinaryService('storage', false), storageUpload = drawerTest.uploads.shift();
  assert(storageUpload && storageUpload.data.get('kind') === 'rustfs' && storageUpload.data.get('console_port') === '9001' && [...storageUpload.data.keys()].at(-1) === 'file', 'RustFS deployment payload is wrong');
  storageUpload.resolve({ result: 'installed', username: 'JPTEST', password: 'sample-storage-secret', data_dir: 'D:/agent/storage/rustfs-main' }); await storageCreating;
  assert(el('storageResultUser').value === 'JPTEST' && el('storageResultPassword').value === 'sample-storage-secret', 'object storage credentials were not shown');
  closeDrawers(); myRole = 'viewer';
  toggleAdd(true); toggleTomcat(true); toggleBinaryService('cache', true); toggleBinaryService('storage', true);
  assert(!el('serviceDrawer').classList.contains('open'), 'viewer opened creation drawer');
  myRole = 'admin'; selNode('n1'); await tick();
  assert(el('terminalBtn') && el('terminalBtn').disabled && el('nodeActionsMenu').contains(el('terminalBtn')) && el('nodeActionsMenu').contains(el('machineEnvBtn')) && el('nodeActionsMenu').contains(el('systemTimeBtn')) && el('nodeActionsMenu').contains(el('machineRebootBtn')), 'machine operations were not grouped or old Agent terminal remained enabled');
  nodes.find(node => node.id === 'n1').terminal_exec = true; renderMain();
  const headActions = [...el('nodeActions').children].filter(child => child.tagName === 'BUTTON' || child.id === 'nodeActionsMenu').map(child => child.textContent.trim());
  assert(headActions.slice(0, 4).every((label, index) => label.startsWith(['Agent 日志','机器操作','JDK 管理','添加服务'][index])), 'node header actions are not in the requested order: ' + headActions.join(' / '));
  const headButtons = ['.node-head-log','.node-head-machine','.node-head-jdk','.node-head-add'].map(selector => el('nodeActions').querySelector(selector));
  assert(headButtons.every(button => button && parseFloat(getComputedStyle(button).borderRadius) >= 8) && new Set(headButtons.map(button => getComputedStyle(button).backgroundColor)).size === 4, 'node header actions lack distinct colors or rounded corners');
  document.documentElement.dataset.theme = 'dark';
  assert(new Set(headButtons.map(button => getComputedStyle(button).backgroundColor)).size === 4, 'dark theme node action colors are indistinguishable');
  document.documentElement.dataset.theme = 'light';
  const machineBar = el('nodeHead').closest('.node-info-head');
  assert(machineBar.classList.contains('node-info-head') && machineBar.contains(el('nodeExportConfig')) && machineBar.contains(el('nodeImportConfig')) && el('nodeActionsMenu').contains(el('nodeExportConfig')) && !el('nodeHead').textContent.includes('导出配置'), 'import/export controls are not in the machine menu');
  assert(el('nodeActionsMenu').getBoundingClientRect().top < el('siData').getBoundingClientRect().top, 'machine controls remained under the metric cards');
  assert(el('terminalBtn') && !el('terminalBtn').disabled, 'supported Agent terminal button is unavailable');
  el('nodeActionsMenu').open = true; renderMain();
  assert(el('nodeActionsMenu').open, 'status refresh closed machine actions menu');
  openTerminal(); el('terminalCommand').value = 'echo enter';
  const terminalBefore = drawerTest.calls.filter(call => call.url === '/api/nodes/n1/terminal').length;
  const shiftedEnter = new KeyboardEvent('keydown', {key:'Enter',shiftKey:true,bubbles:true,cancelable:true});
  el('terminalCommand').dispatchEvent(shiftedEnter);
  const composingEnter = new KeyboardEvent('keydown', {key:'Enter',isComposing:true,bubbles:true,cancelable:true});
  el('terminalCommand').dispatchEvent(composingEnter);
  assert(!shiftedEnter.defaultPrevented && !composingEnter.defaultPrevented && drawerTest.calls.filter(call => call.url === '/api/nodes/n1/terminal').length === terminalBefore, 'Shift+Enter or IME confirmation executed a command');
  const plainEnter = new KeyboardEvent('keydown', {key:'Enter',bubbles:true,cancelable:true});
  el('terminalCommand').dispatchEvent(plainEnter); await tick();
  assert(plainEnter.defaultPrevented && drawerTest.calls.some(call => call.url === '/api/nodes/n1/terminal' && call.body.command === 'echo enter'), 'Enter did not execute the terminal command');
  el('terminalCommand').value = 'echo test'; await executeTerminal();
  assert(drawerTest.calls.some(call => call.url === '/api/nodes/n1/terminal' && call.body.command === 'echo test') && el('terminalOutput').textContent.includes('<script>') && !el('terminalOutput').querySelector('script'), 'terminal command, target binding, or output escaping failed');
  const outputPanel=el('terminalOutput').closest('.output-panel'),outputCopy=outputPanel.querySelector('.output-copy');
  const panelBounds=outputPanel.getBoundingClientRect(),copyBounds=outputCopy.getBoundingClientRect();
  assert(copyBounds.right<=panelBounds.right+1&&panelBounds.right-copyBounds.right<20&&copyBounds.top-panelBounds.top<20,'terminal copy icon is not at output top right');
  outputCopy.click();await tick();
  assert(drawerTest.copied.at(-1)===el('terminalOutput').textContent,'terminal copy icon did not copy exact output');
  assert(readCommandHistory('terminal','n1')[0]==='echo test'&&!localStorage.getItem(commandHistoryKey('terminal','n1')).includes('<script>'),'terminal command history saved output or lost command');
  el('terminalCommand').value='';restoreTerminalHistory(0);assert(el('terminalCommand').value==='echo test','terminal history did not restore command');
  selNode('n2');
  assert(!el('terminalDrawer').classList.contains('open') && el('terminalCommand').value === '', 'changing nodes retained the terminal command');
  selNode('n1'); await tick();
  accountUsers = [{username:'dingchaoming',role:'developer',all_nodes:false,node_ids:['n1']}];
  accountNodeGroups = [{id:'production',name:'生产环境'}];
  accountNodeCatalog = [{id:'n1',name:'A very long machine name used to verify readable permissions',ip:'192.0.2.11',group_id:'production',online:true},{id:'n2',name:'Second node',ip:'192.0.2.12',online:false}];
  openDrawer('accountDrawer'); openAccountNodeAccess('dingchaoming');
  assert(el('accountNodeChoices').querySelectorAll('.node-access-item').length === 2 && el('accountNodeSelectedCount').textContent.includes('1 台'), 'machine permission cards or count missing');
  assert(el('accountNodeChoices').textContent.includes('生产环境') && el('accountNodeChoices').textContent.includes('根目录'), 'machine permissions omitted group names');
  assert(getComputedStyle(el('accountNodeChoices').querySelector('input')).width === '17px', 'machine checkbox inherited full-width account input styling');
  el('accountNodeSearch').value = '192.0.2.12'; filterAccountNodeChoices();
  assert(el('accountNodeChoices').querySelectorAll('.node-access-item:not([hidden])').length === 1, 'machine permission search did not filter');
  el('accountNodeSearch').value = '生产环境'; filterAccountNodeChoices();
  assert(el('accountNodeChoices').querySelectorAll('.node-access-item:not([hidden])').length === 1, 'machine permission group search did not filter');
  el('accountNodeSearch').value = '192.0.2.12'; filterAccountNodeChoices();
  selectAccountNodeChoices(true);
  assert(el('accountNodeSelectedCount').textContent.includes('2 台'), 'selecting search results lost existing selection');
  el('accountAllNodes').checked = true; accountAllNodesChanged();
  assert(el('accountNodeSelectedCount').textContent === '全部机器' && [...el('accountNodeChoices').querySelectorAll('input')].every(input => input.disabled), 'all machines mode did not disable individual choices');
  closeDrawers();
  myRole = 'developer'; renderNodeGroupControls(); renderMain();
  assert(!el('addNodeBtn').hidden && el('existingServiceBtn') && [...el('nodeActionsMenu').querySelectorAll('button')].map(button => button.id).join() === 'nodeExportConfig' && !el('machineRebootBtn') && !el('terminalBtn'), 'developer node/service controls, reboot, or terminal boundary are wrong');
  assert(canProxyOperate() && canManageFilesAndBackups(), 'developer proxy/file/backup controls are unavailable');
  openAdd(); assert(opened('add'), 'developer could not open service creation drawer'); closeDrawers();
  myRole = 'operator'; renderMain();
  assert(!el('machineRebootBtn') && !el('terminalBtn') && el('nodeActionsMenu')?.contains(el('machineEnvBtn')) && el('existingServiceBtn'), 'operator machine actions are wrong');
  const savedApi = api, savedRefresh = refresh, savedLoadUpdData = loadUpdData;
  let savedSpec;
  refresh = async () => {};
  loadUpdData = async () => {};
  updSvc = 'middleware';
  for (const kind of ['minio', 'rustfs', 'redis', 'nacos']) {
    const specFixture = {name:'middleware',kind,label:'服务',jar:'C:/apps/server.jar',exec:['C:/apps/server.exe','--config','C:/apps/config.yml'],
      java_home:'C:/jdk',jvm_opts:['-Xmx1g'],args:['--port','9000'],web_dirs:['C:/site'],workdir:'C:/apps',deploy_timeout_seconds:45,
      auto_start:true,restart:{enabled:true,max_retries:3,backoff_seconds:5},health_check:{type:'tcp',target:'9000'}};
    api = async (method, path, body) => { if (method === 'GET') return {spec:specFixture}; savedSpec = body; return {}; };
    await editSpec();
    assert(!el('e_jar') && !el('e_web') && !el('e_jvm') && !el('e_args') && !el('e_java') && !el('e_deploy_timeout'), kind + ' editor still shows JAR-only fields');
    assert(el('e_label') && el('e_check') && el('e_auto') && el('e_restart'), kind + ' editor lost supervision fields');
    assert((kind === 'nacos') === !el('e_workdir'), kind + ' workdir visibility is wrong');
    el('e_label').value = '新名称'; await saveSpec();
    assert(savedSpec.label === '新名称' && savedSpec.jar === specFixture.jar && JSON.stringify(savedSpec.exec) === JSON.stringify(specFixture.exec)
      && JSON.stringify(savedSpec.jvm_opts) === JSON.stringify(specFixture.jvm_opts) && JSON.stringify(savedSpec.args) === JSON.stringify(specFixture.args)
      && savedSpec.java_home === specFixture.java_home && JSON.stringify(savedSpec.web_dirs) === JSON.stringify(specFixture.web_dirs)
      && savedSpec.deploy_timeout_seconds === 45, kind + ' save modified hidden runtime fields');
  }
  api = savedApi; refresh = savedRefresh; loadUpdData = savedLoadUpdData;
  myRole = 'admin'; selNode('n1'); drawerTest.nodes.find(node => node.id === 'n1').agent_upgrading = true; nodes.find(node => node.id === 'n1').agent_upgrading = true; renderMain();
  assert(el('nodeHead').textContent.includes('Agent 升级中') && el('existingServiceBtn').disabled && serviceActionError('n1','start').includes('升级'), 'upgrading node did not disable mutations');
  try { await api('POST','/api/nodes/n1/services/app/start',{}); throw new Error('mutating API was sent during Agent upgrade'); }
  catch (error) { assert(error.message.includes('升级'), 'wrong upgrading-node error: '+error.message); }
  nodes.find(node => node.id === 'n1').agent_upgrading = false; drawerTest.nodes.find(node => node.id === 'n1').agent_upgrading = false; renderMain();
  myRole = 'developer'; myRoleMenus = new Set(['monitoring']); myRoleActions = new Set(['machine.files','machine.web']);
  Object.assign(nodes.find(node => node.id === 'n1'), {machine_files:true,machine_web_proxy:true,encrypted_control:true});
  selNode('n1'); renderMain();
  assert(canMachineFiles()&&canMachineWeb()&&el('nodeActionsMenu')?.querySelector('[data-role-action="machine.files"]')&&!el('nodeActionsMenu').querySelector('[data-role-action="machine.files"]').disabled&&el('nodeActionsMenu').querySelector('[data-role-action="machine.web"]'), 'machine actions still require the machine-list menu');
  openDrawer('machineFilesDrawer');applyRoleControlVisibility();assert(getComputedStyle(el('machineFilesDrawer')).display!=='none','machine file drawer remained hidden without machine-list menu');
  openDrawer('machineWebDrawer');applyRoleControlVisibility();assert(getComputedStyle(el('machineWebDrawer')).display!=='none','machine web drawer remained hidden without machine-list menu');closeDrawers();
  myRole = 'admin'; myRoleMenus = null; myRoleActions = null; renderMain();
  assert(!agentUpgradeFileAllowed(new File(['zip'], 'jarpilot-agent.zip'), ['n1']), 'upgrade picker accepted a precompressed archive');
  const originalAgent = new File([new Uint8Array(1024 * 1024)], 'jarpilot-agent.exe');
  try { await new Response(originalAgent.stream().pipeThrough(new CompressionStream('gzip'))).blob(); }
  catch (error) { throw new Error('browser compression primitive failed: ' + error.message); }
  nodes.find(node => node.id === 'n1').agent_compressed_upgrade = true;
  assert(nodes.find(node => node.id === 'n1').agent_compressed_upgrade, 'test capability absent');
  const compressedAgent = await agentUpgradePayloadFile(originalAgent, ['n1']);
  assert(compressedAgent.name === 'jarpilot-agent.exe.gz' && compressedAgent.size < originalAgent.size / 10, 'browser did not auto-compress original Agent executable: ' + compressedAgent.name + ' ' + compressedAgent.size + ' CompressionStream=' + typeof CompressionStream + ' stream=' + typeof originalAgent.stream);
  nodes.find(node => node.id === 'n1').agent_compressed_upgrade = false;
  assert(await agentUpgradePayloadFile(originalAgent, ['n1']) === originalAgent, 'older Agent did not use raw executable');
  let portalLocation = '';
  const popup = {opener:window,location:{replace:url => { portalLocation = url; }}};
  navigateToServiceConsole(popup, {url:'http://127.0.0.1:17800/',ticket:'one-time-ticket'});
  assert(portalLocation === 'http://127.0.0.1:17800/_jarpilot/console-login#one-time-ticket' && popup.opener === null,
    'native console did not navigate to the ticket bridge');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  document.documentElement.setAttribute('data-service-drawer-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-service-drawer-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'service-drawer-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-service-drawer-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=20000', 'file://' + page], { detached: process.platform !== 'win32' });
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
    if (!result.stdout.includes('data-service-drawer-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="service-drawer-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish');
    }
    console.log('PASS: service drawer lifecycle; admin terminal and node isolation; developer/operator terminal hidden; viewer guard.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
