// Generate role guide screenshots from the real UI with clearly fictional data.
// Run: node scripts/generate-role-manual-screenshots.js
const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');

const root = path.join(__dirname, '..');
const html = fs.readFileSync(path.join(root, 'internal/server/web/index.html'), 'utf8');
const chrome = process.env.BROWSER_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(candidate => fs.existsSync(candidate));
if (!chrome) throw new Error('Set BROWSER_BIN to Chrome or Chromium');

const outputDir = path.join(root, 'docs/images/roles');
fs.mkdirSync(outputDir, { recursive: true });
const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-role-guide-'));
const requestedScenes = new Set(process.argv.slice(2));

function fixture(role, scene) {
  const setup = `<script>
const manualRole = ${JSON.stringify(role)};
const manualResponse = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
const manualNodes = [{
  id: 'demo-node-01', name: 'demo-agent', label: '演示应用机', ip: '192.0.2.10',
  os: 'linux', arch: 'amd64', version: '0.52.2', data_dir: '/opt/jarpilot-agent',
  online: true, latency_probe: true, latency_ms: 12, existing_services: true, managed_processes: true, nacos_install: true, binary_service_install: true, service_console: true, machine_env: true, file_manage: true, file_download: true, nginx_dir_manage: true, nginx_file_rename: true, db_data: true,
  web_backups: true, web_rollback: true, backup_delete: true, backup_notes: true,
  services: [
    { name: 'order-api', state: 'running', pid: 12560, mem_rss: 183500800, uptime_sec: 86520, restarts: 0, healthy: true, jar: '/opt/apps/order-api.jar' },
    { name: 'report-job', state: 'stopped', pid: 0, mem_rss: 0, uptime_sec: 0, restarts: 0, jar: '/opt/apps/report-job.jar' }
  ]
}];
window.fetch = async (url, options = {}) => {
  if (url === '/api/me') return manualResponse({ role: manualRole, username: manualRole + '-demo', csrf: 'demo' });
  if (url === '/api/nodes') return manualResponse(manualNodes);
  if (url === '/api/node-groups') return manualResponse({ groups: [] });
  if (url === '/api/dial') return manualResponse({ endpoints: ['tls://agent.example.test:7720'], tls_certificates: { 'tls://agent.example.test:7720': true }, reboot_allowed: {} });
  if (url === '/api/server/info') return manualResponse({ version: '0.52.2', listen_addr: '127.0.0.1:7700', nodes: 1, online: 1, started_at: '2026-10-19 09:00', sysinfo: { hostname: 'demo-server', os: 'linux', arch: 'amd64', cpu_percent: 12.5, num_cpu: 8, mem_total: 17179869184, mem_used: 5368709120, disk_total: 214748364800, disk_used: 80530636800, uptime_sec: 86400 }, upgrade: { supported: false } });
  if (url === '/api/operations') return manualResponse({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url === '/api/nodes/demo-node-01/sysinfo') return manualResponse({ cpu_percent: 19.2, num_cpu: 8, mem_total: 17179869184, mem_used: 5368709120, disk_total: 214748364800, disk_used: 80530636800, uptime_sec: 86400 });
  if (url === '/api/nodes/demo-node-01/nginx') return manualResponse({ configured: true, conf_ok: true, bin_ok: true, running: true, pid: 1642, config: { type: 'nginx', bin: '/usr/sbin/nginx', conf_dir: '/etc/nginx' } });
  if (url.startsWith('/api/nodes/demo-node-01/nginx/files?')) return manualResponse({ tree: true, path: '', offset: 0, conf_dir: '/etc/nginx', files: [{ name: 'nginx.conf', path: 'nginx.conf', is_dir: false, is_regular: true, size: 4180, editable: true }, { name: 'conf.d', path: 'conf.d', is_dir: true }] });
  if (url === '/api/nodes/demo-node-01/jdks') return manualResponse({ jdks: [] });
  if (url === '/api/nodes/demo-node-01/existing-service/processes') return manualResponse([{ pid: 1321, name: 'java', kind: 'nacos', jar: '/opt/nacos/target/nacos-server.jar' }, { pid: 2468, name: 'redis-server', kind: 'redis' }, { pid: 3512, name: 'minio', kind: 'minio' }, { pid: 4620, name: 'rustfs', kind: 'rustfs' }]);
  if (url === '/api/nodes/demo-node-01/machine-env') return manualResponse({ values: { JAVA_HOME: '/opt/jdk17', APP_PROFILE: 'production' }, revision: 'demo-revision' });
  if (url === '/api/nodes/demo-node-01/services/nacos-demo/nacos') {
    const op = JSON.parse(options.body || '{}').op;
    if (op === 'namespaces') return manualResponse({ namespaces: [{ id: 'public', name: 'public', desc: '', config_count: 2 }, { id: 'production', name: '生产环境', desc: '线上配置', config_count: 3 }] });
    if (op === 'configs') return manualResponse({ configs: [{ data_id: 'application.yml', group: 'DEFAULT_GROUP', type: 'yaml', md5: 'demo-md5' }, { data_id: 'gateway.properties', group: 'DEFAULT_GROUP', type: 'properties', md5: 'demo-md5-2' }], total: 2, page: 1 });
    return manualResponse({ result: 'ok' });
  }
  if (url === '/api/nodes/demo-node-01/db') return manualResponse({ conns: [{ name: 'demo-mysql', type: 'mysql', host: '192.0.2.20', port: 3306, db_name: 'app_demo', revision: 'demo-revision' }] });
  if (url.startsWith('/api/nodes/demo-node-01/services/order-api/logs?')) return manualResponse({ lines: ['2026-10-20 09:00:00 order-api started', '2026-10-20 09:00:01 listening on port 8080'] });
  if (url.startsWith('/api/nodes/demo-node-01/db/demo-mysql/data?')) {
    if (url.includes('op=tables')) return manualResponse({ tables: [{ name: 'orders', type: 'BASE TABLE' }] });
    const columns = [{ name: 'id', data_type: 'bigint', primary_key: true, nullable: false }, { name: 'status', data_type: 'varchar', nullable: false }, { name: 'amount', data_type: 'decimal', nullable: false }];
    if (url.includes('op=schema')) return manualResponse({ columns, primary_key: ['id'] });
    if (url.includes('op=rows')) return manualResponse({ columns, primary_key: ['id'], offset: 0, limit: 50, rows: [{ values: { id: '1001', status: 'paid', amount: '99.50' }, row_token: 'demo-row-token' }, { values: { id: '1002', status: 'pending', amount: '28.00' }, row_token: 'demo-row-token-2' }] });
  }
  if (url === '/api/nodes/demo-node-01/reboot') return manualResponse({});
  return manualResponse({});
};
try { localStorage.clear(); sessionStorage.clear(); } catch (_) {}
</script>`;
  const run = `<script>
(async () => {
  if (${JSON.stringify(scene)} === 'nacos_manager') { manualNodes[0].nacos_manage = true; manualNodes[0].services.push({ name: 'nacos-demo', kind: 'nacos', nacos_major: 3, health_target: '8848', state: 'running', pid: 3012, uptime_sec: 7200, restarts: 0, jar: '/opt/jarpilot-agent/apps/nacos-demo/nacos/target/nacos-server.jar' }); }
  if (${JSON.stringify(scene)} === 'console') { manualNodes[0].services.push({ name: 'nacos-demo', kind: 'nacos', nacos_major: 3, health_target: '8848', state: 'running', pid: 3012, uptime_sec: 7200, restarts: 0, jar: '/opt/jarpilot-agent/apps/nacos-demo/nacos/target/nacos-server.jar' }, { name: 'minio-demo', kind: 'minio', state: 'running', pid: 3022, uptime_sec: 3600, restarts: 0, jar: '/opt/jarpilot-agent/apps/minio-demo/bin/minio' }); }
  await refresh();
  await new Promise(resolve => setTimeout(resolve, 60));
  if (['services', 'console', 'process', 'takeover', 'machine_env', 'nacos', 'nacos_manager', 'cache', 'storage', 'proxy', 'database', 'database_add', 'database_dm', 'database_edit', 'database_sql', 'logs'].includes(${JSON.stringify(scene)})) {
    selNode('demo-node-01');
    await new Promise(resolve => setTimeout(resolve, 100));
    if (${JSON.stringify(scene)} === 'proxy') await openNginx();
    if (${JSON.stringify(scene)} === 'nacos') { toggleNacos(true); const password = document.getElementById('nacos_admin_password'); password.value = 'example-password-123'; password.dispatchEvent(new Event('input')); }
    if (${JSON.stringify(scene)} === 'nacos_manager') { openNacosManager('nacos-demo'); document.getElementById('nacPassword').value='demo-password'; await nacosManagerConnect(); await nacosManagerSwitch('configs'); }
    if (${JSON.stringify(scene)} === 'process') { toggleExistingService(true); document.getElementById('ex_mode').value='process'; existingModeChanged(); await new Promise(resolve => setTimeout(resolve, 100)); openDrawer('serviceDrawer'); }
    if (${JSON.stringify(scene)} === 'takeover') { toggleExistingService(true, true); await new Promise(resolve => setTimeout(resolve, 100)); }
    if (${JSON.stringify(scene)} === 'machine_env') await openMachineEnv();
    if (${JSON.stringify(scene)} === 'cache' || ${JSON.stringify(scene)} === 'storage') toggleBinaryService(${JSON.stringify(scene)}, true);
    if (${JSON.stringify(scene)} === 'database_add') toggleDBAdd();
    if (${JSON.stringify(scene)} === 'database_dm') { toggleDBAdd(); document.getElementById('db_type').value='dm'; document.getElementById('db_type').dispatchEvent(new Event('change')); document.getElementById('db_name').value='dameng-main'; document.getElementById('db_host').value='192.0.2.30'; document.getElementById('db_user').value='APP'; document.getElementById('db_dbname').value='BUSINESS'; }
    if (${JSON.stringify(scene)} === 'database_edit') editDB('demo-mysql');
    if (${JSON.stringify(scene)} === 'database' || ${JSON.stringify(scene)} === 'database_sql') {
      const button = document.querySelector('[data-db-action="open"]');
      if (!button) throw new Error('database connection row missing');
      await dbConnectionAction(button);
      await new Promise(resolve => setTimeout(resolve, 100));
      if (${JSON.stringify(scene)} === 'database_sql') {
        document.getElementById('dbConsoleTab').click();
        document.getElementById('dbQ').value = "UPDATE orders SET status = 'paid' WHERE id = 1002";
      }
    }
    if (${JSON.stringify(scene)} === 'logs') await openLogs('order-api');
  } else {
    goHome();
    dialOpen = true;
    await renderDial();
  }
  const required = ${JSON.stringify(role)} === 'operator'
    ? (${JSON.stringify(scene)} === 'home'
      ? !!document.querySelector('#dialRows .dial-cert-label') && !document.getElementById('addNodeBtn').hidden
      : ${JSON.stringify(scene)} === 'machine_env'
        ? document.getElementById('machineEnvDrawer').classList.contains('open') && document.getElementById('machineEnvText').value.includes('APP_PROFILE=production')
        : ${JSON.stringify(scene)} === 'takeover'
          ? !!existingDraft('demo-node-01').middlewareOnly && document.getElementById('ex_mode').parentElement.hidden
          : !!document.querySelector('#svcTbody .danger') && !document.getElementById('machineRebootBtn') && (${JSON.stringify(scene)} !== 'console' || document.querySelectorAll('[data-console-service]:not([disabled])').length === 2))
    : (${JSON.stringify(scene)} === 'home'
      ? !document.getElementById('addNodeBtn').hidden
      : ${JSON.stringify(scene)} === 'services'
        ? !!document.getElementById('existingServiceBtn') && !document.querySelector('#svcTbody .danger')
        : ${JSON.stringify(scene)} === 'console'
          ? document.querySelectorAll('[data-console-service]:not([disabled])').length === 2
        : ${JSON.stringify(scene)} === 'takeover'
          ? !!existingDraft('demo-node-01').middlewareOnly && document.getElementById('ex_processes').options.length >= 4
        : ${JSON.stringify(scene)} === 'process'
          ? !!document.getElementById('ex_processes') && document.getElementById('ex_processes').options.length === 5 && document.getElementById('serviceDrawer').classList.contains('open')
        : ${JSON.stringify(scene)} === 'nacos'
          ? !!document.getElementById('nacosFields') && !document.getElementById('serviceTabNacos').disabled && document.getElementById('nacosDeployBtn').hidden
        : ${JSON.stringify(scene)} === 'nacos_manager'
          ? document.getElementById('nacosManageDrawer').classList.contains('open') && document.getElementById('nacosManageBody').textContent.includes('application.yml')
        : ${JSON.stringify(scene)} === 'cache' || ${JSON.stringify(scene)} === 'storage'
          ? !!document.getElementById(${JSON.stringify(scene)} + 'Fields') && !document.getElementById(${JSON.stringify(scene)} === 'cache' ? 'serviceTabCache' : 'serviceTabStorage').disabled
        : ${JSON.stringify(scene)} === 'proxy'
          ? [...document.querySelectorAll('#ngBody button')].some(button => button.textContent.includes('检测配置') && !button.disabled)
          : ${JSON.stringify(scene)} === 'logs'
            ? !!document.getElementById('clearLogBtn') && document.getElementById('clearLogBtn').style.display !== 'none'
            : ${JSON.stringify(scene)} === 'database_add'
              ? !!document.getElementById('dbConnectionForm') && !document.getElementById('dbConnectionForm').hidden && !!document.querySelector('[data-db-action="edit"]') && !document.querySelector('[data-db-action="remove"]')
            : ${JSON.stringify(scene)} === 'database_dm'
              ? document.getElementById('db_type')?.value === 'dm' && document.getElementById('db_port')?.value === '5236'
            : ${JSON.stringify(scene)} === 'database_edit'
              ? !!document.getElementById('db_passset') && !document.getElementById('dbConnectionForm').hidden && !document.querySelector('[data-db-action="remove"]')
            : ${JSON.stringify(scene)} === 'database_sql'
              ? !!document.getElementById('dbQ') && !document.getElementById('dbConsolePane').hidden
              : !!document.getElementById('dbInsertRowBtn') && !!document.getElementById('dbConsoleTab'));
  if (!required) throw new Error('role-specific controls missing');
  document.documentElement.setAttribute('data-manual-ready', 'yes');
})().catch(error => {
  document.documentElement.setAttribute('data-manual-error', error.message);
});
</script>`;
  return html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
}

try {
  for (const [role, scene] of [
    ['operator', 'home'], ['operator', 'services'], ['operator', 'console'], ['operator', 'takeover'], ['operator', 'machine_env'],
    ['developer', 'home'], ['developer', 'services'], ['developer', 'console'], ['developer', 'process'], ['developer', 'takeover'], ['developer', 'nacos'], ['developer', 'nacos_manager'], ['developer', 'cache'], ['developer', 'storage'], ['developer', 'proxy'], ['developer', 'database'], ['developer', 'database_add'], ['developer', 'database_dm'], ['developer', 'database_edit'], ['developer', 'database_sql'], ['developer', 'logs'],
  ]) {
    const name = `${role}-${scene}`;
    if (requestedScenes.size && !requestedScenes.has(name)) continue;
    const page = path.join(temporary, `${name}.html`);
    const target = path.join(outputDir, `${name}.png`);
    fs.writeFileSync(page, fixture(role, scene));
    const result = spawnSync(chrome, [
      '--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking',
      '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage',
      '--user-data-dir=' + path.join(temporary, `profile-${name}`),
      '--window-size=' + (scene === 'database_add' || scene === 'database_dm' || scene === 'database_edit' || scene === 'nacos' || scene === 'nacos_manager' || scene === 'process' || scene === 'takeover' || scene === 'machine_env' || scene === 'cache' || scene === 'storage' ? '1800,1200' : '1800,900'), '--virtual-time-budget=1800',
      '--screenshot=' + target, '--dump-dom', 'file://' + page,
    ], { encoding: 'utf8', timeout: 20000, maxBuffer: 20 * 1024 * 1024 });
    if (result.error || result.status !== 0 || !result.stdout.includes('data-manual-ready="yes"')) {
      throw new Error(`${name}: ${result.error || result.stdout.match(/data-manual-error="([^"]+)/)?.[1] || result.stderr || 'not ready'}`);
    }
    console.log(target);
  }
} finally {
  fs.rmSync(temporary, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}
