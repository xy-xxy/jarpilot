// 远程终端：输出随命令运行实时显示；旧 Agent 在命令结束后一次返回。
let terminalState = null;            // the open drawer: {node, stream, busy, run}
const terminalRuns = new Map();      // machine ID → its last command, kept while the drawer is closed
const terminalShownLimit = 512 * 1024;
const terminalRetryLimit = 60;       // 2 s apart: long enough for a restart in between
const terminalTimeouts = {
  stream: [[60, '1 分钟'], [600, '10 分钟', true], [3600, '1 小时']],
  once: [[10, '10 秒'], [30, '30 秒', true], [60, '60 秒'], [120, '120 秒']]
};

function renderTerminalHistory() {
  const box = document.getElementById('terminalHistoryList');
  if (!box || !terminalState) return;
  const entries = readCommandHistory('terminal', terminalState.node);
  box.innerHTML = entries.length ? entries.map((command, index) => `<button type="button" onclick="restoreTerminalHistory(${index})">${esc(command.replace(/\s+/g, ' ').slice(0, 180))}</button>`).join('') : '<div class="d-note">暂无记录</div>';
}
function restoreTerminalHistory(index) {
  if (!terminalState) return;
  const command = readCommandHistory('terminal', terminalState.node)[index];
  if (command) { document.getElementById('terminalCommand').value = command; document.getElementById('terminalCommand').focus(); }
}

function terminalStatus(text) { document.getElementById('terminalStatus').textContent = text; }
function terminalDuration(ms) { return ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(1) + ' 秒'; }

// The command's ID outlives a page reload, so that it can still be stopped.
function terminalStoreKey(node) { return 'jp_terminal_' + encodeURIComponent(myUsername) + '_' + encodeURIComponent(node); }
function storeTerminalRun(run) {
  try { sessionStorage.setItem(terminalStoreKey(run.node), run.id); } catch (_) {}
}
function forgetTerminalRun(run) {
  if (terminalRuns.get(run.node) === run) terminalRuns.delete(run.node);
  try { if (sessionStorage.getItem(terminalStoreKey(run.node)) === run.id) sessionStorage.removeItem(terminalStoreKey(run.node)); } catch (_) {}
}
function unfinishedTerminalRun(node) {
  if (terminalRuns.has(node)) return terminalRuns.get(node);
  let id = '';
  try { id = sessionStorage.getItem(terminalStoreKey(node)) || ''; } catch (_) {}
  if (!/^[0-9a-f]{32}$/.test(id)) return null;
  const run = newTerminalRun(node, id);
  run.restored = true;
  terminalRuns.set(node, run);
  return run;
}
function newTerminalRun(node, id) { return { node, id, offset: 0, text: '', tail: '', reading: false, stopping: false, finished: false }; }

function openTerminal() {
  const node = nodes.find(item => item.id === selId);
  if (!assignedRoleAction('machine.terminal', canManage()) || !node || !node.online || !node.terminal_exec) return;
  const state = terminalState = { node: node.id, stream: !!node.terminal_stream, busy: false, run: null };
  document.getElementById('terminalTitle').textContent = '远程终端命令 · ' + (node.label || node.name);
  document.getElementById('terminalCommand').value = '';
  document.getElementById('terminalCommand').placeholder = node.os === 'windows' ? '例如：dir D:\\Tools' : '例如：pwd && ls -la';
  document.getElementById('terminalNote').textContent = '命令以目标 Agent 服务的系统账号运行，工作目录为 Agent 数据目录。每次执行都是独立命令，'
    + (state.stream ? '输出实时显示，不支持需要键盘操作的程序（如 vi、top）。关闭抽屉不会停止命令，重新打开可继续查看；要结束它请点“停止”或按 Ctrl+C。'
      : '目标 Agent 版本较旧，命令结束后才显示输出，升级 Agent 后可实时显示。关闭抽屉不会终止已经下发的命令。')
    + '请勿在命令中填写密码等敏感信息。';
  const timeout = document.getElementById('terminalTimeout'), mode = state.stream ? 'stream' : 'once';
  if (timeout.dataset.mode !== mode) {
    timeout.innerHTML = terminalTimeouts[mode].map(([value, label, chosen]) => `<option value="${value}"${chosen ? ' selected' : ''}>${label}</option>`).join('');
    timeout.dataset.mode = mode;
  }
  terminalStatus('');
  document.getElementById('terminalOutput').textContent = '';
  openDrawer('terminalDrawer');
  renderTerminalHistory();
  const run = state.stream ? unfinishedTerminalRun(node.id) : null;
  if (run) { state.run = run; state.busy = true; renderTerminalRun(run); readTerminal(run); }
  updateTerminalButtons();
  document.getElementById('terminalCommand').focus();
}
function updateTerminalButtons() {
  const state = terminalState;
  if (!state) return;
  const running = !!state.run && !state.run.finished;
  document.getElementById('terminalExecute').disabled = state.busy;
  document.getElementById('terminalStop').hidden = !running;
  document.getElementById('terminalStop').disabled = running && state.run.stopping;
}
function handleTerminalCommandKeydown(event) {
  if (event.key !== 'Enter' || event.shiftKey || event.altKey || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  executeTerminal();
}
// Ctrl+C stops the running command unless it would copy selected text.
document.addEventListener('keydown', event => {
  if (!event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || event.key.toLowerCase() !== 'c') return;
  const run = terminalState?.run;
  if (!run || run.finished || !document.getElementById('terminalDrawer').classList.contains('open')) return;
  const field = document.activeElement;
  if (String(window.getSelection() || '') || (field && 'selectionStart' in field && field.selectionStart !== field.selectionEnd)) return;
  event.preventDefault();
  stopTerminal();
});

async function executeTerminal() {
  const state = terminalState;
  if (!state) return;
  if (state.busy) { toast(state.run ? '上一条命令还在运行，请先停止它' : '上一条命令还在执行', true); return; }
  const command = document.getElementById('terminalCommand').value;
  if (!command.trim() || new TextEncoder().encode(command).length > 4096) { toast('请输入不超过 4096 字节的命令', true); return; }
  const body = { command, timeout_seconds: Number(document.getElementById('terminalTimeout').value) };
  state.busy = true;
  state.run = null;
  updateTerminalButtons();
  terminalStatus('正在目标机器上执行…');
  document.getElementById('terminalOutput').textContent = '';
  rememberCommandHistory('terminal', state.node, command);
  renderTerminalHistory();
  try {
    if (state.stream) {
      const started = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/terminal/start`, body);
      const run = newTerminalRun(state.node, started.id);
      terminalRuns.set(state.node, run);
      storeTerminalRun(run);
      if (terminalState === state) { state.run = run; updateTerminalButtons(); renderTerminalRun(run); await readTerminal(run); }
      else if (terminalState?.node === state.node && !terminalState.busy) openTerminal(); // reopened meanwhile
      return;
    }
    const result = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/terminal`, body);
    if (terminalState !== state) return;
    document.getElementById('terminalOutput').textContent = result.output || '（无输出）';
    terminalStatus(`${result.timed_out ? '已超时' : '执行结束'} · 退出码 ${result.exit_code} · ${result.duration_ms} ms${result.truncated ? ' · 输出已截断（256 KiB）' : ''}`);
  } catch (e) {
    if (terminalState === state) { terminalStatus('执行失败：' + e.message); document.getElementById('terminalOutput').textContent = e.message; }
  } finally {
    if (!state.run || state.run.finished) state.busy = false;
    if (terminalState === state) updateTerminalButtons();
  }
}

// readTerminal shows the output as it arrives. It ends with the command or when
// another drawer replaces this one; reopening continues at the same place.
async function readTerminal(run) {
  if (run.reading) return;
  run.reading = true;
  const shown = () => terminalState?.run === run;
  try {
    for (let failures = 0; shown() && !run.finished;) {
      let reply;
      try { reply = await api('GET', `/api/nodes/${encodeURIComponent(run.node)}/terminal/output/${run.id}?offset=${run.offset}&wait=15`); }
      catch (e) {
        if (!shown()) return;
        if (e.status === 404 || e.status === 403) { endTerminalRun(run, run.restored ? '' : '读取输出失败：' + e.message); return; }
        if (++failures > terminalRetryLimit) {
          terminalState.busy = false;
          terminalStatus('读取输出失败：' + e.message + '。重新打开终端可继续查看');
          updateTerminalButtons();
          return;
        }
        terminalStatus('读取输出失败，正在重试：' + e.message);
        await new Promise(resolve => setTimeout(resolve, 2000));
        continue;
      }
      failures = 0;
      run.restored = false;
      appendTerminalOutput(run, (reply.skipped ? '…（输出过多，较早的部分已省略）…\n' : '') + (reply.output || ''), reply.done);
      run.offset = reply.offset;
      if (reply.done) endTerminalRun(run, terminalResultText(reply));
      else if (shown() && !run.stopping) terminalStatus('正在运行，输出实时显示');
    }
  } finally { run.reading = false; }
}
function terminalResultText(reply) {
  if (reply.lost) return '命令已不在 Agent 上：Agent 重启过，或结束太久结果已清除';
  const how = reply.timed_out ? '已到最长运行时间，命令已结束' : reply.stopped ? '已停止' : '执行结束';
  return how + (reply.timed_out || reply.exit_code < 0 ? '' : ' · 退出码 ' + reply.exit_code) + ' · 用时 ' + terminalDuration(reply.duration_ms);
}
function endTerminalRun(run, status) {
  run.finished = true;
  forgetTerminalRun(run);
  if (terminalState?.run !== run) return;
  terminalState.busy = false;
  if (status && !run.text && !run.tail && !document.getElementById('terminalOutput').textContent) document.getElementById('terminalOutput').textContent = '（无输出）';
  terminalStatus(status);
  updateTerminalButtons();
}
async function stopTerminal() {
  const run = terminalState?.run;
  if (!run || run.finished || run.stopping) return;
  run.stopping = true;
  updateTerminalButtons();
  terminalStatus('正在停止…');
  try { await api('POST', `/api/nodes/${encodeURIComponent(run.node)}/terminal/stop/${run.id}`); }
  catch (e) { toast('停止失败：' + e.message, true); }
  run.stopping = false; // pressed again, the Agent ends it at once
  if (terminalState?.run === run) updateTerminalButtons();
}

// A carriage return starts the line over, as progress displays do; colours and
// cursor movements are left out.
function terminalLine(line) {
  line = line.replace(/\x1b\[[0-9;?]*[ -\/]*[@-~]/g, '').replace(/\r+$/, '');
  return line.slice(line.lastIndexOf('\r') + 1);
}
function appendTerminalOutput(run, output, last) {
  if (!output && !last) return;
  const raw = run.tail + output, cut = raw.lastIndexOf('\n') + 1;
  let added = cut ? raw.slice(0, cut).split('\n').map(terminalLine).join('\n') : '';
  run.tail = raw.slice(cut);
  const restart = run.tail.replace(/\r+$/, '').lastIndexOf('\r');
  if (restart > 0) run.tail = run.tail.slice(restart);
  if (run.tail.length > 16384) { added += terminalLine(run.tail); run.tail = ''; }
  run.text += added;
  let whole = false;
  if (run.text.length > terminalShownLimit * 1.25) {
    const from = run.text.length - terminalShownLimit;
    run.text = '…（只显示最近的输出）…\n' + run.text.slice(run.text.indexOf('\n', from) + 1 || from);
    whole = true;
  }
  if (terminalState?.run === run) renderTerminalRun(run, whole ? null : added);
}
// The text nodes are extended in place, so that selected text stays selected.
function renderTerminalRun(run, added = null) {
  const box = document.getElementById('terminalOutput');
  const follow = box.scrollTop + box.clientHeight >= box.scrollHeight - 24;
  if (added === null || run.box?.parentNode !== box || run.line?.parentNode !== box) {
    run.box = document.createTextNode(run.text);
    run.line = document.createTextNode('');
    box.replaceChildren(run.box, run.line);
  } else if (added) run.box.appendData(added);
  const tail = terminalLine(run.tail);
  if (run.line.data !== tail) run.line.data = tail;
  if (follow || added === null) box.scrollTop = box.scrollHeight;
}
