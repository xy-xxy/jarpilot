// node scripts/test-machines-overview-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
// The list of all machines opened from the “机器连接” tile: drawn at once, live
// readings filled in later, search, filters, sorting, jumps, roles and CSV.
// SCREENSHOT=/path/to.png saves the filled drawer instead of running the checks.
const fs = require('fs'), os = require('os'), path = require('path');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const GB = 1073741824, evil = '<img src=x onerror="window.injected=1">';
window.mo = { calls: [], toasts: [], downloads: [], hold: null, failure: '', menus: null, actions: null,
  nodes: [
    { id:'n1', name:'app-host-01', label:'生产应用-01', group_id:'g1', ip:'192.0.2.11', os:'linux', arch:'amd64', version:'0.68.5', data_dir:'/data/agent', online:true, latency_probe:true, latency_ms:2,
      services:[{ name:'app', state:'running', healthy:true }, { name:'broken', state:'failed', last_error:'x' }, { name:'sick', state:'running', healthy:false }, { name:'idle', state:'stopped' }] },
    { id:'n2', name:'old-02', group_id:'g1', ip:'192.0.2.12', os:'linux', arch:'arm64', version:'0.68.0', data_dir:'/opt/agent', online:true, latency_probe:true, latency_ms:41, services:[{ name:'app', state:'running' }] },
    { id:'n3', name:'off-03', group_id:'', ip:'192.0.2.13', os:'linux', arch:'amd64', version:'0.68.0', data_dir:'/agent', online:false, last_seen:'2026-12-01T08:00:00+08:00', services:[{ name:'app', state:'failed' }] },
    { id:'n4', name:'WIN-04', label:evil, group_id:'g2', ip:'192.0.2.14', os:'windows', arch:'amd64', version:'0.68.5', data_dir:'=cmd|calc', online:true, latency_probe:true, latency_ms:9, services:[] },
    { id:'n5', name:'测试-05', group_id:'', ip:'192.0.2.15', os:'linux', arch:'amd64', version:'0.68.5', data_dir:'/agent', online:true, latency_probe:true, latency_error:true, services:[] },
    { id:'n6', name:'upgrading-06', group_id:'gone', ip:'', os:'darwin', arch:'arm64', version:'0.68.5', data_dir:'/agent', online:true, agent_upgrading:true, services:[] },
    { id:'abcd1234~x1', name:'child-01', label:'+下级', group_id:'', ip:'198.51.100.7', os:'linux', arch:'amd64', version:'0.68.1', data_dir:'/agent', online:true, latency_probe:true, latency_ms:120, services:[], child:{ id:'abcd1234', name:'上海', path:['上海'], group:'核心', server_online:true, owner_version:'0.68.1' } } ],
  readings: {
    n1:{ hostname:'prod-app', os:'linux', arch:'amd64', os_name:'Ubuntu', os_version:'22.04', os_bits:64, kernel_version:'5.15.0-generic', num_cpu:16, cpu_percent:37.4, load:[18.42,12.05,9.8], mem_total:64*GB, mem_used:41*GB, disk_path:'/data/agent', disk_total:500*GB, disk_used:100*GB,
      mounts:[{ path:'/', used:30*GB, available:20*GB, total:50*GB }, { path:'/data', used:460*GB, available:40*GB, total:500*GB }], uptime_sec:10627200, clock_offset_ms:-192000 },
    n2:{ hostname:'old-02', os:'linux', arch:'arm64', os_name:'Kylin Linux Advanced Server', os_version:'V10', os_bits:64, kernel_version:'4.19', num_cpu:4, cpu_percent:92.5, mem_total:8*GB, mem_used:2*GB, disk_path:'/opt/agent', disk_total:100*GB, disk_used:30*GB, uptime_sec:3600, clock_offset_ms:0 },
    n4:{ hostname:evil, os:'windows', arch:'amd64', os_name:'Windows Server 2019', os_bits:64, num_cpu:8, cpu_percent:-1, mem_total:16*GB, mem_used:13*GB, disk_path:'D:', disk_total:0, disk_used:0, mounts:[{ path:'D:' + evil, used:10*GB, available:90*GB, total:100*GB, inode_percent:0 }], uptime_sec:-1 },
    n5:{ cpu_percent:-1, uptime_sec:-1, error:'等待节点响应超时 ' + evil },
    n6:{ hostname:'mac', os:'darwin', arch:'arm64', os_name:'macOS', os_version:'26', os_bits:64, num_cpu:10, cpu_percent:5, mem_total:32*GB, mem_used:8*GB, disk_path:'/', disk_total:100*GB, disk_used:10*GB, mounts:[{ path:'/srv/files', used:10*GB, available:90*GB, total:100*GB, inode_percent:88.2 }], uptime_sec:7200 },
    'abcd1234~x1':{ hostname:'child-01', os:'linux', arch:'amd64', os_name:'Debian', os_version:'12', os_bits:64, num_cpu:2, cpu_percent:1, mem_total:4*GB, mem_used:1*GB, disk_path:'/agent', disk_total:40*GB, disk_used:4*GB, uptime_sec:90000 } } };
const reply = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  mo.calls.push(url);
  if (url === '/api/me') return reply({ role:'admin', username:'admin' });
  if (url === '/api/nodes') return reply(mo.nodes);
  if (url === '/api/node-groups') return reply({ groups:[{ id:'g1', name:'生产' }, { id:'g2', name:'办公 <b>x</b>' }] });
  if (url === '/api/machines/sysinfo') { const data = JSON.parse(JSON.stringify(mo.readings)), failure = mo.failure; if (mo.hold) await mo.hold; return failure ? reply({ error: failure }, 502) : reply({ machines: data, sampled_at:'2026-12-17 10:00:00' }); }
  if (url === '/api/server/info') return reply({ version:'0.68.5', sysinfo:{}, upgrade:{ supported:false } });
  if (url === '/api/operations') return reply({ active:[], recent:[], upgrade:{ state:'idle' } });
  if (url.startsWith('/api/events')) return reply({ events:[], pending:0 });
  if (url === '/api/dial') return reply({ endpoints:[] });
  if (url === '/api/children') return reply({ children:[] });
  if (url.endsWith('/nginx')) return reply({ configured:false });
  if (url.endsWith('/db')) return reply({ conns:[] });
  return reply({});
};
const RealBlob = window.Blob;
window.Blob = function (parts, options) { mo.blob = { text: parts.join(''), type: options && options.type }; return new RealBlob(parts, options); };
HTMLAnchorElement.prototype.click = function () { mo.downloads.push(this.download); };
try { localStorage.clear(); sessionStorage.clear(); localStorage.setItem('jp_refresh_ms', '0'); localStorage.setItem('jp_sv_ms', '0'); } catch (e) {}
</script>`;

const open = `
  const assert = (value, message) => { if (!value) throw new Error(message); };
  const tick = (n = 8) => new Promise(resolve => { let i = 0; const step = () => ++i >= n ? resolve() : setTimeout(step, 0); step(); });
  const el = id => document.getElementById(id);
  await refresh(); await tick(); await loadServerInfo(); await tick();`;

const run = `<script>
(async () => {${open}
  const plainToast = toast; window.toast = toast = (message, bad) => { mo.toasts.push(message); plainToast(message, bad); };
  const ids = () => [...document.querySelectorAll('#machinesWrap tbody tr')].map(row => row.dataset.nodeId).join();
  const row = id => [...document.querySelectorAll('#machinesWrap tbody tr')].find(item => item.dataset.nodeId === id);
  const heads = () => [...document.querySelectorAll('#machinesWrap thead th')].map(th => th.firstChild.textContent);
  const cell = (id, label) => row(id).children[heads().indexOf(label)];
  const asked = () => mo.calls.filter(url => url === '/api/machines/sysinfo').length;
  const type = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('input', { bubbles: true })); };
  const choose = value => { el('machinesGroup').value = value; assert(el('machinesGroup').value === value, 'no such group option: ' + value); el('machinesGroup').dispatchEvent(new Event('change', { bubbles: true })); };
  const state = key => document.querySelector('#machinesStates [data-state="' + key + '"]');
  const sort = key => document.querySelector('#machinesWrap th[data-sort="' + key + '"]');
  const isOpen = () => el('machinesDrawer').classList.contains('open');
  const all = 'n3,n5,n6,n1,n2,n4,abcd1234~x1'; // root, the groups in order, then the child controller

  // ---- the tile ----
  const key = (target, name) => target.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true }));
  const slowest = () => el('svMachinesTile').querySelector('.sit-link');
  assert(el('svMachinesTile').getAttribute('role') === 'button' && slowest().textContent === '+下级', 'the tile or the slowest machine is wrong: ' + el('svMachinesTile').outerHTML);
  key(slowest(), 'Enter'); await tick(); assert(!isOpen(), 'Enter on the slowest machine opened the list');
  slowest().click(); await tick(); assert(selId === 'abcd1234~x1' && !isOpen(), 'the slowest machine opened the list, or not the machine');
  goHome(); await tick(); await loadServerInfo();
  el('svMachinesTile').focus(); const sameTile = el('svMachinesTile'); refreshHomeTiles();
  assert(el('svMachinesTile') === sameTile, 'an unchanged tile was redrawn');
  nodes[1].latency_ms = 500; refreshHomeTiles(); nodes[1].latency_ms = 41;
  assert(el('svMachinesTile') !== sameTile && document.activeElement === el('svMachinesTile') && slowest().textContent === 'old-02', 'the tile did not follow the machines or lost the focus');
  slowest().focus(); refreshHomeTiles(); assert(document.activeElement === slowest() && slowest().textContent === '+下级', 'the button in the tile lost the focus');
  el('svMachinesTile').focus(); await loadServerInfo(); assert(document.activeElement === el('svMachinesTile'), 'a reading of the Server took the focus from the tile');

  // ---- drawn at once, readings later ----
  assert(asked() === 0, 'readings were asked for before the list was opened');
  let release; mo.hold = new Promise(resolve => { release = resolve; });
  key(el('svMachinesTile'), 'Enter');
  assert(isOpen() && ids() === all, 'the list is not there at once or out of order: ' + ids());
  assert(heads().join() === '机器,状态,IP,操作系统,CPU,内存,磁盘,开机时长,延迟,Agent 版本,服务', 'columns: ' + heads());
  assert(cell('n1', 'CPU').textContent === '采集中…' && cell('n3', 'CPU').textContent === '-' && cell('n1', '操作系统').textContent === 'linux/amd64' && el('machinesNote').textContent.includes('采集中'), 'what is shown while reading is wrong: ' + row('n1').innerText);
  assert(el('machinesDrawerCount').textContent === '共 7 台', 'count: ' + el('machinesDrawerCount').textContent);
  el('machinesSearch').focus(); await tick(); assert(asked() === 1, 'readings asked ' + asked() + ' times');
  release(); mo.hold = null; await tick();
  assert(document.activeElement === el('machinesSearch'), 'the readings took the focus from the search');
  const cpu = cell('n1', 'CPU'), mem = cell('n1', '内存'), disk = cell('n1', '磁盘');
  assert(cpu.textContent.includes('37.4%') && cpu.textContent.includes('16 核') && cpu.textContent.includes('18.42 / 12.05 / 9.80') && !cpu.querySelector('.err-text, .warn-text'), 'CPU: ' + cpu.innerHTML);
  assert(cell('n2', 'CPU').querySelector('b.err-text').textContent === '92.5%' && cell('n4', 'CPU').textContent.startsWith('-') && cell('n4', '内存').querySelector('b.warn-text'), 'thresholds are wrong');
  assert(mem.textContent.includes('64.1%') && mem.textContent.includes('41.0 GB / 64.0 GB'), 'memory: ' + mem.innerHTML);
  assert(disk.querySelector('b.err-text').textContent === '92%' && disk.textContent.includes('/data') && disk.textContent.includes('460.0 GB / 500.0 GB') && disk.title.includes('/  60%') && disk.title.includes('Agent 数据目录 /data/agent'), 'disk: ' + disk.outerHTML);
  assert(cell('n2', '磁盘').textContent.includes('30%') && cell('n6', '磁盘').textContent.includes('文件数 89%'), 'disk without mounts or by inode: ' + cell('n6', '磁盘').textContent);
  assert(cell('n1', '操作系统').textContent === 'Ubuntu 22.04 · 64位' && cell('n1', '操作系统').title.includes('内核 5.15.0-generic') && cell('n1', '操作系统').title.includes('linux/amd64'), 'system: ' + cell('n1', '操作系统').outerHTML);
  assert(cell('n1', '开机时长').textContent.includes('123 天') && cell('n1', '开机时长').textContent.includes('比控制端慢 3 分 12 秒') && !cell('n2', '开机时长').textContent.includes('控制端') && cell('n4', '开机时长').textContent === '-', 'uptime: ' + cell('n1', '开机时长').textContent);
  assert(cell('n1', '机器').textContent.includes('生产 · prod-app') && cell('n1', '机器').title.includes('/data/agent') && cell('n2', '机器').querySelector('.machine-sub').textContent === '生产' && cell('n6', '机器').textContent.includes('未分组') && cell('abcd1234~x1', '机器').textContent.includes('下级 · 上海 · 核心'), 'group and host name: ' + cell('n1', '机器').textContent);
  assert(cell('n3', '状态').textContent.includes('离线') && cell('n3', '状态').textContent.includes('2026') && cell('n6', '状态').textContent === '升级中' && cell('n1', '状态').textContent === '在线', 'state: ' + cell('n3', '状态').textContent);
  assert(cell('n1', '延迟').textContent === '2 ms' && cell('n5', '延迟').querySelector('.err-text').textContent === '超时' && cell('n3', '延迟').textContent === '-', 'latency is wrong');
  assert(cell('n2', 'Agent 版本').querySelector('.warn-text') && cell('n2', 'Agent 版本').title.includes('0.68.5') && !cell('n1', 'Agent 版本').querySelector('.warn-text') && !cell('abcd1234~x1', 'Agent 版本').querySelector('.warn-text'), 'version marks are wrong');
  assert(cell('n1', '服务').innerText.replace(/\\s+/g, ' ') === '2 / 4 2 异常' && cell('n3', '服务').textContent === '0 / 1', 'services: ' + cell('n1', '服务').textContent);
  assert(el('machinesNote').textContent.includes('2026-12-17 10:00:00'), 'the time of the readings is not shown');

  // ---- one machine that failed, and names that look like markup ----
  assert(cell('n5', 'CPU').textContent.includes('采集失败') && cell('n5', 'CPU').title.includes('等待节点响应超时') && cell('n5', '内存').textContent === '-', 'a failed reading: ' + cell('n5', 'CPU').outerHTML);
  assert(!el('machinesDrawer').querySelector('img, #machinesWrap b b') && !window.injected && row('n4').textContent.includes('<img src=x') && el('machinesGroup').options[3].textContent === '办公 <b>x</b>', 'text from a machine was taken as markup');
  assert(!cell('n5', '机器').querySelector('button').dataset.icon, 'a machine named like an action got its icon');

  // ---- search, group and state ----
  for (const [text, want] of [['PROD-APP', 'n1'], ['192.0.2.12', 'n2'], ['kylin', 'n2'], ['5.15.0', 'n1'], ['生产', 'n1,n2'], ['上海', 'abcd1234~x1'], ['0.68.1', 'abcd1234~x1'], ['/opt/agent', 'n2'], ['n6', 'n6'], ['没有这台', '']]) {
    type('machinesSearch', ' ' + text + ' '); assert(ids() === want, 'search ' + text + ': ' + ids());
  }
  assert(el('machinesWrap').textContent === '没有符合条件的机器' && el('machinesDrawerCount').textContent === '显示 0 / 7 台', 'no match: ' + el('machinesWrap').textContent);
  type('machinesSearch', '');
  for (const [group, want] of [['group:', 'n3,n5,n6'], ['group:g1', 'n1,n2'], ['child:abcd1234', 'abcd1234~x1'], ['child:abcd1234|核心', 'abcd1234~x1'], ['all', all]]) { choose(group); assert(ids() === want, 'group ' + group + ': ' + ids()); }
  for (const [name, want] of [['online', 'n5,n6,n1,n2,n4,abcd1234~x1'], ['offline', 'n3'], ['mismatch', 'n2'], ['problem', 'n3,n5,n6,n1,n2'], ['all', all]]) {
    state(name).click(); assert(ids() === want && state(name).getAttribute('aria-pressed') === 'true', 'state ' + name + ': ' + ids());
  }
  assert(state('offline').textContent === '离线 1' && state('problem').classList.contains('seg-bad'), 'state counts: ' + state('offline').textContent);
  choose('group:g1'); assert(state('all').textContent === '全部 2' && state('offline').textContent === '离线 0', 'state counts ignore the group'); choose('all');

  // ---- sorting: machines without a value stay last both ways ----
  for (const [name, up, down] of [['cpu', 'abcd1234~x1,n6,n1,n2,n4,n3,n5', 'n2,n1,n6,abcd1234~x1,n4,n3,n5'], ['mem', 'abcd1234~x1,n2,n6,n1,n4,n3,n5', 'n4,n1,n6,n2,abcd1234~x1,n3,n5'],
    ['disk', 'abcd1234~x1,n4,n2,n6,n1,n3,n5', 'n1,n6,n2,n4,abcd1234~x1,n3,n5'], ['uptime', 'n2,n6,abcd1234~x1,n1,n3,n5,n4', 'n1,abcd1234~x1,n6,n2,n3,n5,n4'], ['latency', 'n1,n4,n2,abcd1234~x1,n5,n3,n6', 'n5,abcd1234~x1,n2,n4,n1,n3,n6'],
    ['services', 'n5,n6,n4,abcd1234~x1,n3,n2,n1', 'n1,n2,n3,n5,n6,n4,abcd1234~x1']]) {
    sort(name).click(); assert(ids() === up && sort(name).getAttribute('aria-sort') === 'ascending' && sort(name).textContent.endsWith('▲'), name + ' ascending: ' + ids());
    sort(name).click(); assert(ids() === down && sort(name).getAttribute('aria-sort') === 'descending' && sort(name).textContent.endsWith('▼'), name + ' descending: ' + ids());
    sort(name).click(); assert(ids() === all && sort(name).getAttribute('aria-sort') === 'none', name + ' does not return to the default order: ' + ids());
  }
  sort('state').click(); assert(ids().endsWith('n6,n3'), 'state order: ' + ids()); sort('state').click(); sort('state').click();
  sort('version').focus(); key(sort('version'), 'Enter'); assert(ids().startsWith('n3,n2,abcd1234~x1') && document.activeElement === sort('version'), 'keyboard sorting, or it lost the focus: ' + ids());
  key(sort('version'), ' '); key(sort('version'), ' '); assert(ids() === all, 'order after the keyboard: ' + ids());

  // ---- arriving data leaves the place, the focus and a selection alone ----
  const filler = document.createElement('tr'); filler.innerHTML = '<td style="height:3000px"></td>'; document.querySelector('#machinesWrap tbody').appendChild(filler); el('machinesWrap').scrollTop = 400;
  const body = el('machinesDrawer').querySelector('.d-body'), bar = document.querySelector('.machines-toolbar').getBoundingClientRect();
  assert(el('machinesWrap').scrollTop === 400 && body.scrollTop === 0 && bar.top >= el('machinesDrawer').getBoundingClientRect().top && Math.abs(document.querySelector('#machinesWrap th').getBoundingClientRect().top - el('machinesWrap').getBoundingClientRect().top) < 2, 'the list does not scroll on its own under a fixed header');
  filler.remove(); el('machinesWrap').style.maxHeight = '120px'; el('machinesWrap').scrollTop = 60;
  const button = cell('n2', '机器').querySelector('button'); button.focus({ preventScroll: true });
  mo.readings.n1.cpu_percent = 55.5; await loadMachinesReadings();
  assert(cell('n1', 'CPU').textContent.includes('55.5%') && el('machinesWrap').scrollTop === 60 && document.activeElement === cell('n2', '机器').querySelector('button') && document.activeElement !== button, 'a reading moved the list or took the focus: ' + el('machinesWrap').scrollTop);
  el('machinesWrap').style.maxHeight = '';
  const range = document.createRange(), held = cell('n1', 'IP'); range.selectNodeContents(held); getSelection().removeAllRanges(); getSelection().addRange(range);
  mo.readings.n1.cpu_percent = 66.6; await loadMachinesReadings(); assert(held.isConnected && cell('n1', 'CPU').textContent.includes('55.5%'), 'a reading replaced the selected text');
  getSelection().removeAllRanges(); renderMain(); assert(cell('n1', 'CPU').textContent.includes('66.6%'), 'the list does not catch up after the selection');
  // An older answer that arrives late does not replace a newer one.
  mo.hold = new Promise(resolve => { release = resolve; }); mo.readings.n1.cpu_percent = 11.1; const late = loadMachinesReadings(); mo.hold = null;
  mo.readings.n1.cpu_percent = 22.2; await loadMachinesReadings(); release(); await late; await tick();
  assert(cell('n1', 'CPU').textContent.includes('22.2%'), 'an older answer replaced a newer one: ' + cell('n1', 'CPU').textContent);
  // A whole reading that fails says so and keeps what was read.
  mo.failure = '网关错误 ' + evil; await loadMachinesReadings();
  assert(el('machinesNote').querySelector('.err-text').textContent.includes('网关错误 <img') && cell('n1', 'CPU').textContent.includes('22.2%'), 'a failed reading is not reported'); mo.failure = '';
  // The refresh button reads both lists, once at a time.
  const before = mo.calls.length; mo.nodes[1].ip = '192.0.2.99'; el('machinesRefreshBtn').click(); assert(el('machinesRefreshBtn').disabled, 'the refresh button is not held'); refreshMachinesOverview(); await tick(20);
  const during = mo.calls.slice(before); assert(during.filter(url => url === '/api/nodes').length === 1 && during.filter(url => url === '/api/machines/sysinfo').length === 1, 'refresh asked: ' + during);
  assert(!el('machinesRefreshBtn').disabled && el('machinesRefreshBtn').textContent === '刷新' && cell('n2', 'IP').textContent === '192.0.2.99' && !el('machinesNote').querySelector('.err-text'), 'refresh did not update the list');

  // ---- CSV: what is shown, in its order, safe in a spreadsheet ----
  exportMachinesCSV();
  assert(/^jarpilot-machines-\\d{8}-\\d{6}\\.csv$/.test(mo.downloads[0]) && mo.blob.type.startsWith('text/csv') && mo.blob.text.startsWith('\\uFEFF"机器","主机名"'), 'CSV file: ' + mo.downloads[0] + ' ' + mo.blob.text.slice(0, 40));
  const line = name => mo.blob.text.split('\\r\\n').find(item => item.includes('"' + name + '"'));
  assert(mo.blob.text.split('\\r\\n').length === 8 && line('n4').includes('"\\'=cmd|calc"') && line('n4').includes('"<img src=x onerror=""window.injected=1"">"') && line('abcd1234~x1').startsWith('"\\'+下级"'), 'CSV is not escaped: ' + line('n4'));
  assert(line('n1').includes('"-192000"') && line('n6').includes('"-"') && line('n1').includes('"/data  92%（460.0 GB / 500.0 GB）；/  60%') && line('n5').includes('等待节点响应超时') && line('n2').includes('"是，预期 0.68.5"'), 'CSV values: ' + line('n1'));
  for (const [value, want] of [['=1+1', "'=1+1"], ['+86', "'+86"], ['-cmd', "'-cmd"], ['@SUM(A1)', "'@SUM(A1)"], ['\\t=1', "'\\t=1"], ['\\r=1', "'\\r=1"], [' =1', "' =1"], ['-', '-'], [-12.5, '-12.5'], ['a"b', 'a""b'], [null, '']]) assert(machinesCSVCell(value) === '"' + want + '"', 'CSV cell ' + JSON.stringify(value) + ': ' + machinesCSVCell(value));
  state('online').click(); sort('cpu').click(); sort('cpu').click(); exportMachinesCSV();
  assert(mo.blob.text.split('\\r\\n').slice(1).map(item => item.split('","')[3]).join() === ids() && ids().startsWith('n2,n1'), 'CSV does not follow the filter and the order');
  type('machinesSearch', '没有这台'); exportMachinesCSV(); assert(mo.downloads.length === 2 && mo.toasts.pop().includes('没有可导出'), 'an empty list was exported');
  type('machinesSearch', ''); state('all').click(); sort('cpu').click();

  // ---- width: wide at first, its own once dragged ----
  const width = id => Math.round(parseFloat(el(id).style.width));
  assert(width('machinesDrawer') === 1160, 'width: ' + width('machinesDrawer'));
  el('machinesDrawer').style.transition = 'none';
  el('machinesDrawer').querySelector('.d-resize').dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 })); document.dispatchEvent(new MouseEvent('mousemove', { clientX: innerWidth - 900 })); document.dispatchEvent(new MouseEvent('mouseup'));
  closeDrawers(); openMachinesDrawer(); assert(width('machinesDrawer') === 900, 'the dragged width is forgotten: ' + width('machinesDrawer'));
  openEventsDrawer(); assert(width('eventsDrawer') === 680 && !isOpen(), 'the list widened the other drawers: ' + width('eventsDrawer'));

  // ---- jumps ----
  openMachinesDrawer(); await tick(); cell('n2', '机器').querySelector('button').click(); await tick();
  assert(!isOpen() && el('drawerBg').style.display === 'none' && selId === 'n2', 'a machine name does not open the machine');
  goHome(); await tick(); openMachinesDrawer(); await tick(); cell('n1', '服务').querySelector('.sit-problem').click(); await tick();
  assert(!isOpen() && selId === 'n1' && serviceFilterOf('n1') === 'problem' && [...document.querySelectorAll('#svcTbody tr[data-service]')].map(item => item.dataset.service).join() === 'broken,sick', 'the problem count does not open the failing services');
  setServiceFilter('all'); goHome(); await tick();

  // ---- a role without the monitoring menu ----
  myRoleMenus = new Set(['dashboard', 'machines', 'services']); myRoleActions = new Set(); const count = asked();
  sortMachines('cpu'); openMachinesDrawer(); await tick(); await refreshMachinesOverview(); await tick();
  assert(asked() === count, 'readings were asked for without the menu');
  assert(heads().join() === '机器,状态,IP,操作系统,延迟,Agent 版本,服务' && ids() === all && cell('n1', '操作系统').textContent === 'linux/amd64' && !el('machinesNote').textContent, 'the list without the menu: ' + heads() + ' ' + ids());
  const visible = element => element.getClientRects().length > 0;
  assert(visible(cell('n1', '机器').querySelector('button')) && visible(cell('n1', '服务').querySelector('button')) && visible(el('machinesRefreshBtn')), 'the role hides buttons of the list');
  exportMachinesCSV(); assert(!mo.blob.text.includes('CPU') && !mo.blob.text.includes('37.4') && mo.blob.text.includes('"/data/agent"'), 'CSV carries readings the role may not see');
  document.title = 'PASS'; document.body.innerHTML = '<pre id="result">PASS</pre>';
})().catch(error => { document.title = 'FAIL'; document.body.innerHTML = '<pre id="result"></pre>'; document.getElementById('result').textContent = 'FAIL ' + (error && error.stack || error); });
</script>`;

const shot = process.env.SCREENSHOT;
const page = shot ? `<script>(async () => {${open} document.querySelectorAll('.drawer').forEach(d => { d.style.transition = 'none'; }); openMachinesDrawer(); })();</script>` : run;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-machines-ui-'));
const file = path.join(dir, 'index.html');
fs.writeFileSync(file, html.replace('<head>', '<head>' + setup).replace('</body>', page + '</body>'));
const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--window-size=' + (process.env.WINDOW_SIZE || '1440,900'), '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=20000', ...(shot ? ['--screenshot=' + path.resolve(shot)] : ['--dump-dom']), 'file://' + file], { stdio: ['ignore', 'pipe', 'ignore'] });
let out = '';
const timer = setTimeout(() => child.kill('SIGKILL'), 60000);
child.stdout.on('data', data => { out += data; });
child.on('exit', () => {
  clearTimeout(timer); fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
  if (shot) { console.log('saved ' + shot); return; }
  const result = (out.match(/<pre id="result">([\s\S]*?)<\/pre>/) || [])[1];
  if (result === 'PASS') console.log('PASS: list of all machines, readings, filters, sorting, jumps, roles and CSV.');
  else { console.error(result || 'no result\n' + out.slice(-1500)); process.exit(1); }
});
