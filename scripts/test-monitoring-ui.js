// Run: node scripts/test-monitoring-ui.js
// Alert events, resource history charts, multi-node compare, release rollback
// and the admin-only controller backup entry, against mocked APIs.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Chrome/Chromium required');
const setup = `<script>
const now = Math.floor(Date.now() / 1000);
window.monTest = { posts: [], role: 'admin',
  events: [
    { id: 'e1', time: new Date().toISOString(), level: 'critical', kind: 'service_failed', node: 'n1', node_name: 'App-1', service: 'app', message: '服务 app 连续重启失败' },
    { id: 'e2', time: new Date().toISOString(), level: 'info', kind: 'node_online', node: 'n2', node_name: 'App-2', message: '机器 App-2 已恢复连接' },
  ],
  releases: [{ id: 'r1', time: new Date().toISOString(), user: 'dev', service: 'app', file: 'app-2.jar', size: 2048, sha256: 'abc',
    targets: [{ node: 'n1', node_name: 'App-1', ok: true, backup: '20261122-100000.jar' }, { node: 'n2', node_name: 'App-2', ok: false, error: 'disk full' }] }] };
const points = [];
for (let i = 0; i < 60; i++) if (i < 20 || i > 30) points.push({ t: now - (60 - i) * 60, cpu: i % 50, mem: 40 + i % 10, disk: 70, svc: { app: { mem: 300e6 + i * 1e6 }, worker: { mem: 100e6 } } });
const reply = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const svc = { name: 'app', state: 'running', jar: '/opt/app/app.jar', auto_start: true };
window.fetch = async (url, opt = {}) => {
  const method = opt.method || 'GET', body = opt.body && typeof opt.body === 'string' ? JSON.parse(opt.body) : null;
  if (method !== 'GET') monTest.posts.push({ url, method, body });
  if (url === '/api/me') return reply({ role: monTest.role, role_id: monTest.role, username: 'admin', menus: 'dashboard,machines,monitoring,services,files,releases', actions: 'service.control,service.backup,monitoring.ack,release.rollback' });
  if (url === '/api/nodes') return reply([
    { id: 'n1', name: 'App-1', online: true, os: 'linux', arch: 'amd64', version: '0.63.0', services: [svc] },
    { id: 'n2', name: 'App-2', online: true, os: 'linux', arch: 'amd64', version: '0.62.0', services: [svc] }]);
  if (url.startsWith('/api/events?')) return reply({ events: monTest.events, pending: monTest.events.filter(e => !e.acked_at && e.level !== 'info').length });
  if (url === '/api/events/ack') { monTest.events.forEach(e => { if (body.all || body.ids.includes(e.id)) e.acked_at = new Date().toISOString(), e.acked_by = 'admin'; }); return reply({ acked: 1 }); }
  if (url.startsWith('/api/nodes/n1/metrics')) return reply({ points, step: 60, interval: 60 });
  if (url.startsWith('/api/releases?')) return reply({ releases: monTest.releases });
  if (url === '/api/releases/r1/rollback') { monTest.releases[0].rollback = { time: new Date().toISOString(), user: 'admin', results: [{ node: 'n1', ok: true }] }; return reply({ results: [{ node: 'n1', node_name: 'App-1', ok: true }, { node: 'n2', skipped: true }] }); }
  if (url === '/api/server/restore') return reply({ pending: false });
  const spec = node => ({ spec: { name: 'app', jar: '/opt/app/app.jar', jvm_opts: node === 'n1' ? ['-Xmx512m'] : ['-Xmx1g'], auto_start: true, env: { PROFILE: 'prod' } }, status: svc });
  if (url === '/api/nodes/n1/services/app') return reply(spec('n1'));
  if (url === '/api/nodes/n2/services/app') return reply(spec('n2'));
  if (/\\/api\\/nodes\\/n[12]\\/services\\/app\\/files\\?tree=1/.test(url)) return reply({ tree: true, path: '', files: [{ name: 'app.jar', size: 1000, mod_time: '2026-11-20 10:00' }, { name: 'application.yml', size: 20, editable: true }] });
  if (url === '/api/nodes/n1/services/app/files/read') return reply({ content: 'server:\\n  port: 8080\\nspring:\\n  profiles: prod\\n' });
  if (url === '/api/nodes/n2/services/app/files/read') return reply({ content: 'server:\\n  port: 9090\\nspring:\\n  profiles: prod\\n' });
  if (url === '/api/server/info') return reply({ version: '0.63.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return reply({ endpoints: [] });
  if (url === '/api/node-groups') return reply({ groups: [] });
  if (url === '/api/operations') return reply({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url.endsWith('/nginx')) return reply({ configured: false });
  if (url.endsWith('/jdks')) return reply({ jdks: [] });
  if (url.endsWith('/db')) return reply({ conns: [] });
  if (url.endsWith('/sysinfo')) return reply({});
  return reply({});
};
window.confirm = () => true;
try { localStorage.clear(); } catch (_) {}
</script>`;
const run = `<script>(async () => {
  const assert = (ok, msg) => { if (!ok) throw new Error(msg); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  await refresh(); await sleep(50); await loadEvents(); await sleep(10);
  assert(!el('alertBadge').hidden && el('alertBadge').textContent === '1' && el('alertButton').classList.contains('has-alerts'), 'alert badge missing: ' + el('alertBadge').textContent);
  // Alerts are not on the home page; the header button opens them in a drawer.
  assert(!el('main').querySelector('#eventsWrap, #eventsCard'), 'alerts still on the home page');
  el('alertButton').click(); await sleep(10);
  assert(el('eventsDrawer').classList.contains('open') && el('eventsDrawer').contains(el('eventsWrap')), 'alert button did not open the drawer');
  assert(el('eventsWrap').textContent.includes('连续重启失败') && !el('eventsWrap').textContent.includes('已恢复连接'), 'pending list wrong: ' + el('eventsWrap').textContent);
  eventsShowAcked = true; renderEvents();
  assert(el('eventsWrap').textContent.includes('已恢复连接'), 'show-all omitted info events');
  await ackEvents(['e1'], false); await sleep(10);
  assert(monTest.posts.some(p => p.url === '/api/events/ack' && p.body.ids[0] === 'e1') && el('alertBadge').hidden && !el('alertButton').classList.contains('has-alerts'), 'ack did not post or clear badge');
  closeDrawers();
  assert(el('serverBackupSlot').textContent.includes('下载备份'), 'admin backup entry missing');
  const tools = document.querySelector('.home-server-card h2 .home-server-tools'), rate = el('svSel').getBoundingClientRect();
  const download = [...el('serverBackupSlot').querySelectorAll('button')].find(b => b.textContent === '下载备份').getBoundingClientRect();
  assert(tools.contains(el('svSel')) && tools.contains(el('serverBackupSlot')) && rate.right <= download.left + 1, 'sampling rate is not left of the backup button in the title row');

  selNode('n1'); await sleep(20);
  setNodeTab('history'); await sleep(50);
  assert(!el('nodePanelHistory').hidden && el('nodePanelServices').hidden, 'history tab did not replace the service list');
  const charts = document.querySelectorAll('#historyWrap .hchart');
  assert(charts.length === 4, 'expected 4 history charts, got ' + charts.length);
  assert(document.querySelectorAll('#historyWrap .hline')[0].getAttribute('d').split('M').length - 1 === 2, 'outage gap did not break the CPU line');
  assert(charts[3].querySelector('.hlegend').textContent.includes('worker'), 'service legend missing');
  const svg = charts[0].querySelector('svg'), box = svg.getBoundingClientRect();
  svg.dispatchEvent(new MouseEvent('mousemove', { clientX: box.left + box.width * 0.5, clientY: box.top + 20, bubbles: true }));
  assert(!el('htip0').hidden && el('htip0').textContent.includes('CPU'), 'hover tooltip missing');
  assert(document.querySelector('#historyWrap .history-table tbody tr'), 'data table missing');
  setHistoryRange('7d'); await sleep(30);
  assert(document.querySelector('#historyBox .history-range[aria-pressed="true"]').dataset.range === '7d', 'range button not active');

  openCompare('app'); await runCompare(); await sleep(20);
  const table = el('compareBody').querySelector('.compare-table');
  assert(table && table.querySelector('tr.diff') && table.textContent.includes('-Xmx1g'), 'spec difference not highlighted');
  await compareFile('application.yml'); await sleep(10);
  const diff = el('compareBody').querySelector('.diff-view').textContent;
  assert(diff.includes('- ' + '  port: 8080') && diff.includes('+ ' + '  port: 9090') && !diff.includes('+   profiles'), 'file diff wrong: ' + diff);

  await openReleases('app'); await sleep(10);
  assert(el('releaseBody').textContent.includes('1/2 台成功'), 'release summary missing');
  await rollbackRelease('r1'); await sleep(20);
  assert(monTest.posts.some(p => p.url === '/api/releases/r1/rollback'), 'rollback not requested');
  assert(el('releaseBody').textContent.includes('回退') && !el('releaseBody').querySelector('button.danger'), 'rolled-back release still offers rollback');
  el('releaseDrawer').querySelector('.d-head button:last-child').click();
  assert(!el('releaseDrawer').classList.contains('open'), 'release drawer close button left it open');
  for (const drawer of document.querySelectorAll('.drawer')) {
    drawer.classList.add('open'); closeDrawers();
    assert(!document.querySelector('.drawer.open'), drawer.id + ' stays open after closeDrawers');
  }

  myRole = 'manager'; builtFor = null; selId = null; renderMain(); await sleep(10);
  assert(!el('serverBackupSlot').textContent.includes('下载备份'), 'manager sees controller backup');
  myRole = 'viewer'; myRoleActions = new Set(); builtFor = null; renderMain(); await sleep(10);
  assert(!canAckEvents() && !canRollbackReleases(), 'viewer may ack or roll back');
  // Acknowledging and rolling back are their own permissions, not 启停服务 and 管理备份.
  myRole = 'operator'; myRoleActions = new Set(['service.control', 'service.backup']); myRoleMenus = new Set(['dashboard', 'machines', 'monitoring', 'services', 'files', 'releases']);
  assert(!canAckEvents() && !canRollbackReleases(), 'service control or backup still allows ack or rollback');
  myRoleActions = new Set(['monitoring.ack', 'release.rollback']);
  assert(canAckEvents() && canRollbackReleases(), 'the new permissions do not allow ack or rollback');
  myRoleMenus.delete('releases');
  assert(!canRollbackReleases(), 'rollback offered without the release records menu');
  myRole = 'admin'; myRoleActions = null; myRoleMenus = null; builtFor = null; selId = null; renderMain(); await sleep(10);
  myRoleMenus = new Set(['dashboard', 'machines', 'monitoring', 'services', 'files']); applyRoleControlVisibility(); await sleep(0);
  const card = [...document.querySelectorAll('.home-section-card')].find(c => c.textContent.includes('发布记录'));
  assert(card && card.dataset.roleHidden === '1' && el('updReleaseBtn').dataset.roleHidden === '1', 'release records shown without their menu');
  myRoleMenus.add('releases'); applyRoleControlVisibility(); await sleep(0);
  assert(!card.dataset.roleHidden && !el('updReleaseBtn').dataset.roleHidden, 'release records hidden with their menu');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer);
  document.documentElement.dataset.monitoringTest = 'PASS';
})().catch(error => { document.documentElement.dataset.monitoringTest = 'FAIL'; const pre = document.createElement('pre'); pre.id = 'monitoring-error'; pre.textContent = error.stack; document.body.appendChild(pre); });</script>`;
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-monitoring-ui-'));
(async () => {
  try {
    const file = path.join(temp, 'test.html');
    fs.writeFileSync(file, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--window-size=1400,1000',
        '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=8000', 'file://' + file]);
      let stdout = '', stderr = '';
      const timer = setTimeout(() => child.kill(), 20000);
      child.stdout.on('data', d => stdout += d); child.stderr.on('data', d => stderr += d);
      child.on('error', reject); child.on('close', () => { clearTimeout(timer); resolve({ stdout, stderr }); });
    });
    if (!result.stdout.includes('data-monitoring-test="PASS"')) {
      const failure = [...result.stdout.matchAll(/<pre id="monitoring-error">([\s\S]*?)<\/pre>/g)];
      throw new Error(failure.length ? failure[failure.length - 1][1] : result.stderr || 'UI test did not finish');
    }
    console.log('PASS: alert badge/list/ack, history charts with gaps/hover/table/range, compare spec+file diff, release rollback, ack and rollback and the release records menu are their own permissions, every drawer closes, admin-only backup');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(e => { console.error(e); process.exitCode = 1; });
