// Run: node scripts/test-system-packages-ui.js
// Offline Linux system package installation drawer: visibility/disabled rules
// across OS, online state, Agent capability and custom roles; non-root guard;
// preflight tables, core library warnings and confirmation gate; live log
// streaming, drawer close/reopen recovery, post-install executable guidance,
// and DOM XSS neutralization.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { execFile } = require('child_process');

const chrome = process.env.BROWSER_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
  '/usr/bin/chromium-browser',
].find(fs.existsSync);
if (!chrome) throw new Error('Chrome/Chromium required (set BROWSER_BIN)');

const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) {
  new vm.Script(script);
}

const setup = `<script>
window.sysPkgXSS = 0;
window.spTest = {
  calls: [],
  uploads: [],
  outputReads: [],
  copied: [],
  nodeInfos: {},
  preflightReply: null,
  installReply: null,
  cancelError: '',
};

const answer = (data, status = 200) => ({
  ok: status < 400,
  status,
  text: async () => JSON.stringify(data),
});

window.fetch = async (url, opt = {}) => {
  const method = opt.method || 'GET';
  let body = null;
  if (typeof opt.body === 'string' && opt.body) {
    try { body = JSON.parse(opt.body); } catch (_) { body = opt.body; }
  }
  spTest.calls.push({ method, url, body });

  if (url === '/api/me') return answer({ role: 'admin', role_id: 'admin', username: 'admin', csrf: 'csrf-tok', all_nodes: 'true' });
  if (url === '/api/nodes') return answer([
    { id: 'linux-new', name: 'rocky-01', label: '生产 Linux', os: 'linux', arch: 'amd64', online: true, terminal_exec: true, terminal_stream: true, disk_mount: true, system_packages: true, services: [] },
    { id: 'linux-nonroot', name: 'rocky-nonroot', label: '非Root机器', os: 'linux', arch: 'amd64', online: true, terminal_exec: true, system_packages: true, services: [] },
    { id: 'linux-old', name: 'centos-old', label: '旧版 Linux', os: 'linux', arch: 'amd64', online: true, terminal_exec: true, system_packages: false, services: [] },
    { id: 'linux-off', name: 'ubuntu-off', label: '离线 Linux', os: 'linux', arch: 'amd64', online: false, terminal_exec: true, system_packages: true, services: [] },
    { id: 'win-01', name: 'win-srv', label: 'Windows 节点', os: 'windows', arch: 'amd64', online: true, terminal_exec: true, system_packages: false, services: [] },
    { id: 'mac-01', name: 'mac-mini', label: 'macOS 节点', os: 'darwin', arch: 'arm64', online: true, terminal_exec: true, system_packages: false, services: [] },
  ]);
  if (url === '/api/node-groups') return answer({ groups: [] });
  if (url === '/api/dial') return answer({ endpoints: [] });
  if (url === '/api/operations') return answer({ active: [], recent: [], upgrade: { state: 'idle' } });
  if (url === '/api/server/info') return answer({ version: '0.68.1', sysinfo: {}, upgrade: { supported: false } });

  const infoMatch = url.match(/^\\/api\\/nodes\\/([^/?]+)\\/system-packages$/);
  if (infoMatch && method === 'GET') {
    const nid = decodeURIComponent(infoMatch[1]);
    return answer(spTest.nodeInfos[nid] || { supported: true, os: 'linux', arch: 'amd64', machine_arch: 'x86_64', os_name: 'Rocky Linux', os_version: '9.3', kernel_version: '5.14.0-362.el9.x86_64', package_family: 'rpm', managers: ['dnf', 'rpm'], batch: null });
  }

  const cancelMatch = url.match(/^\\/api\\/nodes\\/([^/?]+)\\/system-packages\\/cancel$/);
  if (cancelMatch && method === 'POST') {
    const nid = decodeURIComponent(cancelMatch[1]);
    if (spTest.cancelError) return answer({ error: spTest.cancelError }, 502);
    if (spTest.nodeInfos[nid]) spTest.nodeInfos[nid].batch = null;
    return answer({ result: 'ok' });
  }

  const installMatch = url.match(/^\\/api\\/nodes\\/([^/?]+)\\/system-packages\\/install$/);
  if (installMatch && method === 'POST') {
    const nid = decodeURIComponent(installMatch[1]);
    const batch = spTest.installReply;
    if (spTest.nodeInfos[nid]) spTest.nodeInfos[nid].batch = batch;
    return answer(batch);
  }

  if (url.includes('/system-packages/output?')) {
    return new Promise(resolve => {
      spTest.outputReads.push({
        url,
        reply: (data, status = 200) => resolve(answer(data, status)),
      });
    });
  }

  return answer({});
};

try { localStorage.clear(); sessionStorage.clear(); } catch (_) {}
</script>`;

const run = `<script>(async () => {
  const assert = (ok, msg) => { if (!ok) throw new Error(msg); };
  const el = id => document.getElementById(id);
  const tick = async (n = 12) => {
    for (let i = 0; i < n; i++) {
      await Promise.resolve();
      await new Promise(resolve => setTimeout(resolve, 0));
    }
  };
  const waitOutputRead = async () => {
    for (let i = 0; i < 120 && !spTest.outputReads.length; i++) await tick(2);
    assert(spTest.outputReads.length === 1, 'expected 1 pending output read, got ' + spTest.outputReads.length);
    return spTest.outputReads.shift();
  };

  uploadWithProgress = async (url, fd, label) => {
    const file = fd.get('file');
    spTest.uploads.push({ url, filename: fd.get('filename'), fileName: file ? file.name : '', label });
    if (typeof spTest.preflightReply === 'function') return spTest.preflightReply(url, fd);
    return spTest.preflightReply;
  };
  copyText = async text => { spTest.copied.push(text); return true; };

  await refresh();
  applyPageRefresh(0);
  if (typeof svTimer !== 'undefined' && svTimer) clearInterval(svTimer);
  if (typeof siTimer !== 'undefined' && siTimer) clearInterval(siTimer);
  await tick();

  // ---- 1. Entry visibility & disabled states across OS, online/capability, and roles ----
  selNode('linux-new');
  await tick(4);
  assert(el('sysPkgBtn') && !el('sysPkgBtn').disabled && !el('sysPkgBtn').dataset.roleHidden, 'online Linux node with system_packages should have enabled #sysPkgBtn');

  selNode('linux-old');
  await tick(4);
  assert(el('sysPkgBtn') && el('sysPkgBtn').disabled, 'old Linux node (!system_packages) must render disabled #sysPkgBtn');
  openSystemPackages();
  assert(!el('sysPkgDrawer').classList.contains('open') && el('toast').textContent.includes('升级'), 'openSystemPackages on old Linux node must not open drawer');

  selNode('linux-off');
  await tick(4);
  assert(el('sysPkgBtn') && el('sysPkgBtn').disabled, 'offline Linux node must render disabled #sysPkgBtn');

  selNode('win-01');
  await tick(4);
  assert(!el('sysPkgBtn'), 'Windows node must NOT render #sysPkgBtn');

  selNode('mac-01');
  await tick(4);
  assert(!el('sysPkgBtn'), 'macOS node must NOT render #sysPkgBtn');

  // Role checks: operator, developer, viewer, and manager-without-terminal must not see #sysPkgBtn;
  // custom viewer role granted machine.terminal must see #sysPkgBtn.
  const setRole = (role, actionsCsv) => {
    myRole = role;
    myRoleID = role;
    myRoleActions = actionsCsv === null ? null : new Set(actionsCsv.split(',').filter(Boolean));
    myRoleMenus = new Set(['dashboard', 'machines', 'services']);
    myAllNodes = true;
    builtFor = null;
    renderMain();
    applyRoleControlVisibility(document);
  };

  selNode('linux-new');
  for (const [r, acts] of [
    ['operator', null],
    ['developer', null],
    ['viewer', null],
    ['manager', 'machine.group,machine.env'],
  ]) {
    setRole(r, acts);
    await tick(2);
    const btn = el('sysPkgBtn');
    assert(!btn || btn.dataset.roleHidden === '1', 'role ' + r + ' (' + acts + ') should not see #sysPkgBtn');
  }

  setRole('viewer', 'machine.terminal');
  await tick(2);
  assert(el('sysPkgBtn') && !el('sysPkgBtn').disabled && !el('sysPkgBtn').dataset.roleHidden, 'custom viewer role with machine.terminal must see enabled #sysPkgBtn');

  // Restore admin role.
  setRole('admin', null);
  await tick(2);

  // ---- 2. Non-root Linux interaction aligned with disks.js ----
  spTest.nodeInfos['linux-nonroot'] = {
    supported: false,
    reason: 'Agent 不是以 root 运行，无法安装系统包',
    os: 'linux',
    arch: 'amd64',
    machine_arch: 'x86_64',
    os_name: 'Rocky Linux',
    os_version: '9.3',
    kernel_version: '5.14.0-362.el9.x86_64',
    package_family: 'rpm',
    managers: ['dnf', 'rpm'],
  };
  selNode('linux-nonroot');
  openSystemPackages();
  await tick();
  const nonRootText = el('sysPkgBody').textContent;
  assert(el('sysPkgDrawer').classList.contains('open'), 'sysPkgDrawer should open on non-root Linux node');
  assert(nonRootText.includes('Rocky Linux 9.3') && nonRootText.includes('x86_64（amd64）') && nonRootText.includes('RPM 系') && nonRootText.includes('dnf / rpm'), 'non-root drawer header should still display distro, arch and managers: ' + nonRootText);
  assert(nonRootText.includes('Agent 不是以 root 运行，无法安装系统包'), 'non-root drawer body should explain non-root reason');
  assert(!el('sysPkgArchiveInput') && !el('sysPkgBody').textContent.includes('上传离线包归档并预检'), 'non-root drawer must not expose upload entry');
  closeDrawers();

  // ---- 3. Upload validation, preflight display, core warnings & confirmation gate ----
  spTest.nodeInfos['linux-new'] = {
    supported: true,
    os: 'linux',
    arch: 'amd64',
    machine_arch: 'x86_64',
    os_name: 'Rocky Linux',
    os_version: '9.3',
    kernel_version: '5.14.0-362.el9.x86_64',
    package_family: 'rpm',
    managers: ['dnf', 'rpm'],
    batch: null,
  };
  selNode('linux-new');
  openSystemPackages();
  await tick();
  assert(el('sysPkgArchiveInput'), 'supported root Linux node should show upload section');

  const pickArchive = name => {
    const dt = new DataTransfer();
    dt.items.add(new File(['archive-bytes'], name));
    const input = el('sysPkgArchiveInput');
    input.files = dt.files;
    input.dispatchEvent(new Event('change', { bubbles: true }));
  };

  // Invalid bare .rpm file must be rejected on client before upload.
  pickArchive('google-chrome.rpm');
  await tick(4);
  assert(spTest.uploads.length === 0 && el('toast').textContent.includes('.tar.gz'), 'bare .rpm should be rejected before uploading');

  const xssPayload = '<img src=x onerror="window.sysPkgXSS=1">';
  const preflightBatch = {
    batch_id: 'batch-ui-001',
    state: 'preflight_ready',
    archive_name: 'chrome-deps-' + xssPayload + '.tar.gz',
    format: 'rpm',
    tool: 'dnf',
    total_packages: 4,
    expires_at: '2026-12-04T12:30:00Z',
    new_packages: [
      { name: 'google-chrome-stable', version: '120.0.6099.109-1', arch: 'x86_64', file: 'google-chrome-stable.rpm' },
      { name: 'libgbm-' + xssPayload, version: '21.3.0-1.el9', arch: 'x86_64', file: 'libgbm' + xssPayload + '.rpm' },
    ],
    upgrade_packages: [
      { name: 'glibc', version: '2.34-83.el9_3.7', current_version: '2.34-60.el9', arch: 'x86_64', file: 'glibc.rpm', core: true },
    ],
    core_warnings: [
      '将变更系统基础包 glibc（2.34-60.el9 -> 2.34-83.el9_3.7），可能影响系统及运行中服务稳定性，且无法自动回滚 ' + xssPayload,
    ],
    preflight_output: 'Dependencies resolved.\\nOperation aborted.\\n' + xssPayload,
  };
  spTest.preflightReply = preflightBatch;

  pickArchive('chrome-deps.tar.gz');
  await tick();
  assert(spTest.uploads.length === 1 && spTest.uploads[0].url === '/api/nodes/linux-new/system-packages/preflight' && spTest.uploads[0].filename === 'chrome-deps.tar.gz', 'preflight upload call mismatch');

  const pfBodyText = el('sysPkgBody').textContent;
  assert(pfBodyText.includes('google-chrome-stable') && pfBodyText.includes('120.0.6099.109-1'), 'new package missing in preflight table');
  assert(pfBodyText.includes('2.34-60.el9') && pfBodyText.includes('2.34-83.el9_3.7') && pfBodyText.includes('核心基础包'), 'upgrade version comparison or core badge missing');
  assert(pfBodyText.includes('已装同版本跳过 1 个'), 'skipped identical package count missing');
  const alertBox = el('sysPkgBody').querySelector('.notice-bad[role="alert"]');
  assert(alertBox && alertBox.textContent.includes('高风险告警：检测到核心系统基础库升级') && alertBox.textContent.includes('glibc（2.34-60.el9 -> 2.34-83.el9_3.7）'), 'red core library warning box missing');
  assert(pfBodyText.includes('预检清单仅供确认') && pfBodyText.includes('系统包安装不可自动回滚'), 'preflight disclaimers missing');
  assert(!el('sysPkgBody').querySelector('img') && !window.sysPkgXSS, 'XSS executed in preflight view');

  // Confirmation checkbox gate: disabled until checked!
  const chk = el('sysPkgConfirmChk');
  const installBtn = el('sysPkgInstallBtn');
  assert(chk && !chk.checked && installBtn && installBtn.disabled && installBtn.classList.contains('danger'), 'install button must be disabled and styled danger before confirmation');
  await confirmSystemPkgInstall('batch-ui-001');
  assert(!spTest.calls.some(c => c.url.endsWith('/install')), 'confirmSystemPkgInstall must not fire while unconfirmed');

  // Exercise cancel preflight and re-upload.
  await cancelSystemPkgPreflight('batch-ui-001');
  await tick();
  assert(spTest.calls.some(c => c.method === 'POST' && c.url === '/api/nodes/linux-new/system-packages/cancel' && c.body.batch_id === 'batch-ui-001'), 'cancel preflight API was not called');
  assert(el('sysPkgArchiveInput'), 'cancel preflight should return to upload form');

  // Re-upload preflight and check confirmation box.
  pickArchive('chrome-deps.tar.gz');
  await tick();
  el('sysPkgConfirmChk').checked = true;
  el('sysPkgConfirmChk').dispatchEvent(new Event('change', { bubbles: true }));
  assert(!el('sysPkgInstallBtn').disabled, 'install button should be enabled once checkbox is checked');

  // ---- 4. Streaming logs, drawer close/reopen recovery & post-install guidance ----
  spTest.installReply = {
    ...preflightBatch,
    state: 'installing',
    started_at: '2026-12-04T12:05:00Z',
  };
  el('sysPkgInstallBtn').click();
  let outRead = await waitOutputRead();
  assert(spTest.calls.some(c => c.method === 'POST' && c.url === '/api/nodes/linux-new/system-packages/install' && c.body.batch_id === 'batch-ui-001'), 'install POST missing');
  assert(outRead.url === '/api/nodes/linux-new/system-packages/output?batch_id=batch-ui-001&offset=0&wait=4', 'initial output poll URL wrong: ' + outRead.url);
  assert(!el('sysPkgArchiveInput'), 'upload input must not be shown while installing');
  startNewSystemPkgUpload();
  assert(!el('sysPkgArchiveInput'), 'startNewSystemPkgUpload must be blocked during installing');

  // Stream chunk 1 (with ANSI escape sequences and XSS string).
  outRead.reply({
    batch_id: 'batch-ui-001',
    state: 'installing',
    data: '$ dnf install -y --disablerepo=*\\r\\n\\x1b[32mInstalling\\x1b[0m : libgbm 1/3 ' + xssPayload + '\\n',
    offset: 80,
    done: false,
  });
  outRead = await waitOutputRead();
  assert(outRead.url.includes('offset=80'), 'second output poll did not advance offset: ' + outRead.url);
  assert(el('sysPkgLogPre').textContent.includes('Installing : libgbm 1/3 ' + xssPayload) && !el('sysPkgLogPre').textContent.includes('\\x1b'), 'stream log ANSI cleanup or append failed');
  assert(!el('sysPkgBody').querySelector('img') && !window.sysPkgXSS, 'XSS executed in live log output');

  // Close drawer while installing: polling stops cleanly without cancelling backend install.
  closeDrawers();
  assert(!el('sysPkgDrawer').classList.contains('open'), 'drawer did not close');
  outRead.reply({
    batch_id: 'batch-ui-001',
    state: 'installing',
    data: 'Upgrading : glibc 2/3\\n',
    offset: 102,
    done: false,
  });
  await tick();
  assert(spTest.outputReads.length === 0, 'closed drawer continued polling output');

  // Reopen drawer: GET /system-packages returns in-flight installing batch -> automatically resumes output polling & blocks upload!
  spTest.nodeInfos['linux-new'].batch = {
    ...spTest.installReply,
    state: 'installing',
    output_offset: 102,
  };
  openSystemPackages();
  outRead = await waitOutputRead();
  assert(outRead.url === '/api/nodes/linux-new/system-packages/output?batch_id=batch-ui-001&offset=0&wait=4', 'reopened drawer did not resume polling from offset 0');
  assert(!el('sysPkgArchiveInput') && el('sysPkgBody').textContent.includes('正在使用'), 'reopened drawer should display installing state and block upload');

  // Stream chunk after reopen with truncated=true, then finish with succeeded batch!
  outRead.reply({
    batch_id: 'batch-ui-001',
    state: 'installing',
    data: 'Installing : libgbm 1/3\\nUpgrading : glibc 2/3\\n',
    offset: 102,
    truncated: true,
    done: false,
  });
  outRead = await waitOutputRead();
  assert(el('sysPkgLogPre').textContent.startsWith('…（输出较多，较早的日志已省略）…'), 'truncated prefix not displayed');

  const maliciousExe = '/opt/chrome/chrome-' + '\"><img src=x onerror=\"window.sysPkgXSS=1\">' + \"'\\\\\";
  const finishedBatch = {
    ...spTest.installReply,
    state: 'succeeded',
    finished_at: '2026-12-04T12:06:30Z',
    changed_packages: [
      { name: 'google-chrome-stable', version: '120.0.6099.109-1', arch: 'x86_64' },
      { name: 'glibc', version: '2.34-83.el9_3.7', current_version: '2.34-60.el9', arch: 'x86_64', core: true },
    ],
    executables: [
      '/usr/bin/google-chrome-stable',
      maliciousExe,
    ],
  };
  spTest.nodeInfos['linux-new'].batch = finishedBatch;
  outRead.reply({
    batch_id: 'batch-ui-001',
    state: 'succeeded',
    data: 'Installing : google-chrome-stable 3/3\\nComplete!\\n',
    offset: 150,
    done: true,
    exit_code: 0,
    batch: finishedBatch,
  });
  await tick();

  const doneText = el('sysPkgBody').textContent;
  assert(doneText.includes('系统包批量安装成功') && doneText.includes('实际变更 2 个软件包'), 'completion banner missing: ' + doneText);
  assert(doneText.includes('google-chrome-stable') && doneText.includes('2.34-60.el9') && doneText.includes('2.34-83.el9_3.7'), 'changed_packages details missing');
  assert(doneText.includes('/usr/bin/google-chrome-stable') && doneText.includes(maliciousExe), 'executables list missing');
  assert(doneText.includes('环境变量仅在服务启动时注入，修改后须重启对应 JAR 服务生效'), 'JAR service restart guidance missing');
  assert(!el('sysPkgBody').querySelector('img') && !window.sysPkgXSS, 'XSS executed in finished view');

  // Click copy button on the malicious executable path to verify inline onclick jsArg escaping.
  const copyBtns = [...el('sysPkgBody').querySelectorAll('.syspkg-exec-item button')];
  assert(copyBtns.length === 2, 'expected 2 executable copy buttons');
  copyBtns[1].click();
  await tick(4);
  assert(spTest.copied.at(-1) === maliciousExe && !window.sysPkgXSS, 'copying malicious executable path failed or triggered XSS');

  // Toggle to new upload form and back to last result.
  startNewSystemPkgUpload();
  await tick(2);
  assert(el('sysPkgArchiveInput') && el('sysPkgBody').textContent.includes('查看上次安装结果'), 'startNewSystemPkgUpload did not show upload form with last-result button');
  showLastSystemPkgResult();
  await tick(2);
  assert(!el('sysPkgArchiveInput') && el('sysPkgBody').textContent.includes('系统包批量安装成功'), 'showLastSystemPkgResult did not return to result view');

  // ---- 5. Failed batch error XSS neutralization & audit operations rendering ----
  closeDrawers();
  spTest.nodeInfos['linux-new'].batch = {
    batch_id: 'batch-ui-fail',
    state: 'failed',
    archive_name: 'bad.tgz',
    tool: 'apt-get',
    error: 'dpkg postinst error ' + xssPayload,
    changed_packages: [],
    executables: [],
  };
  openSystemPackages();
  outRead = await waitOutputRead();
  outRead.reply({ batch_id: 'batch-ui-fail', state: 'failed', data: 'err log\\n', offset: 8, done: true, exit_code: 100 });
  await tick();
  assert(el('sysPkgBody').textContent.includes('系统包安装未成功') && el('sysPkgBody').textContent.includes('dpkg postinst error ' + xssPayload), 'failed batch error text missing');
  assert(!el('sysPkgBody').querySelector('img') && !window.sysPkgXSS, 'XSS executed in failed batch error');

  // Verify auditMerge & auditRowsHtml keep preflight, install and END distinct, truncate >120-char successful result with full title, and stay XSS-safe.
  const longPreflightResult = '预检共 38 个包：' + Array.from({ length: 18 }, (_, idx) => 'libdep-' + (idx + 1) + ' (1.2.' + idx + '-1.el9)').join('、') + ' ' + xssPayload;
  assert(longPreflightResult.length > 120, 'expected longPreflightResult > 120 chars');
  auditEntries = auditMerge([
    { time: '2026-12-04 12:06:30', username: 'admin', role: 'admin', ip: '127.0.0.1', method: 'END', path: '/api/nodes/linux-new/system-packages/install', status: 200, command_id: 'batch-ui-001', duration_ms: 9000, exit: { code: 0 }, result: '安装成功 ' + xssPayload },
    { time: '2026-12-04 12:05:00', username: 'admin', role: 'admin', ip: '127.0.0.1', method: 'POST', path: '/api/nodes/linux-new/system-packages/install', status: 200, command_id: 'batch-ui-001', result: '新装 2 个' },
    { time: '2026-12-04 12:04:30', username: 'admin', role: 'admin', ip: '127.0.0.1', method: 'POST', path: '/api/nodes/linux-new/system-packages/preflight', status: 200, command_id: 'batch-ui-001', result: longPreflightResult },
  ]);
  assert(auditEntries.length === 3, 'system-packages END entry must not swallow install or preflight rows');
  const auditBox = document.createElement('tbody');
  auditBox.innerHTML = auditRowsHtml('');
  assert(auditBox.textContent.includes('系统包安装结束') && auditBox.textContent.includes('安装系统包') && auditBox.textContent.includes('预检系统安装包'), 'audit labels missing: ' + auditBox.textContent);
  const okTags = [...auditBox.querySelectorAll('span.tag.ok')];
  const preflightTag = okTags.find(tag => tag.textContent.startsWith('预检共 38 个包：'));
  assert(preflightTag, 'expected truncated ok tag for long preflight result');
  assert(preflightTag.textContent === longPreflightResult.slice(0, 120) + '…', 'expected >120-char successful audit result truncated to 120 chars + ellipsis, got: ' + preflightTag.textContent);
  assert(preflightTag.getAttribute('title') === longPreflightResult, 'expected full untruncated audit result in title attribute');
  assert(!auditBox.querySelector('img') && !window.sysPkgXSS, 'XSS executed in audit rows');

  document.documentElement.dataset.sysPkgTest = 'PASS';
})().catch(error => {
  document.documentElement.dataset.sysPkgTest = 'FAIL';
  const out = document.createElement('pre');
  out.id = 'syspkg-test-error';
  out.textContent = error.stack || String(error);
  document.body.appendChild(out);
});</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-syspkg-ui-'));
(async () => {
  try {
    const file = path.join(temp, 'test.html');
    fs.writeFileSync(file, html.replace('<script>', () => setup + '<script>').replace('</body>', () => run + '</body>'));
    const stdout = await new Promise((resolve, reject) => execFile(
      chrome,
      [
        '--headless=new',
        '--disable-gpu',
        '--no-first-run',
        '--disable-background-networking',
        '--disable-dev-shm-usage',
        '--allow-file-access-from-files',
        '--virtual-time-budget=20000',
        '--user-data-dir=' + path.join(temp, 'profile'),
        '--dump-dom',
        'file://' + file,
      ],
      { maxBuffer: 64 << 20, timeout: 60000 },
      (error, out, stderr) => (error && !out ? reject(new Error(error.message + '\n' + stderr)) : resolve(out))
    ));
    if (!stdout.includes('data-sys-pkg-test="PASS"')) {
      const match = stdout.match(/<pre id="syspkg-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(match ? match[1] : 'system packages UI test did not finish');
    }
    console.log('PASS: system packages UI visibility/disabled rules, custom roles, non-root guard, preflight core warnings & checkbox gate, live streaming, close/reopen recovery, post-install guidance, and XSS safety.');
  } finally {
    fs.rmSync(temp, { recursive: true, force: true, maxRetries: 5 });
  }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
