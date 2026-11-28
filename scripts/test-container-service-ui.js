// Run: node scripts/test-container-service-ui.js
// Deploying a container, the docker run importer, the edit page and changing the image.
const fs = require('fs'), os = require('os'), path = require('path'), { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw Error('Chrome/Chromium required');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
const A = 'sha256:' + 'a'.repeat(64), B = 'sha256:' + 'b'.repeat(64);
window.ct = { calls: [], fail: '', confirms: [], info: { available: true, runtime: 'docker', version: '24.0.7', os: 'linux', arch: 'amd64', networks: ['appnet', 'host'],
  images: [{ image: 'shop:1.2', image_id: A, size: '120MB' }, { image_id: B, size: '9MB' }], containers: [{ name: 'left', orphan: true }, { name: 'other' }] },
  spec: { name: 'web', kind: 'container', label: '网站', workdir: '/agent/apps/web', auto_start: true, restart: { enabled: true, max_retries: 10 }, env: { PASSWORD: 'top-secret', CERT: 'a\\nb' },
    container: { runtime: 'docker', image: 'shop:1.2', image_id: A, ports: ['8080:80'], mounts: ['./conf:/etc/shop:ro'], command: ['serve', '--requirepass', 'hidden one', '--title', 'my shop'], options: ['--init'], memory: '512m', history: [{ image: 'shop:1.1', image_id: B, at: '2026-11-20 10:00:00' }] } } };
const answer = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { ct.confirms.push(text); return true; };
window.fetch = async (url, opt = {}) => {
  const method = opt.method || 'GET', body = opt.body && typeof opt.body === 'string' ? JSON.parse(opt.body) : opt.body || null;
  ct.calls.push({ method, url, body });
  if (url === '/api/me') return answer({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return answer([
    { id: 'n1', name: 'new', label: '新机器', os: 'linux', arch: 'amd64', online: true, containers: true, existing_services: true, start_dependencies: true, file_manage: true, remove_files: true, services: [
      { name: 'web', kind: 'container', state: 'running', pid: 77, healthy: true, uptime_sec: 60, container: { runtime: 'docker', image: 'shop:1.2', id: 'abc123def456', ports: ['8080:80', '53:53/udp'] } },
      { name: 'java', state: 'running', jar: '/a/java.jar', health_target: '9000' }] },
    { id: 'n2', name: 'old', label: '旧机器', os: 'linux', online: true, existing_services: true, services: [] }]);
  if (url === '/api/node-groups') return answer({ groups: [] });
  if (url === '/api/dial') return answer({ endpoints: [] });
  if (url === '/api/nodes/n1/containers' && method === 'GET') return answer(ct.info);
  if (url.startsWith('/api/nodes/n1/containers?image=')) return answer({ available: true, detail: { image: 'shop:1.2', image_id: A, ports: ['80/tcp', '53/udp'], volumes: ['/var/lib/shop'] } });
  if (url === '/api/nodes/n1/containers') return ct.fail ? answer({ error: ct.fail }, 502) : answer({ result: 'installed', image: body.fields.spec.container.image, path: '/agent/apps/x', warnings: ['镜像声明了数据目录 <x>'], start_error: ct.startError || undefined });
  if (url === '/api/nodes/n1/services/web' && method === 'GET') return answer({ spec: ct.spec });
  if (url === '/api/nodes/n1/services/web/container' && ct.hold) await ct.hold;
  if (url === '/api/nodes/n1/services/web/container') return ct.fail ? answer({ error: ct.fail }, 502) : answer({ result: 'ok', image: body.fields.image || 'shop:1.1', started: true });
  if (url.includes('/remove-plan')) return answer({ revision: 'r', items: [{ id: 'container', label: '容器', path: 'web' }, { id: 'volume-0', label: '数据卷', path: 'v', data: true }, { id: 'image-0', label: '镜像', path: 'shop:1.2' }] });
  if (url.includes('/files')) return answer({ files: [] });
  if (url.includes('/logs')) return answer({ lines: ['container says hi'] });
  return answer({ sysinfo: {}, upgrade: { supported: false } });
};
</script>`;
const run = `<script>(async () => {
  const assert = (ok, message) => { if (!ok) throw Error(message); };
  const el = id => document.getElementById(id);
  const tick = async (n = 30) => { for (let i = 0; i < n; i++) await Promise.resolve(); await new Promise(resolve => setTimeout(resolve, 0)); };
  const equal = (got, want, what) => assert(JSON.stringify(got) === JSON.stringify(want), what + ': ' + JSON.stringify(got));
  await refresh(); applyPageRefresh(0);

  // docker run commands become fields.
  const parsed = parseDockerRun("sudo docker run -dit --name shop \\\\\\n -p 8080:80 -p127.0.0.1:53:53/udp -v /data/shop:/data:ro --mount type=bind,source=/etc/x,target=/x,readonly -e 'TZ=Asia/Shanghai' --env NAME=\\"a b\\" --restart=always --network appnet -m 512m --cpus=1.5 -u1000 --shm-size 1g --rm --ulimit nofile=65535 harbor.local:8443/app/shop:1.2 serve --title 'my shop'");
  equal([parsed.image, parsed.name, parsed.ports, parsed.mounts, parsed.env, parsed.network, parsed.memory, parsed.cpus, parsed.command, parsed.options, parsed.restart],
    ['harbor.local:8443/app/shop:1.2', 'shop', ['8080:80', '127.0.0.1:53:53/udp'], ['/data/shop:/data:ro', '/etc/x:/x:ro'], ['TZ=Asia/Shanghai', 'NAME=a b'], 'appnet', '512m', '1.5', ['serve', '--title', 'my shop'],
      ['--interactive', '--tty', '--user=1000', '--shm-size=1g', '--ulimit=nofile=65535'], true], 'docker run');
  assert(parsed.notes.some(note => note.includes('--rm')), 'ignored option not mentioned');
  assert(parseDockerRun('docker run -v $PWD/x:/x -e SECRET --env-file f a').notes.length === 3 && parseDockerRun('docker run -p').error && parseDockerRun("docker run 'x").error && parseDockerRun('docker run -d').error, 'faulty commands');
  equal(splitShellWords(joinShellWords(["it's", 'a b', '', '$x', '--k=v'])), ["it's", 'a b', '', '$x', '--k=v'], 'quoting does not survive');
  equal(parseContainerEnv('# note\\nA=1=2\\n\\nB= x ').env, { A: '1=2', B: ' x ' }, 'environment');
  assert(parseContainerEnv('1A=2').error && parseContainerEnv('novalue').error, 'bad environment accepted');

  // An old Agent cannot do this.
  selNode('n2'); toggleAdd(true);
  assert(el('serviceTabContainer').disabled && el('serviceTabContainer').title.includes('0.65.0'), 'old Agent offers containers');
  toggleContainer(true); assert(!el('containerFields'), 'form opened for an old Agent');
  assert(el('containerServiceBtn').disabled && el('containerServiceBtn').title.includes('0.65.0'), 'old Agent offers the container button');
  // The header button next to "添加服务" opens the same form as the drawer tab.
  closeDrawers(); selNode('n1'); await tick();
  assert(el('existingServiceBtn').nextElementSibling === el('containerServiceBtn') && !el('containerServiceBtn').disabled, 'container button not beside 添加服务');
  assert(el('containerServiceBtn').textContent === '部署容器（Docker）' && el('containerServiceBtn').classList.contains('node-head-container') && !el('containerServiceBtn').classList.contains('node-head-add')
    && getComputedStyle(el('containerServiceBtn')).color !== getComputedStyle(el('existingServiceBtn')).color, 'container button text or colour not its own');
  el('containerServiceBtn').click(); await tick();
  assert(!el('containerWrap').hidden && el('serviceTabContainer').getAttribute('aria-pressed') === 'true' && el('containerFields'), 'container button did not open the form');
  // Opened from the header it shows only the container form, starting on the command tab.
  assert(el('serviceDrawerTabs').hidden && el('serviceDrawerTitle').textContent.startsWith('部署容器'), 'header button shows the other service kinds');
  const tabNames = () => [...document.querySelectorAll('#ct_tabs [role=tab]')].map(b => b.textContent + (b.getAttribute('aria-selected') === 'true' ? '*' : '')).join();
  assert(tabNames() === '命令*,其他' && !el('ct_pane_command').hidden && el('ct_pane_other').hidden && el('ct_run'), 'tabs: ' + tabNames());
  el('ct_tab_other').click(); assert(tabNames() === '命令,其他*' && el('ct_pane_command').hidden && !el('ct_pane_other').hidden, 'other tab did not open');
  el('ct_tab_other').dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
  assert(tabNames() === '命令*,其他' && document.activeElement === el('ct_tab_command'), 'arrow keys do not switch tabs');
  el('ct_tab_other').click(); closeDrawers(); el('containerServiceBtn').click(); await tick();
  assert(tabNames() === '命令*,其他', 'reopening does not start on the command tab');
  closeDrawers();
  selNode('n1'); toggleAdd(true);
  assert(!el('serviceDrawerTabs').hidden, 'add-service drawer lost its kind picker');
  el('serviceTabContainer').click(); await tick();
  assert(!el('containerWrap').hidden && el('serviceTabContainer').getAttribute('aria-pressed') === 'true' && !el('serviceDrawerTabs').hidden, 'form did not open');
  assert(el('ct_runtime').textContent.includes('Docker 24.0.7') && [...el('ct_networks').options].map(o => o.value).join() === 'appnet,host', 'machine not described');
  const shown = () => [...document.querySelectorAll('#containerFields [data-source]')].filter(x => !x.hidden).map(x => x.dataset.source).join('|');
  assert(shown() === 'upload|upload path pull', 'upload fields: ' + shown());
  for (const [source, want] of [['path', 'path|upload path pull'], ['local', 'local'], ['pull', 'upload path pull|pull|pull']]) { el('ct_source').value = source; el('ct_source').dispatchEvent(new Event('change')); assert(shown() === want, source + ' fields: ' + shown()); }

  // From an image on the machine, with its declared ports and directories.
  el('ct_source').value = 'local'; el('ct_source').dispatchEvent(new Event('change'));
  assert([...el('ct_local').options].map(o => o.value).join() === ',shop:1.2,' + B, 'images: ' + [...el('ct_local').options].map(o => o.value));
  el('ct_local').value = 'shop:1.2'; el('ct_local').dispatchEvent(new Event('change')); await tick();
  const chips = [...el('ct_detail').querySelectorAll('button')]; chips.forEach(b => b.click()); chips[0].click();
  assert(el('ct_ports').value === '80:80\\n53:53/udp' && el('ct_mounts').value === './data/var/lib/shop:/var/lib/shop', 'declared ports: ' + el('ct_ports').value + el('ct_mounts').value);
  el('ct_name').value = 'left'; el('ct_name').dispatchEvent(new Event('input'));
  assert(getComputedStyle(el('ct_replace_row')).display !== 'none', 'left-over container not offered');
  el('ct_replace').checked = true;
  el('ct_name').value = 'shop'; el('ct_name').dispatchEvent(new Event('input'));
  assert(getComputedStyle(el('ct_replace_row')).display === 'none' && !el('ct_replace').checked, 'replacement stays ticked for another name');
  el('ct_ports').value = '8081:80\\n\\n 8443:443 '; el('ct_env').value = 'TZ=Asia/Shanghai'; el('ct_options').value = '-u 1000 --shm-size=1g'; el('ct_command').value = "serve --title 'my shop'"; el('ct_depends').value = 'java'; el('ct_check').value = '8081';
  await addContainer(true);
  const sent = ct.calls.filter(c => c.method === 'POST' && c.url === '/api/nodes/n1/containers').at(-1).body;
  equal(sent.source, { type: 'local' }, 'source');
  equal([sent.fields.start, sent.fields.replace, sent.fields.spec.name, sent.fields.spec.container, sent.fields.spec.env, sent.fields.spec.depends_on, sent.fields.spec.health_check.target, sent.fields.spec.restart.enabled],
    [true, false, 'shop', { image: 'shop:1.2', ports: ['8081:80', '8443:443'], mounts: ['./data/var/lib/shop:/var/lib/shop'], command: ['serve', '--title', 'my shop'], options: ['--user=1000', '--shm-size=1g'] }, { TZ: 'Asia/Shanghai' }, ['java'], '8081', true], 'spec');
  assert(el('containerResult').textContent.includes('已部署 shop') && el('containerResult').textContent.includes('<x>') && !el('containerFields').disabled, 'result: ' + el('containerResult').innerHTML);
  // Failures stay readable.
  ct.startError = '宿主机端口已被占用'; el('ct_name').value = 'shop2'; await addContainer(true);
  assert(el('containerError').textContent.includes('宿主机端口已被占用') && el('containerResult').textContent.includes('没有启动成功'), 'start error lost');
  ct.startError = ''; ct.fail = '镜像是 arm64'; el('ct_name').value = 'shop3'; await addContainer(false);
  assert(el('containerError').textContent === '部署失败：镜像是 arm64', 'failure lost'); ct.fail = '';
  const count = () => ct.calls.filter(c => c.method === 'POST' && c.url.includes('/container')).length;
  let before = count();
  for (const [id, value, back] of [['ct_ports', '80', '8081:80'], ['ct_mounts', 'data', ''], ['ct_env', 'X', ''], ['ct_options', 'image:1', ''], ['ct_command', "'x", ''], ['ct_name', 'x', 'shop4'], ['ct_name', 'web', 'shop4'], ['ct_stop', '601', '']]) {
    el(id).value = value; await addContainer(true); assert(count() === before, id + '=' + value + ' was sent'); el(id).value = back;
  }
  // Deploying from the command tab uses the pasted command; one that cannot be read is not sent.
  setContainerTab('command'); before = count();
  el('ct_run').value = 'docker run -p'; el('ct_run').dispatchEvent(new Event('input')); await addContainer(true);
  assert(count() === before && !el('ct_pane_command').hidden && el('ct_run_note').textContent, 'unreadable command was sent');
  el('ct_run').value = 'docker run -d --name shop9 -p 9090:80 -e B=2 shop:1.2'; el('ct_run').dispatchEvent(new Event('input')); await addContainer(true);
  const fromCommand = ct.calls.filter(c => c.method === 'POST' && c.url === '/api/nodes/n1/containers').at(-1).body;
  equal([fromCommand.source, fromCommand.fields.spec.name, fromCommand.fields.spec.container.image, fromCommand.fields.spec.container.ports, fromCommand.fields.spec.env], [{ type: 'local' }, 'shop9', 'shop:1.2', ['9090:80'], { B: '2' }], 'deploy from the command tab');
  // A problem in the form shows the form.
  setContainerTab('command'); el('ct_name').value = 'x'; await addContainer(true);
  assert(!el('ct_pane_other').hidden, 'form problem left the command tab showing'); el('ct_name').value = 'shop4';
  // From a pasted command; the password does not outlive the drawer.
  el('ct_run').value = 'docker run -d --name cache -p 6380:6379 -e A=1 redis:7 --appendonly yes'; importDockerRun();
  assert(el('ct_name').value === 'cache' && el('ct_ports').value === '6380:6379' && el('ct_env').value === 'A=1' && el('ct_image').value === 'redis:7' && el('ct_command').value === '--appendonly yes' && el('ct_source').value === 'upload', 'import');
  el('ct_source').value = 'pull'; containerSourceChanged('ct'); el('ct_user').value = 'robot'; el('ct_password').value = 'pull-pass'; await addContainer(false);
  equal(ct.calls.filter(c => c.method === 'POST').at(-1).body.source, { type: 'pull', username: 'robot', password: 'pull-pass' }, 'pull');
  assert(el('ct_password').value === '', 'registry password kept after the deployment');
  el('ct_password').value = 'x'; closeDrawers(); assert(!el('ct_password') || el('ct_password').value === '', 'registry password kept');
  ct.info.available = false; ct.info.reason = 'Docker 没有运行'; el('containerWrap').innerHTML = ''; toggleContainer(true); await tick();
  assert(el('ct_runtime').textContent.includes('Docker 没有运行') && el('ct_runtime').classList.contains('warn-text'), 'missing Docker not explained'); ct.info.available = true; closeDrawers();

  // The service list, logs and the edit page.
  renderMain();
  const row = document.querySelector('tr[data-service=web]');
  assert(row.textContent.includes('shop:1.2') && row.querySelector('.svc-port').textContent === '8080、53', 'row: ' + row.querySelector('.svc-port').textContent);
  await openLogs('web'); assert(el('clearLogBtn').style.display === 'none' && el('logFileSel').options[1].textContent === '启停记录', 'container log offers clearing');
  await openLogs('java'); assert(el('clearLogBtn').style.display !== 'none' && el('logFileSel').options[1].textContent.includes('轮转'), 'JAR log lost clearing'); closeDrawers();
  openUpdate('web'); await tick(60);
  const tabs = [...document.querySelectorAll('#updTabs button')].map(b => b.textContent);
  equal(tabs.slice(0, 3), ['概览', '镜像', '文件'], 'tabs');
  const body = el('updBody');
  assert(body.textContent.includes('./conf:/etc/shop:ro') && body.textContent.includes('PASSWORD') && !body.textContent.includes('top-secret') && !body.textContent.includes('hidden one') && body.textContent.includes("'my shop'"), 'overview shows a secret or lacks facts');
  assert(el('updReleaseBtn').hidden, 'JAR release offered');
  before = ct.calls.filter(c => c.url === '/api/nodes/n1/containers').length; setUpdTab('image'); await tick();
  assert(ct.calls.filter(c => c.url === '/api/nodes/n1/containers').length === before + 1 && el('ce_runtime').textContent.includes('Docker'), 'images not read on opening the tab');
  el('ce_source').value = 'pull'; containerSourceChanged('ce'); el('ce_image').value = 'shop:1.3';
  renderUpd(); await tick();
  assert(el('ce_image').value === 'shop:1.3' && el('ce_source').value === 'pull', 'a refresh emptied the form');
  ct.fail = '新镜像没有正常运行，已恢复原来的容器'; await updateContainerImage(); await loadUpdData(); renderUpd();
  assert(el('containerImageError').textContent.includes('已恢复原来的容器') && !el('containerImageFields').disabled && el('ce_image').value === 'shop:1.3', 'failed update'); ct.fail = '';
  // The page refreshes while the new image is being tried, which the Agent already reports.
  let release; ct.hold = new Promise(resolve => { release = resolve; });
  const pending = updateContainerImage(); ct.spec.container.image_id = B; await loadUpdData(); renderUpd();
  assert(el('containerImageFields').disabled && el('containerImageNote').textContent.includes('正在更新') && el('ce_image').value === 'shop:1.3', 'update in progress is not shown');
  release(); ct.hold = null; await pending; await tick(60); ct.spec.container.image_id = A;
  assert(!el('containerImageFields').disabled && el('ce_image').value === '' && el('containerImageNote').textContent === '', 'form is not ready for the next update');
  let update = ct.calls.filter(c => c.url.endsWith('/services/web/container')).at(-1).body;
  equal([update.source.type, update.fields], ['pull', { image: 'shop:1.3' }], 'update');
  assert(ct.confirms.at(-1).includes('短暂中断'), 'update was not confirmed');
  setUpdTab('image'); [...document.querySelectorAll('#updBody button')].find(b => b.textContent === '回到此镜像').click(); await tick(60);
  update = ct.calls.filter(c => c.url.endsWith('/services/web/container')).at(-1).body;
  equal([update.source, update.fields], [{ type: 'history' }, { history_id: B }], 'rollback');

  await editSpec(); await tick();
  assert(el('ce_ports').value === '8080:80' && el('ce_env').value === 'PASSWORD=top-secret' && el('ce_command').value === "serve --requirepass 'hidden one' --title 'my shop'" && el('ce_memory').value === '512m' && el('ce_options').value === '--init', 'edit form');
  el('ce_ports').value = '8090:80'; el('ce_env').value = 'PASSWORD=new'; el('ce_memory').value = ''; await saveContainerSpec(false);
  const saved = ct.calls.filter(c => c.method === 'PUT').at(-1);
  equal([saved.url, saved.body.container.ports, saved.body.env, saved.body.container.memory, saved.body.container.image_id, saved.body.kind, saved.body.container.history.length],
    ['/api/nodes/n1/services/web', ['8090:80'], { PASSWORD: 'new', CERT: 'a\\nb' }, undefined, A, 'container', 1], 'saved');
  await tick(60); await editSpec(); await tick(); el('ce_ports').value = '1'; before = ct.calls.filter(c => c.method === 'PUT').length; await saveContainerSpec(false);
  assert(ct.calls.filter(c => c.method === 'PUT').length === before && el('containerSpecError').textContent.includes('端口映射'), 'bad port saved');
  editingSpec = false; closeDrawers();

  await removeSvc('web'); await tick();
  assert(el('removeServiceBody').textContent.includes('容器停止后保留') && removeDialog.items.has('container') && !removeDialog.items.has('volume-0') && !removeDialog.items.has('image-0'), 'removal: ' + [...removeDialog.items]);
  closeRemoveDialog();

  // Buttons follow the role's permissions.
  for (const [action, want] of [['toggleContainer(true, true)', 'service.add.container'], ['addContainer(true)', 'service.add.container'], ['importDockerRun()', 'service.add.container'],
    ['toggleAdd(true)', 'service.add'], ['addSvc()', 'service.add'], ['toggleNacos(true)', 'service.add.nacos'], ['testNacosDeployDatabase()', 'service.add.nacos'],
    ["toggleBinaryService('cache', true)", 'service.add.cache'], ["addBinaryService('cache', false)", 'service.add.cache'], ["toggleBinaryService('storage', true)", 'service.add.storage'],
    ['toggleTomcat(true)', 'service.add.tomcat'], ['toggleExistingService(true, true)', 'service.add.existing'], ['saveExistingService()', 'service.add.existing'],
    ['updateContainerImage()', 'service.jar'], ['rollbackContainerImage(1)', 'service.jar'], ['saveSpec()', 'service.edit']]) {
    const button = document.createElement('button'); button.setAttribute('onclick', action); assert(roleControlAction(button) === want, action + ' needs ' + roleControlAction(button));
  }
  // Each kind is its own permission: the header and the kind picker show only what the role may add.
  closeDrawers();
  myRoleActions = new Set(['service.add.container']); renderMain(); applyRoleControlVisibility(); await tick();
  assert(!el('existingServiceBtn') && el('containerServiceBtn'), 'container-only role sees 添加服务');
  myRoleActions = new Set(['service.add.nacos', 'service.add.cache']); nodes.find(n => n.id === 'n1').binary_service_install = true; renderMain(); applyRoleControlVisibility(); await tick();
  assert(el('existingServiceBtn') && !el('containerServiceBtn'), 'header buttons do not follow the role');
  el('existingServiceBtn').click(); await tick();
  const visibleKinds = [...el('serviceDrawerTabs').children].filter(x => !x.hidden && !x.dataset.roleHidden).map(x => (x.querySelector('b') || x).textContent.trim()).join();
  assert(serviceDrawerMode === 'cache' && visibleKinds === '部署新服务,Nacos,缓存服务', 'kind picker for the role (this Agent cannot install Nacos, so cache opens): ' + serviceDrawerMode + ' ' + visibleKinds);
  closeDrawers(); myRoleActions = null; renderMain(); applyRoleControlVisibility();
  document.documentElement.dataset.containerTest = 'PASS';
})().catch(error => { document.documentElement.dataset.containerTest = 'FAIL'; const out = document.createElement('pre'); out.id = 'container-test-error'; out.textContent = error.stack; document.body.appendChild(out); });</script>`;
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-container-'));
(async () => {
  try {
    const file = path.join(temp, 'test.html');
    fs.writeFileSync(file, html.replace('<script>', () => setup + '<script>').replace('</body>', () => run + '</body>'));
    const output = await new Promise((resolve, reject) => execFile(chrome, ['--headless=new', '--disable-gpu', '--no-first-run', '--allow-file-access-from-files', '--virtual-time-budget=20000', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', 'file://' + file], { maxBuffer: 64 << 20, timeout: 60000 }, (error, stdout) => error && !stdout ? reject(error) : resolve(stdout)));
    if (!output.includes('data-container-test="PASS"')) {
      const match = output.match(/<pre id="container-test-error">([\s\S]*?)<\/pre>/);
      throw Error(match ? match[1] : 'container test did not finish');
    }
    console.log('PASS: container deployment, docker run import, edit page, image update and rollback.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 5 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
