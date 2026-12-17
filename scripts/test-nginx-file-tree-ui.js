// Run with node scripts/test-nginx-file-tree-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Real directory-tree/editor/file-input events run against a mock HTTP API.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
const proxyConfig = root => ({ type: 'nginx', bin: '/usr/sbin/nginx', prefix: '/usr/share/nginx', conf_dir: root, conf_file: '' });
window.ngTest = { calls: [], uploads: [], downloads: [], copied: [], pendingUploads: [], pendingTrees: [], pendingReads: [], pendingWrites: [], choices: [], prompts: [], renamePrompts: [], promptAnswer: null, confirm: true,
  holdTree: null, holdRead: false, holdWrite: false, holdUpload: false, testOK: true, rootOverride: null, deleted: new Set(),
  configs: { n1: proxyConfig('/etc/nginx'), n2: proxyConfig('/srv/proxy'), old: proxyConfig('/legacy/conf') },
  nodes: ['n1', 'n2', 'old'].map(id => ({ id, name: id === 'n1' ? 'First node' : id === 'n2' ? 'Second node' : 'Old Agent', online: true, os: 'linux', arch: 'amd64', version: '0.21.0', preserve_upgrade: true, file_download: id !== 'old', nginx_dir_manage: id !== 'old', nginx_file_rename: id !== 'old', crest_discovery: id !== 'old', proxy_auto_restart: id !== 'old', services: [] })) };
ngTest.status = {}; ngTest.dropAutoRestart = false;
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async value=>ngTest.copied.push(value)}});
const file = name => ({ name, editable: true, is_regular: true, size: 12, mod_time: '2026-10-12 09:00:00' });
const dir = name => ({ name, is_dir: true });
const hostile = "quote' <img src=x onerror=window.ngInjected=1>.conf";
const treeData = (node, path, offset) => {
  const root = ngTest.rootOverride || ngTest.configs[node].conf_dir;
  if (node === 'old') return { conf_dir: root, files: [file('legacy/deep/site.conf'), file('legacy.conf')] };
  let files = [];
  if (!path) files = [dir('conf.d'), dir('empty'), dir('many'), { name: 'linked', is_dir: true, is_link: true }, file('nginx.conf'), { ...file('large.bin'), editable: false }, file(hostile)];
  if (path === 'conf.d') files = [dir('conf.d/deep'), file('conf.d/site.conf')];
  if (path === 'conf.d/deep') files = [dir('conf.d/deep/level')];
  if (path === 'conf.d/deep/level') files = [file('conf.d/deep/level/deep.conf')];
  if (path === 'many') files = offset === 0 ? Array.from({ length: 1000 }, (_, i) => file('many/' + (i + 1) + '.conf')) : [file('many/1001.conf')];
  return { tree: true, dir: root, conf_dir: root, path, files: files.filter(item => !ngTest.deleted.has(node + ':' + item.name)), limited: path === 'many' && offset === 0, next_offset: path === 'many' && offset === 0 ? 1000 : 0, offset, limit: 1000 };
};
window.confirm = text => { ngTest.prompts.push(text); return ngTest.confirm; };
window.prompt = (text, value) => { ngTest.renamePrompts.push({ text, value }); return ngTest.promptAnswer; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined, request = { url, method, body };
  ngTest.calls.push(request);
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(ngTest.nodes);
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/server/info') return response({ version: '0.21.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  if (url.endsWith('/sysinfo')) return response({});
  const parsed = new URL(url, 'https://test.invalid'), match = parsed.pathname.match(/^\\/api\\/nodes\\/([^/]+)\\/nginx(?:\\/(.*))?$/);
  if (!match) throw new Error('Unexpected API: ' + method + ' ' + url);
  const node = decodeURIComponent(match[1]), action = match[2] || '';
  if (!action && method === 'GET') return response({ configured: true, conf_ok: true, bin_ok: true, file_ok: true, config: { ...ngTest.configs[node] }, raw: { ...ngTest.configs[node] }, ...ngTest.status });
  if (!action && method === 'PUT') { if (ngTest.dropAutoRestart) delete body.auto_restart; ngTest.configs[node] = { ...body }; return response({ config: { ...body } }); }
  if (action === 'discover') return response({ processes: node === 'old' ? [] : [{ pid: 123, type:'nginx', bin: '/opt/nginx/sbin/nginx', prefix: '/opt/nginx', conf_dir: '/opt/nginx/conf', conf_file: '/opt/nginx/conf/custom.conf' }, { pid:456, type:'crest', bin:'/opt/crest/crest', conf_dir:'/opt/crest', conf_file:'/opt/crest/crest.yml' }] });
  if (action === 'files') {
    const path = parsed.searchParams.get('path') || '', offset = Number(parsed.searchParams.get('offset') || 0), data = treeData(node, path, offset);
    if (ngTest.holdTree === path) return new Promise(resolve => ngTest.pendingTrees.push({ ...request, node, path, data, resolve }));
    return response(data);
  }
  if (action === 'read') {
    if (ngTest.holdRead) return new Promise(resolve => ngTest.pendingReads.push({ ...request, resolve }));
    return response({ content: '# ' + node + ' ' + body.path + '\\nserver {}' });
  }
  if (action === 'write') {
    if (ngTest.holdWrite) return new Promise(resolve => ngTest.pendingWrites.push({ ...request, resolve }));
    return response({ result: 'saved' });
  }
  if (action === 'delete') { ngTest.deleted.add(node + ':' + body.path); return response({ result: 'deleted' }); }
  if (action === 'rename-file') return response({ result: 'ok', path: body.path.split('/').slice(0, -1).concat(body.new_name).join('/') });
  if (action === 'rename-dir') return response({ result: 'ok', path: body.path.split('/').slice(0, -1).concat(body.new_name).join('/') });
  if (action === 'delete-dir') { ngTest.deleted.add(node + ':' + body.path); return response({ result: 'ok' }); }
  if (action === 'exec') return response({ ok: body.op === 'test' ? ngTest.testOK : true, command: 'nginx ' + body.op, output: body.op === 'test' && !ngTest.testOK ? 'invalid configuration' : 'OK' });
  throw new Error('Unexpected Nginx API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
document.addEventListener('click', event => { const link = event.target.closest('a[download]'); if (link) { ngTest.downloads.push({ href: link.href, filename: link.download }); event.preventDefault(); } }, true);
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const waitFor = async (predicate, label) => { for (let i = 0; i < 400; i++) { if (predicate()) return; await sleep(10); } throw new Error('Timed out: ' + label); };
  const button = (action, path) => [...document.querySelectorAll('[data-ng-tree-action]')].find(item => item.dataset.ngTreeAction === action && item.dataset.ngTreePath === path);
  const clickTree = async (action, path) => { assert(button(action, path), 'missing tree action: ' + action + ' ' + path); button(action, path).click(); await sleep(0); };
  const open = async id => { selNode(id); await sleep(0); await openNginx(); await sleep(0); };
  const actionButton = action => [...document.querySelectorAll('#ngBody button')].find(item => item.getAttribute('onclick') === action);
  const posts = () => ngTest.calls.filter(call => call.method === 'POST' || call.method === 'PUT');
  const returnToTree = () => actionButton("ngRender('main')").click();
  const picker = (id, items, paths) => { const transfer = new DataTransfer(); items.forEach(item => transfer.items.add(item)); el(id).files = transfer.files; if (paths) [...el(id).files].forEach((item, i) => Object.defineProperty(item, 'webkitRelativePath', { value: paths[i], configurable: true })); el(id).dispatchEvent(new Event('change', { bubbles: true })); };
  ['ngUpFiles', 'ngUpDir', 'ngBinFile', 'ngBinDir', 'agentUpFile'].forEach(id => { el(id).click = () => ngTest.choices.push(id); });
  uploadWithProgress = async (url, data) => { const upload = { url, data }; ngTest.uploads.push(upload); if (ngTest.holdUpload) return new Promise(resolve => ngTest.pendingUploads.push({ ...upload, resolve })); return { result: 'uploaded', extracted: 2 }; };
  await refresh(); await sleep(0); await open('n1');
  const writesBeforeDiscovery = posts().length;
  ngRender('setup'); await ngDiscoverRunning();
  const discovered = document.querySelector('[data-ng-discovery="0"]');
  assert(discovered && el('ngDiscoverResults').textContent.includes('PID 123'), 'running nginx was not offered');
  discovered.click();
  assert(el('ng_bin').value === '/opt/nginx/sbin/nginx' && el('ng_prefix').value === '/opt/nginx' && el('ng_conf_file').value === '/opt/nginx/conf/custom.conf', 'discovered nginx paths were not filled');
  el('ng_bin').value = '/app/nginx/'; await ngSaveSetup();
  assert(posts().length === writesBeforeDiscovery && el('toast').textContent.includes('不能填写安装目录'), 'nginx directory was submitted as executable');
  el('ng_bin').value = '/opt/nginx/sbin/nginx';
  assert(posts().length === writesBeforeDiscovery, 'discovery saved configuration without confirmation');
  el('ng_type').value='crest';ngTypeChanged();
  assert(el('ngDiscoverBtn').textContent.includes('Crest'),'Crest selection did not update discovery button');
  nodes.find(node=>node.id==='n1').crest_discovery=false;
  const oldDiscoverReads=ngTest.calls.filter(call=>call.url.endsWith('/nginx/discover')).length;
  await ngDiscoverRunning();
  assert(el('ngDiscoverResults').textContent.includes('升级 Agent')&&ngTest.calls.filter(call=>call.url.endsWith('/nginx/discover')).length===oldDiscoverReads,'old Agent was offered unsupported Crest discovery');
  nodes.find(node=>node.id==='n1').crest_discovery=true;
  await ngDiscoverRunning();
  const crestCandidate=document.querySelector('[data-ng-discovery="0"]');
  assert(crestCandidate&&el('ngDiscoverResults').textContent.includes('PID 456')&&!el('ngDiscoverResults').textContent.includes('PID 123'),'Crest discovery showed nginx or missed Crest');
  crestCandidate.click();
  assert(el('ng_type').value==='crest'&&el('ng_bin').value==='/opt/crest/crest'&&el('ng_file').value==='/opt/crest/crest.yml'&&posts().length===writesBeforeDiscovery,'Crest candidate did not fill configuration without saving');
  el('ng_type').value='nginx';ngTypeChanged();
  ngRender('main');
  assert(el('ngFileTreeBody') && button('toggle', 'conf.d') && button('upload', 'conf.d') && button('rename-dir', 'conf.d') && button('delete-dir', 'conf.d') && button('rename-file', 'nginx.conf') && button('rename-file', 'large.bin') && button('download', 'large.bin') && !button('edit', 'large.bin') && !button('download', 'conf.d') && !button('download', 'linked') && !button('rename-file', 'conf.d') && !button('rename-file', 'linked') && !button('upload', 'linked') && !button('rename-dir', 'linked') && !button('delete-dir', 'linked') && !button('delete', 'conf.d') && !button('edit', 'linked') && !button('delete', 'linked') && !button('toggle', 'linked'), 'directory/link controls are unsafe or tree is missing');
  const treeStyle = action => getComputedStyle(button(action, action === 'rename-file' ? 'nginx.conf' : 'conf.d'));
  assert(['upload', 'rename-dir', 'delete-dir'].every(action => treeStyle(action).borderTopWidth === '0px' && treeStyle(action).backgroundColor === 'rgba(0, 0, 0, 0)'), 'proxy tree actions still have button chrome');
  assert(treeStyle('upload').color !== treeStyle('rename-dir').color && treeStyle('rename-dir').color !== treeStyle('delete-dir').color, 'proxy tree action colors are not distinct');
  await clickTree('download', 'large.bin');
  const download = new URL(ngTest.downloads.at(-1).href);
  assert(download.pathname.endsWith('/api/nodes/n1/nginx/download') && download.searchParams.get('path') === 'large.bin' && ngTest.downloads.at(-1).filename === 'large.bin', 'proxy tree download lost full file path');
  assert(!window.ngInjected && !el('ngFileTreeBody').querySelector('img') && button('edit', hostile), 'filename was executed as markup or lost its literal path');
  const beforeDirectoryCalls = posts().length;
  await ngDelFile('conf.d'); await ngEdit('linked'); assert(posts().length === beforeDirectoryCalls, 'direct handlers operated on directory/link');
  await clickTree('toggle', 'empty'); assert([...document.querySelectorAll('[data-ng-file-path]')].find(item => item.dataset.ngFilePath === 'empty').textContent.includes('空目录'), 'empty directory is missing');
  for (const path of ['conf.d', 'conf.d/deep', 'conf.d/deep/level']) await clickTree('toggle', path);
  assert(button('edit', 'conf.d/deep/level/deep.conf'), 'deep configuration file cannot be reached');
  el('ng_subdir').value = 'unrelated/input';
  await clickTree('upload', 'conf.d/deep');
  assert(ngTest.choices.at(-1) === 'ngUpFiles' && ngUploadSelections.files.sub === 'conf.d/deep', 'folder upload did not pin its directory');
  picker('ngUpFiles', [new File(['new'], 'uploaded.conf')]);
  await waitFor(() => !ngUploadActive, 'folder upload completion');
  assert(ngTest.uploads.at(-1).data.get('path') === 'conf.d/deep/uploaded.conf' && ngTest.prompts.at(-1).includes('/etc/nginx/conf.d/deep'), 'folder upload used toolbar subdirectory instead of clicked folder');
  const oldFolderUpload = button('upload', 'conf.d/deep');
  await open('n2');
  const chooserCount = ngTest.choices.length;
  oldFolderUpload.click(); await sleep(0);
  assert(ngTest.choices.length === chooserCount, 'detached folder upload retargeted another node');
  ngTest.uploads.length = 0;
  await open('n1');
  for (const path of ['conf.d', 'conf.d/deep', 'conf.d/deep/level']) if (button('toggle', path)?.getAttribute('aria-expanded') === 'false') await clickTree('toggle', path);
  await clickTree('toggle', 'many');
  assert(button('more', 'many') && button('edit', 'many/1000.conf'), 'first 1000-item page is incomplete');
  await clickTree('more', 'many');
  assert(button('edit', 'many/1001.conf') && !button('more', 'many') && ngTest.calls.some(call => call.url.includes('path=many') && call.url.includes('offset=1000')), 'load-more did not request/display the next page');
  el('ngRefreshFilesBtn').click(); await sleep(0);
  assert(button('edit', 'conf.d/deep/level/deep.conf') && button('toggle', 'conf.d').getAttribute('aria-expanded') === 'true', 'tree refresh lost expanded directories');
  await clickTree('toggle', 'many');

  await clickTree('edit', 'conf.d/deep/level/deep.conf');
  assert(el('ngEd_t') && el('ngEd_t').value.includes('conf.d/deep/level/deep.conf'), 'editor lost full relative path');
  el('ngEd_t').value = 'server { listen 8080; }'; actionButton('ngSaveFile()').click(); await sleep(0);
  const write = posts().at(-1);
  assert(write.url === '/api/nodes/n1/nginx/write' && write.body.path === 'conf.d/deep/level/deep.conf' && write.body.content.includes('8080'), 'save used wrong node/path/content');
  assert(el('toast').textContent.includes('.bak'), 'save no longer explains automatic backup');
  ngTest.testOK = false; let before = posts().length;
  actionButton('ngSaveTestReload()').click(); await sleep(0);
  assert(posts().slice(before).map(call => call.body.op || 'write').join(',') === 'write,test' && el('ngEditOut').textContent.includes('未重载'), 'failed test still reloaded configuration');
  assert(!el('ngEditCopy').hidden,'nginx result has no copy icon');el('ngEditCopy').click();await sleep(0);
  assert(ngTest.copied.at(-1)===el('ngEditOut').textContent,'nginx result copy changed output');
  ngTest.testOK = true; before = posts().length;
  actionButton('ngSaveTestReload()').click(); await sleep(0);
  assert(posts().slice(before).map(call => call.body.op || 'write').join(',') === 'write,test,reload' && posts().slice(before).every(call => call.url.startsWith('/api/nodes/n1/nginx/')), 'save/test/reload did not remain on captured node');
  assert(ngTest.prompts.at(-1).includes('First node'), 'reload confirmation omitted target node');
  returnToTree();
  ngTest.confirm = false; before = posts().length; await clickTree('delete', hostile);
  assert(posts().length === before, 'cancelled file deletion dispatched');
  ngTest.confirm = true; await clickTree('delete', hostile);
  assert(posts().at(-1).body.path === hostile && !button('delete', hostile), 'file deletion lost literal full path or did not refresh');

  // A refresh begun in the tree must not replace an editor opened before its response.
  ngTest.holdTree = ''; const refreshing = loadNginx(); await waitFor(() => ngTest.pendingTrees.length === 1, 'held root refresh');
  await clickTree('edit', 'nginx.conf'); const editor = el('ngEd_t'); editor.value = 'unsaved draft';
  const rootRead = ngTest.pendingTrees.shift(); ngTest.holdTree = null; rootRead.resolve(response(rootRead.data)); await refreshing;
  assert(el('ngEd_t') === editor && editor.value === 'unsaved draft', 'late tree refresh replaced the active editor');
  returnToTree();
  ngTest.holdRead = true; await clickTree('edit', 'nginx.conf'); const lateRead = ngTest.pendingReads.shift();
  selNode('n2'); assert(!el('ngDrawer').classList.contains('open'), 'node switch left the old proxy drawer open');
  await openNginx(); ngTest.holdRead = false; lateRead.resolve(response({ content: 'STALE NODE A' })); await sleep(0);
  assert(!el('ngEd_t') && !el('ngBody').textContent.includes('STALE NODE A') && el('ngBody').textContent.includes('/srv/proxy'), 'late file read polluted a new node');

  // Closing and reopening the same root invalidates old child busy flags and responses.
  await open('n1');
  if (button('toggle', 'conf.d').getAttribute('aria-expanded') === 'true') await clickTree('toggle', 'conf.d');
  ngTest.holdTree = 'conf.d'; await clickTree('toggle', 'conf.d');
  const oldChild = ngTest.pendingTrees.shift(); closeDrawers(); const reopening = openNginx();
  await waitFor(() => ngTest.pendingTrees.length === 1, 'new session child request');
  const newChild = ngTest.pendingTrees.shift(); ngTest.holdTree = null; newChild.resolve(response(newChild.data)); await reopening;
  oldChild.resolve(response({ ...oldChild.data, files: [file('conf.d/stale.conf')] })); await sleep(0);
  assert(button('edit', 'conf.d/site.conf') && !button('edit', 'conf.d/stale.conf') && !el('ngFileTreeBody').textContent.includes('正在读取目录'), 'reopening same root accepted stale child or stayed busy');

  // A child response can detect a root change while a save is in progress.
  if (button('toggle', 'empty').getAttribute('aria-expanded') === 'true') await clickTree('toggle', 'empty');
  ngTest.holdTree = 'empty'; await clickTree('toggle', 'empty'); const changedRootRead = ngTest.pendingTrees.shift();
  await clickTree('edit', 'nginx.conf'); ngTest.holdWrite = true; before = posts().length;
  actionButton('ngSaveTestReload()').click(); await sleep(0); const staleRootWrite = ngTest.pendingWrites.shift();
  ngTest.holdTree = null; changedRootRead.resolve(response({ ...changedRootRead.data, dir: '/other-root', conf_dir: '/other-root' })); await sleep(0);
  ngTest.holdWrite = false; staleRootWrite.resolve(response({ result: 'saved' })); await sleep(0);
  assert(posts().slice(before).length === 1 && el('toast').textContent.includes('未继续检测或重载'), 'detected root mismatch did not stop save/test/reload chain');
  returnToTree(); el('ngRefreshFilesBtn').click(); await sleep(0);
  assert(button('edit', 'nginx.conf'), 'root mismatch recovery left file actions disabled');

  await clickTree('edit', 'nginx.conf'); ngTest.holdWrite = true; before = posts().length;
  actionButton('ngSaveTestReload()').click(); await sleep(0); const heldWrite = ngTest.pendingWrites.shift();
  actionButton('ngSaveTestReload()').click(); await ngSaveTestReload(); assert(posts().length === before + 1, 'duplicate save/test/reload was submitted');
  await open('n2'); ngTest.holdWrite = false; heldWrite.resolve(response({ result: 'saved' })); await sleep(0);
  assert(posts().slice(before).length === 1 && posts()[before].url === '/api/nodes/n1/nginx/write' && !el('ngEd_t'), 'pending save continued test/reload in another node/editor');

  // Configuration roots are checked both at file selection and between metadata/list reads.
  await open('n1'); pickNgUp(false);
  ngTest.configs.n1 = proxyConfig('/etc/new-nginx'); await loadNginx();
  picker('ngUpFiles', [new File(['changed'], 'site.conf')]); await sleep(0);
  assert(ngTest.uploads.length === 0, 'configuration change retargeted an already-open file chooser');
  ngTest.rootOverride = '/mismatched-root'; await loadNginx();
  assert(el('ngBody').textContent.includes('根目录已变化') && !button('edit', 'nginx.conf'), 'mismatched metadata/list roots were accepted for editing');
  const metadataReads = ngTest.calls.filter(call => call.method === 'GET' && call.url === '/api/nodes/n1/nginx').length;
  ngTest.rootOverride = null; await clickTree('retry', '');
  assert(button('edit', 'nginx.conf') && ngTest.calls.filter(call => call.method === 'GET' && call.url === '/api/nodes/n1/nginx').length > metadataReads, 'retry did not reload/recover changed root metadata');

  setUpMode('files'); el('ng_subdir').value = 'captured/sub'; pickNgUp(false); el('ng_subdir').value = 'changed-sub';
  ngTest.holdUpload = true;
  picker('ngUpFiles', [new File(['a'], 'a.conf'), new File(['b'], 'b.conf')]); await waitFor(() => ngTest.pendingUploads.length === 1, 'first upload');
  const upload = ngTest.pendingUploads.shift();
  ngRender('setup'); el('ng_conf').value = '/not-saved-during-upload'; const beforeSetup = ngTest.calls.filter(call => call.method === 'PUT').length;
  await ngSaveSetup(); assert(ngTest.calls.filter(call => call.method === 'PUT').length === beforeSetup, 'active batch allowed changing its configuration root');
  await open('n2'); ngTest.holdUpload = false; upload.resolve({ result: 'uploaded' }); await waitFor(() => !ngUploadActive, 'upload completion');
  assert(ngTest.uploads.length === 2 && ngTest.uploads.every(item => item.url === '/api/nodes/n1/nginx/upload') && ngTest.uploads[1].data.get('path') === 'captured/sub/b.conf', 'multi-file upload changed original node/subdirectory');
  assert(el('ngBody').textContent.includes('/srv/proxy'), 'old upload completion replaced the current node tree');
  pickNgUp(false); await open('n1'); picker('ngUpFiles', [new File(['x'], 'wrong.conf')]); await sleep(0);
  assert(ngTest.uploads.length === 2, 'node switch retargeted an open configuration file chooser');

  // Program uploads use the same captured node/config protections.
  ngRender('setup'); pickNgBin(true); ngTest.holdUpload = true;
  picker('ngBinDir', [new File(['a'], 'nginx'), new File(['b'], 'module.so')], ['bundle/nginx', 'bundle/modules/module.so']);
  await waitFor(() => ngTest.pendingUploads.length === 1, 'first program upload'); const program = ngTest.pendingUploads.shift();
  await open('n2'); ngTest.holdUpload = false; program.resolve({ result: 'uploaded' }); await waitFor(() => !ngUploadActive, 'program upload completion');
  assert(ngTest.uploads.slice(2).length === 2 && ngTest.uploads.slice(2).every(item => item.url === '/api/nodes/n1/nginx/upload' && item.data.get('dest') === 'bin') && ngTest.uploads[3].data.get('path') === 'modules/module.so', 'program folder upload lost node/destination/relative path');

  await open('n1');
  ngTest.promptAnswer = 'renamed.conf';
  await clickTree('rename-file', 'nginx.conf');
  assert(posts().at(-1).url === '/api/nodes/n1/nginx/rename-file' && posts().at(-1).body.path === 'nginx.conf' && posts().at(-1).body.new_name === 'renamed.conf' && ngTest.renamePrompts.at(-1).value === 'nginx.conf', 'file rename lost source or new name');
  assert(ngTest.prompts.at(-1).includes(ngTest.configs.n1.conf_dir + '/nginx.conf'), 'file rename confirmation omitted full path');
  ngTest.promptAnswer = 'new-conf';
  await clickTree('rename-dir', 'conf.d');
  assert(posts().at(-1).url === '/api/nodes/n1/nginx/rename-dir' && posts().at(-1).body.path === 'conf.d' && posts().at(-1).body.new_name === 'new-conf' && ngTest.renamePrompts.at(-1).value === 'conf.d', 'folder rename lost source or new name');
  assert(ngTest.prompts.at(-1).includes(ngTest.configs.n1.conf_dir + '/conf.d'), 'rename confirmation omitted folder path');
  const beforeDelete = posts().length;
  ngTest.confirm = false; await clickTree('delete-dir', 'empty');
  assert(posts().length === beforeDelete, 'cancelled folder deletion reached Agent');
  ngTest.confirm = true; await clickTree('delete-dir', 'empty');
  assert(posts().at(-1).url === '/api/nodes/n1/nginx/delete-dir' && posts().at(-1).body.path === 'empty' && ngTest.prompts.at(-1).includes('所有文件'), 'folder deletion did not confirm recursive target');
  assert(!button('delete-dir', 'empty'), 'deleted folder remained in tree');

  // Automatic restart: saved with the settings, filled in again, and its state
  // and last failure shown in the drawer and on the machine page.
  await open('n1'); ngRender('setup');
  assert(el('ng_auto_restart') && !el('ng_auto_restart').checked && !el('ng_auto_restart').disabled, 'automatic restart not offered, or on by itself');
  el('ng_auto_restart').click(); await ngSaveSetup(); await sleep(0);
  let saved = ngTest.calls.filter(call => call.method === 'PUT').at(-1);
  assert(saved.url === '/api/nodes/n1/nginx' && saved.body.auto_restart === true && ngView === 'main', 'automatic restart was not saved: ' + JSON.stringify(saved.body));
  ngRender('setup'); assert(el('ng_auto_restart').checked, 'saved automatic restart was not filled in');
  ngTest.dropAutoRestart = true; await ngSaveSetup(); ngTest.dropAutoRestart = false;
  assert(el('toast').textContent.includes('版本过旧') && ngView === 'setup', 'an Agent that dropped the automatic restart went unnoticed');
  el('ng_auto_restart').checked = false; await ngSaveSetup(); await sleep(0);
  saved = ngTest.calls.filter(call => call.method === 'PUT').at(-1);
  assert(saved.body.auto_restart === false && el('ngBody').textContent.includes('自动拉起: 未开启'), 'automatic restart was not switched off');

  const on = { config: { auto_restart: true } };
  for (const [data, want] of [
    [null, '未开启'], [{ config: {}, watch_armed: true, running: true }, '未开启'],
    [{ ...on, watch_armed: true, running: true }, '守护中'],
    [{ ...on, watch_armed: true, running: true, watch_restarts: 2 }, '守护中（已自动拉起 2 次）'],
    [{ ...on, watch_manual_stop: true }, '已暂停（人工停止，启动后恢复）'],
    [{ ...on, watch_armed: true }, '待拉起'], [{ ...on }, '已开启（启动后进入守护）'],
    [{ ...on, watch_armed: true, watch_failures: 3 }, '重试中（已失败 3 次）'],
    [{ ...on, watch_armed: true, watch_failures: 3, watch_retry_in_sec: 20, watch_restarts: 1 }, '重试中（已失败 3 次，约 20s 后重试 · 已拉起 1 次）'],
  ]) assert(proxyAutoRestartText(data) === want, 'automatic restart state: ' + proxyAutoRestartText(data) + ', want ' + want);

  ngTest.configs.n1.auto_restart = true;
  ngTest.status = { running: false, watch_armed: true, watch_failures: 2, watch_retry_in_sec: 10, watch_last_error: 'bind() failed <img src=x onerror="window.ngInjected=1">' };
  await open('n1');
  const text = '重试中（已失败 2 次，约 10s 后重试）', reason = '最近自动拉起失败：bind() failed <img src=x';
  assert(el('ngBody').textContent.includes('自动拉起: ' + text) && el('ngBody').querySelector('.err-text').textContent.includes(reason), 'drawer does not show the failed restart');
  const panel = el('nodePanelProxy');
  setNodeTab('proxy'); await waitFor(() => panel.querySelector('.kv-grid')?.textContent.includes('重试中'), 'proxy panel');
  assert(panel.querySelector('.kv-grid').textContent.includes('自动拉起' + text) && panel.querySelector('.err-text').textContent.includes(reason), 'machine page does not show the failed restart: ' + panel.textContent);
  assert(!panel.querySelector('img') && !el('ngBody').querySelector('img') && !window.ngInjected, 'the failure reason became markup');
  // Starting there shows the new state without waiting for the next refresh.
  closeDrawers(); ngTest.status = { running: true, pid: 77, watch_armed: true };
  [...panel.querySelectorAll('button')].find(item => item.getAttribute('onclick') === "ngQuickOp('start')").click();
  await waitFor(() => panel.querySelector('.kv-grid').textContent.includes('自动拉起守护中'), 'state after starting');
  assert(posts().at(-1).url === '/api/nodes/n1/nginx/exec' && posts().at(-1).body.op === 'start' && !panel.querySelector('.err-text'), 'start did not refresh the panel');
  ngTest.status = { running: false, watch_manual_stop: true }; await ngQuickOp('stop');
  assert(panel.textContent.includes('已暂停（人工停止，启动后恢复）'), 'stop did not refresh the panel');
  ngTest.status = {}; delete ngTest.configs.n1.auto_restart; setNodeTab('services');

  // An old Agent cannot do it, and refreshing the controls does not offer it.
  await open('old'); ngRender('setup');
  assert(el('ng_auto_restart').disabled && !el('ng_auto_restart').checked && el('ngBody').textContent.includes('升级到 0.68.4'), 'an old Agent was offered the automatic restart');
  refreshNgUploadControls();
  assert(el('ng_auto_restart').disabled && !el('ng_bin').disabled, 'refreshing the controls offered it to an old Agent');
  ngRender('main');

  await open('old');
  assert(el('ngFileTreeBody').textContent.includes('旧 Agent') && el('ngBody').textContent.includes('/legacy/conf'), 'legacy flat response has no compatibility warning/root');
  assert(!button('rename-dir', 'legacy') && !button('delete-dir', 'legacy') && !button('rename-file', 'legacy.conf') && !button('download', 'legacy.conf') && el('ngFileTreeBody').textContent.includes('更新该节点 Agent'), 'old Agent exposes unsupported file or folder operations');
  const legacyReads = ngTest.calls.filter(call => call.url.includes('/nginx/files')).length;
  await clickTree('toggle', 'legacy'); await clickTree('toggle', 'legacy/deep');
  assert(button('edit', 'legacy/deep/site.conf') && ngTest.calls.filter(call => call.url.includes('/nginx/files')).length === legacyReads, 'legacy list was not folded locally into a tree');
  el('ngTreeUpgradeAgent').click(); assert(ngTest.choices.at(-1) === 'agentUpFile', 'same-version legacy Agent has no upgrade entry');
  myRole = 'viewer'; ngRender('main'); before = posts().length;
  assert(!document.querySelector('[data-ng-tree-action="edit"], [data-ng-tree-action="delete"], [data-ng-tree-action="upload"], [data-ng-tree-action="rename-dir"], [data-ng-tree-action="delete-dir"], [data-ng-tree-action="rename-file"], [data-ng-tree-action="download"]'), 'viewer has writable file or folder controls');
  await ngEdit('legacy.conf'); await ngDelFile('legacy.conf'); pickNgUp(false); await ngExec('reload'); ngRender('setup'); await ngSaveSetup();
  assert(posts().length === before, 'viewer handler bypass mutated/read config through forbidden POST');
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  document.documentElement.setAttribute('data-nginx-tree-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-nginx-tree-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'nginx-tree-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-nginx-tree-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=24000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 40000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-nginx-tree-test="PASS"')) { const failure = result.stdout.match(/<pre id="nginx-tree-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: Nginx lazy/deep/empty/link trees and 1000-item pagination; expansion-preserving refresh; escaped full paths; edit/delete/.bak; save-test-reload sequencing; stale tree/file replies and same-root reopen; node/config chooser and multi-stage upload binding; root-mismatch recovery; automatic restart setting, state, failure reason and old Agents; legacy flat fallback/same-version upgrade; viewer guards.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
