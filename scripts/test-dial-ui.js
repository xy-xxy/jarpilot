// Run with node scripts/test-dial-ui.js. Set BROWSER_BIN when Chrome/Chromium is not in a standard location.
// Uses the real page in headless Chrome with a mock HTTP API; no npm packages are needed.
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
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.dialTestAPI = { nodeReads: 0, posts: [], postedEndpoints: [], certUploads: [], reconnects: [], rebootChanges: [], legacyChanges: [], removes: [], reads: [], holdReads: false, holdPosts: false, tlsEndpoint: '' };
window.confirm = () => true;
const testResponse = (data, ok = true) => ({ ok, status: ok ? 200 : 500, text: async () => JSON.stringify(data) });
window.fetch = async (url, options = {}) => {
  const mock = window.dialTestAPI;
  if (url === '/api/me') return testResponse({ role: 'admin' });
  if (url === '/api/nodes') { mock.nodeReads++; return testResponse([]); }
  if (url === '/api/server/info') return testResponse({ sysinfo: {}, nodes: 0, online: 0 });
  if (url === '/api/dial/cert' && options.method === 'POST') {
    mock.certUploads.push({ endpoint: options.body.get('endpoint'), file: options.body.get('file').name });
    mock.tlsEndpoint = options.body.get('endpoint');
    return testResponse({ result: 'ok' });
  }
  if (url === '/api/dial/reconnect' && options.method === 'POST') { mock.reconnects.push(JSON.parse(options.body).endpoint); return testResponse({result:'reconnecting'}); }
  if (url === '/api/dial/reboot' && options.method === 'POST') { mock.rebootChanges.push(JSON.parse(options.body)); return testResponse({result:'ok'}); }
  if (url === '/api/dial/legacy' && options.method === 'POST') { mock.legacyChanges.push(JSON.parse(options.body).endpoint); return testResponse({result:'ok'}); }
  if (url === '/api/dial/remove' && options.method === 'POST') { mock.removes.push(JSON.parse(options.body).endpoint); return testResponse({result:'ok'}); }
  if (url === '/api/dial' && options.method === 'POST') {
    mock.postedEndpoints.push(JSON.parse(options.body).endpoint);
    if (mock.holdPosts) return new Promise(resolve => mock.posts.push(resolve));
    return testResponse({ result: 'ok' });
  }
  if (url === '/api/dial') {
    if (mock.holdReads) return new Promise(resolve => mock.reads.push(resolve));
    return testResponse({ endpoints: ['127.0.0.1:7720', ...(mock.tlsEndpoint ? [mock.tlsEndpoint] : [])], tls_certificates: mock.tlsEndpoint ? { [mock.tlsEndpoint]: true } : {} });
  }
  throw new Error('Unexpected API call: ' + url);
};
try { localStorage.clear(); } catch (e) {}
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const mock = window.dialTestAPI;
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const input = () => document.getElementById('dialEp');
  const type = value => { input().value = value; input().dispatchEvent(new Event('input', { bubbles: true })); };
  await refresh();
  dialOpen = true;
  await renderDial();
  assert(dialHasPath('via://jump/172.163.12.22:7777/jarpilot') && !dialHasPath('172.163.12.22:7720'), 'path-based forward dial was not distinguished from raw TCP');
  dialEndpoints.push('via://jump/172.163.12.22:7777/jarpilot'); drawDial(document.getElementById('dialWrap'));
  const pathRow=[...document.querySelectorAll('#dialRows tr')].find(row=>row.textContent.includes('/jarpilot'));
  assert(pathRow && !pathRow.querySelector('[onclick*="toggleLegacyDial"]'), 'path-based WebSocket dial exposed legacy handshake');
  const original = input();
  type('192.168.1.50:7720');
  original.focus();
  original.setSelectionRange(4, 10, 'backward');
  const reads = mock.nodeReads;
  await sleep(5200);
  assert(mock.nodeReads > reads, 'the real five-second refresh timer did not run');
  assert(input() === original, 'automatic refresh replaced the input');
  assert(input().value === '192.168.1.50:7720', 'automatic refresh lost the draft');
  assert(document.activeElement === original, 'automatic refresh lost focus');
  assert(input().selectionStart === 4 && input().selectionEnd === 10 && input().selectionDirection === 'backward', 'automatic refresh lost the selection');

  mock.holdReads = true;
  const older = renderDial(), newer = renderDial();
  mock.reads.pop()(testResponse({ endpoints: ['newer:7720'] }));
  await newer;
  mock.reads.pop()(testResponse({ endpoints: ['older:7720'] }));
  await older;
  assert(dialEndpoints[0] === 'newer:7720', 'an old response overwrote newer data');
  assert(input() === original && document.activeElement === original, 'async response replaced the focused input');

  const detached = renderDial();
  const oldResponse = mock.reads.pop();
  builtFor = null;
  renderMain();
  assert(input() !== original && input().value === '192.168.1.50:7720', 'remount lost the draft');
  mock.reads.pop()(testResponse({ endpoints: ['remounted:7720'] }));
  await sleep(0);
  oldResponse(testResponse({ endpoints: ['detached:7720'] }));
  await detached;
  assert(dialEndpoints[0] === 'remounted:7720', 'detached card response changed current data');

  const failedRead = renderDial();
  mock.reads.pop()(testResponse({ error: 'temporary failure' }, false));
  await failedRead;
  assert(dialEndpoints[0] === 'remounted:7720', 'failed refresh erased the previous list');
  mock.holdReads = false;

  toggleDial();
  assert(document.getElementById('dialBody').hidden, 'collapse did not apply immediately');
  toggleDial();
  assert(!document.getElementById('dialBody').hidden && input().value === '192.168.1.50:7720', 'reopen lost the draft');
  mock.holdPosts = true;
  const failedAdd = addDial();
  await addDial();
  assert(mock.posts.length === 1 && document.getElementById('dialAdd').disabled, 'duplicate add was not suppressed');
  mock.posts.pop()(testResponse({ error: 'add rejected' }, false));
  await failedAdd;
  assert(input().value === '192.168.1.50:7720' && dialDraft === input().value, 'failed add cleared the draft');
  assert(!document.getElementById('dialAdd').disabled, 'failed add left the button disabled');

  const successfulAdd = addDial();
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await successfulAdd;
  assert(input().value === '' && dialDraft === '', 'successful add did not clear its draft');
  type('first:7720');
  const concurrentEdit = addDial();
  type('second:7720');
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await concurrentEdit;
  assert(input().value === 'second:7720' && dialDraft === 'second:7720', 'successful add erased a newer draft');
  const tlsCheck = document.getElementById('dialUseTLS');
  tlsCheck.click();
  type('secure.example.com:7720');
  const tlsAdd = addDial();
  mock.posts.pop()(testResponse({ result: 'ok' }));
  await tlsAdd;
  assert(mock.postedEndpoints[mock.postedEndpoints.length - 1] === 'tls://secure.example.com:7720', 'TLS checkbox did not set the endpoint mode');
  mock.holdPosts = false;
  type('pinned.example.com:7720');
  assert(!document.getElementById('dialCertWrap').hidden, 'TLS certificate chooser is hidden');
  const certificate = new File(['test-crt'], 'agent.crt', { type: 'application/x-x509-ca-cert' });
  const chosen = new DataTransfer(); chosen.items.add(certificate);
  document.getElementById('dialCertFile').files = chosen.files;
  await addDial();
  assert(mock.certUploads.length === 1 && mock.certUploads[0].endpoint === 'tls://pinned.example.com:7720' && mock.certUploads[0].file === 'agent.crt', 'adding a TLS node did not upload its certificate');
  await renderDial();
  const row = [...document.querySelectorAll('#dialRows tr')].find(r => r.textContent.includes('pinned.example.com'));
  assert(row && row.cells[0].textContent.includes('CRT 已上传'), 'uploaded certificate status missing');
  assert(row.cells[1].textContent.includes('更新证书'), 'certificate update action is not in the operation column');
  const menu = row.querySelector('.dial-more-select');
  assert(menu && menu.tagName === 'SELECT' && [...menu.options].some(option => option.value === 'cert') && [...menu.options].some(option => option.value === 'reboot') && [...menu.options].some(option => option.value === 'remove') && [...menu.options].some(option => option.value === 'legacy'), 'dial row action choices missing');
  assert(row.querySelector('.dial-row-actions > button')?.textContent === '刷新连接' && menu.options[0].textContent === '更多', 'refresh and more are not always-visible peer actions');
  drawDial(document.getElementById('dialWrap'));
  assert(row.querySelector('.dial-more-select') === menu, 'unchanged status refresh replaced an open action select');
  const updateInput = document.getElementById('dialCertUpdateFile');
  let pickerOpens = 0; updateInput.click = () => { pickerOpens++; };
  menu.value = 'cert'; dialMoreChanged(menu);
  assert(pickerOpens === 1 && dialCertTarget === mock.tlsEndpoint && menu.value === '', 'certificate choice did not open the stable file input or reset selection');
  menu.value = 'reboot'; dialMoreChanged(menu); await sleep(0);
  assert(mock.rebootChanges.at(-1)?.endpoint === mock.tlsEndpoint && mock.rebootChanges.at(-1)?.allowed === true, 'reboot permission choice did not submit');
  menu.value = 'legacy'; dialMoreChanged(menu); await sleep(0);
  assert(mock.legacyChanges.at(-1) === mock.tlsEndpoint, 'legacy protocol choice did not submit');
  menu.value = 'remove'; dialMoreChanged(menu); await sleep(0);
  assert(mock.removes.at(-1) === mock.tlsEndpoint, 'remove choice did not submit');
  await reconnectDial(mock.tlsEndpoint);
  assert(mock.reconnects.at(-1) === mock.tlsEndpoint, 'refresh connection did not call the saved address');
  dialCertTarget = 'tls://pinned.example.com:7720';
  const replacement = new DataTransfer(); replacement.items.add(new File(['new-crt'], 'replacement.crt'));
  updateInput.files = replacement.files;
  await updateDialCertificate(updateInput.files[0]);
  assert(mock.certUploads.length === 2 && mock.certUploads[1].file === 'replacement.crt', 'certificate update was not uploaded');
  assert(document.getElementById('dialCertUpdateFile') === updateInput, 'refresh replaced the stable certificate file input');
  applyPageRefresh(0);
  if (svTimer) clearInterval(svTimer);
  document.documentElement.setAttribute('data-dial-test', 'PASS');
})().catch(error => {
  document.documentElement.setAttribute('data-dial-test', 'FAIL');
  const result = document.createElement('pre');
  result.id = 'dial-test-error';
  result.textContent = error.stack;
  document.body.appendChild(result);
});
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-dial-ui-'));
(async () => {
try {
  const page = path.join(temp, 'test.html');
  fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
  const args = [
    '--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking',
    '--use-mock-keychain', '--password-store=basic',
    '--disable-dev-shm-usage', '--user-data-dir=' + path.join(temp, 'profile'),
    '--dump-dom', '--virtual-time-budget=10000', 'file://' + page,
  ];
  const result = await new Promise((resolve, reject) => {
    const child = spawn(browser, args, { detached: process.platform !== 'win32' });
    let stdout = '', stderr = '', done = false;
    const finish = error => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      const complete = () => {
        clearTimeout(shutdown);
        if (error) reject(error);
        else resolve({ stdout, stderr });
      };
      const shutdown = setTimeout(() => {
        try {
          if (process.platform === 'win32') child.kill('SIGKILL');
          else process.kill(-child.pid, 'SIGKILL');
        } catch (e) {}
        complete();
      }, 2000);
      child.once('close', complete);
      // Some macOS Chrome helpers retain their pipes after --dump-dom has finished.
      // Stop only this test's isolated browser process group once the document arrives.
      try {
        if (process.platform === 'win32') child.kill();
        else process.kill(-child.pid, 'SIGTERM');
      } catch (e) {}
    };
    const timer = setTimeout(() => finish(new Error('Browser test timed out: ' + stderr)), 30000);
    child.stdout.on('data', data => {
      stdout += data;
      if (stdout.includes('</html>')) finish();
    });
    child.stderr.on('data', data => { stderr += data; });
    child.on('error', finish);
    child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
  });
  if (!result.stdout.includes('data-dial-test="PASS"')) {
    const failure = result.stdout.match(/<pre id="dial-test-error">([\s\S]*?)<\/pre>/);
    throw new Error(failure ? failure[1] : result.stderr || 'Browser tests did not complete');
  }
  console.log('PASS: dial refresh and draft; TLS CRT upload, operation-column update and stable file input.');
} finally {
  fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
}
})().catch(error => { console.error(error); process.exitCode = 1; });
