// node scripts/test-resource-tune-ui.js; optional BROWSER_BIN points to Chrome/Chromium.
// Resource usage targets: the words "CPU" and "内存" open them for the super
// administrator only, without looking like a link, and what is sent is correct.
const fs = require('fs'), os = require('os'), path = require('path');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const GB = 1073741824;
window.rt = { calls: [], role: 'admin', roleID: '', error: '', hold: null,
  sysinfo: { cpu_percent:12.5, num_cpu:8, cpu_cores:Array.from({ length:8 }, () => 12), load:[1, 1, 1], mem_total:64*GB, mem_used:16*GB, swap_total:0, swap_used:0, disk_total:50*GB, disk_used:20*GB, mounts:[], os:'linux', os_name:'Linux', os_bits:64, uptime_sec:1000 },
  status: { cpu:{ enabled:false, min_percent:0, max_percent:0 }, memory:{ enabled:false, min_percent:0, max_percent:0 }, disk:{ enabled:false, target_percent:0 }, duration_minutes:0, active:false, remaining_sec:0,
    num_cpu:8, cpu_percent:12.5, self_cpu_percent:0, current_cpu_target:0, mem_total:64*GB, mem_used:16*GB, self_mem_bytes:0, current_mem_target:0, self_disk_bytes:0,
    mounts:[{ path:'/', total:2000*GB, used:100*GB, available:1900*GB }, { path:'/data', total:500*GB, used:100*GB, available:400*GB }, { path:'/data2<b>', total:900*GB, used:100*GB, available:800*GB }] } };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  const body = typeof options.body === 'string' ? JSON.parse(options.body) : undefined, method = options.method || 'GET';
  rt.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: rt.role, role_id: rt.roleID || rt.role, username: 'u', csrf: 'token', all_nodes: 'true' });
  if (url === '/api/nodes') return response([
    { id:'n1', name:'web-01', os:'linux', arch:'amd64', version:'0.68.3', online:true, resource_tune:true, services:[] },
    { id:'n2', name:'old-02', os:'linux', arch:'amd64', version:'0.68.2', online:true, services:[] } ]);
  if (url === '/api/server/info') return response({ version:'0.68.3', sysinfo:rt.sysinfo, upgrade:{ supported:false } });
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url === '/api/operations') return response({ active: [], recent: [], upgrade: { state:'idle' } });
  if (url.startsWith('/api/events')) return response({ events: [], pending: 0 });
  if (url.endsWith('/sysinfo')) return response(rt.sysinfo);
  if (url.endsWith('/resource-tune')) {
    if (rt.hold) await rt.hold;
    if (rt.error) return response({ error: rt.error }, 400);
    if (method === 'POST') { const on = body.cpu.enabled || body.memory.enabled || body.disk.enabled; rt.status = { ...rt.status, ...body, active:on, remaining_sec:body.duration_minutes * 60, self_cpu_percent: body.cpu.enabled ? 20 : 0, current_cpu_target: body.cpu.enabled ? 33 : 0 }; }
    return response(rt.status);
  }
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
  const el = id => document.getElementById(id), same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
  const requests = method => rt.calls.filter(c => c.url.endsWith('/resource-tune') && (!method || c.method === method));
  const type = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('input', { bubbles: true })); };
  const pick = (id, value) => { el(id).value = value; el(id).dispatchEvent(new Event('change', { bubbles: true })); };
  const open = () => el('resourceTuneDrawer').classList.contains('open');
  const tiles = () => Object.fromEntries([...document.querySelectorAll('#siData .sit')].map(tile => [tile.querySelector('.sit-l').textContent, tile]));
  // What a mouse click at a point of the page reaches.
  const clickAt = (x, y) => { const target = document.elementFromPoint(x, y); assert(target, 'nothing at ' + x + ',' + y); target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, clientX: x, clientY: y })); return target; };
  const clickCentre = node => { const r = node.getBoundingClientRect(); return clickAt(r.left + r.width / 2, r.top + r.height / 2); };
  // Where the label's text is, whether or not an element wraps it.
  const word = tile => { const range = document.createRange(); range.selectNodeContents(tile.querySelector('.sit-l')); return range; };
  const as = async (role, id) => { rt.role = role; rt.roleID = id || role; await identify(); selNode('n1'); await tick(); await pollSysInfo(); await tick(); };
  const identify = async () => { myRole = rt.role; myRoleID = rt.roleID; myRoleMenus = rt.role === 'admin' ? null : new Set(['dashboard','machines','monitoring','services','files','releases','database','proxy','jdk','logs','accounts','operations']); };
  await refresh(); await tick();
  applyPageRefresh(0);

  // ---- other roles ----
  const looks = {};
  for (const [role, id] of [['manager'], ['operator'], ['developer'], ['viewer'], ['viewer', 'custom'], ['manager', 'custom']]) {
    await as(role, id);
    const found = tiles();
    assert(found.CPU && found['内存'], role + ' lost the CPU or memory tile');
    assert(!document.querySelector('[data-res-tune]'), role + ' is given the entry');
    for (const name of ['CPU', '内存']) { clickCentre(word(found[name])); await tick(); assert(!open(), role + ' opened the panel from ' + name); }
    openResourceTune('cpu'); await tick(); assert(!open(), role + ' opened the panel by calling it');
    looks.other = found;
    looks.plain = { html: getComputedStyle(found.CPU.querySelector('.sit-l')).cssText, width: word(found.CPU).getBoundingClientRect().width, height: found.CPU.getBoundingClientRect().height };
  }
  assert(!requests().length, 'another role asked for the setting');

  // ---- the entry ----
  await as('admin');
  const cpu = tiles().CPU, memory = tiles()['内存'];
  assert(document.querySelectorAll('#siData [data-res-tune]').length === 2, 'entry count is wrong');
  for (const [name, tile] of [['CPU', cpu], ['内存', memory]]) {
    const trigger = tile.querySelector('[data-res-tune]'), label = tile.querySelector('.sit-l'), style = getComputedStyle(trigger), around = getComputedStyle(label), box = trigger.getBoundingClientRect();
    assert(trigger.textContent === name && label.textContent === name, name + ' label reads ' + label.textContent);
    assert(box.width > 5 && box.width < 60 && label.getBoundingClientRect().width > box.width + 20, name + ' hot zone is ' + box.width + 'px of ' + label.getBoundingClientRect().width);
    assert(style.cursor !== 'pointer' && around.cursor !== 'pointer' && getComputedStyle(tile).cursor !== 'pointer', name + ' has a pointer cursor');
    assert(style.borderTopWidth === '0px' && style.borderBottomWidth === '0px' && style.outlineStyle === 'none' && style.textDecorationLine === 'none' && style.boxShadow === 'none', name + ' has a border or underline');
    assert(style.backgroundColor === 'rgba(0, 0, 0, 0)' && style.backgroundImage === 'none', name + ' has a background');
    for (const key of ['color', 'fontSize', 'fontWeight', 'fontFamily', 'letterSpacing', 'opacity', 'cursor']) assert(style[key] === around[key] || key === 'opacity' && style[key] === '1', name + ' differs from its label in ' + key);
    for (const pseudo of ['::before', '::after']) assert(getComputedStyle(trigger, pseudo).content === 'none' && getComputedStyle(label, pseudo).content === 'none', name + ' shows a mark');
    assert(!trigger.title && !label.title && !tile.title && [...trigger.attributes].map(a => a.name).join() === 'data-res-tune' && !tile.classList.contains('sit-open'), name + ' gives a hint');
  }
  assert(getComputedStyle(cpu.querySelector('.sit-l')).cssText === looks.plain.html && word(cpu).getBoundingClientRect().width === looks.plain.width && cpu.getBoundingClientRect().height === looks.plain.height, 'the tile looks different to the super administrator');
  // Beside the word, on the figures and on the card nothing happens.
  for (const tile of [cpu, memory]) {
    const label = tile.querySelector('.sit-l').getBoundingClientRect(), text = tile.querySelector('[data-res-tune]').getBoundingClientRect(), card = tile.getBoundingClientRect();
    for (const [x, y] of [[text.right + 4, text.top + text.height / 2], [label.right - 3, label.top + label.height / 2], [card.left + 3, card.bottom - 3]]) clickAt(x, y);
    clickCentre(tile.querySelector('.sit-v')); clickCentre(tile); await tick();
    assert(!open() && !requests().length, 'a click outside the word opened the panel');
  }

  // ---- opening ----
  clickCentre(cpu.querySelector('[data-res-tune]')); await tick();
  const tab = () => document.querySelector('[data-tune-tab][aria-selected="true"]').dataset.tuneTab;
  assert(open() && tab() === 'cpu' && el('resourceTuneTitle').textContent.includes('web-01'), 'CPU does not open the CPU tab');
  assert(el('tune_cpu_min').value === '30' && el('tune_cpu_max').value === '45' && !el('tune_cpu_enabled').checked && el('tune_duration').value === '0', 'CPU defaults are wrong');
  closeDrawers(); await tick(); assert(!open() && !resourceTuneState && !el('resourceTuneBody').innerHTML, 'closing keeps the panel');
  const idle = requests().length; await new Promise(resolve => setTimeout(resolve, 4500)); assert(requests().length === idle, 'a closed panel keeps asking');
  clickCentre(tiles()['内存'].querySelector('[data-res-tune]')); await tick();
  assert(open() && tab() === 'memory' && el('tune_memory_min').value === '35' && el('tune_memory_max').value === '50', 'memory does not open the memory tab');
  document.querySelector('[data-tune-tab="disk"]').click();
  assert(tab() === 'disk' && el('tune_disk_path').value === '/data2<b>' && el('tune_disk_path').options.length === 3 && !el('resourceTuneBody').querySelector('#tune_disk_path b, small b'), 'disk does not start with the largest data disk: ' + el('tune_disk_path').value);
  const before = requests('GET').length; await new Promise(resolve => setTimeout(resolve, 4500));
  assert(requests('GET').length - before >= 2 && requests('GET').length - before <= 3, 'status is not read every 2 seconds: ' + (requests('GET').length - before));

  // ---- applying ----
  const off = { enabled:false, min_percent:0, max_percent:0 }, posts = () => requests('POST');
  document.querySelector('[data-tune-tab="cpu"]').click();
  el('tune_cpu_enabled').click(); type('tune_cpu_min', '50'); await tick();
  // What is typed survives a status refresh and a tab change; a mistake is not sent.
  await loadResourceTune(); assert(el('tune_cpu_min').value === '50', 'a refresh undid typing');
  document.querySelector('[data-tune-tab="memory"]').click(); el('resourceTuneApply').click(); await tick();
  assert(!posts().length && tab() === 'cpu' && el('toast').textContent.includes('不能大于'), 'min over max was sent or not explained');
  type('tune_cpu_max', '86'); el('resourceTuneApply').click(); await tick(); assert(!posts().length && el('toast').textContent.includes('85%'), '86% was sent');
  type('tune_cpu_min', ''); el('resourceTuneApply').click(); await tick(); assert(!posts().length, 'an empty value was sent');
  document.querySelector('.tune-presets button').click(); assert(el('tune_cpu_min').value === '25' && el('tune_cpu_max').value === '35' && el('tune_cpu_enabled').checked, 'preset is wrong');
  type('tune_cpu_min', '30'); type('tune_cpu_max', '45');
  document.querySelector('[data-tune-tab="disk"]').click(); el('tune_disk_enabled').click(); pick('tune_disk_path', '/data'); type('tune_disk_target', '55');
  pick('tune_duration', 'custom'); assert(!el('tune_minutes_box').hidden, 'custom minutes are hidden');
  type('tune_minutes', '43201'); el('resourceTuneApply').click(); await tick(); assert(!posts().length, '43201 minutes were sent');
  type('tune_minutes', '90');
  let go; rt.hold = new Promise(resolve => { go = resolve; });
  el('resourceTuneApply').click(); await tick(); assert(el('resourceTuneApply').disabled && el('resourceTuneReset').disabled, 'buttons stay usable while sending');
  el('resourceTuneApply').click(); rt.hold = null; go(); await tick();
  assert(posts().length === 1 && posts()[0].url === '/api/nodes/n1/resource-tune' && same(posts()[0].body, { cpu:{ enabled:true, min_percent:30, max_percent:45 }, memory:off, disk:{ enabled:true, path:'/data', target_percent:55 }, duration_minutes:90 }), 'applied ' + JSON.stringify(posts().map(p => p.body)));
  const summary = el('resourceTuneStatus').textContent;
  assert(summary.includes('补差 +20.0%') && summary.includes('当前目标 33.0%') && summary.includes('剩余 1 小时 30 分钟') && document.querySelectorAll('.tab-dot.running').length >= 2, 'status after applying is wrong: ' + summary);
  // Opened again, the form starts from what is in force.
  closeDrawers(); openResourceTune('disk'); await tick();
  assert(el('tune_disk_enabled').checked && el('tune_disk_path').value === '/data' && el('tune_disk_target').value === '55' && el('tune_duration').value === 'custom' && el('tune_minutes').value === '90', 'the form does not show the setting in force');
  rt.error = '硬盘空间不足'; el('resourceTuneApply').click(); await tick();
  assert(el('toast').textContent.includes('硬盘空间不足') && el('tune_disk_target').value === '55' && !el('resourceTuneApply').disabled, 'a refusal is not shown or lost the form'); rt.error = '';

  // ---- mount boundary matching & polling tab-dot sync on expiry ----
  const origMounts = rt.status.mounts;
  rt.status.mounts = [
    { path:'/', total:2000*GB, used:100*GB, available:1900*GB },
    { path:'/data', total:500*GB, used:100*GB, available:400*GB },
    { path:'/data2', total:1000*GB, used:600*GB, available:400*GB }
  ];
  rt.status.disk = { enabled:true, path:'/data2/sub', target_percent:55 };
  await loadResourceTune();
  assert(document.querySelector('[data-tune-card="disk"] b').textContent === '60.0%', '/data2/sub matched the wrong mount: ' + document.querySelector('[data-tune-card="disk"]').textContent);
  rt.status.mounts = [
    { path:'/', total:2000*GB, used:100*GB, available:1900*GB },
    { path:'/data', total:500*GB, used:100*GB, available:400*GB }
  ];
  await loadResourceTune();
  assert(document.querySelector('[data-tune-card="disk"] b').textContent === '5.0%', '/data2/sub falsely matched /data when /data2 was absent: ' + document.querySelector('[data-tune-card="disk"]').textContent);
  assert(!resourceTunePathWithin('D:\\\\data2\\\\logs', 'D:\\\\data') && resourceTunePathWithin('D:\\\\data2\\\\logs', 'D:\\\\') && resourceTunePathWithin('d:/data/logs', 'D:\\\\data'), 'Windows mount boundary matching is wrong');
  rt.status.mounts = origMounts;
  rt.status.disk = { enabled:true, path:'/data', target_percent:55 };
  await loadResourceTune();
  assert(document.querySelectorAll('#resourceTuneBody [data-tune-tab] .tab-dot.running').length === 2, 'expected 2 running tab dots before expiry');
  type('tune_disk_target', '62');
  rt.status = { ...rt.status, cpu:off, memory:off, disk:{ enabled:false, path:'', target_percent:0 }, duration_minutes:0, active:false, remaining_sec:0, self_cpu_percent:0, current_cpu_target:0 };
  await loadResourceTune();
  assert(el('resourceTuneStatus').textContent.includes('当前未启用') && !document.querySelector('#resourceTuneBody [data-tune-tab] .tab-dot') && el('tune_disk_target').value === '62', 'polling after expiry did not clear tab dots or clobbered form input');

  // ---- turning everything off ----
  el('resourceTuneReset').click(); await tick();
  assert(same(posts()[posts().length - 1].body, { cpu:off, memory:off, disk:{ enabled:false, path:'', target_percent:0 }, duration_minutes:0 }), 'reset sent ' + JSON.stringify(posts()[posts().length - 1].body));
  assert(el('resourceTuneStatus').textContent.includes('当前未启用') && !el('tune_disk_enabled').checked && !document.querySelector('[data-tune-tab] .tab-dot'), 'the panel still shows a setting after reset');

  // ---- another machine, and an Agent from before the feature ----
  selNode('n2'); await tick(); assert(!open() && !resourceTuneState, 'switching machines kept the panel');
  await pollSysInfo(); await tick();
  const count = requests().length; clickCentre(tiles().CPU.querySelector('[data-res-tune]')); await tick();
  assert(!open() && requests().length === count && el('toast').textContent.includes('该机器 Agent 版本较旧，请先升级 Agent'), 'an old Agent is not explained');
  goHome(); await tick(); await loadServerInfo(); await tick();
  const home = document.querySelector('#svData .sit-l'); assert(home && home.textContent === 'CPU', 'no CPU tile on the home page'); clickCentre(home.querySelector('[data-res-tune]') || home); await tick();
  assert(!open() && requests().length === count, 'the controller\\'s own CPU tile opens the panel');
  document.title = 'PASS'; document.body.innerHTML = '<pre id="result">PASS</pre>';
})().catch(error => { document.title = 'FAIL'; document.body.innerHTML = '<pre id="result"></pre>'; document.getElementById('result').textContent = 'FAIL ' + (error && error.stack || error); });
</script>`;

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-resource-tune-ui-'));
const file = path.join(dir, 'index.html');
fs.writeFileSync(file, html.replace('<head>', '<head>' + setup).replace('</body>', run + '</body>'));
const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--window-size=1440,900', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=30000', '--dump-dom', 'file://' + file], { stdio: ['ignore', 'pipe', 'ignore'] });
let out = '';
const timer = setTimeout(() => child.kill('SIGKILL'), 60000);
child.stdout.on('data', data => { out += data; });
child.on('exit', () => {
  clearTimeout(timer); fs.rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
  const result = (out.match(/<pre id="result">([\s\S]*?)<\/pre>/) || [])[1];
  if (result === 'PASS') console.log('PASS: resource usage targets: hidden entry for the super administrator only, hot zone, tabs, defaults, requests, reset, old Agent.');
  else { console.error(result || 'no result\n' + out.slice(-1500)); process.exit(1); }
});
