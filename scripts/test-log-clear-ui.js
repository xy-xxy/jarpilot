// Run: node scripts/test-log-clear-ui.js (optional BROWSER_BIN=Chrome/Chromium path).
// Real browser UI with controlled responses; never clears real logs.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.logTest = { calls: [], posts: [], reads: [], holdReads: false, failReads: false, confirm: true, prompts: [], lines: {}, proxyFiles: [],
  entries: [{ time: '2026-09-22 12:00:00', role: 'admin', ip: '127.0.0.1', method: 'POST', path: '/api/old-action', status: 200 }] };
const mockResponse = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
const logKey = (pathname, file, prev) => pathname + '|' + (file || '') + '|' + !!prev;
window.confirm = text => { logTest.prompts.push(text); return logTest.confirm; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined;
  logTest.calls.push({ url, method, body });
  if (url === '/api/me') return mockResponse({ role: 'admin' });
  if (url === '/api/nodes') return mockResponse([]);
  if (url === '/api/server/info') return mockResponse({ version: 'test', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return mockResponse({ endpoints: [] });
  if (method === 'POST' && url.endsWith('/clear')) return new Promise(resolve => logTest.posts.push({ url, body, resolve }));
  const parsed = new URL(url, 'http://test.local');
  if (method === 'GET' && parsed.pathname.endsWith('/nginx/logs') && !parsed.search) return mockResponse({ dir: '/opt/crest/log', files: logTest.proxyFiles.map(name => ({ name, size: 1024 })) });
  if (method === 'GET' && (parsed.pathname === '/api/audit' || /(?:logs|agentlog)$/.test(parsed.pathname))) {
    if (logTest.failReads) return mockResponse({ error: 'read unavailable' }, 503);
    const key = logKey(parsed.pathname, parsed.searchParams.get('file'), parsed.searchParams.get('prev') === '1');
    const data = parsed.pathname === '/api/audit' ? { entries: logTest.entries.slice() } : { lines: (logTest.lines[key] || ['old visible log', 'ERROR needle']).slice() };
    if (logTest.holdReads) return new Promise(resolve => logTest.reads.push({ url, data, resolve }));
    return mockResponse(data);
  }
  throw new Error('Unexpected request: ' + method + ' ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const button = () => document.getElementById('clearLogBtn');
  const shown = () => document.getElementById('logBody').textContent;
  const postCount = () => logTest.calls.filter(c => c.method === 'POST').length;
  const resolveClear = (pending, status = 200) => {
    if (status < 400) {
      if (pending.url === '/api/audit/clear') logTest.entries = [{ time: '2026-09-22 12:01:00', role: 'admin', ip: '127.0.0.1', method: 'POST', path: '/api/audit/clear', status: 200 }];
      else logTest.lines[logKey(pending.url.slice(0, -6), pending.body.file, pending.body.prev)] = [];
    }
    pending.resolve(mockResponse(status < 400 ? { result: 'ok' } : { error: 'truncate denied' }, status));
  };
  const verifySelection = (expected, endpoint) => {
    const current = selectedLog();
    assert(JSON.stringify(current) === JSON.stringify(expected), 'wrong selection: ' + JSON.stringify(current));
    assert(logEndpoint(current) === endpoint, 'wrong endpoint: ' + logEndpoint(current));
    const read = new URL(logReadURL(current, 500), 'http://test.local');
    assert(read.pathname === endpoint && read.searchParams.get('lines') === '500', 'read URL lost endpoint/line count');
    assert(read.searchParams.get('file') === (expected.file || null), 'read URL lost selected file');
    assert(read.searchParams.get('prev') === (expected.prev ? '1' : null), 'read URL lost rotation flag');
  };
  const clearAndCheck = async (endpoint, file, prev) => {
    const task = clearCurrentLog();
    const pending = logTest.posts.pop();
    assert(pending && pending.url === endpoint + '/clear', 'clear used wrong endpoint');
    assert(JSON.stringify(pending.body) === JSON.stringify({ file, prev }), 'clear body used wrong target');
    resolveClear(pending); await task;
  };
  await refresh(); await sleep(0);
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer);
  document.getElementById('logLiveSel').value = '0';
  selId = 'node/one';
  await openLogs('app name');
  verifySelection({ service: 'app name', node: 'node/one', file: '', prev: false }, '/api/nodes/node%2Fone/services/app%20name/logs');
  document.getElementById('logFileSel').value = '1'; await refreshLogs();
  verifySelection({ service: 'app name', node: 'node/one', file: '', prev: true }, '/api/nodes/node%2Fone/services/app%20name/logs');
  await clearAndCheck('/api/nodes/node%2Fone/services/app%20name/logs', '', true);
  await openLogs('app name', 'logs/custom.log.2026');
  document.getElementById('logFileSel').value = '1';
  verifySelection({ service: 'app name', node: 'node/one', file: 'logs/custom.log.2026', prev: false }, '/api/nodes/node%2Fone/services/app%20name/logs');
  await clearAndCheck('/api/nodes/node%2Fone/services/app%20name/logs', 'logs/custom.log.2026', false);
  await openLogs('app name', 'application.yml');
  const beforeUnsafe = postCount(); await clearCurrentLog();
  assert(button().disabled && postCount() === beforeUnsafe, 'non-log file was clearable');

  for (const [service, prefix, files] of [
    ['@agent', '/api/nodes/node%2Fone/agentlog', ['agent.log', 'agent-upgrade.log']],
    ['@server', '/api/server/logs', ['server.log', 'server-upgrade.log']],
  ]) {
    await openLogs(service);
    for (const file of files) {
      document.getElementById('logSystemSel').value = file; await refreshLogs();
      verifySelection({ service, node: service === '@server' ? null : 'node/one', file, prev: false }, prefix);
      await clearAndCheck(prefix, file, false);
    }
  }
  document.getElementById('logNgSel').innerHTML = '<option value="access.log">access</option><option value="error.log">error</option>';
  await openLogs('@nginx');
  document.getElementById('logNgSel').value = 'error.log'; await refreshLogs();
  verifySelection({ service: '@nginx', node: 'node/one', file: 'error.log', prev: false }, '/api/nodes/node%2Fone/nginx/logs');
  await clearAndCheck('/api/nodes/node%2Fone/nginx/logs', 'error.log', false);
  // The Agent lists files by name, so a rotated console-<time>.log comes before the live console.log.
  for (const [files, expected] of [
    [['access.log', 'console-20261217.log', 'console.log', 'stdio.log'], 'console.log'],
    [['access.log', 'console-20261217.log', 'stdio.log', 'stdio.log.1'], 'stdio.log'],
    [['access.log', 'site_error.log'], 'site_error.log'],
  ]) {
    logTest.proxyFiles = files;
    await openNginxLogs();
    const select = document.getElementById('logNgSel');
    assert([...select.options].map(o => o.value).join() === files.join(), 'proxy log list is wrong: ' + select.innerHTML);
    assert(select.value === expected, 'proxy log default for ' + files.join() + ' is ' + select.value);
    verifySelection({ service: '@nginx', node: 'node/one', file: expected, prev: false }, '/api/nodes/node%2Fone/nginx/logs');
    const read = new URL(logTest.calls.at(-1).url, 'http://test.local');
    assert(read.pathname === '/api/nodes/node%2Fone/nginx/logs' && read.searchParams.get('file') === expected, 'proxy log opened the wrong file: ' + logTest.calls.at(-1).url);
  }

  await openLogs('filtered');
  document.getElementById('logFilter').value = 'needle'; renderLogView(false);
  assert(shown().includes('ERROR needle') && !shown().includes('old visible log'), 'filter was not active');
  logTest.confirm = false;
  const canceled = postCount(); await clearCurrentLog();
  assert(postCount() === canceled && shown().includes('ERROR needle'), 'canceled dialog changed logs');
  myRole = 'viewer'; updateLogClearButton(); await clearCurrentLog();
  assert(button().style.display === 'none' && postCount() === canceled, 'viewer could clear logs');
  myRole = 'admin'; logTest.confirm = true;
  const clearing = clearCurrentLog(); await clearCurrentLog();
  assert(logTest.posts.length === 1 && button().disabled, 'duplicate clear was sent');
  let pending = logTest.posts.pop();
  assert(Object.keys(pending.body).sort().join(',') === 'file,prev', 'filter/visible lines constrained whole-file clear');
  assert(logTest.prompts.at(-1).includes('整个所选文件') && logTest.prompts.at(-1).includes('不仅是当前筛选'), 'confirmation omitted whole-file scope');
  resolveClear(pending); await clearing;
  assert(!button().disabled && !lastLogLines.length, 'successful clear did not refresh/unlock');

  await openLogs('bound-service');
  selNode('node/two'); await sleep(0);
  const bound = clearCurrentLog(); pending = logTest.posts.pop();
  assert(pending.url === '/api/nodes/node%2Fone/services/bound-service/logs/clear', 'node switch changed open drawer clear target');
  resolveClear(pending); await bound;
  selId = 'node/one'; await openLogs('before-switch');
  const changing = clearCurrentLog(); pending = logTest.posts.pop();
  await openLogs('after-switch');
  resolveClear(pending); await changing;
  assert(selectedLog().service === 'after-switch' && lastLogLines.length === 2 && shown().includes('old visible log'), 'old clear completion erased newly selected log');
  assert(logTest.calls.at(-1).url.startsWith('/api/nodes/node%2Fone/services/after-switch/logs?'), 'clear completion refreshed wrong selection');

  await openLogs('read-race');
  logTest.holdReads = true;
  const oldRead = refreshLogs(), oldResponse = logTest.reads.pop();
  const racingClear = clearCurrentLog(); pending = logTest.posts.pop();
  logTest.holdReads = false; resolveClear(pending); await racingClear;
  oldResponse.resolve(mockResponse(oldResponse.data)); await oldRead;
  assert(!lastLogLines.length && !shown().includes('old visible log'), 'pre-clear GET restored deleted text');

  await openLogs('failure');
  const contentBeforeFailure = shown();
  const failure = clearCurrentLog(); pending = logTest.posts.pop();
  resolveClear(pending, 500); await failure;
  assert(shown() === contentBeforeFailure && !button().disabled && document.getElementById('toast').textContent.includes('truncate denied'), 'clear failure lost content/button/error');

  myRole = 'developer';
  await openLogs('developer-service');
  assert(button().style.display !== 'none', 'developer service log clear is hidden');
  await clearAndCheck('/api/nodes/node%2Fone/services/developer-service/logs', '', false);
  await openLogs('@agent');
  const developerPostCount = postCount();
  await clearCurrentLog();
  assert(button().style.display === 'none' && postCount() === developerPostCount, 'developer cleared a system log');
  myRole = 'admin';

  goHome(); await sleep(0); auditOpen = true; await renderAudit();
  logTest.confirm = false; const auditCanceled = postCount(); await clearAuditLog();
  assert(postCount() === auditCanceled && auditEntries.length === 1, 'canceled audit clear changed records');
  myRole = 'viewer'; await clearAuditLog(); await renderAudit();
  assert(postCount() === auditCanceled && !document.getElementById('clearAuditBtn'), 'viewer could clear audit');
  myRole = 'admin'; logTest.confirm = true; await renderAudit();
  logTest.holdReads = true;
  const oldAuditRead = renderAudit(), auditResponse = logTest.reads.pop();
  const auditClear = clearAuditLog(); await clearAuditLog();
  assert(logTest.posts.length === 1, 'duplicate audit clear sent');
  pending = logTest.posts.pop();
  assert(pending.url === '/api/audit/clear' && JSON.stringify(pending.body) === '{}', 'wrong audit clear POST');
  assert(logTest.prompts.at(-1).includes('保留本次清空操作的审计记录') && logTest.prompts.at(-1).includes('最近 30 天的每日记录文件和更早的按月归档压缩包'), 'audit confirmation missing retained self-record/daily files/archives');
  logTest.holdReads = false; resolveClear(pending); await auditClear;
  auditResponse.resolve(mockResponse(auditResponse.data)); await oldAuditRead;
  assert(auditEntries.length === 1 && auditEntries[0].path === '/api/audit/clear', 'old audit GET overwrote retained clear record');
  assert(!document.getElementById('clearAuditBtn').disabled, 'audit clear left button disabled');
  const auditFailure = clearAuditLog(); pending = logTest.posts.pop(); resolveClear(pending, 500); await auditFailure;
  assert(auditEntries[0].path === '/api/audit/clear' && !document.getElementById('clearAuditBtn').disabled, 'audit failure lost records or button');

  // A failed clear followed by an unavailable read must retain the last visible content.
  selId = 'node/one'; await openLogs('offline-failure');
  const offlineContent = shown();
  const offlineFailure = clearCurrentLog(); pending = logTest.posts.pop();
  logTest.failReads = true; resolveClear(pending, 500); await offlineFailure; logTest.failReads = false;
  assert(shown() === offlineContent && !button().disabled, 'failed clear plus failed refresh erased visible log content');
  await renderAudit();
  const auditContent = document.getElementById('auditWrap').textContent;
  const offlineAudit = clearAuditLog(); pending = logTest.posts.pop();
  logTest.failReads = true; resolveClear(pending, 500); await offlineAudit; logTest.failReads = false;
  assert(document.getElementById('auditWrap').textContent === auditContent && !document.getElementById('clearAuditBtn').disabled, 'failed audit clear plus failed refresh erased records/controls');
  closeDrawers(); applyPageRefresh(0); if (svTimer) clearInterval(svTimer);
  document.documentElement.setAttribute('data-log-clear-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-log-clear-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'log-clear-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-log-clear-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=12000', 'file://' + page], { detached: process.platform !== 'win32' });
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
    if (!result.stdout.includes('data-log-clear-test="PASS"')) { const failure = result.stdout.match(/<pre id="log-clear-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: all log target routes; live proxy log preferred over rotated files; confirmation/auth/duplicates; full-file semantics; drawer node binding; selection/read races; failure preservation; retained audit clear record.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
