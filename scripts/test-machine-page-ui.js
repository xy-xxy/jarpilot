// node scripts/test-machine-page-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
// Home page, machine tabs, service filters, deleting a service with its files,
// the Nacos startup mode and mounting disks.
const fs = require('fs'), os = require('os'), path = require('path');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
// Last-update times in the browser's own time zone, so the shown text does not depend on where the test runs.
const at = (y, mo, d, h, mi, se) => new Date(y, mo - 1, d, h, mi, se).getTime();
window.mp = { server: { process_mem: 50331648, online_users: 2, online_sessions: 3, tls_expires_at: new Date(Date.now() + 20.5 * 86400000).toISOString() },
  sysinfo: { cpu_percent:37.4, num_cpu:16, cpu_cores:Array.from({ length:16 }, (_, i) => i * 6), load:[18.42, 12.05, 9.8], mem_total:68719476736, mem_used:44023414784, swap_total:8589934592, swap_used:5583457485, disk_total:53687091200, disk_used:50465865728,
    physical_disks:[{ name:'vda', size:53687091200, used:33285996544 }, { name:'vdb', size:536870912000, used:128849018880 }], mounts:[{ path:'/data/a/very/long/mount/point', used:493921239040, available:32212254720, total:536870912000 }, { path:'/', used:33285996544, available:18253611008, total:53687091200 }],
    disk_io:{ device:'vda1', read_bps:1200000, write_bps:8100000, latency_ms:12.4, operations_ps:1342, pressure_some:10.2, sampled:true }, network_io:{ receive_bps:2300000, send_bps:12500000, receive_errors:0, send_errors:0, receive_drops:12345, send_drops:0, drops_available:true, sampled:true }, tcp:{ established:12894, time_wait:3521 }, os:'linux', os_name:'Kylin Linux Advanced Server', os_version:'V10 (Halberd)', os_bits:64, kernel_version:'4.19.90-89.11.v2401.ky10.aarch64', uptime_sec:10627200 },
  calls: [], confirms: [], confirmAnswer: true, role: 'admin', removeResult: { result:'ok', removed:['/agent/apps/app'], failed:[] }, mountError: '', diskReads: 0, nacosDbError: '',
  nacosDb: { db:{ type:'' }, password_set:false, mode:'standalone', revision:'rev-a' },
  nacosTest: { ok:true, version:'16.4 <b>x</b>', latency_ms:3, tables:'none', script:'conf/pg-schema.sql', missing:['JDBC 驱动（x）'] },
  files: { 'nacos|bin/startup.sh': '#!/bin/bash\\n# export MODE="cluster"\\nexport MODE="cluster"\\nif [ "\${MODE}" = "standalone" ]; then :; fi\\n', 'nacos|conf/application.properties': 'nacos.console.port=8080\\n#db.num=1\\nnacos.core.auth.enabled=true\\n' },
  plan: { revision: 'rev-1', items: [
    { id:'program', label:'程序目录', path:'/agent/apps/app', files:3, bytes:2048 },
    { id:'data-cache', label:'持久化数据', path:'/agent/cache/app', files:9, bytes:4096, partial:true, data:true },
    { id:'external', label:'启动程序', path:'/usr/bin/<b>x</b>', blocked:'可能与其它软件共用' } ] },
  disks: { supported:true, filesystems:['xfs','ext4'], suggested:['/data','/data1'], volumes:[
    { name:'vda', device:'/dev/vda', type:'disk', size:42949672960 },
    { name:'vda1', device:'/dev/vda1', parent:'vda', type:'part', size:42949672960, fstype:'xfs', uuid:'root', mount_point:'/', used:5, available:35, persistent:true },
    { name:'vdb', device:'/dev/vdb', type:'disk', size:536870912000, action:'format' },
    { name:'vdc', device:'/dev/vdc', type:'disk', size:107374182400, fstype:'ext4', uuid:'vdc-uuid', action:'mount' },
    { name:'vdd', device:'/dev/vdd', type:'disk', size:107374182400, fstype:'LVM2_member', blocked:'LVM 物理卷，请在机器上管理' },
    { name:'vde', device:'/dev/vde', type:'disk', size:107374182400, fstype:'xfs', uuid:'vde-uuid', mount_point:'/srv/pics', used:10, available:90, action:'persist' },
    { name:'vdf', device:'/dev/vdf', type:'disk', size:214748364800, fstype:'ext4', uuid:'vdf-uuid', mount_point:'/srv/logs', mount_read_only:true, used:20, available:180, persistent:true, actions:['remount','unmount','reformat'] },
    { name:'vdg', device:'/dev/vdg', type:'disk', size:107374182400, fstype:'xfs', uuid:'vdg-uuid', mount_point:'/opt/agent', used:5, available:95, persistent:true, actions:['remount'] } ] },
  services: [
    { name:'app', label:'<img src=x onerror="window.injected=1">', state:'running', healthy:true, pid:10, mem_rss:1048576, uptime_sec:60, restarts:0, jar:'/agent/apps/app/app.jar', health_target:'8080', web_dirs:[], backend_updated_at:at(2026, 12, 18, 16, 30, 45) },
    { name:'broken', state:'failed', last_error:'exit status 1', restarts:9, jar:'/agent/apps/broken/broken.jar', backend_updated_at:at(2026, 12, 17, 9, 5, 7) },
    { name:'sick', label:'<img src=y onerror="window.injected=1">', state:'running', healthy:false, pid:12, restarts:0, jar:'/x/sick.jar', health_target:'http://127.0.0.1:9090/health' },
    { name:'idle', state:'stopped', restarts:0, jar:'/x/idle.jar', web_dirs:['/www/idle-a', '/www/idle"><img src=z onerror="window.injected=1">'],
      backend_updated_at:at(2026, 12, 1, 8, 0, 0), frontend_updated_at:at(2026, 12, 18, 17, 0, 59), web_updated_at:{ '/www/idle-a':at(2026, 12, 18, 17, 0, 59) } },
    { name:'site', frontend_only:true, state:'stopped', restarts:0, jar:'', web_dirs:['/www/site'], frontend_updated_at:at(2026, 11, 30, 23, 59, 1) },
    { name:'nacos', kind:'nacos', label:'Nacos 3.x', state:'backoff', last_error:'exit status 1', restarts:4, jar:'/agent/apps/nacos/nacos/target/nacos-server.jar', backend_updated_at:at(2025, 1, 2, 3, 4, 5) } ] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { mp.confirms.push(text); return mp.confirmAnswer; };
window.fetch = async (url, options = {}) => {
  const body = typeof options.body === 'string' ? JSON.parse(options.body) : undefined, method = options.method || 'GET';
  mp.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: mp.role, username: 'admin' });
  if (url === '/api/nodes') return response([
    { id:'n1', name:'web-01', ip:'192.0.2.11', os:'linux', arch:'amd64', version:'0.64.0', data_dir:'/agent', online:true, service_update_times:true, file_manage:true, remove_files:true, disk_mount:true, nacos_mode:true, nacos_database:true, nacos_install:true, nacos_manage:true, existing_services:true, services: mp.services },
    { id:'n2', name:'old-02', ip:'192.0.2.12', os:'linux', arch:'amd64', version:'0.63.1', data_dir:'/agent', online:true, nacos_install:true, existing_services:true, services:[{ name:'app', state:'stopped', restarts:0, jar:'/x/app.jar' }] },
    { id:'n3', name:'off-03', ip:'192.0.2.13', os:'linux', arch:'amd64', version:'0.64.0', data_dir:'/agent', online:false, services:[] } ]);
  if (url === '/api/server/info') return response({ version:'0.64.0', sysinfo:mp.sysinfo, upgrade:{ supported:false }, ...mp.server });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/operations') return response({ active: [], recent: [], upgrade: { state:'idle' } });
  if (url.startsWith('/api/events')) return response({ events: [], pending: 0 });
  if (url === '/api/machines/sysinfo') return response({ machines:{ n1:mp.sysinfo, n2:mp.sysinfo }, sampled_at:'2026-12-17 10:00:00' });
  if (url.endsWith('/sysinfo')) return response({ ...mp.sysinfo, clock_offset_ms:-192000 });
  if (url === '/api/nodes/n1/disks') { mp.diskReads++; return response(mp.disks); }
  if (url === '/api/nodes/n1/disks/dirs') return response({ path: body.path, usable: body.path === '/srv/new', dirs: body.path === '/' ? [{ name:'data', path:'/data', usable:true }, { name:'etc', path:'/etc', reason:'不能挂载到系统目录 /etc' }, { name:'opt', path:'/opt', reason:'目录不是空的' }] : [] });
  if (url === '/api/nodes/n1/disks/mount') {
    if (mp.mountError) return response({ error: mp.mountError }, 502);
    const vol = mp.disks.volumes.find(v => v.device === body.device);
    return response({
      device: body.device,
      mount_point: body.action === 'unmount' ? '' : (body.mount_point || (vol && vol.mount_point) || '/srv/pics'),
      previous_point: vol && vol.mount_point || undefined,
      fstype: body.fstype || (vol && vol.fstype) || 'ext4',
      uuid: (body.action === 'format' || body.action === 'reformat') ? 'new' : ((vol && vol.uuid) || 'new'),
      formatted: body.action === 'format' || body.action === 'reformat',
      unmounted: body.action === 'unmount',
      persistent: body.action === 'persist' || !!body.persistent
    });
  }
  const m = url.match(/^\\/api\\/nodes\\/(n\\d)\\/services\\/([^/?]+)(.*)$/);
  if (m) {
    const name = decodeURIComponent(m[2]), rest = m[3];
    if (rest === '/remove-plan') return response(mp.plan);
    if (rest === '/nacos/database') {
      if (body.op === 'get') return response(mp.nacosDb);
      if (body.op === 'test' || body.op === 'init') return response(Object.assign({}, mp.nacosTest, body.op === 'init' ? { tables:'ready', created:13 } : {}));
      if (mp.nacosDbError && !body.force) return response({ error: mp.nacosDbError }, 502);
      return response(mp.nacosDb);
    }
    if (method === 'DELETE') return response(mp.removeResult);
    if (rest.startsWith('/files/read')) { const c = mp.files[name + '|' + body.path]; return c === undefined ? response({ error:'文件不存在' }, 502) : response({ path: body.path, content: c }); }
    if (rest.startsWith('/files/write')) { mp.files[name + '|' + body.path] = body.content; return response({ result:'ok' }); }
    if (rest.startsWith('/files')) return response({ tree:true, path:'', files:[] });
    if (rest.startsWith('/backups')) return response({ backups: [] });
    if (rest.startsWith('/remote-web')) return response({ links: [] });
    if (/^\\/(start|stop|restart)$/.test(rest)) return response({ result:'ok' });
  }
  if (url === '/api/nodes/n1/nacos/database') return response(mp.nacosTest);
  if (url.endsWith('/nginx')) return response({ configured:false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  return response({});
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const tick = (n = 8) => new Promise(resolve => { let i = 0; const step = () => ++i >= n ? resolve() : setTimeout(step, 0); step(); });
  const el = id => document.getElementById(id), rows = () => [...document.querySelectorAll('#svcTbody tr[data-service]')].map(row => row.dataset.service);
  const type = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('input', { bubbles: true })); };
  const visible = id => el(id) && !el(id).closest('[hidden]') && el(id).getClientRects().length > 0;
  const posts = end => mp.calls.filter(c => c.url.endsWith(end) && c.method === 'POST');
  await refresh(); await tick(); await loadEvents();

  // ---- home ----
  const order = ['svData', 'batchUpWrap', 'dialWrap', 'operationWrap'];
  assert(!el('main').querySelector('#eventsWrap, #homeProblems'), 'alerts are still on the home page');
  assert(order.every(visible) && !el('homeTabs') && order.every((id, i) => !i || el(order[i - 1]).getBoundingClientRect().bottom <= el(id).getBoundingClientRect().top), 'home page is not one page in order: ' + order.map(id => id + '=' + visible(id)));
  assert(!document.querySelector('.batch-platform-grid') && el('dialBody').hidden && el('batchUpWrap').offsetHeight <= 70, 'upgrade and dial cards are not compact by default');
  document.querySelector('#batchUpWrap h2').click(); assert(document.querySelector('.batch-platform-grid') && localStorage.getItem('jp_batch_open') === '1', 'opening the upgrade card is not remembered');
  document.querySelector('#batchUpWrap h2').click(); assert(localStorage.getItem('jp_batch_open') === '0', 'closing the upgrade card is not remembered');
  // The current problems head the alert drawer, opened from the header.
  openEventsDrawer(); await tick();
  const problems = el('homeProblems').textContent, chips = [...document.querySelectorAll('.home-problem')];
  assert(problems.includes('当前异常 4 项') && chips.length === 4 && problems.includes('off-03') && problems.includes('不健康') && !problems.includes('idle'), 'problem line is wrong: ' + problems);
  assert(chips.some(chip => chip.title.includes('exit status 1')) && !el('homeProblems').querySelector('img') && !window.injected, 'problem reason is missing or executed markup');
  renderMain(); assert(document.querySelector('.home-problem') === chips[0], 'refresh replaced unchanged problem buttons');
  const healthy = nodes; nodes = nodes.map(n => ({ ...n, online: true, services: [] })); renderHomeProblems(); assert(el('homeProblems').hidden, 'problem line stays without problems');
  nodes = []; renderHomeProblems(); assert(visible('homeEmpty'), 'no hint without machines'); nodes = healthy; renderHomeProblems(); assert(!visible('homeEmpty') && visible('homeProblems'), 'hint stays with machines');
  // On a machine page the drawer still follows the current problems.
  selNode('n2'); await tick(); nodes = nodes.map(n => ({ ...n, online: true, services: [] })); renderMain(); assert(el('homeProblems').hidden, 'drawer kept stale problems on a machine page'); nodes = healthy; renderMain(); goHome(); await tick();
  closeDrawers();
  // Many dial addresses scroll inside the card at a fixed height.
  const savedDial = dialEndpoints; dialEndpoints = Array.from({ length: 40 }, (_, i) => '10.0.0.' + (i + 1) + ':7701'); renderDial(); toggleDial();
  const dialRows = el('dialRows');
  assert(dialRows.offsetHeight <= 302 && dialRows.scrollHeight > 1000 && getComputedStyle(dialRows.querySelector('thead th')).position === 'sticky', 'many dial addresses push the home page: ' + dialRows.offsetHeight);
  toggleDial(); dialEndpoints = savedDial; renderDial();
  openAddNode(); await tick(); assert(!el('dialBody').hidden && document.activeElement === el('dialEp'), 'adding a machine does not open the dial card'); toggleDial();
  assert(el('operationWrap').textContent.includes('当前没有进行中的用户操作'), 'operations were not read');
  selNode('n2'); goHome(); assert(!el('operationWrap').textContent.includes('正在读取'), 'returning home hides the operations already read');
  // ---- controller cards ----
  goHome(); nodes[0].latency_probe = nodes[1].latency_probe = true; nodes[0].latency_ms = 2; nodes[1].latency_ms = 41; await tick(); await loadServerInfo();
  const tiles = box => Object.fromEntries([...document.querySelectorAll('#' + box + ' .sit')].map(tile => [tile.querySelector('.sit-l').textContent.replace(' ›', ''), tile.querySelector('.sit-v').innerText]));
  const clipped = box => [...document.querySelectorAll('#' + box + ' .sit-v')].filter(value => value.scrollHeight > value.clientHeight + 1 || value.scrollWidth > value.clientWidth + 1).map(value => value.parentElement.querySelector('.sit-l').textContent);
  const server = tiles('svData');
  // Before the first reading the tiles are drawn empty at full size, so the page below does not jump.
  const serverHeight = el('svData').offsetHeight, metaHeight = el('svMeta').offsetHeight;
  el('svData').innerHTML = infoTilesSkeleton(serverInfoTiles.concat(homeTileLabels()), '控制端信息采集中…'); el('svMeta').innerHTML = '<div class="sv-meta-skeleton"><span class="skel"></span></div>';
  assert(el('svData').querySelectorAll('.sit-skeleton').length === 12 && el('svData').offsetHeight === serverHeight && Math.abs(el('svMeta').offsetHeight - metaHeight) <= 1, 'server skeleton is not the size of the tiles: ' + el('svData').offsetHeight + '/' + serverHeight + ' ' + el('svMeta').offsetHeight + '/' + metaHeight);
  await loadServerInfo(); assert(!el('svData').querySelector('.sit-skeleton') && el('svData').querySelectorAll('.sit').length === 12, 'server skeleton not replaced');
  // Text selected for copying is not replaced by the periodic refreshes; a refresh the user asks for still runs.
  const select = node => { const range = document.createRange(); range.selectNodeContents(node); getSelection().removeAllRanges(); getSelection().addRange(range); };
  const selectedTile = document.querySelector('#svData .sit-v'); select(selectedTile);
  assert(selectingIn(el('svData')) && !selectingIn(el('batchUpWrap')), 'the selection is not placed');
  const shownNodes = nodes; await loadServerInfo(true); await refresh(false, true); await tick(); nodes = shownNodes;
  assert(selectedTile.isConnected && String(getSelection()).trim(), 'a periodic refresh replaced the selected text');
  await loadServerInfo(); assert(!selectedTile.isConnected, 'a refresh the user asked for was held back');
  getSelection().removeAllRanges(); assert(!selectingIn(el('svData')), 'a cleared selection still holds refreshes back');
  assert(Object.keys(server).join() === 'CPU,内存,物理磁盘,磁盘 I/O,网络,机器连接,系统信息,传输限速,告警事件,操作记录,MCP 接入,下级控制端', 'controller cards are wrong: ' + Object.keys(server));
  // Alerts, MCP and child Servers are tiles of the Server card; each opens its drawer, and none is a card of its own on the home page.
  assert(server['传输限速'].includes('不限速') && server['告警事件'].includes('当前异常 4 项') && !el('main').querySelector('#eventsWrap, #mcpWrap, #childrenWrap'), 'alert tile or home cards wrong: ' + server['告警事件']);
  for (const [tile, drawer, inside] of [['svMachinesTile', 'machinesDrawer', 'machinesWrap'], ['svAlertTile', 'eventsDrawer', 'eventsWrap'], ['svAuditTile', 'auditDrawer', 'auditWrap'], ['svMcpTile', 'mcpDrawer', 'mcpWrap'], ['svChildTile', 'childrenDrawer', 'childrenWrap']]) {
    el(tile).dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); await tick();
    assert(el(drawer).classList.contains('open') && el(drawer).contains(el(inside)), tile + ' did not open ' + drawer);
    // Only the list scrolls; what is around it stays in view.
    for (let i = 0; i < 20 && !el(drawer).querySelector('.drawer-list'); i++) await tick();
    const list = el(drawer).querySelector('.drawer-list'), body = el(drawer).querySelector('.d-body');
    // The operation record has no rows here; test-service-layout-ui checks it with rows.
    assert(list || drawer === 'auditDrawer', drawer + ' has no list of its own');
    if (list) {
      const filler = document.createElement('div'); filler.style.height = '3000px'; list.appendChild(filler); list.scrollTop = 4000;
      const frame = el(drawer).getBoundingClientRect(), first = [...body.querySelectorAll('*')].find(node => !list.contains(node) && !node.contains(list) && node.getClientRects().length);
      const box = first && first.getBoundingClientRect();
      assert(list.scrollTop > 0 && body.scrollTop === 0 && list.getBoundingClientRect().bottom <= frame.bottom + 1, drawer + ': the list does not scroll on its own');
      assert(!first || box.top >= frame.top && box.bottom <= frame.bottom, drawer + ': what is around the list scrolled away');
      filler.remove(); list.scrollTop = 0;
    }
    closeDrawers();
  }
  assert(el('svData').querySelectorAll('.sit-open[role="button"][tabindex="0"]').length === 6, 'the drawer tiles are not keyboard buttons');
  assert(!el('main').querySelector('#auditWrap'), 'the operation record is still a card of the home page');
  assert(server['机器连接'].includes('2 / 3') && server['机器连接'].includes('1 离线') && server['机器连接'].includes('平均延迟 22 ms') && server['机器连接'].includes('最慢 old-02 41 ms') && server['机器连接'].includes('1 台版本不一致'), 'connection card is wrong: ' + server['机器连接']);
  assert(server['CPU'].includes('负载 18.4 · 12.1 · 9.80') && server['内存'].includes('可用 23.0 GB') && server['内存'].includes('交换：5.2 GB') && server['物理磁盘'].includes('94%') && server['磁盘 I/O'].includes('1342 次/秒') && server['网络'].includes('连接 1.3 万 · TW 3521') && !server['系统信息'].includes('比控制端'), 'controller values are missing: ' + JSON.stringify(server));
  const meta = el('svMeta').innerText;
  assert(meta.includes('进程内存 48 MB') && meta.includes('数据目录剩余 3.0 GB（6%）') && meta.includes('在线账号 2 个') && meta.includes('TLS 证书剩余 20 天') && el('svMeta').querySelector('.err-text').textContent.includes('数据目录'), 'controller facts are wrong: ' + meta);
  nodes[0].latency_error = true; const slowest = document.querySelector('#svMachinesTile .sit-link');
  slowest.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); await tick(); assert(!machinesDrawerOpen(), 'Enter on the slowest machine opened the list of all machines');
  slowest.click(); await tick(); assert(selId === 'n2' && !machinesDrawerOpen(), 'slowest machine does not open, or the list of all machines opened too'); goHome(); await tick(); await loadServerInfo();
  document.querySelector('#svMachinesTile .sit-l').click(); await tick(); assert(machinesDrawerOpen() && el('machinesWrap').querySelectorAll('tbody tr').length === 3, 'the rest of the connection card does not open the list of all machines'); closeDrawers(); await tick(); await loadServerInfo();
  assert(tiles('svData')['机器连接'].includes('1 台超时') && !tiles('svData')['机器连接'].includes('最慢'), 'timeouts are not shown: ' + tiles('svData')['机器连接']);
  mp.server = { tls_expires_at: new Date(Date.now() - 86400000).toISOString() }; mp.sysinfo = { ...mp.sysinfo, load: undefined, swap_total: 0, mounts: undefined, tcp: undefined, disk_io: undefined }; await loadServerInfo();
  assert(el('svMeta').innerText.includes('TLS 证书已过期') && !/在线账号|进程内存/.test(el('svMeta').innerText) && !/负载|最满|连接 \d|交换/.test(el('svData').innerText) && tiles('svData')['磁盘 I/O'].includes('不可用'), 'missing values are not left out: ' + el('svData').innerText);
  mp.server = { tls_error: '证书文件夹 /data/certs 里有证书 a.crt，但没有私钥（.key 文件）。<b>x</b>' }; await loadServerInfo();
  const tlsOff = [...el('svMeta').querySelectorAll('.err-text')].find(span => span.textContent.startsWith('HTTPS 未启用：'));
  assert(tlsOff && tlsOff.textContent.includes('没有私钥') && tlsOff.textContent.includes('<b>x</b>') && !el('svMeta').querySelector('b'), 'why HTTPS is off is not shown, or not escaped: ' + el('svMeta').innerHTML);
  mp.server = { tls_expires_at: new Date(Date.now() + 5 * 86400000).toISOString(), tls_cert_file: '/data/certs/server.crt' }; await loadServerInfo();
  assert(el('svMeta').querySelector('[title*="/data/certs/server.crt"]') && !el('svMeta').innerText.includes('HTTPS 未启用'), 'the certificate in use is not named: ' + el('svMeta').innerHTML);
  openProblem('n1'); await tick();
  assert(selId === 'n1' && rows().join() === 'broken,nacos,sick', 'opening a problem did not show the failing services: ' + rows());
  setServiceFilter('all');

  // ---- machine cards ----
  mp.sysinfo = { ...mp.sysinfo, load:[0.5, 1, 1], swap_total:8589934592, swap_used:0, mounts:[{ path:'/data/a/very/long/mount/point', used:9, available:1, total:10, inode_percent:97.2 }], tcp:{ established:3, time_wait:-1 }, disk_io:{ device:'vda1', read_bps:1, write_bps:1, latency_ms:12.4, operations_ps:1342, pressure_some:10.2, sampled:true } };
  siBusyNode = ''; await pollSysInfo(); siBusyNode = ''; await pollSysInfo();
  const machine = tiles('siData');
  const machineHeight = el('siData').offsetHeight;
  el('siData').innerHTML = infoTilesSkeleton(machineInfoTiles, '机器信息采集中…');
  assert(el('siData').querySelectorAll('.sit-skeleton').length === 7 && el('siData').offsetHeight === machineHeight, 'machine skeleton is not the size of the tiles: ' + el('siData').offsetHeight + '/' + machineHeight);
  await pollSysInfo(); assert(!el('siData').querySelector('.sit-skeleton') && el('siData').querySelectorAll('.sit').length >= 7, 'machine skeleton not replaced');
  const machineTile = document.querySelector('#siData .sit-v'); select(machineTile);
  const machineNodes = nodes; await pollSysInfo(true); await refresh(false, true); await tick(); nodes = machineNodes;
  assert(machineTile.isConnected && String(getSelection()).trim(), 'a periodic refresh replaced the selected machine reading');
  getSelection().removeAllRanges(); await pollSysInfo(true); assert(!machineTile.isConnected, 'machine readings stay frozen after the selection is cleared');
  const shownMachine = selId; selNode('n3'); await tick();
  assert(!el('siData').querySelector('.sit-skeleton') && el('siData').textContent.includes('节点离线'), 'an offline machine shows a skeleton: ' + el('siData').textContent);
  selNode(shownMachine); await tick(); await pollSysInfo();
  assert(Object.keys(machine).join() === 'CPU,内存,物理磁盘,磁盘 I/O,网络,受管服务,系统信息', 'machine cards changed: ' + Object.keys(machine));
  assert(machine['CPU'].includes('负载 0.50') && machine['内存'].includes('交换：0') && machine['物理磁盘'].includes('文件数 98%') && machine['磁盘 I/O'].includes('1342 次/秒') && machine['网络'].includes('连接 3') && !machine['网络'].includes('TW') && machine['系统信息'].includes('比控制端慢 3 分 12 秒'), 'machine values are missing: ' + JSON.stringify(machine));
  assert(machine['受管服务'].includes('2 个运行中') && machine['受管服务'].includes('3 异常') && machine['受管服务'].includes('重启 13 次'), 'service card is wrong: ' + machine['受管服务']);
  setServiceFilter('all'); document.querySelector('#siData .sit-problem').click(); await tick(); assert(rows().join() === 'broken,nacos,sick', 'problem count does not filter the services: ' + rows()); setServiceFilter('all');
  el('siData').style.width = '980px'; siBusyNode = ''; await pollSysInfo();
  assert(!clipped('siData').length && [...document.querySelectorAll('#siData .sit')].every(tile => tile.offsetHeight === 118), 'card contents are cut off: ' + clipped('siData')); el('siData').style.width = '';

  // ---- machine tabs and service list ----
  assert(visible('nodePanelServices') && !visible('nodePanelProxy') && !visible('dbWrap') && !visible('nodePanelHistory'), 'machine tabs overlap');
  for (const [key, panel] of [['proxy', 'nodePanelProxy'], ['database', 'dbWrap'], ['services', 'nodePanelServices']]) { setNodeTab(key); await tick(); assert(visible(panel), key + ' tab is empty'); }
  assert(el('nodeTabs').textContent.includes('3 异常'), 'problem count missing on the service tab: ' + el('nodeTabs').textContent);
  const cells = name => [...document.querySelectorAll('[data-service="' + name + '"] > td')], cell = (name, label) => cells(name).find(td => td.dataset.label === label)?.textContent.trim();
  assert([...document.querySelectorAll('#serviceTable thead th')].slice(1).map(th => th.textContent.replace(/[?▲▼]/g, '')).join() === '服务,状态,健康,PID,端口,内存,运行时长,重启,文件,最后更新,操作', 'columns are wrong');
  const facts = name => ['状态', '健康', 'PID', '端口'].map(label => cell(name, label)).join('|');
  assert(facts('app') === '运行中|健康|10|8080' && facts('sick') === '运行中|不健康|12|9090' && facts('idle') === '已停止|—|—|—' && facts('site') === '前端站点|—|—|—', 'state, health, PID and port are not separate: ' + ['app', 'sick', 'idle', 'site'].map(facts));
  assert(facts('broken') === '已失败|||—' && cell('broken', '原因') === 'exit status 1', 'failure reason is missing: ' + facts('broken'));
  assert(rows().every(name => cells(name).reduce((sum, td) => sum + td.colSpan, 0) === serviceColumns.length), 'a row does not fill every column');
  assert([...document.querySelectorAll('#serviceTable thead th')].every(th => !th.dataset.sort || th.dataset.sort === th.dataset.col) && document.querySelectorAll('#serviceTable col').length === serviceColumns.length, 'column widths are attached to the wrong headings');
  for (const [target, want] of [['8080', '8080'], ['127.0.0.1:9000', '9000'], ['http://u:p@192.0.2.1:49780/health?a=1', '49780'], ['https://example.invalid/health', '443'], ['http://example.invalid', '80'], ['[::1]:6379', '6379'], ['', ''], [undefined, '']]) assert(servicePort(target) === want, 'port of ' + target + ' is ' + servicePort(target));
  setSort('port'); setSort('port'); assert(rows().slice(0, 2).join() === 'sick,app', 'sorting by port shows ' + rows()); setSort('pid'); setSort('pid'); assert(rows().slice(0, 2).join() === 'sick,app', 'sorting by PID shows ' + rows()); setSort('pid');
  assert(!document.querySelector('#svcTbody img') && !window.injected, 'service label executed markup');
  for (const [key, want] of [['running', 'app'], ['stopped', 'idle'], ['problem', 'broken,nacos,sick']]) { setServiceFilter(key); assert(rows().join() === want, key + ' filter shows ' + rows()); }
  type('svcSearch', 'zzz'); assert(rows().length === 0 && el('svcTbody').textContent.includes('没有符合条件') && document.querySelector('#svcTbody td').colSpan === serviceColumns.length, 'empty filter result is unexplained');
  clearServiceFilters(); assert(rows().length === 6 && el('svcSearch').value === '', 'filters were not cleared');
  const table = el('serviceTable'), last = table.querySelector('tbody td.svc-actions');
  assert(getComputedStyle(last).position === 'sticky' && last.getBoundingClientRect().right <= el('main').getBoundingClientRect().right + 1, 'action column is off screen');
  assert([...table.querySelectorAll('tbody tr')].every(row => row.offsetHeight <= 64), 'service rows are too tall');
  assert(serviceColumns.reduce((sum, column) => sum + column.width, 0) === 1250 && serviceColumns.map(column => column.key).slice(-3).join() === 'jar,updated_at,actions', 'default columns changed: ' + serviceColumns.map(column => column.key + ':' + column.width));

  // ---- last-update times ----
  const updated = name => cells(name).find(td => td.dataset.label === '最后更新'), lines = name => [...updated(name).children].map(line => line.className + '=' + line.textContent);
  assert(lines('app').join() === 'svc-file=后端 2026-12-18 16:30' && updated('app').firstElementChild.title === '后端 /agent/apps/app/app.jar：2026-12-18 16:30:45', 'JAR-only service time is wrong: ' + lines('app') + ' / ' + updated('app').firstElementChild.title);
  assert(lines('idle').join() === 'svc-file=后端 2026-12-01 08:00,svc-sub=前端 2026-12-18 17:00', 'backend and frontend times are not on two lines: ' + lines('idle'));
  const idleTip = updated('idle').querySelector('.svc-sub').title;
  assert(idleTip === '后端 /x/idle.jar：2026-12-01 08:00:00\\n前端 /www/idle-a：2026-12-18 17:00:59\\n前端 /www/idle"><img src=z onerror="window.injected=1">：目录不存在', 'per-directory tooltip is wrong: ' + JSON.stringify(idleTip));
  assert(!updated('idle').querySelector('img') && !window.injected, 'a web directory name executed markup in the last-update cell');
  assert(lines('site').join() === 'svc-file=前端 2026-11-30 23:59' && updated('site').firstElementChild.title === '前端 /www/site：2026-11-30 23:59:01', 'frontend-only site time is wrong: ' + lines('site') + ' / ' + updated('site').firstElementChild.title);
  assert(lines('sick').join() === 'svc-file=后端 —' && updated('sick').firstElementChild.title === '后端 /x/sick.jar：未找到文件', 'missing backend time is not explained: ' + lines('sick'));
  const lineTops = name => ['.svc-file', '.svc-sub'].map(selector => [cells(name).find(td => td.dataset.label === '文件'), updated(name)].map(td => Math.round(td.querySelector(selector).getBoundingClientRect().top)));
  assert(lineTops('idle').every(([file, time]) => file === time), 'time lines are not level with the file lines: ' + JSON.stringify(lineTops('idle')));
  const oldNode = nodes.find(n => n.id === 'n2'), oldCell = document.createElement('div');
  oldCell.innerHTML = serviceUpdatedCell(oldNode, oldNode.services[0]);
  assert(oldCell.textContent === '—' && oldCell.firstElementChild.title.includes('升级该机器 Agent'), 'an old Agent does not explain the missing times: ' + oldCell.innerHTML);
  oldCell.innerHTML = serviceUpdatedCell(nodes.find(n => n.id === 'n1'), { name:'redis', state:'stopped', jar:'', exec:['redis-server'] });
  assert(oldCell.textContent === '—', 'a program found on PATH shows a backend time line: ' + oldCell.innerHTML);
  // A PATH command with web_dirs shows only its frontend line, level with the single file line.
  const pathWeb = { name:'cmd', state:'stopped', jar:'', exec:['nginx'], web_dirs:['/www/cmd'], frontend_updated_at:at(2026, 12, 18, 17, 0, 59), web_updated_at:{ '/www/cmd':at(2026, 12, 18, 17, 0, 59) } };
  oldCell.innerHTML = serviceUpdatedCell(nodes.find(n => n.id === 'n1'), pathWeb);
  assert(oldCell.children.length === 1 && oldCell.firstElementChild.className === 'svc-file' && oldCell.textContent === '前端 2026-12-18 17:00' && !oldCell.firstElementChild.title.includes('后端'), 'a PATH command with web_dirs shows an extra backend line: ' + oldCell.innerHTML);
  // Non-finite or out-of-range times render as missing, never as NaN, and sort as unknown.
  const badTimes = { name:'bad', state:'stopped', jar:'/x/bad.jar', web_dirs:['/www/bad'], backend_updated_at:9e15, frontend_updated_at:Infinity, web_updated_at:{ '/www/bad':'soon' } };
  oldCell.innerHTML = serviceUpdatedCell(nodes.find(n => n.id === 'n1'), badTimes);
  assert([...oldCell.children].map(line => line.textContent).join() === '后端 —,前端 —' && !oldCell.innerHTML.includes('NaN') && oldCell.firstElementChild.title.includes('未找到文件') && oldCell.firstElementChild.title.includes('目录不存在'), 'invalid times are rendered: ' + oldCell.innerHTML);
  assert(!serviceStripHtml({ ...badTimes, backend_updated_at:'x', frontend_updated_at:-1 }).includes('更新 ') && !serviceStripHtml(badTimes).includes('NaN'), 'drawer summary shows invalid times');
  assert(serviceUpdatedAt(badTimes) === 0 && serviceUpdatedAt({ backend_updated_at:NaN, frontend_updated_at:at(2026, 1, 1, 0, 0, 0) }) === at(2026, 1, 1, 0, 0, 0) && fmtUpdatedShort(-Infinity) === '—' && fmtUpdatedFull(8.65e15) === '—', 'invalid times are not ignored');
  setSort('updated_at'); assert(rows().join() === 'sick,nacos,site,broken,app,idle' && el('si_updated_at').textContent === '▲', 'ascending last-update sort shows ' + rows());
  setSort('updated_at'); assert(rows().join() === 'idle,app,broken,site,nacos,sick' && el('si_updated_at').textContent === '▼', 'descending last-update sort shows ' + rows());
  setSort('updated_at'); assert(!el('si_updated_at').textContent, 'last-update sort was not cleared');
  // The service drawer's summary shows the same times, on phones too.
  assert(serviceStripHtml(mp.services.find(s => s.name === 'idle')).includes('后端更新 2026-12-01 08:00') && serviceStripHtml(mp.services.find(s => s.name === 'idle')).includes('前端更新 2026-12-18 17:00')
    && serviceStripHtml(mp.services.find(s => s.name === 'site')).includes('前端更新 2026-11-30 23:59') && !serviceStripHtml(mp.services.find(s => s.name === 'sick')).includes('更新 '), 'drawer summary times are wrong');

  // ---- deleting a service ----
  removeSvc('app'); await tick();
  assert(el('removeServiceDialog').open && document.querySelector('input[name="removeMode"][value="keep"]').checked && !document.querySelector('.remove-items'), 'deletion does not keep files by default');
  assert(el('removeServiceSubmit').textContent === '移除服务' && !el('removeServiceSubmit').disabled, 'keeping files needs no further confirmation');
  await submitRemoveSvc(); await tick();
  let deletion = mp.calls.filter(c => c.method === 'DELETE').pop();
  assert(deletion.url === '/api/nodes/n1/services/app' && !el('removeServiceDialog').open, 'definition-only removal sent ' + deletion.url);
  removeSvc('app'); await tick(); setRemoveMode('files');
  const boxes = [...document.querySelectorAll('.remove-item input')];
  assert(boxes.map(box => box.value + (box.checked ? '*' : '')).join() === 'program*,data-cache', 'only the program may be preselected: ' + boxes.map(b => b.value));
  assert(document.querySelector('.remove-blocked').textContent.includes('可能与其它软件共用') && !document.querySelector('.remove-blocked b b') && document.querySelector('.remove-items').textContent.includes('至少 9 个文件'), 'kept or large items are not explained');
  assert(el('removeServiceSubmit').disabled, 'files can be deleted without typing the name');
  type('removeConfirmName', 'ap'); assert(el('removeServiceSubmit').disabled, 'a partial name was accepted');
  const deletes = mp.calls.filter(c => c.method === 'DELETE').length; await submitRemoveSvc(); assert(mp.calls.filter(c => c.method === 'DELETE').length === deletes, 'unconfirmed deletion was sent');
  type('removeConfirmName', 'app'); boxes[0].click(); assert(el('removeServiceSubmit').disabled, 'nothing selected, yet deletion is offered'); boxes[0].click(); boxes[1].click();
  mp.removeResult = { result:'ok', removed:['/agent/apps/app'], failed:[{ path:'/agent/cache/app', error:'<i>busy</i>' }] };
  await submitRemoveSvc(); await tick();
  deletion = mp.calls.filter(c => c.method === 'DELETE').pop();
  assert(deletion.url === '/api/nodes/n1/services/app?items=program,data-cache&revision=rev-1', 'selected files were not sent: ' + deletion.url);
  assert(el('removeServiceDialog').open && el('removeServiceBody').textContent.includes('/agent/cache/app') && el('removeServiceBody').textContent.includes('<i>busy</i>'), 'files that stayed behind are not reported');
  closeRemoveDialog();
  mp.plan.items[0].data = true; mp.plan.items[0].label = '程序目录（含 Nacos 内置数据库，删除后无法恢复）';
  removeSvc('app'); await tick(); setRemoveMode('files');
  assert(document.querySelectorAll('.remove-item input:checked').length === 0 && document.querySelectorAll('.remove-item.remove-data').length === 2 && el('removeServiceSubmit').disabled, 'a program directory holding data is preselected');
  closeRemoveDialog(); delete mp.plan.items[0].data; mp.plan.items[0].label = '程序目录';
  selNode('n2'); await tick(); const before = mp.calls.filter(c => c.url.includes('remove-plan')).length;
  removeSvc('app'); await tick();
  assert(!document.querySelector('input[name="removeMode"]') && el('removeServiceBody').textContent.includes('升级 Agent') && mp.calls.filter(c => c.url.includes('remove-plan')).length === before, 'old Agent offers deleting files');
  closeRemoveDialog();

  // ---- Nacos mode ----
  toggleNacos(true); await tick();
  assert(!document.querySelector('input[name="nacos_mode"]') && el('nacosFields').textContent.includes('升级 Agent'), 'old Agent offers a startup mode');
  closeDrawers(); selNode('n1'); await tick(); toggleNacos(true); await tick();
  assert(nacosModeValue() === 'standalone' && el('nacos_db').hidden, 'Nacos does not default to a mode that starts');
  assert(JSON.stringify(nacosModeFields(true)) === JSON.stringify({ mode:'standalone' }), 'standalone fields are wrong');
  const choose = value => { document.querySelector('input[name="nacos_mode"][value="' + value + '"]').checked = true; nacosModeChanged(); };
  choose('cluster'); assert(!el('nacos_db').hidden && !el('nacos_members_wrap').hidden && nacosModeFields(true) === null, 'cluster without a database can be started');
  assert(nacosModeFields(false).mode === 'cluster', 'cluster cannot be prepared without starting');
  type('nacos_db_host', '10.0.0.9'); type('nacos_db_user', 'nacos'); type('nacos_db_password', ' p=1 ');
  assert(nacosModeFields(true) === null, 'cluster without members can be started');
  type('nacos_members', '10.0.0.1:8848\\n10.0.0.2:8848');
  assert(JSON.stringify(nacosModeFields(true)) === JSON.stringify({ mode:'cluster', db_type:'mysql', db_user:'nacos', db_password:' p=1 ', db_host:'10.0.0.9', db_port:'3306', db_name:'nacos', members:'10.0.0.1:8848\\n10.0.0.2:8848' }), 'cluster fields are wrong');
  choose('standalone-db'); assert(el('nacos_members_wrap').hidden && nacosModeFields(true).mode === 'standalone' && !('members' in nacosModeFields(true)), 'standalone with a database fields are wrong');
  const pick = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('change', { bubbles:true })); };
  for (const [kind, port, name, jars] of [['postgresql', '5432', 'nacos', '3.2.4'], ['oracle', '1521', '', 'ojdbc'], ['sqlserver', '1433', 'nacos', 'mssql-jdbc'], ['dm', '5236', 'NACOS', 'DmJdbcDriver'], ['mysql', '3306', 'nacos', '']]) {
    pick('nacos_db_type', kind);
    assert(el('nacos_db_port').value === port && el('nacos_db_name').value === name && el('nacos_db_jars_wrap').hidden === !jars && el('nacos_db_jars_hint').textContent.includes(jars), kind + ' defaults are wrong');
  }
  pick('nacos_db_type', 'dm'); type('nacos_db_name', ''); assert(nacosModeFields(true).db_name === '', 'a DM schema is optional');
  pick('nacos_db_type', 'oracle'); assert(nacosModeFields(true) === null, 'Oracle without a service name was accepted');
  type('nacos_db_url', 'http://x'); assert(nacosModeFields(true) === null, 'a URL that is not JDBC was accepted');
  type('nacos_db_url', 'jdbc:oracle:thin:@h:1521:ORCL');
  assert(el('nacos_db_host').disabled && JSON.stringify(nacosModeFields(true)) === JSON.stringify({ mode:'standalone', db_type:'oracle', db_user:'nacos', db_password:' p=1 ', db_url:'jdbc:oracle:thin:@h:1521:ORCL' }), 'a JDBC URL does not replace the address');
  pick('nacos_db_type', 'postgresql'); assert(el('nacos_db_url').value === '' && !el('nacos_db_host').disabled, 'the URL of another database stays');
  await testNacosDeployDatabase(); await tick();
  assert(el('nacos_db_result').textContent.includes('连接成功') && el('nacos_db_result').textContent.includes('还没有 Nacos 的表') && el('nacos_db_result').textContent.includes('缺少JDBC 驱动') && !el('nacos_db_result').querySelector('b') && !el('nacos_db_result').querySelector('button'), 'connection test before deployment is wrong: ' + el('nacos_db_result').textContent);
  const jarFiles = new DataTransfer(); jarFiles.items.add(new File(['x'], '驱动.jar')); el('nacos_db_jars').files = jarFiles.files;
  assert(nacosDbJars('nacos_') === null, 'an unusable JAR name was accepted');
  const transfer = new DataTransfer(); transfer.items.add(new File(['x'], 'nacos-server-3.2.4.tar.gz')); el('nacos_file').files = transfer.files; nacosFileChanged();
  assert(el('nacos_major').value === '3', 'version was not taken from the package name');
  closeDrawers(); assert(!el('nacos_db_password'), 'database password stays in the closed drawer');
  await openUpdate('nacos'); await tick(12);
  assert(el('updBody').textContent.includes('当前配置无法启动') && el('updBody').textContent.includes('集群'), 'cluster without a database is not explained: ' + el('updBody').textContent);
  assert(posts('/files/read').length === 2, 'configuration was read more than once'); await loadUpdData(); await tick(); assert(posts('/files/read').length === 2, 'timed refresh re-read audited files');
  await switchNacosMode('standalone'); await tick(12);
  assert(mp.files['nacos|bin/startup.sh'].includes('\\nexport MODE="standalone"\\n') && mp.files['nacos|bin/startup.sh'].includes('# export MODE="cluster"') && mp.files['nacos|bin/startup.sh'].includes('= "standalone" ]'), 'startup script was not switched cleanly');
  assert(posts('/services/nacos/restart').length === 1 && el('updBody').textContent.includes('内置数据库') && !el('updBody').textContent.includes('当前配置无法启动'), 'mode switch was not applied');
  // ---- Nacos database ----
  assert([...el('updBody').querySelectorAll('button')].some(b => b.textContent === '数据库设置' && !b.disabled), 'database settings are missing');
  await openNacosDatabase(); await tick();
  assert(el('nacosDatabaseDialog').open && el('nsvc_db_type').value === '' && el('nsvc_db_external').hidden, 'embedded database is not shown');
  pick('nsvc_db_type', 'postgresql'); type('nsvc_db_host', 'pg'); type('nsvc_db_user', 'nacos'); type('nsvc_db_password', 'p,1');
  await testNacosDatabase(); await tick();
  const dbCalls = () => posts('/services/nacos/nacos/database'), lastDb = () => dbCalls().pop().body;
  assert(JSON.stringify(lastDb()) === JSON.stringify({ op:'test', db:{ type:'postgresql', user:'nacos', password:'p,1', host:'pg', port:5432, name:'nacos' }, revision:'rev-a' }), 'test request is wrong: ' + JSON.stringify(lastDb()));
  assert([...el('nsvc_db_result').querySelectorAll('button')].some(b => b.textContent === '建表'), 'an empty database offers no tables');
  mp.confirmAnswer = false; let sent = dbCalls().length; await initNacosDatabase(); await tick(); assert(dbCalls().length === sent, 'tables were created without confirmation'); mp.confirmAnswer = true;
  await initNacosDatabase(); await tick(); assert(lastDb().op === 'init' && el('nsvc_db_result').textContent.includes('已建 13 张表'), 'tables were not created');
  const upload = new DataTransfer(); upload.items.add(new File(['x'], 'postgresql-42.jar')); el('nsvc_db_jars').files = upload.files;
  const uploaded = []; const realUpload = window.uploadWithProgress; window.uploadWithProgress = async (url, fd) => { uploaded.push([url, fd.get('path')]); return {}; };
  await uploadNacosJars(); await tick(); window.uploadWithProgress = realUpload;
  assert(JSON.stringify(uploaded) === JSON.stringify([['/api/nodes/n1/services/nacos/file', 'plugins/postgresql-42.jar']]) && el('nsvc_db_jars').files.length === 0, 'JAR upload is wrong: ' + JSON.stringify(uploaded));
  mp.nacosDbError = '缺少数据源插件，请先上传到 plugins 目录'; mp.confirmAnswer = false; sent = dbCalls().length;
  await saveNacosDatabase(true); await tick(); assert(dbCalls().length === sent, 'a changed database was saved without confirmation'); mp.confirmAnswer = true;
  const restarts = posts('/services/nacos/restart').length + posts('/services/nacos/start').length;
  mp.nacosDb = { db:{ type:'postgresql', host:'pg', port:5432, name:'nacos', user:'nacos' }, password_set:true, mode:'standalone', revision:'rev-b', missing:['数据源插件'] };
  await saveNacosDatabase(true); await tick(12);
  const saves = dbCalls().filter(c => c.body.op === 'set');
  assert(saves.length === 2 && !saves[0].body.force && saves[1].body.force === true && !el('nacosDatabaseDialog').open && posts('/services/nacos/restart').length + posts('/services/nacos/start').length === restarts + 1, 'missing parts are not confirmed, or the service was not restarted');
  assert(el('updBody').textContent.includes('PostgreSQL · pg:5432/nacos · 账号 nacos') && el('updBody').textContent.includes('缺少数据源插件'), 'overview does not show the database: ' + el('updBody').textContent);
  mp.nacosDbError = ''; await openNacosDatabase(); await tick();
  assert(el('nsvc_db_password').value === '' && el('nsvc_db_password').placeholder === '留空不修改' && el('nsvc_db_host').value === 'pg', 'stored settings are not shown');
  type('nsvc_db_host', 'pg2'); await saveNacosDatabase(false); await tick();
  assert(lastDb().op === 'get' || dbCalls().filter(c => c.body.op === 'set').pop().body.db.keep_password === true, 'the stored password was dropped');
  assert(dbCalls().filter(c => c.body.op === 'set').pop().body.db.keep_password === true && !('password' in dbCalls().filter(c => c.body.op === 'set').pop().body.db), 'the stored password was dropped');
  await openNacosDatabase(); await tick(); pick('nsvc_db_type', 'mysql'); type('nsvc_db_host', 'm');
  await testNacosDatabase(); await tick(); assert(lastDb().db.password === '' && !lastDb().db.keep_password, 'the password of another database type is reused');
  closeNacosDatabase();
  mp.nacosDb = Object.assign({}, mp.nacosDb, { read_only:'配置了多个数据库地址' }); await openNacosDatabase(); await tick();
  assert(el('nacosDatabaseBody').textContent.includes('多个数据库地址') && !el('nsvc_db_type'), 'an unsupported configuration can be overwritten'); closeNacosDatabase();
  assert(nacosScriptMode('@echo off\\r\\nset MODE="cluster"\\r\\n') === 'cluster' && nacosScriptWithMode('set MODE="cluster"\\r\\n', 'standalone') === 'set MODE="standalone"\\r\\n' && nacosScriptMode('#MODE=cluster\\nMODE=$OPTARG\\n') === '', 'startup script variants are misread');

  // ---- disks ----
  closeDrawers(); setNodeTab('services'); await pollSysInfo(); await tick();
  document.querySelector('#siData .sit-disk').click(); await tick();
  assert(el('diskDrawer').classList.contains('open') && mp.diskReads === 1, 'disk tile does not open the disks');
  const item = name => document.querySelector('.disk-item[data-device="/dev/' + name + '"]'), button = name => item(name).querySelector(':scope > .disk-row > button');
  assert(item('vda').contains(item('vda1')) && !button('vda') && !button('vda1') && !button('vdd') && item('vdd').textContent.includes('LVM') && button('vdb') && button('vdc') && button('vde'), 'actions are offered for the wrong disks');
  button('vdb').click(); await tick();
  assert(el('diskPoint').value === '/data' && el('diskSubmit').disabled && el('diskPersistent').checked && item('vdb').textContent.includes('将被格式化'), 'formatting starts without confirmation');
  await submitDisk(); assert(posts('/disks/mount').length === 0, 'unconfirmed format was sent');
  await toggleDiskBrowse(); await tick();
  assert(document.querySelector('.disk-browse') && document.querySelectorAll('.disk-dir').length === 3 && document.querySelector('.disk-browse').textContent.includes('系统目录') && document.querySelector('.disk-browse').textContent.includes('非空'), 'directories cannot be chosen');
  el('diskNewDir').value = 'mysql'; [...document.querySelectorAll('.disk-newdir button')][0].click();
  assert(el('diskPoint').value === '/mysql', 'new directory was not taken: ' + el('diskPoint').value);
  setDiskPoint('/srv/new'); type('diskConfirm', 'vdc'); assert(el('diskSubmit').disabled, 'another disk name confirmed the format');
  type('diskConfirm', 'vdb'); el('diskFs').value = 'ext4'; el('diskFs').dispatchEvent(new Event('change')); assert(!el('diskSubmit').disabled, 'confirmed format is blocked');
  mp.mountError = '目录不是空的'; await submitDisk(); await tick();
  assert(el('diskError').textContent.includes('目录不是空的') && el('diskPoint').value === '/srv/new', 'failure is not kept beside the form');
  mp.mountError = ''; await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdb', size:536870912000, uuid:'', action:'format', mount_point:'/srv/new', persistent:true, fstype:'ext4', confirm:'vdb' }), 'format request is wrong: ' + JSON.stringify(posts('/disks/mount').pop().body));
  assert(el('diskBody').textContent.includes('已格式化为 ext4') && el('diskBody').textContent.includes('/srv/new'), 'result is not shown');
  button('vdc').click(); await tick(); assert(!el('diskConfirm') && !el('diskFs') && !el('diskSubmit').disabled, 'existing filesystem asks to format');
  for (const bad of ['', 'data', '/my data', '/a"b']) { type('diskPoint', bad); assert(el('diskSubmit').disabled, 'bad directory accepted: ' + bad); }
  type('diskPoint', '/backup'); el('diskPersistent').click(); await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdc', size:107374182400, uuid:'vdc-uuid', action:'mount', mount_point:'/backup', persistent:false }), 'mount request is wrong');
  button('vde').click(); await tick(); assert(!el('diskPoint') && item('vde').textContent.includes('vde-uuid'), 'mounted disk asks for a directory'); await submitDisk(); await tick();
  assert(posts('/disks/mount').pop().body.action === 'persist', 'boot mount was not requested');
  // Mounted data disk on newer Agent: read-only tag, in-place remount, changing directory, unmounting and reformatting.
  assert(item('vdf').textContent.includes('只读挂载') && button('vdf') && button('vdf').textContent === '重新挂载…', 'mounted data disk does not offer remount');
  button('vdf').click(); await tick();
  assert(document.querySelectorAll('[data-disk-mode]').length === 3 && el('diskPoint').value === '/srv/logs' && el('diskPersistent').checked && el('diskResetPoint').hidden && el('diskPointHint').textContent.includes('目录不变') && el('diskSubmit').textContent === '重新挂载 /srv/logs', 'in-place remount defaults are wrong');
  await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdf', size:214748364800, uuid:'vdf-uuid', action:'remount', mount_point:'/srv/logs', persistent:true }) && el('diskBody').textContent.includes('已在 /srv/logs 重新挂载'), 'in-place remount request or message is wrong');
  button('vdf').click(); await tick();
  type('diskPoint', '/data2');
  assert(!el('diskResetPoint').hidden && el('diskPointHint').textContent.includes('先卸载原目录 /srv/logs') && el('diskSubmit').textContent === '改挂到 /data2', 'changing mount directory did not update hints or submit label');
  el('diskResetPoint').click(); await tick();
  assert(el('diskPoint').value === '/srv/logs' && el('diskResetPoint').hidden, 'resetting to original mount point failed');
  type('diskPoint', '/data2'); el('diskPersistent').click();
  assert(el('diskPersistHint').textContent.includes('移除'), 'dropping fstab entry is not warned');
  await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdf', size:214748364800, uuid:'vdf-uuid', action:'remount', mount_point:'/data2', persistent:false }) && el('diskBody').textContent.includes('已从 /srv/logs 改挂到 /data2'), 'move directory request or message is wrong');
  button('vdf').click(); await tick();
  document.querySelector('[data-disk-mode="unmount"]').click(); await tick();
  assert(!el('diskPoint') && el('diskRemoveFstab').checked && el('diskSubmit').textContent === '卸载 /srv/logs' && el('diskSubmit').classList.contains('danger'), 'unmount mode defaults are wrong');
  await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdf', size:214748364800, uuid:'vdf-uuid', action:'unmount', persistent:false }) && el('diskBody').textContent.includes('已卸载 /srv/logs'), 'unmount with fstab removal is wrong');
  button('vdf').click(); await tick();
  document.querySelector('[data-disk-mode="unmount"]').click(); await tick();
  el('diskRemoveFstab').click(); await submitDisk(); await tick();
  assert(posts('/disks/mount').pop().body.persistent === true && el('diskBody').textContent.includes('保留 /etc/fstab'), 'unmount keeping fstab is wrong');
  button('vdf').click(); await tick();
  document.querySelector('[data-disk-mode="reformat"]').click(); await tick();
  assert(el('diskPoint').value === '/srv/logs' && el('diskFs').value === 'ext4' && el('diskSubmit').disabled && item('vdf').textContent.includes('将被卸载并重新格式化'), 'reformat mode does not gate on confirmation');
  const beforeReformat = posts('/disks/mount').length; await submitDisk(); assert(posts('/disks/mount').length === beforeReformat, 'unconfirmed reformat was sent');
  type('diskConfirm', 'vde'); assert(el('diskSubmit').disabled, 'wrong device name unlocked reformat');
  type('diskConfirm', 'vdf'); pick('diskFs', 'xfs'); type('diskPoint', '/srv/clean');
  assert(!el('diskSubmit').disabled && el('diskSubmit').textContent === '卸载并格式化挂载到 /srv/clean', 'confirmed reformat button is wrong');
  await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdf', size:214748364800, uuid:'vdf-uuid', action:'reformat', mount_point:'/srv/clean', persistent:true, fstype:'xfs', confirm:'vdf' }) && el('diskBody').textContent.includes('已重新格式化为 xfs 并挂载到 /srv/clean'), 'reformat request or message is wrong');
  // Mode switching (reformat -> unmount -> remount) leaves a clean payload, and nested/trailing-slash/unclean paths disable submit.
  button('vdf').click(); await tick();
  document.querySelector('[data-disk-mode="reformat"]').click(); await tick();
  type('diskConfirm', 'vdf'); pick('diskFs', 'xfs'); type('diskPoint', '/srv/tmp');
  document.querySelector('[data-disk-mode="unmount"]').click(); await tick();
  document.querySelector('[data-disk-mode="remount"]').click(); await tick();
  assert(el('diskPoint').value === '/srv/logs' && !el('diskConfirm') && !el('diskFs'), 'switching back to remount kept stale form fields');
  for (const bad of ['/srv/logs/sub', '/data/', '/data//sub', '/data/.', '/data/../etc', '/']) {
    type('diskPoint', bad);
    assert(el('diskSubmit').disabled, 'unsafe mount path enabled submit: ' + bad);
  }
  type('diskPoint', '/data3'); assert(!el('diskSubmit').disabled, 'clean target /data3 remained disabled');
  await submitDisk(); await tick();
  assert(JSON.stringify(posts('/disks/mount').pop().body) === JSON.stringify({ device:'/dev/vdf', size:214748364800, uuid:'vdf-uuid', action:'remount', mount_point:'/data3', persistent:true }), 'remount after mode switches leaked stale fields: ' + JSON.stringify(posts('/disks/mount').pop().body));
  // Restricted mounted disk (e.g. hosting Agent: actions=['remount'] only) hides unmount and reformat modes.
  button('vdg').click(); await tick();
  assert([...document.querySelectorAll('[data-disk-mode]')].map(b => b.dataset.diskMode).join() === 'remount', 'restricted disk offered unmount or reformat');
  // If a volume becomes blocked on refresh after an error, the error stays visible and no undefined button appears.
  mp.mountError = '该设备存在多层挂载';
  const vdgObj = mp.disks.volumes.find(v => v.name === 'vdg');
  delete vdgObj.actions; vdgObj.blocked = '该设备或目录存在多层挂载，请在机器上管理';
  await submitDisk(); await tick();
  assert(el('diskError') && el('diskError').textContent.includes('多层挂载') && !el('diskSubmit') && !el('diskBody').textContent.includes('undefined'), 'blocked volume after refresh lost error or rendered undefined button');
  mp.mountError = '';
  selNode('n2'); await tick(); assert(!el('diskDrawer').classList.contains('open') && diskState === null, 'node switch kept the other machine\\'s disks');
  await pollSysInfo(); await tick(); assert(!document.querySelector('#siData .sit-disk'), 'old Agent offers disks');
  mp.role = 'operator'; myRole = 'operator'; selNode('n1'); await tick(); await pollSysInfo(); await tick();
  assert(!canManageDisks(nodes.find(n => n.id === 'n1')) && !document.querySelector('#siData .sit-disk'), 'operator can manage disks');
  document.title = 'PASS'; document.body.innerHTML = '<pre id="result">PASS</pre>';
})().catch(error => { document.title = 'FAIL'; document.body.innerHTML = '<pre id="result"></pre>'; document.getElementById('result').textContent = 'FAIL ' + (error && error.stack || error); });
</script>`;

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-machine-ui-'));
const file = path.join(dir, 'index.html');
fs.writeFileSync(file, html.replace('<head>', '<head>' + setup).replace('</body>', run + '</body>'));
const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--window-size=1440,900', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=30000', '--dump-dom', 'file://' + file], { stdio: ['ignore', 'pipe', 'ignore'] });
let out = '';
const timer = setTimeout(() => child.kill('SIGKILL'), 60000);
child.stdout.on('data', data => { out += data; });
child.on('exit', () => {
  clearTimeout(timer); fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
  const result = (out.match(/<pre id="result">([\s\S]*?)<\/pre>/) || [])[1];
  if (result === 'PASS') console.log('PASS: home overview, machine tabs, service removal, Nacos mode and disks.');
  else { console.error(result || 'no result\n' + out.slice(-1500)); process.exit(1); }
});
