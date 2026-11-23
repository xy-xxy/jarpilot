// Run with node scripts/test-web-file-tree-ui.js; optional BROWSER_BIN selects Chromium.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(file => fs.existsSync(file));
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const setup = String.raw`<script>
const file = name => ({ name, size: 16, editable: true, is_regular: true, mod_time: '2026-10-12 12:00:00' });
const directory = name => ({ name, is_dir: true, size: 0 });
const service = (name, dirs) => ({ name, jar: '/apps/' + name + '.jar', state: 'stopped', web_dirs: dirs, restarts: 0 });
window.treeTest = { calls: [], reads: [], posts: [], downloads: [], pending: [], holdPath: null, holdRead: false, pendingRead: null, failPath: null, upgrades: 0, nodes: [
  { id: 'n1', name: 'First', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, preserve_upgrade: true, file_download: true, services: [service('app', ['/web/site', '/web/second']), service('other', ['/web/other'])] },
  { id: 'n2', name: 'Second', os: 'windows', arch: 'amd64', version: '0.21.0', online: true, preserve_upgrade: true, file_download: true, services: [service('app', ['C:/web'])] },
  { id: 'old', name: 'Old', os: 'linux', arch: 'amd64', version: '0.21.0', online: true, preserve_upgrade: true, services: [service('app', ['/old'])] }
] };
const xssName = "quote'\"><img src=x onerror=window.treeXSS=1>.txt";
const treeResponse = (node, serviceName, scope, path, offset) => {
  if (node === 'old') return { files: [file('known/inside.js')] };
  let files = [], limited = false, next = offset;
  if (node !== 'n1' || serviceName !== 'app' || scope !== 'web:0') files = path ? [file(path + '/isolated.txt')] : [directory('assets'), file(node + '-' + serviceName + '-' + scope.replace(':', '-') + '.txt')];
  else if (!path) files = [directory('assets'), directory('deep'), directory('empty'), directory('paged'), directory('slow'), { name: 'linked', is_link: true }, file(xssName)];
  else if (path === 'assets') files = [file("assets/quote'file.js"), directory('assets/nested')];
  else if (path === 'assets/nested') files = [file('assets/nested/app.js')];
  else if (path === 'paged') {
    if (offset === 0) { files = Array.from({ length: 1000 }, (_, i) => file('paged/item-' + String(i).padStart(4, '0') + '.txt')); limited = true; next = 1000; }
    else { files = [file('paged/last.txt')]; next = 1001; }
  } else if (path === 'slow') files = [file('slow/original-only.txt')];
  else if (path.startsWith('deep')) files = path.split('/').length < 8 ? [directory(path + '/level')] : [file(path + '/bottom.js')];
  return { tree: true, path, files, offset, limited, next_offset: next || files.length, limit: 1000 };
};
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = () => true;
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined;
  treeTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(treeTest.nodes);
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/remote-web') && method === 'GET') return response({ links: [] });
  if (url.endsWith('/nginx')) return response({ configured: false });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (url.endsWith('/backups')) return response({ backups: [] });
  if (method === 'POST' && /\/files\/(read|delete|write)$/.test(url)) {
    treeTest.posts.push({ url, body });
    if (url.endsWith('/read') && treeTest.holdRead) return new Promise(resolve => { treeTest.pendingRead = resolve; });
    return response(url.endsWith('/read') ? { content: 'original text' } : { result: 'ok' });
  }
  if (method === 'GET' && url.includes('/files')) {
    const parsed = new URL(url, 'https://test.invalid'), parts = parsed.pathname.split('/');
    if (!parsed.searchParams.has('scope')) return response({ tree: true, path: '', files: [file('settings.yml')] });
    const node = parts[3], serviceName = parts[5], scope = parsed.searchParams.get('scope'), path = parsed.searchParams.get('path') || '', offset = Number(parsed.searchParams.get('offset') || 0);
    const request = { node, serviceName, scope, path, offset }; treeTest.reads.push(request);
    if (path === treeTest.failPath) return response({ error: 'directory unavailable' }, 500);
    const data = treeResponse(node, serviceName, scope, path, offset);
    if (path === treeTest.holdPath) return new Promise(resolve => treeTest.pending.push({ request, data, resolve }));
    return response(data);
  }
  throw new Error('Unexpected API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
document.addEventListener('click', event => { const link = event.target.closest('a[download]'); if (link) { treeTest.downloads.push({ href: link.href, filename: link.download }); event.preventDefault(); } }, true);
</script>`;
const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const tree = () => el('webFileTreeBody');
  const control = (path, action = 'toggle') => [...document.querySelectorAll('#webFileTreeBody button')].find(button => button.dataset.treePath === path && button.dataset.treeAction === action);
  const click = async (path, action = 'toggle') => { const button = control(path, action); assert(button, 'missing tree control ' + action + ': ' + path); button.click(); await sleep(0); };
  const open = async (node, service = 'app') => { selNode(node); await sleep(0); await openUpdate(service); el('webTreeToggle').click(); await sleep(0); };
  const scope = async index => { el('webDirSelect').value = String(index); el('webDirSelect').dispatchEvent(new Event('change', { bubbles: true })); await sleep(0); };
  await refresh(); await sleep(0); await open('n1');
  const styles = [control('assets', 'toggle'), document.querySelector('#serviceFileTreeBody [data-cfg-tree-action="download"]')].map(button => getComputedStyle(button));
  assert(styles.every(style => style.borderTopWidth === '0px' && style.backgroundColor === 'rgba(0, 0, 0, 0)'), 'web or JAR tree button still has border/background');
  assert(control('assets') && control('empty') && !control("assets/quote'file.js", 'edit'), 'root did not start as direct collapsed directories');
  assert(treeTest.reads.every(read => !read.path), 'initial listing recursively scanned child directories');
  assert(!tree().querySelector('img') && !window.treeXSS && tree().textContent.includes(xssName), 'file names were interpreted as HTML');
  assert(tree().textContent.includes('符号链接') && !control('linked') && !control('linked', 'edit') && !control('linked', 'delete'), 'link was expandable or actionable');
  await click('empty'); assert(tree().textContent.includes('空目录'), 'empty directory vanished');
  await click('assets'); await click('assets/nested');
  assert(control("assets/quote'file.js", 'edit') && control('assets/nested/app.js', 'delete'), 'nested children lost full relative paths');
  await click('assets/nested/app.js', 'download');
  let download = new URL(treeTest.downloads.at(-1).href);
  assert(download.pathname.endsWith('/api/nodes/n1/services/app/files/download') && download.searchParams.get('scope') === 'web:0' && download.searchParams.get('path') === 'assets/nested/app.js' && treeTest.downloads.at(-1).filename === 'app.js', 'web tree download lost target or filename');
  const serviceDownload = document.querySelector('[data-cfg-tree-action="download"][data-cfg-tree-path="settings.yml"]');
  assert(serviceDownload, 'JAR configuration tree download missing'); serviceDownload.click();
  download = new URL(treeTest.downloads.at(-1).href);
  assert(download.pathname.endsWith('/api/nodes/n1/services/app/files/download') && download.searchParams.get('scope') === null && download.searchParams.get('path') === 'settings.yml', 'JAR tree download used wrong scope or path');
  let deep = 'deep';
  for (let i = 0; i < 8; i++) { await click(deep); if (i < 7) deep += '/level'; }
  assert(control(deep + '/bottom.js', 'edit'), 'file below the old four-level limit vanished');
  await click('assets', 'toggle');
  assert(!control('assets/nested/app.js', 'edit'), 'collapsing parent did not hide children');
  await click('assets'); assert(control('assets/nested/app.js', 'edit'), 'reopening parent lost nested expansion');

  const beforeRefresh = treeTest.reads.length; await sleep(10200);
  assert(treeTest.reads.length > beforeRefresh && control('assets/nested/app.js', 'edit'), 'periodic refresh lost expansion or failed to reload children');
  await click('paged');
  assert(control('paged', 'more') && !control('paged/last.txt', 'edit'), 'large directory is silently truncated or not paginated');
  await click('paged', 'more');
  assert(control('paged/last.txt', 'edit') && !control('paged', 'more'), 'load more did not reveal the final page');
  assert(treeTest.reads.some(read => read.path === 'paged' && read.offset === 1000), 'continuation offset was not sent');
  await loadUpdData(); await sleep(0);
  assert(control('paged', 'more') && !control('paged/last.txt', 'edit'), 'refresh did not reset loaded pages consistently');

  await click("assets/quote'file.js", 'edit');
  let request = treeTest.posts[treeTest.posts.length - 1];
  assert(request.url === '/api/nodes/n1/services/app/files/read' && request.body.path === "assets/quote'file.js" && request.body.scope === 'web:0', 'edit changed node, scope, or quoted relative path');
  assert(editPath === "assets/quote'file.js" && el('cfgEd'), 'nested file editor did not open');
  const editorInput=el('cfgEd_t'),editorHighlight=el('cfgEd_h');
  editorInput.value=Array.from({length:80},(_,i)=>i===0?'key: '+ 'x'.repeat(350):'line: value').join('\\n');
  editorInput.dispatchEvent(new Event('input'));editorInput.scrollLeft=220;editorInput.scrollTop=140;editorInput.dispatchEvent(new Event('scroll'));await sleep(0);
  assert(editorInput.scrollWidth>editorInput.clientWidth&&editorInput.scrollHeight>editorInput.clientHeight&&editorHighlight.clientWidth===editorInput.clientWidth&&editorHighlight.clientHeight===editorInput.clientHeight&&editorHighlight.scrollLeft===editorInput.scrollLeft&&editorHighlight.scrollTop===editorInput.scrollTop,'editor highlight and caret viewport diverged after scrollbars appeared');
  [...el('updBody').querySelectorAll('button')].find(button => button.textContent === '返回').click();
  await click('assets/nested/app.js', 'delete');
  request = treeTest.posts[treeTest.posts.length - 1];
  assert(request.url === '/api/nodes/n1/services/app/files/delete' && request.body.path === 'assets/nested/app.js' && request.body.scope === 'web:0', 'delete lost full relative path or scope');

  const stale = control("assets/quote'file.js", 'edit');
  await scope(1);
  assert(control('assets') && control('assets').getAttribute('aria-expanded') === 'false' && !control("assets/quote'file.js", 'edit'), 'directory scopes share expansion/cache');
  const posts = treeTest.posts.length; stale.click(); await sleep(0);
  assert(treeTest.posts.length === posts, 'detached previous-scope control sent a request');
  await scope(0); assert(control('assets/nested/app.js', 'edit'), 'switching back lost original-scope expansion');
  await open('n1', 'other'); assert(control('assets').getAttribute('aria-expanded') === 'false', 'another service inherited tree expansion');
  await open('n2'); assert(control('assets').getAttribute('aria-expanded') === 'false', 'another node inherited tree expansion');

  await open('n1'); treeTest.holdPath = 'slow'; await click('slow');
  const pending = treeTest.pending.shift(); assert(pending, 'slow directory fixture did not wait');
  await open('n2'); treeTest.holdPath = null; pending.resolve(response(pending.data)); await sleep(0);
  assert(!tree().textContent.includes('original-only.txt'), 'late child response polluted another node');
  await open('n1'); treeTest.holdRead = true; await click("assets/quote'file.js", 'edit');
  assert(treeTest.pendingRead, 'slow editor read fixture did not wait');
  await open('n2'); treeTest.holdRead = false; treeTest.pendingRead(response({ content: 'old node text' })); await sleep(0);
  assert(!el('cfgEd') && !el('updBody').textContent.includes("quote'file.js"), 'late file read replaced another node view');

  await open('n1'); treeTest.failPath = 'assets'; await click('assets'); await click('assets');
  assert(tree().textContent.includes('directory unavailable') && control('assets', 'retry'), 'directory read failure has no actionable feedback');
  treeTest.failPath = null; await click('assets', 'retry'); assert(control("assets/quote'file.js", 'edit'), 'directory retry did not recover');
  el('agentUpFile').click = () => { treeTest.upgrades++; };
  await open('old');
  assert(tree().textContent.includes('旧 Agent') && control('known') && el('webTreeUpgradeAgent'), 'legacy flat listing lacked tree fallback and upgrade entry');
  const legacyReads = treeTest.reads.length; await click('known');
  assert(control('known/inside.js', 'edit') && treeTest.reads.length === legacyReads, 'legacy child expansion rerequested the entire flat list');
  treeTest.failPath = ''; await loadUpdData(); await sleep(0);
  assert(control('', 'retry') && tree().textContent.includes('directory unavailable'), 'legacy root failure lacked retry feedback');
  treeTest.failPath = null; await click('', 'retry');
  assert(control('known/inside.js', 'edit') && !tree().textContent.includes('directory unavailable'), 'legacy root retry did not reload its flat listing');
  el('webTreeUpgradeAgent').click(); assert(treeTest.upgrades === 1, 'same-version old Agent upgrade control did not work');
  myRole = 'viewer'; renderUpd(); assert(!el('webTreeUpgradeAgent') && !control('known/inside.js', 'delete'), 'viewer has mutating tree actions');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.setAttribute('data-file-tree-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-file-tree-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'file-tree-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-file-tree-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    const fixture = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
    for (const [, script] of fixture.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
    fs.writeFileSync(page, fixture);
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=28000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 45000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-file-tree-test="PASS"')) { const failure = result.stdout.match(/<pre id="file-tree-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: lazy direct-child requests; empty/deep directories; collapse and polling expansion preservation; pagination and refresh reset; safe file names; linked entries; full-path edit/delete; node/service/scope isolation; stale controls and late responses; retry feedback; legacy tree fallback and same-version Agent upgrade.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
