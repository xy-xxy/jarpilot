// Run: node scripts/test-server-upgrade-picker-ui.js
// The native file input must remain attached across periodic rendering and
// must not wait for the operations API before its click activation.
const fs = require('fs');
const os = require('os');
const path = require('path');
const vm = require('vm');
const { spawn } = require('child_process');

const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || [
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');

const setup = `<script>
window.pickerTest = { operationReads: 0, opened: 0 };
const mock = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
window.fetch = async url => {
  if (url === '/api/me') return mock({ role: 'admin' });
  if (url === '/api/nodes') return mock([]);
  if (url === '/api/dial') return mock({ endpoints: [] });
  if (url === '/api/server/info') return mock({ version: '1.0', sysinfo: { os: 'windows', arch: 'amd64' }, upgrade: { supported: true, busy: false } });
  if (url === '/api/operations') { pickerTest.operationReads++; return new Promise(() => {}); }
  throw new Error('unexpected API ' + url);
};
try { localStorage.clear(); sessionStorage.clear(); } catch (e) {}
</script>`;
const run = `<script>
(async () => {
  await refresh();
  await loadServerInfo();
  await new Promise(resolve => setTimeout(resolve, 0));
  const input = document.getElementById('serverUpFile');
  const button = document.getElementById('serverUpgradeBtn');
  if (!button || input.disabled) throw new Error('upgrade picker unavailable');
  input.addEventListener('click', event => { pickerTest.opened++; event.preventDefault(); });
  const readsBefore = pickerTest.operationReads;
  button.click();
  if (pickerTest.opened !== 1 || pickerTest.operationReads !== readsBefore)
    throw new Error('file picker was delayed behind an operations request: opened=' + pickerTest.opened + ', reads=' + pickerTest.operationReads + ', before=' + readsBefore);
  renderServerUpgrade();
  if (document.getElementById('serverUpFile') !== input) throw new Error('periodic render replaced the file input');
  operationState.active = [{ id: 'running' }];
  renderServerUpgrade();
  if (!input.disabled) throw new Error('picker remained enabled during an active operation');
  document.documentElement.setAttribute('data-picker-test', 'PASS');
})().catch(error => {
  document.documentElement.setAttribute('data-picker-test', 'FAIL');
  const pre = document.createElement('pre'); pre.id = 'picker-test-error'; pre.textContent = error.stack; document.body.appendChild(pre);
});
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-upgrade-picker-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, [
        '--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking',
        '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage',
        '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=3000', 'file://' + page,
      ]);
      let stdout = '', stderr = '';
      const timer = setTimeout(() => child.kill(), 15000);
      child.stdout.on('data', data => { stdout += data; });
      child.stderr.on('data', data => { stderr += data; });
      child.on('error', reject);
      child.on('close', () => { clearTimeout(timer); resolve({ stdout, stderr }); });
    });
    if (!result.stdout.includes('data-picker-test="PASS"')) {
      const failure = result.stdout.match(/<pre id="picker-test-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'picker test did not finish');
    }
    console.log('PASS: native upgrade picker opens without operations API and survives refresh');
  } finally {
    fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
