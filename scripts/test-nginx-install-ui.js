// Run with node scripts/test-nginx-install-ui.js; BROWSER_BIN may select Chrome/Chromium.
// The reverse proxy's "上传安装包部署": install directory, package, confirmation
// of a directory with files, then test and start, against a mock API.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

const setup = `<script>
window.niTest = { calls: [], uploads: [], prompts: [], answers: [], testOK: true, configs: {},
  nodes: [
    { id: 'win', name: 'Windows node', online: true, os: 'windows', arch: 'amd64', version: '0.67.0', nginx_install: true, proxy_auto_restart: true, services: [] },
    { id: 'old', name: 'Old Agent', online: true, os: 'windows', arch: 'amd64', version: '0.66.2', services: [] },
  ] };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { niTest.prompts.push(text); return niTest.answers.length ? niTest.answers.shift() : true; };
window.fetch = async (url, options = {}) => {
  const method = options.method || 'GET', body = options.body ? JSON.parse(options.body) : undefined;
  niTest.calls.push({ url, method, body });
  if (url === '/api/me') return response({ role: 'admin' });
  if (url === '/api/nodes') return response(niTest.nodes);
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/server/info') return response({ version: '0.67.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.endsWith('/sysinfo')) return response({});
  if (url.endsWith('/jdks')) return response({ jdks: [] });
  if (url.endsWith('/db')) return response({ conns: [] });
  const match = url.match(/^\\/api\\/nodes\\/([^/?]+)\\/nginx(?:\\/([^?]*))?/);
  if (!match) throw new Error('Unexpected API: ' + method + ' ' + url);
  const node = decodeURIComponent(match[1]), action = match[2] || '', config = niTest.configs[node];
  if (!action && method === 'GET') return response(config
    ? { configured: true, conf_ok: true, bin_ok: true, running: false, config, raw: config }
    : { configured: false, conf_ok: false, bin_ok: false, config: { type: 'nginx', bin: 'nginx.exe' }, raw: {} });
  if (action.startsWith('files')) return response({ tree: true, dir: config.conf_dir, conf_dir: config.conf_dir, path: '', files: [{ name: 'nginx.conf', editable: true, is_regular: true, size: 12 }], offset: 0, limit: 1000 });
  if (action === 'exec') {
    const ok = body.op === 'test' ? niTest.testOK : true;
    return response({ ok, command: 'D:\\\\nginx\\\\nginx.exe ' + body.op, output: body.op === 'test' ? (ok ? 'nginx: the configuration file D:\\\\nginx\\\\conf\\\\nginx.conf syntax is ok' : 'nginx: [emerg] unknown directive') : '已在后台启动', error: ok ? undefined : 'exit status 1' });
  }
  throw new Error('Unexpected Nginx API: ' + method + ' ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, text) => { if (!ok) throw new Error(text); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const fields = data => Object.fromEntries([...data.entries()].filter(([key]) => key !== 'file'));
  const choose = name => { const transfer = new DataTransfer(); transfer.items.add(new File(['zip'], name)); el('ngi_file').files = transfer.files; el('ngi_file').dispatchEvent(new Event('change', { bubbles: true })); };
  const execs = () => niTest.calls.filter(call => call.url.endsWith('/nginx/exec')).map(call => call.body.op);
  // The Agent's answers: a directory with files is reported first.
  uploadWithProgress = async (url, data) => {
    const f = fields(data); niTest.uploads.push({ url, fields: f, file: data.get('file').name });
    if (!f.overwrite) return { result: 'not_empty', path: f.path, entries: 3 };
    const config = { type: f.proxy_type, auto_restart: f.auto_restart === '1' || undefined, bin: f.path + '\\\\' + f.proxy_type + '.exe', prefix: f.proxy_type === 'nginx' ? f.path : '', conf_dir: f.path + '\\\\conf' };
    niTest.configs[url.split('/')[3]] = config;
    return { result: 'installed', installed: config.bin, extracted: 12, created_dirs: [f.path + '\\\\logs', f.path + '\\\\temp'], config };
  };
  await refresh(); await sleep(0);

  // A machine without a proxy opens on deploying a package.
  selNode('win'); await sleep(0); await openNginx(); await sleep(0);
  assert(ngView === 'setup' && document.querySelector('input[name="ng_mode"][value="install"]').checked && el('ngi_dir') && !el('ng_bin'), 'setup did not open on the package deploy');
  assert(!el('ngi_deploy').disabled && el('ngi_file_hint').textContent.includes('nginx-1.26.2.zip'), 'deploy not offered or hint missing');
  assert(!el('ngi_auto_restart').disabled && !el('ngi_auto_restart').checked && !el('ngBody').textContent.includes('升级到 0.68.4'), 'automatic restart not offered, or on by itself');

  // The directory must be a full path on the machine.
  el('ngi_dir').value = 'nginx'; ngInstallPlan();
  assert(el('ngi_plan').textContent.includes('请填写完整路径'), 'a relative directory was accepted: ' + el('ngi_plan').textContent);
  await ngDeployPackage();
  assert(!niTest.uploads.length && el('toast').textContent.includes('完整的安装目录'), 'deployed into a relative directory');
  el('ngi_dir').value = 'D:/nginx/'; ngInstallPlan();
  assert(el('ngi_plan').textContent.includes('程序 D:\\\\nginx\\\\nginx.exe') && el('ngi_plan').textContent.includes('前缀 D:\\\\nginx') && el('ngi_plan').textContent.includes('配置目录 D:\\\\nginx\\\\conf'), 'plan wrong: ' + el('ngi_plan').textContent);
  await ngDeployPackage();
  assert(!niTest.uploads.length && el('toast').textContent.includes('请选择安装包'), 'deployed without a package');

  // Markup in the directory stays text.
  el('ngi_dir').value = 'D:\\\\<img src=x onerror="window.niInjected=1">'; ngInstallPlan();
  assert(!el('ngi_plan').querySelector('img') && !window.niInjected, 'directory became markup');

  // A directory with files: asked, and nothing is overwritten when declined.
  el('ngi_dir').value = 'D:\\\\nginx'; ngInstallPlan(); choose('nginx-1.26.2.zip');
  niTest.answers = [true, false];
  await ngDeployPackage(); await sleep(0);
  assert(niTest.uploads.length === 1 && niTest.prompts.at(-1).includes('已有 3 个文件') && niTest.prompts.at(-1).includes('conf') && !niTest.configs.win && ngView === 'setup', 'declining the overwrite went on');
  const first = niTest.uploads[0];
  assert(first.url === '/api/nodes/win/nginx/upload' && first.file === 'nginx-1.26.2.zip' && first.fields.dest === 'install' && first.fields.path === 'D:\\\\nginx' && first.fields.proxy_type === 'nginx' && first.fields.extract === '1' && !first.fields.overwrite && !('auto_restart' in first.fields), 'upload fields wrong: ' + JSON.stringify(first));

  // Confirmed: installed, then tested, and started because the test passed.
  niTest.answers = [true, true];
  await ngDeployPackage(); await sleep(0);
  assert(niTest.uploads.length === 3 && niTest.uploads[2].fields.overwrite === '1', 'overwrite was not sent after confirming');
  assert(execs().join() === 'test,start', 'test and start not run in order: ' + execs());
  assert(ngView === 'main' && ngOut.includes('已创建目录：D:\\\\nginx\\\\logs、D:\\\\nginx\\\\temp') && ngOut.includes('syntax is ok') && ngOut.includes('已在后台启动'), 'result not shown: ' + ngOut);
  assert(el('ngBody').textContent.includes('D:\\\\nginx\\\\nginx.exe'), 'the installed paths are not shown');

  // A failed test does not start it.
  ngRender('setup'); await sleep(0);
  assert(document.querySelector('input[name="ng_mode"][value="existing"]').checked && el('ng_bin'), 'a configured machine did not open on its paths');
  document.querySelector('input[name="ng_mode"][value="install"]').click(); await sleep(0);
  assert(el('ngi_plan').textContent.includes('会替换当前的反向代理设置'), 'replacing the settings is not said');
  el('ngi_dir').value = 'E:\\\\nginx'; ngInstallPlan(); choose('nginx-1.26.2.zip');
  niTest.testOK = false; niTest.answers = [true, true];
  const before = execs().length;
  await ngDeployPackage(); await sleep(0);
  assert(execs().slice(before).join() === 'test' && ngOut.includes('没有启动'), 'started after a failed test: ' + execs().slice(before));
  niTest.testOK = true;

  // Crest: one program and its crest.yml.
  ngRender('setup'); await sleep(0); document.querySelector('input[name="ng_mode"][value="install"]').click(); await sleep(0);
  el('ngi_type').value = 'crest'; el('ngi_dir').value = 'D:\\\\crest'; ngInstallPlan();
  assert(el('ngi_plan').textContent.includes('D:\\\\crest\\\\crest.exe') && el('ngi_plan').textContent.includes('D:\\\\crest\\\\crest.yml') && el('ngi_file_hint').textContent.includes('crest.exe'), 'crest plan wrong: ' + el('ngi_plan').textContent);
  el('ngi_start').checked = false; el('ngi_auto_restart').click(); choose('crest.exe'); niTest.answers = [true, true];
  const crestExecs = execs().length;
  await ngDeployPackage(); await sleep(0);
  const crest = niTest.uploads.at(-1);
  assert(crest.fields.proxy_type === 'crest' && !crest.fields.extract && crest.fields.overwrite === '1' && crest.fields.auto_restart === '1' && execs().length === crestExecs, 'crest deploy wrong: ' + JSON.stringify(crest) + ' ' + execs());

  assert(el('ngBody').textContent.includes('自动拉起: 已开启（启动后进入守护）'), 'the automatic restart is not shown after deploying with it');

  // An Agent that cannot install: the deploy stays off, with the reason.
  selNode('old'); await sleep(0); await openNginx(); await sleep(0);
  assert(document.querySelector('input[name="ng_mode"][value="existing"]').checked, 'an old Agent opened on the package deploy');
  document.querySelector('input[name="ng_mode"][value="install"]').click(); await sleep(0);
  assert(el('ngi_deploy').disabled && el('ngBody').textContent.includes('版本较旧'), 'an old Agent was offered the deploy');
  assert(el('ngi_auto_restart').disabled && el('ngBody').textContent.includes('升级到 0.68.4'), 'an old Agent was offered the automatic restart');
  refreshNgUploadControls();
  assert(el('ngi_deploy').disabled && el('ngi_auto_restart').disabled && !el('ngi_dir').disabled, 'refreshing the controls enabled the deploy for an old Agent');

  document.documentElement.setAttribute('data-nginx-install-test', 'PASS');
})().catch(error => { document.documentElement.setAttribute('data-nginx-install-test', 'FAIL'); const out = document.createElement('pre'); out.id = 'nginx-install-test-error'; out.textContent = error.stack; document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-nginx-install-ui-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--allow-file-access-from-files', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=15000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        try { process.platform === 'win32' ? child.kill() : process.kill(-child.pid, 'SIGKILL'); } catch (e) {}
        error ? reject(error) : resolve({ stdout, stderr });
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 30000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done) finish(stdout ? null : new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-nginx-install-test="PASS"')) { const failure = result.stdout.match(/<pre id="nginx-install-test-error">([\s\S]*?)<\/pre>/); throw new Error(failure ? failure[1] : result.stderr || 'Tests did not finish'); }
    console.log('PASS: reverse proxy package deploy: opens on it without a proxy, full-path directory and package required, plan escaped, a directory with files confirmed or left alone, fields sent, test then start only when the test passes, Crest program, automatic restart sent only when checked, old Agents kept off.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
