// Run with node scripts/test-mcp-ui.js; BROWSER_BIN may select Chrome/Chromium.
// Exercises the home-page "MCP 接入" card with a mock API, without npm packages.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

// A small guide with each format the renderer knows, and markup that must stay text.
const guideMD = [
  '# 调用说明',
  '',
  '1. [连接方式](#1-连接方式)',
  '2. [仓库里的文件](../README.md#mcp) 和 [脚本](javascript:alert(1))',
  '',
  '## 1. 连接方式',
  '',
  '说明里有 <img src=x onerror="window.mcpInjected=1"> 和 **粗体** 和 `jarpilot_api`。',
  '',
  '| 接口 | 说明 |',
  '|---|:-:|',
  '| `start` \\| `stop` | 启停 <b>x</b> |',
  '',
  '```bash',
  'curl -s http://控制端IP:7700/mcp -d \'<img src=x onerror="window.mcpInjected=1">\'',
  '```',
  '',
  '- 第一项',
  '  续行',
  '- 第二项',
].join('\n');

const setup = `<script>
window.mcpGuideMD = ${JSON.stringify(guideMD).replace(/</g, '\\u003c')};
const role = parent.mcpTestScenario === 'manager' ? 'manager' : 'admin';
const token = (id, name, extra = {}) => ({ id, name, username: 'admin', read_only: false, hint: 'ab12', created_by: 'admin', created_at: '2026-11-27T03:00:00Z', expired: false, ...extra });
window.mcpTest = { calls: [], confirms: [], confirmAnswer: true,
  state: { enabled: false, lan_only: true, path: '/mcp', client_ip: '10.0.0.9', client_lan: true,
    accounts: [{ username: 'admin', role: 'admin' }, { username: 'ops1', role: 'operator' }],
    tokens: [token('t1', '旧令牌 <img src=x onerror="window.mcpInjected=1">', { last_used_at: '2026-11-27T04:00:00Z', last_ip: '10.0.0.7' })] } };
const response = (data, status = 200) => ({ ok: status < 400, status, text: async () => JSON.stringify(data) });
window.confirm = text => { mcpTest.confirms.push(text); return mcpTest.confirmAnswer; };
window.fetch = async (url, options = {}) => {
  const request = { url, method: options.method || 'GET', body: typeof options.body === 'string' && options.body ? JSON.parse(options.body) : undefined };
  mcpTest.calls.push(request);
  if (url === '/api/mcp' && request.method === 'GET') return response(mcpTest.state);
  if (url === '/api/mcp' && request.method === 'PUT') { Object.assign(mcpTest.state, request.body); return response(mcpTest.state); }
  if (url === '/api/mcp/tokens' && request.method === 'POST') {
    const item = token('t2', request.body.name, { username: request.body.username, read_only: request.body.read_only, hint: 'WXYZ' });
    mcpTest.state.tokens = [item, ...mcpTest.state.tokens];
    return response({ token: 'jpmcp_TESTTOKENWXYZ', item }, 201);
  }
  if (url.startsWith('/api/mcp/tokens/') && url.endsWith('/reset') && request.method === 'POST') {
    const id = url.slice('/api/mcp/tokens/'.length, -'/reset'.length);
    const target = mcpTest.state.tokens.find(t => t.id === id);
    if (!target) return response({ error: '令牌不存在' }, 404);
    if (target.expired) return response({ error: '该令牌已过期，请撤销后重新生成' }, 400);
    target.hint = 'R999';
    delete target.last_used_at;
    delete target.last_ip;
    return response({ token: 'jpmcp_RESETTOKENR999', item: { ...target } });
  }
  if (url.startsWith('/api/mcp/tokens/') && !url.endsWith('/reset') && request.method === 'PUT') {
    const id = url.slice('/api/mcp/tokens/'.length);
    const target = mcpTest.state.tokens.find(t => t.id === id);
    if (!target) return response({ error: '令牌不存在' }, 404);
    target.name = request.body.name.trim();
    return response({ item: { ...target } });
  }
  if (url.startsWith('/api/mcp/tokens/') && request.method === 'DELETE') {
    mcpTest.state.tokens = mcpTest.state.tokens.filter(t => '/api/mcp/tokens/' + t.id !== url);
    return response({ result: 'deleted' });
  }
  if (url === '/api/mcp/guide') { mcpTest.guideReads = (mcpTest.guideReads || 0) + 1; return response({ markdown: window.mcpGuideMD, version: '0.67.0', path: '/base/mcp' }); }
  if (url === '/api/me') return response({ role, username: role, csrf: 'csrf', all_nodes: 'true' });
  if (url === '/api/node-groups') return response({ groups: [] });
  if (url === '/api/nodes') return response([]);
  if (url === '/api/children') return response({ children: [], server_id: 'f'.repeat(32) });
  if (url.startsWith('/api/server/info')) return response({ version: '0.67.0', sysinfo: {}, upgrade: { supported: false } });
  if (url === '/api/dial') return response({ endpoints: [] });
  if (url.startsWith('/api/events')) return response({ events: [], pending: 0 });
  if (url.startsWith('/api/operations')) return response({ active: [
      { id: '1', username: 'admin', role: 'admin', method: 'POST', path: '/api/nodes/n1/services/app/restart', via: 'MCP · 运维助手', started_at: new Date().toISOString(), phase: '执行中' },
      { id: '2', username: 'admin', role: 'admin', method: 'POST', path: '/api/nodes/n1/services/app/stop', started_at: new Date().toISOString(), phase: '执行中' }],
    recent: [{ time: '2026-11-27 12:00:00', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'MCP', path: '/api/nodes', tool: '列出机器', via: 'MCP · 运维助手', status: 200 },
      { time: '2026-11-27 11:58:03', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'END', path: '/api/nodes/n1/terminal/r1', command_id: 'r1', status: 200, duration_ms: 3000, exit: { code: 0 } },
      { time: '2026-11-27 11:58:00', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/terminal/start', command_id: 'r1', status: 200 }] });
  if (url.startsWith('/api/audit')) return response({ entries: [
    ...(mcpTest.extraAudit || []),
    { time: '2026-11-27 12:00:02', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'MCP', path: '/api/nodes/n1/services', tool: '列出机器上的服务', via: 'MCP · 运维助手 <b>x</b>', status: 200 },
    { time: '2026-11-27 12:00:01', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/services/app/restart', via: 'MCP · 运维助手', status: 200 },
    { time: '2026-11-27 12:00:00', username: 'admin', role: 'admin', ip: '10.0.0.8', method: 'POST', path: '/api/nodes/n1/services/app/stop', status: 200 },
    // A terminal command and its end; the Server sends commands and bodies to the super administrator only.
    { time: '2026-11-27 11:59:58', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'END', path: '/api/nodes/n1/terminal/abc', command_id: 'abc', status: 200, duration_ms: 1500, via: 'MCP · 运维助手', exit: { code: 2 },
      ...(role === 'admin' ? { command: 'systemctl status app <img src=x onerror="window.mcpInjected=1">' } : {}) },
    { time: '2026-11-27 11:59:57', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/terminal/start', command_id: 'abc', status: 200, via: 'MCP · 运维助手',
      ...(role === 'admin' ? { command: 'systemctl status app <img src=x onerror="window.mcpInjected=1">', request: { timeout_seconds: 60 } } : {}) },
    // Still running: no end yet.
    { time: '2026-11-27 11:59:50', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/terminal/start', command_id: 'run1', status: 200, ...(role === 'admin' ? { command: 'sleep 600' } : {}) },
    // Recorded before starts carried the command id.
    { time: '2026-11-27 11:59:41', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'END', path: '/api/nodes/n1/terminal/xyz', status: 200, duration_ms: 20, exit: { code: 0 }, ...(role === 'admin' ? { command: 'uptime' } : {}) },
    { time: '2026-11-27 11:59:40', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/terminal/start', status: 200, ...(role === 'admin' ? { command: 'uptime' } : {}) },
    // Database queries: the SQL and how it went, on one entry.
    { time: '2026-11-27 11:59:30', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/db/main/query', status: 200, duration_ms: 40,
      ...(role === 'admin' ? { command: 'SELECT * FROM orders <img src=x onerror="window.queryInjected=1">', result: '返回 2 行', request: { expected: 'r1' } } : {}) },
    { time: '2026-11-27 11:59:20', username: 'admin', role: 'admin', ip: '10.0.0.7', method: 'POST', path: '/api/nodes/n1/db/main/query', status: 502,
      ...(role === 'admin' ? { command: 'DELETE FROM boom', result: "失败：Table 'app.boom' doesn't exist" } : {}) }] });
  throw new Error('Unexpected API: ' + url);
};
localStorage.clear(); sessionStorage.clear();
</script>`;

const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
  const el = id => document.getElementById(id);
  const until = async (check, message) => { for (let i = 0; i < 300; i++) { if (check()) return; await sleep(10); } throw new Error(message); };
  await until(() => typeof myRole === 'string' && myRole, 'identity never loaded');
  await refresh(); await sleep(0);
  const reads = () => mcpTest.calls.filter(call => call.url === '/api/mcp' && call.method === 'GET').length;
  if (role !== 'admin') {
    await sleep(50);
    assert(!el('mcpCard') && reads() === 0, 'a manager sees MCP or reads its settings');
    auditOpen = true; await renderAudit(); await sleep(0);
    const managerHeaders = [...el('auditWrap').querySelectorAll('thead th')].map(th => th.textContent);
    assert(!managerHeaders.includes('详情') && !el('auditTbody').querySelector('.audit-command') && !el('auditTbody').textContent.includes('终端命令结束')
      && el('auditTbody').textContent.includes('退出码 2') && el('auditTbody').textContent.includes('已开始') && el('auditTbody').querySelectorAll('tr').length === 8 && !el('auditTbody').textContent.includes('返回 2 行'), 'a manager sees details or commands, or unmerged commands');
    applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
    parent.document.documentElement.setAttribute('data-mcp-test', 'PASS');
    return;
  }
  await until(() => el('mcpCard') && el('mcpCount').textContent.includes('1 个令牌'), 'MCP card never loaded');
  assert(el('mcpCount').textContent.includes('未开启'), 'state wrong: ' + el('mcpCount').textContent);
  // MCP is a tile of the Server card on the home page; the tile opens it in a drawer.
  await until(() => el('svMcpTile') && el('svMcpTile').textContent.includes('未开启') && el('svMcpTile').textContent.includes('1 个令牌'), 'MCP tile missing or wrong: ' + (el('svMcpTile') && el('svMcpTile').textContent));
  assert(!el('main').contains(el('mcpCard')), 'MCP card still on the home page');
  el('svMcpTile').click(); await sleep(0);
  assert(el('mcpDrawer').classList.contains('open') && el('mcpDrawer').contains(el('mcpCard')) && !el('mcpBody').hidden, 'tile did not open the MCP drawer');
  // The guide opens from the card title, with MCP off and no token issued; it carries
  // this server's address into the examples and keeps markup as text.
  el('mcpGuideBtn').click();
  await until(() => el('mcpGuideBody').querySelector('.md-doc'), 'guide never rendered');
  const guide = el('mcpGuideBody');
  assert(el('mcpGuideDialog').open && mcpTest.guideReads === 1 && !el('mcpBody').hidden, 'guide dialog not open, not read, or the card toggled');
  assert(guide.querySelector('h2[id="mcpg-1-连接方式"]') && guide.querySelector('a[data-anchor="1-连接方式"]'), 'heading anchor or table of contents link missing: ' + guide.innerHTML.slice(0, 400));
  assert(!window.mcpInjected && !guide.querySelector('img') && guide.textContent.includes('<img src=x'), 'guide text became markup');
  assert([...guide.querySelectorAll('b')].map(b => b.textContent).join() === '粗体', 'bold wrong or cell markup rendered');
  assert(![...guide.querySelectorAll('a')].some(a => /仓库|脚本/.test(a.textContent)) && guide.textContent.includes('仓库里的文件') && guide.textContent.includes('脚本'), 'file or script links stayed links');
  const cells = [...guide.querySelectorAll('tbody td')];
  assert(cells.length === 2 && cells[0].textContent === 'start | stop' && guide.querySelectorAll('th')[1].style.textAlign === 'center', 'table cells or alignment wrong: ' + cells.map(c => c.textContent));
  const code = guide.querySelector('.md-code pre').textContent;
  assert(code.includes(location.origin + '/base/mcp') && !code.includes('控制端IP') && guide.querySelector('.md-endpoint').textContent.includes(location.origin + '/base/mcp'), 'examples not given this address: ' + code);
  const items = [...guide.querySelectorAll('ul li')].map(li => li.textContent);
  assert(items.length === 2 && items[0] === '第一项 续行', 'list wrong: ' + items);
  closeMCPGuide();
  assert(!el('mcpGuideDialog').open, 'guide does not close');
  await openMCPGuide(); closeMCPGuide();
  assert(mcpTest.guideReads === 1, 'guide read again on every open');

  assert(!window.mcpInjected && !el('mcpRows').querySelector('img') && el('mcpRows').textContent.includes('旧令牌 <img'), 'token name became markup');
  assert(el('mcpRows').textContent.includes('10.0.0.7') && el('mcpRows').textContent.includes('…ab12'), 'last use or hint missing');
  assert(el('mcpURL').textContent.endsWith('/mcp'), 'endpoint missing: ' + el('mcpURL').textContent);
  // Refreshing the home page does not re-read the settings every time.
  const before = reads(); await refresh(); await refresh(); await sleep(0);
  assert(reads() === before, 'settings re-read on every refresh');

  // Turning MCP on asks first; cancelling leaves it off.
  mcpTest.confirmAnswer = false;
  el('mcpEnabled').checked = true; await saveMCPSettings();
  assert(!el('mcpEnabled').checked && !mcpTest.calls.some(call => call.method === 'PUT'), 'cancelled enable still sent');
  mcpTest.confirmAnswer = true;
  el('mcpEnabled').checked = true; await saveMCPSettings();
  const put = mcpTest.calls.find(call => call.method === 'PUT');
  assert(put && put.body.enabled === true && put.body.lan_only === true && mcpTest.confirms.at(-1).includes('停止服务'), 'enable not confirmed or sent');
  assert(el('mcpCount').textContent.includes('已开启'), 'state not updated');
  mcpTest.confirmAnswer = false;
  el('mcpLAN').checked = false; await saveMCPSettings();
  assert(el('mcpLAN').checked && mcpTest.calls.filter(call => call.method === 'PUT').length === 1, 'cancelled LAN change still sent');
  mcpTest.confirmAnswer = true;

  // A token needs a name; it is issued for the chosen account and shown once.
  await createMCPToken();
  assert(el('mcpFormNote').textContent.includes('名称') && !mcpTest.calls.some(call => call.url === '/api/mcp/tokens'), 'nameless token sent');
  el('mcpName').value = '张三的 Claude Code'; el('mcpUser').value = 'ops1'; el('mcpScope').value = 'ro'; el('mcpExpire').value = '30';
  await createMCPToken(); await sleep(0);
  const created = mcpTest.calls.find(call => call.url === '/api/mcp/tokens');
  assert(created && created.body.username === 'ops1' && created.body.read_only === true && created.body.expires_days === 30 && created.body.name === '张三的 Claude Code', 'token request wrong: ' + JSON.stringify(created && created.body));
  await until(() => el('mcpToken'), 'issued token not shown');
  const issued = el('mcpIssued').textContent;
  assert(el('mcpToken').textContent === 'jpmcp_TESTTOKENWXYZ' && issued.includes('只显示这一次') && issued.includes('重置密钥') && issued.includes('只读'), 'issued panel incomplete');
  assert(el('mcpCfg0').textContent.startsWith('claude mcp add --transport http jarpilot ') && el('mcpCfg0').textContent.includes('Authorization: Bearer jpmcp_TESTTOKENWXYZ'), 'Claude Code command wrong: ' + el('mcpCfg0').textContent);
  const json = JSON.parse(el('mcpCfg1').textContent);
  assert(json.mcpServers.jarpilot.type === 'http' && json.mcpServers.jarpilot.url.endsWith('/mcp') && json.mcpServers.jarpilot.headers.Authorization === 'Bearer jpmcp_TESTTOKENWXYZ', 'JSON config wrong');
  assert(el('mcpCfg2').textContent.includes('-F "file=@app.jar"'), 'curl example missing');
  assert(el('mcpName').value === '' && el('mcpRows').textContent.includes('张三的 Claude Code'), 'form not reset or list not reloaded');
  // The token stays visible across refreshes until closed, then is gone.
  await refresh(); await sleep(0);
  assert(el('mcpToken'), 'issued token vanished on refresh');
  [...el('mcpIssued').querySelectorAll('button')].find(button => button.textContent.includes('我已保存')).click(); await sleep(0);
  assert(!el('mcpToken') && !el('mcpCard').textContent.includes('jpmcp_TESTTOKENWXYZ'), 'token still on the page after closing');

  // Operations and the operation record mark what came through MCP.
  await loadOperations(true); await sleep(0);
  const activeRows = [...el('operationWrap').querySelectorAll('tr')].filter(row => row.textContent.includes('服务'));
  assert(el('operationWrap').querySelectorAll('.tag.mcp').length === 2, 'operations lack MCP tags: ' + el('operationWrap').innerHTML.slice(0, 300));
  assert(activeRows.some(row => row.textContent.includes('重启服务') && row.querySelector('.tag.mcp')) && activeRows.some(row => row.textContent.includes('停止服务') && !row.querySelector('.tag.mcp')), 'MCP tag on the wrong task');
  assert(el('operationWrap').textContent.includes('列出机器（/api/nodes）'), 'MCP read not labelled: ' + el('operationWrap').textContent);
  const recentCommands = [...el('operationWrap').querySelectorAll('tr')].filter(row => row.textContent.includes('终端命令'));
  assert(recentCommands.length === 1 && recentCommands[0].textContent.includes('执行终端命令') && recentCommands[0].textContent.includes('退出码 0 · 3.0 秒'), 'recent command not one row: ' + recentCommands.map(r => r.textContent));
  auditOpen = true; await renderAudit(); await sleep(0);
  const auditRows = () => [...el('auditTbody').querySelectorAll('tr')];
  assert(auditRows().length === 8 && el('auditTbody').querySelectorAll('.tag.mcp').length === 3, 'audit lacks MCP tags or commands not merged');
  assert(auditRows()[0].textContent.includes('列出机器上的服务（services）') && !el('auditTbody').querySelector('b'), 'MCP audit row wrong or not literal: ' + auditRows()[0].innerHTML);
  el('auditFilter').value = 'mcp'; auditFilterChanged();
  assert(auditRows().length === 3 && auditRows().every(row => row.querySelector('.tag.mcp')), 'filtering by MCP failed');
  el('auditFilter').value = ''; auditFilterChanged();

  // Commands and their end, with a detail view for the super administrator.
  const headers = [...el('auditWrap').querySelectorAll('thead th')].map(th => th.textContent);
  assert(headers.includes('详情') && auditRows().every(row => [...row.querySelectorAll('button')].some(b => b.textContent === '详情')), 'detail column missing: ' + headers);
  // A command's start and end show as one row, with how it ended.
  assert(!el('auditTbody').textContent.includes('终端命令结束'), 'end records shown as their own rows');
  const commandRow = auditRows()[3], runningRow = auditRows()[4], earlierRow = auditRows()[5];
  assert(commandRow.textContent.includes('[n1] 执行终端命令') && commandRow.querySelector('.tag.FAIL').textContent === '退出码 2' && commandRow.textContent.includes('1.5 秒')
    && commandRow.textContent.includes('11:59:57') && commandRow.querySelector('.audit-command').textContent.startsWith('$ systemctl status app <img'), 'merged command row wrong: ' + commandRow.textContent);
  assert(runningRow.textContent.includes('sleep 600') && runningRow.querySelector('.tag').textContent === '已开始' && runningRow.querySelector('.tag').title.includes('仍在运行'), 'running command wrong: ' + runningRow.textContent);
  assert(earlierRow.textContent.includes('$ uptime') && earlierRow.querySelector('.tag.ok').textContent === '退出码 0', 'record without a command id not merged: ' + earlierRow.textContent);
  // A database query shows its SQL and how it went on its row.
  const queryRow = auditRows()[6], failedRow = auditRows()[7];
  assert(queryRow.textContent.includes('[n1] 执行数据库命令（main）') && queryRow.querySelector('.audit-command').textContent.startsWith('> SELECT * FROM orders <img')
    && queryRow.querySelector('.tag.ok').textContent === '返回 2 行', 'query row wrong: ' + queryRow.textContent);
  assert(failedRow.querySelector('.tag.FAIL').textContent === 'HTTP 502' && failedRow.textContent.includes("Table 'app.boom' doesn't exist"), 'failed query row wrong: ' + failedRow.textContent);
  el('auditFilter').value = 'from orders'; auditFilterChanged();
  assert(auditRows().length === 1, 'filtering by SQL failed');
  el('auditFilter').value = '返回 2 行'; auditFilterChanged();
  assert(auditRows().length === 1, 'filtering by result failed');
  [...auditRows()[0].querySelectorAll('button')].find(b => b.textContent === '详情').click(); await sleep(0);
  assert(el('auditDetailBody').textContent.includes('SQL / Redis 命令') && el('auditDetailBody').textContent.includes('执行结果返回 2 行') && !el('auditDetailBody').querySelector('img') && !window.queryInjected, 'query detail wrong: ' + el('auditDetailBody').textContent);
  // Copying works over plain HTTP, where there is no clipboard API: the field to copy from goes into the open dialog.
  Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true });
  const execCommand = document.execCommand;
  let copied = null;
  document.execCommand = command => { const field = document.activeElement; copied = { command, text: field && field.value, inDialog: !!(field && field.closest('dialog[open]')) }; return true; };
  [...el('auditDetailBody').querySelectorAll('button')].find(b => b.textContent.includes('复制')).click(); await sleep(0);
  document.execCommand = execCommand;
  assert(copied && copied.command === 'copy' && copied.text === 'SELECT * FROM orders <img src=x onerror="window.queryInjected=1">' && copied.inDialog && el('toast').textContent === '已复制'
    && !el('auditDetailDialog').querySelector('textarea'), 'copy over plain HTTP failed: ' + JSON.stringify(copied) + ' ' + el('toast').textContent);
  closeAuditDetail();
  el('auditFilter').value = ''; auditFilterChanged();
  assert(!window.mcpInjected && !el('auditTbody').querySelector('img'), 'command became markup');
  el('auditFilter').value = 'systemctl'; auditFilterChanged();
  assert(auditRows().length === 1, 'filtering by command failed');
  el('auditFilter').value = 'timeout_seconds'; auditFilterChanged();
  assert(auditRows().length === 1, 'filtering by request failed');
  [...auditRows()[0].querySelectorAll('button')].find(b => b.textContent === '详情').click(); await sleep(0);
  const detail = el('auditDetailBody');
  assert(el('auditDetailDialog').open && el('auditDetailCommand').textContent === 'systemctl status app <img src=x onerror="window.mcpInjected=1">' && detail.textContent.includes('"timeout_seconds": 60')
    && detail.textContent.includes('MCP · 运维助手') && detail.textContent.includes('POST /api/nodes/n1/terminal/start') && !detail.querySelector('img')
    && detail.textContent.includes('结束时间2026-11-27 11:59:58') && detail.textContent.includes('结果退出码 2') && detail.textContent.includes('耗时1.5 秒'), 'detail wrong: ' + detail.textContent);
  closeAuditDetail();
  assert(!el('auditDetailDialog').open, 'detail does not close');
  el('auditFilter').value = ''; auditFilterChanged();

  // Inline rename: Escape cancels without closing #mcpDrawer, empty check, draft survives refresh, XSS stays literal.
  const rowOf = id => el('mcpRows').querySelector('tr[data-id="' + id + '"]');
  const btnOf = (id, label) => [...rowOf(id).querySelectorAll('button')].find(b => b.textContent === label);
  btnOf('t1', '改名').click(); await sleep(0);
  let renameInput = rowOf('t1').querySelector('.mcp-rename-input');
  assert(renameInput && document.activeElement === renameInput && renameInput.value.includes('<img src=x'), 'inline rename did not prefill and focus');
  renameInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })); await sleep(0);
  assert(!el('mcpRows').querySelector('.mcp-rename-input') && el('mcpDrawer').classList.contains('open'), 'Escape did not cancel inline rename or unexpectedly closed #mcpDrawer');

  btnOf('t1', '改名').click(); await sleep(0);
  renameInput = rowOf('t1').querySelector('.mcp-rename-input');
  // Unchanged name exits without sending PUT.
  btnOf('t1', '保存').click(); await sleep(0);
  assert(!el('mcpRows').querySelector('.mcp-rename-input') && !mcpTest.calls.some(c => c.url === '/api/mcp/tokens/t1' && c.method === 'PUT'), 'unchanged rename should not send PUT');

  btnOf('t1', '改名').click(); await sleep(0);
  renameInput = rowOf('t1').querySelector('.mcp-rename-input');
  renameInput.value = '   ';
  btnOf('t1', '保存').click(); await sleep(0);
  assert(rowOf('t1').querySelector('.mcp-rename-note').textContent.includes('不能为空') && !mcpTest.calls.some(c => c.url === '/api/mcp/tokens/t1' && c.method === 'PUT'), 'empty rename validation failed');

  // Typing clears error and survives periodic reload (even when sibling rows change, including an expired token).
  renameInput.value = '草稿名称 <img src=x onerror="window.mcpInjected=1">';
  renameInput.dispatchEvent(new Event('input', { bubbles: true }));
  renameInput.focus();
  renameInput.setSelectionRange(1, 3);
  mcpTest.state.tokens.push(token('t_exp', '已过期令牌', { expires_at: '2026-11-01T00:00:00Z', expired: true, hint: '0000' }));
  await reloadMCP(); await sleep(0);
  assert(document.activeElement === renameInput && renameInput.value.startsWith('草稿名称 <img') && renameInput.selectionStart === 1 && renameInput.selectionEnd === 3, 'periodic refresh destroyed inline rename input or focus');
  const expResetBtn = btnOf('t_exp', '重置密钥');
  assert(expResetBtn && expResetBtn.disabled && expResetBtn.title.includes('已过期'), 'expired token reset button is not disabled');

  renameInput.value = '新运维令牌 <img src=x onerror="window.mcpInjected=1">';
  renameInput.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
  await until(() => !el('mcpRows').querySelector('.mcp-rename-input'), 'rename did not finish');
  const renameCall = mcpTest.calls.find(c => c.url === '/api/mcp/tokens/t1' && c.method === 'PUT');
  assert(renameCall && renameCall.body.name === '新运维令牌 <img src=x onerror="window.mcpInjected=1">', 'PUT rename call wrong: ' + JSON.stringify(renameCall));
  assert(!window.mcpInjected && !el('mcpRows').querySelector('img') && rowOf('t1').textContent.includes('新运维令牌 <img'), 'renamed token missing or became markup');

  // Reset secret: cancel confirm sends nothing; confirming displays one-time rotated banner, updates hint & clears last_used_at.
  mcpTest.confirmAnswer = false;
  btnOf('t1', '重置密钥').click(); await sleep(0);
  assert(mcpTest.confirms.at(-1).includes('新运维令牌') && mcpTest.confirms.at(-1).includes('原密钥') && !mcpTest.calls.some(c => c.url === '/api/mcp/tokens/t1/reset'), 'cancelled reset still sent');
  mcpTest.confirmAnswer = true;
  btnOf('t1', '重置密钥').click();
  await until(() => el('mcpToken') && el('mcpToken').textContent === 'jpmcp_RESETTOKENR999', 'reset secret banner not shown');
  assert(el('mcpIssued').textContent.includes('密钥已重置') && el('mcpCfg0').textContent.includes('Bearer jpmcp_RESETTOKENR999') && JSON.parse(el('mcpCfg1').textContent).mcpServers.jarpilot.headers.Authorization === 'Bearer jpmcp_RESETTOKENR999', 'reset banner or configs wrong');
  assert(rowOf('t1').textContent.includes('…R999') && rowOf('t1').textContent.includes('未使用') && !rowOf('t1').textContent.includes('10.0.0.7'), 'reset did not update hint or clear last_used_at');
  // Renaming while #mcpIssued is open updates the banner's token name without losing the displayed secret.
  btnOf('t1', '改名').click(); await sleep(0);
  rowOf('t1').querySelector('.mcp-rename-input').value = '轮换后令牌';
  btnOf('t1', '保存').click();
  await until(() => !el('mcpRows').querySelector('.mcp-rename-input'), 'second rename did not finish');
  assert(el('mcpIssued').textContent.includes('令牌「轮换后令牌」密钥已重置') && el('mcpToken').textContent === 'jpmcp_RESETTOKENR999', 'renaming did not sync open #mcpIssued banner');

  // Audit labels for rename and reset.
  mcpTest.extraAudit = [
    { time: '2026-11-27 12:05:01', username: 'admin', role: 'admin', ip: '10.0.0.8', method: 'POST', path: '/api/mcp/tokens/t1/reset', status: 200, result: '新运维令牌（账号 admin，新尾号 …R999）' },
    { time: '2026-11-27 12:05:00', username: 'admin', role: 'admin', ip: '10.0.0.8', method: 'PUT', path: '/api/mcp/tokens/t1', status: 200, result: '旧令牌 -> 新运维令牌（账号 admin）' },
  ];
  await renderAudit(); await sleep(0);
  assert(auditRows()[0].textContent.includes('重置 MCP 令牌密钥') && auditRows()[0].textContent.includes('…R999'), 'audit label for reset missing: ' + auditRows()[0].textContent);
  assert(auditRows()[1].textContent.includes('修改 MCP 令牌名称') && auditRows()[1].textContent.includes('旧令牌 -> 新运维令牌'), 'audit label for rename missing: ' + auditRows()[1].textContent);

  // Revoking asks and deletes.
  await revokeMCPToken('t1'); await sleep(0);
  assert(mcpTest.confirms.at(-1).includes('撤销令牌') && mcpTest.calls.some(call => call.method === 'DELETE' && call.url === '/api/mcp/tokens/t1'), 'revoke not confirmed or sent');
  await until(() => !el('mcpRows').textContent.includes('轮换后令牌') && !el('mcpToken'), 'revoked token still listed or issued banner still open');

  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (siTimer) clearInterval(siTimer);
  parent.document.documentElement.setAttribute('data-mcp-test', 'PASS');
})().catch(error => { parent.document.documentElement.setAttribute('data-mcp-test', 'FAIL'); const out = parent.document.createElement('pre'); out.id = 'mcp-test-error'; out.textContent = error.stack; parent.document.body.appendChild(out); });
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-mcp-ui-'));
async function runBrowser(page, scenario) {
  return new Promise((resolve, reject) => {
    const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1366,900', '--user-data-dir=' + path.join(temp, 'profile-' + scenario), '--dump-dom', '--virtual-time-budget=18000', 'file://' + page + '?scenario=' + scenario], { detached: process.platform !== 'win32' });
    let stdout = '', stderr = '', done = false;
    const finish = error => {
      if (done) return; done = true; clearTimeout(timer);
      const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
      const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
      const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
      child.once('close', complete); kill('SIGTERM');
    };
    const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 35000);
    child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
    child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
    child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
  });
}
(async () => {
  try {
    const page = path.join(temp, 'test.html'), inner = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
    fs.writeFileSync(page, '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="display:block;border:0;width:1366px;height:900px"></iframe><script>window.mcpTestScenario=new URLSearchParams(location.search).get("scenario");document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>');
    for (const scenario of ['admin', 'manager']) {
      const result = await runBrowser(page, scenario);
      if (!result.stdout.includes('data-mcp-test="PASS"')) { const failure = result.stdout.match(/<pre id="mcp-test-error">([\s\S]*?)<\/pre>/); throw new Error(scenario + ': ' + (failure ? failure[1] : result.stderr || 'Tests did not finish')); }
    }
    console.log('PASS: MCP card only for the super administrator, as a tile of the Server card that opens a drawer; enabling and leaving the LAN limit ask first and can be cancelled; token form needs a name and sends account, scope and expiry; the issued token and its Claude Code/JSON/curl configurations show once and close; the guide opens from the card title without a token and renders with this server address in the examples, working anchors, tables and lists, and markup kept as text; revoking asks and deletes; token names stay literal; commands with their end and SQL with its result as one row, the detail view for the super administrator only, and copying over plain HTTP; MCP tasks, reads and records carry an MCP tag and can be filtered; managers neither see the card nor read MCP settings.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
