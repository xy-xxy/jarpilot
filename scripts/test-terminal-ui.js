// Run: node scripts/test-terminal-ui.js
// The remote terminal shows output while the command runs, can stop it, and
// picks it up again after the drawer was closed or the page reloaded.
const fs = require('fs'), os = require('os'), path = require('path'), { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw Error('Chrome/Chromium required');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
const ID = '0123456789abcdef0123456789abcdef';
window.term = { calls: [], reads: [], clipboard: [] };
const answer = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
// Each read waits for the test to hand it a reply, like the server's long poll.
window.fetch = async (url, opt = {}) => {
  const method = opt.method || 'GET';
  if (url === '/api/me') return answer({ role: 'admin', username: 'admin' });
  if (url === '/api/nodes') return answer([
    { id: 'n1', name: 'new', label: '新机器', os: 'linux', online: true, terminal_exec: true, terminal_stream: true, services: [] },
    { id: 'n2', name: 'old', label: '旧机器', os: 'windows', online: true, terminal_exec: true, services: [] }]);
  if (url === '/api/node-groups') return answer({ groups: [] });
  if (url === '/api/dial') return answer({ endpoints: [] });
  if (url.includes('/terminal')) {
    const call = { method, url, body: opt.body ? JSON.parse(opt.body) : null };
    term.calls.push(call);
    if (method === 'GET') return new Promise(resolve => term.reads.push({ url, reply: (data, status) => resolve(answer(data, status)) }));
    if (url.endsWith('/start')) return answer({ id: ID });
    if (url.includes('/stop/')) return answer({ result: 'ok' });
    return answer({ output: 'whole output', exit_code: 0, duration_ms: 5 });
  }
  return answer({ sysinfo: {}, upgrade: { supported: false } });
};
</script>`;
const run = `<script>(async () => {
  const assert = (ok, message) => { if (!ok) throw Error(message); };
  const el = id => document.getElementById(id), text = () => el('terminalOutput').textContent;
  const tick = async () => { for (let i = 0; i < 20; i++) await Promise.resolve(); await new Promise(resolve => setTimeout(resolve, 0)); };
  const waitRead = async () => { for (let i = 0; i < 100 && !term.reads.length; i++) await tick(); assert(term.reads.length === 1, 'expected one waiting read, got ' + term.reads.length); return term.reads.shift(); };
  const key = (target, init) => { const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }); target.dispatchEvent(event); return event; };
  await refresh(); applyPageRefresh(0);
  selNode('n1'); openTerminal();
  assert(el('terminalStop').hidden && !el('terminalExecute').disabled, 'stop button shown without a command');
  assert([...el('terminalTimeout').options].map(o => o.value).join() === '60,600,3600' && el('terminalTimeout').value === '600', 'streaming limits are wrong');
  assert(el('terminalNote').textContent.includes('实时显示') && el('terminalNote').textContent.includes('停止'), 'note does not explain streaming');

  // Output appears piece by piece while the command runs.
  el('terminalCommand').value = 'ping 10.0.0.1';
  key(el('terminalCommand'), { key: 'Enter' });
  let read = await waitRead();
  assert(term.calls[0].url === '/api/nodes/n1/terminal/start' && term.calls[0].body.command === 'ping 10.0.0.1' && term.calls[0].body.timeout_seconds === 600, 'command was not started for streaming');
  assert(read.url.includes(ID + '?offset=0&wait=15'), 'first read is wrong: ' + read.url);
  assert(!el('terminalStop').hidden && el('terminalExecute').disabled, 'running command cannot be stopped');
  read.reply({ output: 'PING 10.0.0.1\\n64 bytes: seq=0\\n', offset: 31, duration_ms: 100, exit_code: 0 });
  read = await waitRead();
  assert(text() === 'PING 10.0.0.1\\n64 bytes: seq=0\\n' && read.url.includes('offset=31'), 'first lines missing: ' + text());
  assert(el('terminalStatus').textContent.includes('正在运行'), 'running state not shown');
  const firstNode = el('terminalOutput').firstChild;
  read.reply({ output: '64 bytes: seq=1\\n<b>not html</b>\\n', offset: 63, duration_ms: 1100, exit_code: 0 });
  read = await waitRead();
  assert(text().endsWith('seq=1\\n<b>not html</b>\\n') && !el('terminalOutput').querySelector('b'), 'second lines missing or rendered as HTML');
  assert(el('terminalOutput').firstChild === firstNode, 'output was redrawn instead of extended');
  // A second command has to wait.
  const before = term.calls.length;
  el('terminalCommand').value = 'echo again'; await executeTerminal();
  assert(term.calls.length === before && el('toast').textContent.includes('还在运行'), 'second command started meanwhile');

  // Progress lines replace themselves, colours are dropped, CRLF is one break.
  read.reply({ output: '10%\\r50%', offset: 70, duration_ms: 1, exit_code: 0 });
  read = await waitRead(); assert(text().endsWith('</b>\\n50%'), 'progress line not replaced: ' + text());
  read.reply({ output: '\\r100%\\r', offset: 76, duration_ms: 1, exit_code: 0 });
  read = await waitRead(); assert(text().endsWith('</b>\\n100%'), 'progress end wrong: ' + text());
  read.reply({ output: '\\n\\x1b[31mred\\x1b[0m\\r\\nnext\\r\\n', offset: 100, duration_ms: 1, exit_code: 0 });
  read = await waitRead(); assert(text().endsWith('</b>\\n100%\\nred\\nnext\\n'), 'line ends or colours wrong: ' + JSON.stringify(text()));

  // Ctrl+C copies selected text, and stops the command otherwise.
  const field = el('terminalCommand'); field.focus(); field.setSelectionRange(0, 4);
  assert(!key(field, { key: 'c', ctrlKey: true }).defaultPrevented, 'Ctrl+C took over copying');
  field.setSelectionRange(2, 2); window.getSelection().removeAllRanges(); field.focus(); field.setSelectionRange(2, 2);
  assert(key(field, { key: 'c', ctrlKey: true }).defaultPrevented, 'Ctrl+C did not stop the command');
  await tick();
  assert(term.calls.some(c => c.method === 'POST' && c.url === '/api/nodes/n1/terminal/stop/' + ID), 'stop request missing');
  assert(el('terminalStatus').textContent.includes('正在停止'), 'stopping not shown');
  read.reply({ output: '--- statistics ---\\n', offset: 119, done: true, stopped: true, exit_code: 0, duration_ms: 12345 });
  await tick();
  assert(text().endsWith('--- statistics ---\\n') && el('terminalStatus').textContent === '已停止 · 退出码 0 · 用时 12.3 秒', 'stopped result wrong: ' + el('terminalStatus').textContent);
  assert(el('terminalStop').hidden && !el('terminalExecute').disabled && !term.reads.length, 'controls not back after the end');
  assert(!key(field, { key: 'c', ctrlKey: true }).defaultPrevented, 'Ctrl+C taken over with nothing running');
  assert(sessionStorage.getItem(terminalStoreKey('n1')) === null, 'ended command still remembered');

  // Closing the drawer leaves the command running; reopening continues there.
  el('terminalCommand').value = 'tail -f app.log'; executeTerminal();
  read = await waitRead(); read.reply({ output: 'one\\n', offset: 4, duration_ms: 1, exit_code: 0 });
  read = await waitRead(); closeDrawers();
  assert(text() === '', 'closing kept the output');
  const stops = term.calls.filter(c => c.url.includes('/stop/')).length;
  read.reply({ output: 'two\\n', offset: 8, duration_ms: 1, exit_code: 0 }); await tick();
  assert(!term.reads.length && term.calls.filter(c => c.url.includes('/stop/')).length === stops, 'closed drawer kept reading or stopped the command');
  openTerminal(); read = await waitRead();
  assert(text() === 'one\\ntwo\\n' && read.url.includes('offset=8') && !el('terminalStop').hidden && el('terminalExecute').disabled, 'reopened drawer lost the command: ' + text());
  // Another machine shows nothing of it, and an old Agent still answers at the end.
  selNode('n2'); openTerminal();
  assert(text() === '' && el('terminalStop').hidden && [...el('terminalTimeout').options].map(o => o.value).join() === '10,30,60,120' && el('terminalTimeout').value === '30', 'old machine terminal is wrong');
  assert(el('terminalNote').textContent.includes('升级 Agent'), 'old Agent not explained');
  el('terminalCommand').value = 'dir'; await executeTerminal();
  assert(text() === 'whole output' && term.calls.at(-1).url === '/api/nodes/n2/terminal' && el('terminalStatus').textContent.includes('退出码 0'), 'old Agent command failed');
  read.reply({ output: 'three\\n', offset: 14, duration_ms: 1, exit_code: 0 }); await tick();
  assert(text() === 'whole output' && !term.reads.length, 'output of another machine leaked');

  // After a page reload only the ID is left; the whole output is read again.
  terminalRuns.clear();
  selNode('n1'); openTerminal(); read = await waitRead();
  assert(read.url.includes(ID + '?offset=0'), 'reload did not pick the command up');
  read.reply({ output: 'one\\ntwo\\nthree\\n', offset: 14, done: true, timed_out: true, exit_code: -1, duration_ms: 600000 }); await tick();
  assert(text() === 'one\\ntwo\\nthree\\n' && el('terminalStatus').textContent === '已到最长运行时间，命令已结束 · 用时 600.0 秒', 'result after reload wrong: ' + el('terminalStatus').textContent);
  // One that is gone by then is dropped without an alarm.
  closeDrawers(); sessionStorage.setItem(terminalStoreKey('n1'), ID); openTerminal();
  read = await waitRead(); read.reply({ error: '终端命令不存在' }, 404); await tick();
  assert(el('terminalStatus').textContent === '' && !el('terminalExecute').disabled && sessionStorage.getItem(terminalStoreKey('n1')) === null, 'vanished command blocks the terminal');
  sessionStorage.setItem(terminalStoreKey('n1'), '../../users'); closeDrawers(); openTerminal(); await tick();
  assert(!term.reads.length && !el('terminalExecute').disabled, 'bad stored ID was used');

  // A lost connection is retried at the same place; an Agent restart ends it.
  el('terminalCommand').value = 'sleep 5'; executeTerminal();
  read = await waitRead(); read.reply({ error: '节点离线' }, 409); await tick();
  assert(el('terminalStatus').textContent.includes('正在重试'), 'retry not shown');
  for (let i = 0; i < 40 && !term.reads.length; i++) await new Promise(resolve => setTimeout(resolve, 100));
  read = await waitRead(); assert(read.url.includes('offset=0'), 'retry lost its place');
  read.reply({ output: '', offset: 0, done: true, lost: true, exit_code: -1, duration_ms: 0 }); await tick();
  assert(el('terminalStatus').textContent.includes('Agent 重启过') && text() === '（无输出）' && !el('terminalExecute').disabled, 'lost command wrong');

  // A flood keeps only the latest part on the page.
  el('terminalCommand').value = 'yes'; executeTerminal();
  const line = 'y'.repeat(99) + '\\n';
  let offset = 0;
  for (let i = 0; i < 20; i++) { read = await waitRead(); offset += 50000; read.reply({ output: line.repeat(500), offset, skipped: i === 5, duration_ms: 1, exit_code: 0 }); }
  read = await waitRead();
  assert(text().length < terminalShownLimit * 1.3 && text().startsWith('…（只显示最近的输出）') && text().endsWith(line), 'flood is not limited: ' + text().length);
  read.reply({ output: '', offset, done: true, stopped: true, exit_code: -1, duration_ms: 900 }); await tick();
  assert(el('terminalStatus').textContent === '已停止 · 用时 900 ms', 'killed command shows an exit code: ' + el('terminalStatus').textContent);
  document.documentElement.dataset.terminalTest = 'PASS';
})().catch(error => { document.documentElement.dataset.terminalTest = 'FAIL'; const out = document.createElement('pre'); out.id = 'terminal-error'; out.textContent = error.stack; document.body.appendChild(out); });</script>`;
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-terminal-'));
(async () => {
  try {
    const file = path.join(temp, 'test.html');
    fs.writeFileSync(file, html.replace('<script>', () => setup + '<script>').replace('</body>', () => run + '</body>'));
    const output = await new Promise((resolve, reject) => execFile(chrome, ['--headless=new', '--disable-gpu', '--no-first-run', '--allow-file-access-from-files', '--virtual-time-budget=20000', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', 'file://' + file], { maxBuffer: 64 << 20, timeout: 60000 }, (error, stdout) => error && !stdout ? reject(error) : resolve(stdout)));
    if (!output.includes('data-terminal-test="PASS"')) {
      const match = output.match(/<pre id="terminal-error">([\s\S]*?)<\/pre>/);
      throw Error(match ? match[1] : 'terminal test did not finish');
    }
    console.log('PASS: live terminal output, stop, reopening, reload, old Agents, retry and output limit.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 5 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
