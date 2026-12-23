// ---- 操作任务与操作记录 ----
let operationState = { active: [], recent: [], upgrade: { state: 'idle' } };
let operationReadBusy = false, operationReadAt = 0;
// 暂停 / 继续请求还没有返回的任务：按钮禁用，连点只发一次请求。
const operationPauseBusy = new Set();

function activeOperationCount() {
  const upgrade = operationState.upgrade || {};
  return (operationState.active || []).length + (['preparing', 'restarting', 'rolling_back'].includes(upgrade.state) ? 1 : 0);
}

function renderOperationTasks() {
  const wrap = document.getElementById('operationWrap'), count = document.getElementById('operationCount');
  if (!wrap || !count || !canReadOperations()) return;
  const active = operationState.active || [], upgrade = operationState.upgrade || {};
  count.textContent = `进行中 ${activeOperationCount()} 项`;
  const rows = active.map(task => {
    const upload = task.upload_total > 0 ? ` · 上传 ${Math.min(100, Math.floor((task.upload_bytes || 0) / task.upload_total * 100))}%（${fmtSize(task.upload_bytes || 0)} / ${fmtSize(task.upload_total)}）`
      : task.upload_bytes > 0 ? ` · 已接收 ${fmtSize(task.upload_bytes)}` : '';
    const step = task.total > 0 ? ` · 已完成 ${task.current || 0}/${task.total} 台` : '';
    const transfer = task.transfer_total > 0 ? ` · ${task.transfer_node || '目标机器'} 分发 ${Math.floor((task.transfer_bytes || 0) / task.transfer_total * 100)}%（${fmtSize(task.transfer_bytes || 0)} / ${fmtSize(task.transfer_total)}）` : '';
    const concurrency = task.transfer_total > 0 ? task.transfer_workers
      ? `${task.transfer_workers} 路${task.transfer_workers_estimated ? '（估算）' : ''}` : '待上报' : '—';
    const percent = task.transfer_total > 0 ? Math.min(99, Math.floor(((task.current || 0) + (task.transfer_bytes || 0) / task.transfer_total) / Math.max(1, task.total || 1) * 100))
      : task.total > 0 && task.phase !== '接收上传文件' ? Math.min(99, Math.floor((task.current || 0) / task.total * 100)) : null;
    const bar = percent == null ? '' : `<div><progress value="${percent}" max="100" aria-label="分发总进度 ${percent}%" style="width:150px;max-width:100%;height:9px"></progress> ${percent}%</div>`;
    const elapsed = Math.max(0, Math.floor((Date.now() - Date.parse(task.started_at)) / 1000));
    const pause = !task.cancel_requested && task.pausable
      ? `<button class="btn-sm" onclick="pauseOperation(${jsArg(task.id)}, ${!task.paused})"${operationPauseBusy.has(task.id) ? ' disabled' : ''}>${task.paused ? '继续分发' : '暂停分发'}</button> ` : '';
    const cancel = task.cancel_requested ? '<span class="d-note">终止已请求</span>' : task.cancellable
      ? `<button class="btn-sm btn-danger" onclick="cancelOperation(${jsArg(task.id)})">终止操作</button>`
      : '<span class="d-note" title="当前步骤已下发，无法安全终止">不可终止</span>';
    return `<tr><td>${esc(task.username || task.role)}${mcpViaTag(task.via)}</td><td>${esc(auditLabel(task))}</td><td>${esc(task.phase || '执行中')}${esc(step + upload + transfer)}${task.paused ? ' · 已暂停' : ''}${task.cancel_requested ? ' · 等待当前节点结束' : ''}${bar}</td><td>${esc(concurrency)}</td><td>${elapsed} 秒</td><td>${pause}${cancel}</td></tr>`;
  });
  if (upgrade.id && ['preparing', 'restarting', 'rolling_back'].includes(upgrade.state)) {
    const labels = { preparing: '准备重启', restarting: '正在重启', rolling_back: '正在回滚', succeeded: '已完成', failed: '失败', rolled_back: '已回滚', unknown: '状态未知' };
    rows.push(`<tr><td>${esc(upgrade.username || '管理员')}</td><td>控制端升级</td><td>${esc(labels[upgrade.state] || upgrade.state)} · ${esc(upgrade.message || '')}</td><td>—</td><td>—</td><td>不可终止</td></tr>`);
  }
  const recent = auditMerge(operationState.recent || []).slice(0, 10).map(entry =>
    `<tr><td>${esc(entry.time)}</td><td>${esc(entry.username || entry.role)}${mcpViaTag(entry.via)}</td><td>${esc(auditLabel(entry))}</td><td>${esc(auditResultText(entry))}</td></tr>`).join('');
  const completedUpgrade = upgrade.id && !['idle', 'preparing', 'restarting', 'rolling_back'].includes(upgrade.state)
    ? `<tr><td>${esc(upgrade.updated_at ? new Date(upgrade.updated_at).toLocaleString() : '')}</td><td>${esc(upgrade.username || '管理员')}</td><td>控制端升级</td><td>${esc(upgrade.state)} · ${esc(upgrade.message || '')}</td></tr>` : '';
  wrap.innerHTML = `<div style="font-weight:600;margin:5px 0">进行中</div>` +
    (rows.length ? `<div class="table-scroll"><table><thead><tr><th>账号</th><th>操作</th><th>进度</th><th>当前并发</th><th>已运行</th><th>管理</th></tr></thead><tbody>${rows.join('')}</tbody></table></div>` : '<div class="d-note">当前没有进行中的用户操作</div>') +
    `<div style="font-weight:600;margin:12px 0 5px">最近完成</div>` +
    (recent || completedUpgrade ? `<div class="table-scroll operation-recent-scroll"><table><thead><tr><th>时间</th><th>账号</th><th>操作</th><th>结果</th></tr></thead><tbody>${completedUpgrade}${recent}</tbody></table></div><div class="d-note">更早的记录点上方“控制端信息”里的“操作记录”卡片查看。</div>` : '<div class="d-note">暂无已完成操作</div>');
  renderServerUpgrade();
}

async function cancelOperation(id) {
  if (!confirm('确定终止该操作？正在执行的单台 Agent 步骤会等待返回，然后停止后续步骤。')) return;
  try {
    await api('POST', `/api/operations/${encodeURIComponent(id)}/cancel`);
    toast('已请求终止操作');
    await loadOperations(true);
  } catch (e) { toast(e.message, true); await loadOperations(true); }
}

// 暂停 / 继续向目标机器或下级控制端分发文件；已传到的部分保留。
async function pauseOperation(id, paused) {
  if (operationPauseBusy.has(id)) return;
  operationPauseBusy.add(id);
  renderOperationTasks();
  try {
    await api('POST', `/api/operations/${encodeURIComponent(id)}/pause`, { paused: !!paused });
    toast(paused ? '已暂停分发' : '已继续分发');
  } catch (e) { toast(e.message, true); }
  finally {
    operationPauseBusy.delete(id);
    await loadOperations(true);
  }
}

async function loadOperations(force = false, periodic = false) {
  if (!canReadOperations() || !document.getElementById('operationWrap') || operationReadBusy || (!force && Date.now() - operationReadAt < 2500)) return operationState;
  operationReadBusy = true;
  try {
    operationState = await api('GET', '/api/operations');
    operationReadAt = Date.now();
    if (!(periodic && selectingIn(document.getElementById('operationWrap')))) renderOperationTasks();
    refreshHomeTiles();
  } catch (e) {
    const wrap = document.getElementById('operationWrap');
    if (wrap) wrap.innerHTML = '<div class="d-note" style="color:var(--bad)">读取操作任务失败：' + esc(e.message) + '</div>';
  } finally { operationReadBusy = false; }
  return operationState;
}

setInterval(() => { if (!selId && canReadOperations() && !selectingIn(document.getElementById('operationWrap'))) loadOperations(true, true); }, 3000);

// ---- 操作记录（审计，管理身份可见），在“操作记录”抽屉里 ----
// Set once the drawer has been opened: the home page then rereads it on refresh.
let auditOpen = false;

function nodeNameOf(id) {
  const n = nodes.find(x => x.id === id);
  return n ? (n.label || n.name) : (id || '').slice(0, 6);
}

// MCP 来源标签：AI 助手经 MCP 令牌做的操作。
function mcpViaTag(via) {
  return via ? ` <span class="tag mcp" title="经 MCP 令牌由 AI 助手执行">${esc(via)}</span>` : '';
}

function decodeAuditPart(s) {
  try { return decodeURIComponent(s); } catch (e) { return s; }
}

function auditLabel(e) {
  const p = e.path, m = e.method;
  if (m === 'MCP') {
    // 只读或被拒绝的 MCP 工具调用，每次调用一条；机器已在前缀里，括号里只写其余路径。
    const node = p.match(/^\/api\/nodes\/([^/]+)\/?(.*)$/);
    if (node) return `[${nodeNameOf(decodeAuditPart(node[1]))}] ${e.tool || 'MCP 调用'}${node[2] ? `（${node[2]}）` : ''}`;
    return `${e.tool || 'MCP 调用'}（${p}）`;
  }
  if (p === '/api/mcp' && m === 'PUT') return '修改 MCP 接入设置';
  if (p === '/api/server/transfer-limit' && m === 'PUT') return '修改传输限速';
  if (p === '/api/mcp/tokens' && m === 'POST') return '生成 MCP 令牌';
  if (/^\/api\/mcp\/tokens\/[^/]+$/.test(p) && m === 'PUT') return '修改 MCP 令牌名称';
  if (/^\/api\/mcp\/tokens\/[^/]+\/reset$/.test(p) && m === 'POST') return '重置 MCP 令牌密钥';
  if (p.startsWith('/api/mcp/tokens/') && m === 'DELETE') return '撤销 MCP 令牌';
  if (p === '/api/users' && m === 'POST') return '创建账号';
  if (p === '/api/users/password' && m === 'POST') return '修改本人密码';
  const nodeAccess = p.match(/^\/api\/users\/([^/]+)\/nodes$/);
  if (nodeAccess && m === 'PUT') return `修改账号机器权限 ${decodeAuditPart(nodeAccess[1])}`;
  const roleChange = p.match(/^\/api\/users\/([^/]+)\/role$/);
  if (roleChange && m === 'POST') return `修改账号角色 ${decodeAuditPart(roleChange[1])}`;
  const passwordReset = p.match(/^\/api\/users\/([^/]+)\/reset$/);
  if (passwordReset && m === 'POST') return `重置账号密码 ${decodeAuditPart(passwordReset[1])}`;
  const userDelete = p.match(/^\/api\/users\/([^/]+)$/);
  if (userDelete && m === 'DELETE' && p !== '/api/users/password') return `删除账号 ${decodeAuditPart(userDelete[1])}`;
  if (p === '/api/roles' && m === 'POST') return '创建角色';
  const roleEdit = p.match(/^\/api\/roles\/([^/]+)$/);
  if (roleEdit && m === 'PUT') return `修改角色权限 ${decodeAuditPart(roleEdit[1])}`;
  if (roleEdit && m === 'DELETE') return `删除角色 ${decodeAuditPart(roleEdit[1])}`;
  const childAction = { '/api/children': '添加或修改下级控制端', '/api/children/remove': '移除下级控制端', '/api/children/reconnect': '重新连接下级控制端',
    '/api/children/retrust': '重新信任下级控制端', '/api/children/upgrade': '升级下级控制端' }[p];
  if (childAction && m === 'POST') return childAction;
  if (p === '/api/dial/edit' && m === 'POST') return '修改拨号地址';
  if (m === 'END') {
    const sysPkgNode = p.match(/^\/api\/nodes\/([^/]+)\/system-packages/);
    if (sysPkgNode) return `[${nodeNameOf(decodeAuditPart(sysPkgNode[1]))}] 系统包安装结束`;
    // How a terminal command ended, recorded when it ends.
    const node = p.match(/^\/api\/nodes\/([^/]+)\/terminal/);
    return `${node ? `[${nodeNameOf(decodeAuditPart(node[1]))}] ` : ''}终端命令结束`;
  }
  const R = [
    [/^\/api\/nodes\/([^/]+)\/terminal(\/start)?$/, () => '执行终端命令'],
    [/^\/api\/nodes\/([^/]+)\/terminal\/stop\/[^/]+$/, () => '停止终端命令'],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/start$/, x => `启动服务 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/stop$/, x => `停止服务 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/restart$/, x => `重启服务 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/nacos\/database$/, x => `读取或修改 Nacos 数据库设置（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/nacos\/database$/, () => '测试 Nacos 数据库连接'],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/nacos$/, x => `管理 Nacos 命名空间/配置（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/jar$/, x => `更新jar → ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/rollback$/, x => `回滚 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/file$/, x => `上传文件 → ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/write$/, x => `编辑文件（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/delete$/, x => `删除文件（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/rename$/, x => `重命名文件（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/mkdir$/, x => `创建文件夹（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/move$/, x => `移动文件（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/files\/read$/, x => `查看文件（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/webdir\/rename$/, x => `重命名前端目录（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/webdir\/rollback$/, x => `回滚前端目录（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)$/, x => m === 'DELETE' ? `删除服务 ${x[2]}` : `修改服务配置 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/services$/, () => '添加服务'],
    [/^\/api\/nodes\/([^/]+)\/containers$/, () => '部署容器'],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/container$/, x => `更新容器镜像 → ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/nginx$/, () => '反向代理设置'],
    [/^\/api\/nodes\/([^/]+)\/nginx\/exec$/, () => '反代 检测/重载'],
    [/^\/api\/nodes\/([^/]+)\/nginx\/write$/, () => '反代 编辑配置'],
    [/^\/api\/nodes\/([^/]+)\/nginx\/read$/, () => '反代 查看配置'],
    [/^\/api\/nodes\/([^/]+)\/nginx\/upload$/, () => '反代 上传文件'],
    [/^\/api\/nodes\/([^/]+)\/jdks$/, () => '安装/更新 JDK'],
    [/^\/api\/nodes\/([^/]+)\/nacos$/, () => '部署 Nacos'],
    [/^\/api\/nodes\/([^/]+)\/binary-service$/, () => '部署缓存/文件服务'],
    [/^\/api\/nodes\/([^/]+)\/jdks\/register$/, () => '登记机器已有 JDK'],
    [/^\/api\/nodes\/([^/]+)\/jdks\/([^/]+)\/registration$/, x => `移除 JDK 登记 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/jdks\/([^/]+)$/, x => `删除 JDK ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/jdks\/([^/]+)\/cert[a-z]*$/, x => `导入证书到 JDK ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/machine-files$/, () => '机器文件操作'],
    [/^\/api\/nodes\/([^/]+)\/machine-files\/upload$/, () => '上传机器文件'],
    [/^\/api\/nodes\/([^/]+)\/machine-files\/download(-folder)?$/, () => '下载机器文件'],
    [/^\/api\/nodes\/([^/]+)\/disks\/mount$/, () => '挂载磁盘'],
    [/^\/api\/nodes\/([^/]+)\/disks\/dirs$/, () => '浏览挂载目录'],
    [/^\/api\/nodes\/([^/]+)\/resource-tune$/, () => '调整资源占用'],
    [/^\/api\/nodes\/([^/]+)\/system-packages\/preflight$/, () => '预检系统安装包'],
    [/^\/api\/nodes\/([^/]+)\/system-packages\/install$/, () => '安装系统包'],
    [/^\/api\/nodes\/([^/]+)\/system-packages\/cancel$/, () => '取消待安装系统包'],
    [/^\/api\/nodes\/([^/]+)\/machine-env$/, () => '修改机器环境变量'],
    [/^\/api\/nodes\/([^/]+)\/system-time$/, () => '同步时间与时区'],
    [/^\/api\/nodes\/([^/]+)\/reboot$/, () => '重启机器'],
    [/^\/api\/nodes\/([^/]+)\/reboot\/cancel$/, () => '取消重启机器'],
    [/^\/api\/nodes\/([^/]+)\/web-proxy$/, () => '开启机器网页代理'],
    [/^\/api\/nodes\/([^/]+)\/web-proxy\/close$/, () => '关闭机器网页代理'],
    [/^\/api\/nodes\/([^/]+)\/tomcat$/, () => '添加 Tomcat'],
    [/^\/api\/nodes\/([^/]+)\/tomcat\/install$/, () => '部署 Tomcat'],
    [/^\/api\/nodes\/([^/]+)\/agent$/, () => '升级 Agent'],
    [/^\/api\/nodes\/([^/]+)\/group$/, () => '移动机器分组'],
    [/^\/api\/nodes\/([^/]+)\/existing-service(\/.*)?$/, () => '接管已有服务'],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/console$/, x => `打开 ${x[2]} 的管理页面`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/logs\/clear$/, x => `清空日志（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/backups\/delete$/, x => `删除备份（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/backups\/note$/, x => `修改备份备注（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/webdir\/backup$/, x => `备份前端目录（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/services\/([^/]+)\/remote-web(\/.*)?$/, x => `关联前端目录（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/db$/, () => '保存数据库连接'],
    [/^\/api\/nodes\/([^/]+)\/db\/([^/]+)$/, x => m === 'DELETE' ? `删除数据库连接 ${x[2]}` : `修改数据库连接 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/db\/([^/]+)\/rename$/, x => `修改数据库连接 ${x[2]}`],
    [/^\/api\/nodes\/([^/]+)\/db\/([^/]+)\/(query|batch)$/, x => `执行数据库命令（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/db\/([^/]+)\/data$/, x => `操作数据（${x[2]}）`],
    [/^\/api\/nodes\/([^/]+)\/nginx\/(.*)$/, () => '反向代理操作'],
    [/^\/api\/nodes\/([^/]+)\/label$/, () => '设置节点中文名'],
    [/^\/api\/nodes\/([^/]+)$/, () => '移除节点'],
  ];
  for (const [re, fn] of R) {
    const x = p.match(re);
    if (x) return `[${nodeNameOf(decodeAuditPart(x[1]))}] ${fn(x)}`;
  }
  return m + ' ' + p;
}

let auditEntries = [];
// 全量查询：由控制端按时间和关键字检索全部记录；默认只读最近 100 条，过滤框在页面里过滤。
let auditFull = false;
// What the rows on show came from: null before anything was read, otherwise
// the request and, for a search, its counts.
let auditShown = null;
let auditLoading = false, auditError = '', auditQueryTimer = 0, auditAbort = null;

// How a terminal command ended, from its "END" entry.
// A streamed terminal command is recorded twice, when it starts and, as
// "END", when it ends; both carry its command_id. The page shows one row:
// the start, with how the command ended.
// Entries come newest first, so a start follows its end.
function auditMerge(entries) {
  const endOf = new Map(); // start entry → its end entry
  entries.forEach((end, i) => {
    if (end.method !== 'END') return;
    const node = (end.path.match(/^\/api\/nodes\/([^/]+)\/terminal(\/|$)/) || [])[1];
    if (!node) return;
    const starts = [`/api/nodes/${node}/terminal/start`, `/api/nodes/${node}/terminal`];
    const start = entries.find((e, k) => k > i && e.method !== 'END' && !endOf.has(e) && (end.command_id
      ? e.command_id === end.command_id
      // Recorded before starts carried the id: the nearest earlier start of
      // the same command, on the same machine, by the same account.
      : !e.command_id && e.method === 'POST' && starts.includes(e.path) && e.command === end.command && e.username === end.username));
    if (start) endOf.set(start, end);
  });
  const merged = new Set(endOf.values());
  return entries.filter(e => !merged.has(e)).map(e => endOf.has(e) ? { ...e, end: endOf.get(e) } : e);
}

// How the command of a row ended: from its end record, or its own (a lone end
// record, or a command run to the end in one request); null when not known.
function auditEnded(e) {
  if (e.end) return { exit: e.end.exit || {}, duration: e.end.duration_ms, time: e.end.time };
  if (e.exit) return { exit: e.exit, duration: e.duration_ms, time: e.method === 'END' ? e.time : e.end_time || '' };
  return null;
}
// Under way: a streamed command or an installation whose end is not recorded
// yet. The preflight and the cancellation of a batch carry its id too, but
// were done with their request. Follows auditOutcome on the Server.
function auditStarted(e) {
  return !!e.command_id && e.method === 'POST' && /^\/api\/nodes\/[^/]+\/(terminal(\/start)?|system-packages\/install)$/.test(e.path)
    && !auditEnded(e) && !e.result && e.status < 400;
}
function auditExitText(x) {
  if (x.unknown) return '结果未知';
  if (x.timed_out) return '超时被结束';
  if (x.stopped) return '已中断';
  return `退出码 ${x.code}`;
}
function auditExitClass(x) { return !x.unknown && !x.timed_out && !x.stopped && x.code === 0 ? 'ok' : x.unknown || x.stopped ? 'backoff' : 'FAIL'; }
const auditStartedTitle = '还没有记录到结束：命令可能仍在运行，或控制端在它结束前重启过';

// A database query keeps its SQL or Redis command, shown with "> ";
// a terminal command with "$ ".
function auditIsQuery(e) { return /^\/api\/nodes\/[^/]+\/db\/[^/]+\/query$/.test(e.path); }
function auditCommandLine(e) {
  if (!e.command) return '';
  const text = e.command.length > 160 ? e.command.slice(0, 160) + '…' : e.command;
  return `<div class="audit-command" title="${esc(e.command)}">${auditIsQuery(e) ? '&gt;' : '$'} ${esc(text)}</div>`;
}

// The result as text, for the recent operations list.
function auditResultText(e) {
  const ended = auditEnded(e);
  if (ended && e.result) return auditExitText(ended.exit) + ' · ' + e.result + (ended.duration ? ` · ${(ended.duration / 1000).toFixed(1)} 秒` : '');
  if (e.result) return e.result + (e.duration_ms ? ` · ${(e.duration_ms / 1000).toFixed(1)} 秒` : '');
  if (ended) return auditExitText(ended.exit) + (ended.duration ? ` · ${(ended.duration / 1000).toFixed(1)} 秒` : '');
  if (auditStarted(e)) return '已开始';
  return (e.status < 400 ? '完成' : `失败（HTTP ${e.status}）`) + (e.duration_ms ? ` · ${(e.duration_ms / 1000).toFixed(1)} 秒` : '');
}

function auditResultHtml(e) {
  const ended = auditEnded(e);
  if (ended && e.result) {
    const summary = e.result.length > 120 ? e.result.slice(0, 120) + '…' : e.result;
    return `<span class="tag ${auditExitClass(ended.exit)}">${esc(auditExitText(ended.exit))}</span>${ended.duration ? ` <span class="d-note">${(ended.duration / 1000).toFixed(1)} 秒</span>` : ''}<div class="d-note" title="${esc(e.result)}">${esc(summary)}</div>`;
  }
  if (e.result) {
    // How a database query went, on its own row.
    if (e.status < 400) {
      const summary = e.result.length > 120 ? e.result.slice(0, 120) + '…' : e.result;
      return `<span class="tag ok" title="${esc(e.result)}">${esc(summary)}</span>`;
    }
    const reason = e.result.length > 120 ? e.result.slice(0, 120) + '…' : e.result;
    return `<span class="tag FAIL" title="${esc(e.result)}">HTTP ${e.status}</span><div class="d-note">${esc(reason)}</div>`;
  }
  if (ended) return `<span class="tag ${auditExitClass(ended.exit)}">${esc(auditExitText(ended.exit))}</span>${ended.duration ? ` <span class="d-note">${(ended.duration / 1000).toFixed(1)} 秒</span>` : ''}`;
  if (auditStarted(e)) return `<span class="tag" title="${esc(auditStartedTitle)}">已开始</span>`;
  return e.status < 400 ? `<span class="tag ok">${e.status}</span>` : `<span class="tag FAIL">${e.status}</span>`;
}

function auditDetailShown() { return svUpgradeRoleReady && myRole === 'admin'; }

function auditRowsHtml(q) {
  const ql = (q || '').toLowerCase();
  const detail = auditDetailShown();
  return auditEntries
    .map((e, index) => ({ e, index, label: auditLabel(e) }))
    .filter(x => !ql || `${x.e.time} ${x.e.username || ''} ${x.e.role} ${x.e.ip} ${x.label} ${x.e.via || ''} ${x.e.command || ''} ${x.e.result || ''} ${x.e.query || ''} ${x.e.request ? JSON.stringify(x.e.request) : ''}`.toLowerCase().includes(ql))
    .map(x => {
      const command = auditCommandLine(x.e);
      return `<tr><td>${esc(x.e.time)}</td><td>${esc(x.e.username ? x.e.username + '（' + x.e.role + '）' : x.e.role)}${mcpViaTag(x.e.via)}</td><td>${esc(x.e.ip)}</td>
        <td>${esc(x.label)}${command}</td><td>${auditResultHtml(x.e)}</td>${detail ? `<td><button type="button" onclick="openAuditDetail(${x.index})">详情</button></td>` : ''}</tr>`;
    }).join('');
}

// 操作详情：超级管理员查看一条记录的全部内容，含完整命令和提交的内容（密码等已隐藏）。
function openAuditDetail(index) {
  const e = auditEntries[index], dialog = document.getElementById('auditDetailDialog');
  if (!e || !dialog || !auditDetailShown()) return;
  const rows = [
    ['时间', e.time],
    ['结束时间', e.end ? e.end.time : e.end_time],
    ['账号', e.username ? `${e.username}（${roleLabel(e.role)}）` : roleLabel(e.role)],
    ['来源 IP', e.ip],
    ['来源', e.via || '网页或 API'],
    ['MCP 工具', e.tool],
    ['操作', auditLabel(e)],
    ['请求', e.method === 'END' ? `命令结束（${e.path}）` : `${e.method} ${e.path}`],
    ['查询参数', e.query],
    ['结果', auditEnded(e) ? auditExitText(auditEnded(e).exit) + (auditEnded(e).exit.unknown ? `：${auditEnded(e).exit.unknown}` : '')
      : auditStarted(e) ? `已开始（${auditStartedTitle}）` : `HTTP ${e.status}${e.status < 400 ? '（成功）' : '（失败）'}`],
    ['执行结果', e.result],
    ['耗时', auditEnded(e) && auditEnded(e).duration ? `${(auditEnded(e).duration / 1000).toFixed(1)} 秒` : e.duration_ms ? `${(e.duration_ms / 1000).toFixed(1)} 秒` : ''],
  ].filter(([, value]) => value !== undefined && value !== null && value !== '');
  let request = '';
  if (e.request !== undefined && e.request !== null) request = typeof e.request === 'string' ? e.request : JSON.stringify(e.request, null, 2);
  document.getElementById('auditDetailBody').innerHTML = `<table class="audit-detail"><tbody>${rows.map(([name, value]) => `<tr><th>${esc(name)}</th><td>${esc(value)}</td></tr>`).join('')}</tbody></table>
    ${e.command ? `<div class="audit-detail-block"><div class="audit-detail-title">${auditIsQuery(e) ? 'SQL / Redis 命令' : '命令'} <button type="button" data-icon="⧉" onclick="copyAuditText()">复制</button></div><pre id="auditDetailCommand">${esc(e.command)}</pre></div>` : ''}
    ${request ? `<div class="audit-detail-block"><div class="audit-detail-title">提交的内容 <span class="d-note">密码、令牌等已隐藏，文件内容只记大小</span></div><pre>${esc(request)}</pre></div>` : ''}
    <div class="d-note" style="margin-top:8px">命令和程序的输出、数据库查询到的数据都不保存。</div>`;
  if (!dialog.open) dialog.showModal();
}

function closeAuditDetail() {
  const dialog = document.getElementById('auditDetailDialog');
  if (dialog && dialog.open) dialog.close();
}

async function copyAuditText() {
  const pre = document.getElementById('auditDetailCommand');
  if (!pre) return;
  if (await copyText(pre.textContent)) toast('已复制');
  else toast('复制失败，请手动选中复制', true);
}

const auditField = id => document.getElementById(id)?.value || '';

function auditFilterChanged(event) {
  if (!auditFull) { drawAuditRows(); return; }
  clearTimeout(auditQueryTimer);
  auditQueryTimer = 0;
  // 拼音还没选成字时不查，选定后由 compositionend 触发。
  if (event && event.isComposing) return;
  auditQueryTimer = setTimeout(() => renderAudit(), 300);
}

function auditFieldKey(event) {
  if (!auditFull || event.key !== 'Enter' || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  renderAudit();
}

// 快捷时间段：从几天前的 0 点到今天结束；全部时间则两头都不限。
const auditQuickRanges = [['今天', 0], ['近 7 天', 6], ['近 30 天', 29], ['全部时间', -1]];
function auditQuickRange(days) {
  if (days < 0) return ['', ''];
  const now = new Date(), two = value => String(value).padStart(2, '0');
  const date = back => { const d = new Date(now.getFullYear(), now.getMonth(), now.getDate() - back); return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`; };
  return [date(days) + 'T00:00', date(0) + 'T23:59'];
}

function setAuditQuick(days) {
  [document.getElementById('auditFrom').value, document.getElementById('auditTo').value] = auditQuickRange(days);
  renderAudit();
}

// Editing a time passes through dates that make no sense yet, so this only
// says so at the foot of the list, without a pop-up.
function auditTimeChanged() { renderAudit(true); }

function auditRangeError() {
  const from = document.getElementById('auditFrom'), to = document.getElementById('auditTo');
  const missing = from.validity.badInput ? '开始时间' : to.validity.badInput ? '结束时间' : '';
  const reversed = !missing && from.value && to.value && from.value > to.value;
  from.setAttribute('aria-invalid', String(!!reversed || from.validity.badInput));
  to.setAttribute('aria-invalid', String(!!reversed || to.validity.badInput));
  return missing ? `${missing}没有填完整` : reversed ? '开始时间不能晚于结束时间' : '';
}

function auditRequestPath() {
  if (!auditFull) return '/api/audit?n=100';
  return '/api/audit?all=1' + [['from', auditField('auditFrom')], ['to', auditField('auditTo')], ['q', auditField('auditFilter').trim()]]
    .filter(([, value]) => value).map(([key, value]) => `&${key}=${encodeURIComponent(value)}`).join('');
}

// 从最近 100 条进入全量查询：保留过滤框里的词，不限时间，马上查一次。
function openAuditFull() {
  auditFull = true;
  document.getElementById('auditFrom').value = document.getElementById('auditTo').value = '';
  renderAudit();
  document.getElementById('auditQueryBtn').focus({ preventScroll: true });
}

function closeAuditFull() {
  leaveAuditFull();
  renderAudit();
  document.getElementById('auditFullBtn').focus({ preventScroll: true });
}

// Also when the drawer closes: it opens with the latest entries again, and
// a search still under way is given up.
function leaveAuditFull() {
  if (!auditFull) return;
  auditFull = auditLoading = false;
  auditError = '';
  auditReadSeq++;
  stopAuditQuery();
}

// The drawer opens with an empty filter and nothing left from before.
function resetAudit() {
  leaveAuditFull();
  auditEntries = [];
  auditShown = null;
  auditError = '';
  document.getElementById('auditWrap').innerHTML = '';
}

let auditClearBusy = false, auditReadSeq = 0;

// Gives up the search waiting for a pause in typing and the read under way:
// the Server need not finish one nobody waits for.
function stopAuditQuery() {
  clearTimeout(auditQueryTimer);
  auditQueryTimer = 0;
  if (auditAbort) auditAbort.abort();
}

async function clearAuditLog() {
  if (!svUpgradeRoleReady || myRole !== 'admin' || auditClearBusy) return;
  if (!confirm('确认清空全部操作审计（含最近 30 天的每日记录文件和更早的按月归档压缩包）？\n\n历史记录无法恢复。清空后仍会保留本次清空操作的审计记录。')) return;
  // A read under way would keep the files open that are to be removed, and
  // one about to start would show what is being cleared: both are given up.
  const wasLoading = auditLoading || !!auditQueryTimer;
  auditClearBusy = true; auditReadSeq++;
  auditLoading = false;
  stopAuditQuery();
  const button = document.getElementById('clearAuditBtn');
  if (button) button.disabled = true;
  let cleared = false;
  try {
    await api('POST', '/api/audit/clear', {});
    cleared = true;
    auditEntries = [];
    auditShown = null;
    drawAuditRows();
    toast('审计记录已清空，本次清空操作已记录');
  } catch (e) { toast('清空审计失败：' + e.message, true); }
  finally {
    auditClearBusy = false;
    const currentButton = document.getElementById('clearAuditBtn');
    if (currentButton) currentButton.disabled = false;
  }
  if (cleared || wasLoading) await renderAudit();
}

// The toolbar is built once and stays: a query redraws only the rows and the
// note, so that typing, the caret and an input method are never interrupted.
function drawAuditFrame(wrap) {
  const detail = auditDetailShown();
  if (wrap.dataset.detail !== String(detail) || !document.getElementById('auditTbody')) {
    const kept = ['auditFilter', 'auditFrom', 'auditTo'].map(id => [id, auditField(id)]);
    wrap.dataset.detail = String(detail);
    wrap.innerHTML = `<div class="audit-toolbar">
        ${detail ? `<button type="button" id="clearAuditBtn" class="danger" onclick="clearAuditLog()" ${auditClearBusy ? 'disabled' : ''}>清空审计记录</button>` : ''}
        <input id="auditFilter" placeholder="${detail ? '过滤（机器/操作/IP/MCP/命令…）' : '过滤（机器/操作/IP/MCP…）'}" aria-label="过滤操作记录" oninput="auditFilterChanged(event)" onkeydown="auditFieldKey(event)">
        <button type="button" id="auditFullBtn" onclick="openAuditFull()" title="按时间范围和过滤条件检索控制端保存的全部操作记录，含按月归档">查询全量记录</button>
        <div id="auditFullBar" class="audit-full" role="group" aria-label="全量查询条件" hidden>
          <label title="控制端本地时间">开始时间 <input type="datetime-local" id="auditFrom" onchange="auditTimeChanged()" onkeydown="auditFieldKey(event)"></label>
          <label title="控制端本地时间，包含所选的这一分钟">至 结束时间 <input type="datetime-local" id="auditTo" onchange="auditTimeChanged()" onkeydown="auditFieldKey(event)"></label>
          <span class="seg" role="group" aria-label="快捷时间段">${auditQuickRanges.map(([label, days]) => `<button type="button" data-audit-days="${days}" onclick="setAuditQuick(${days})">${label}</button>`).join('')}</span>
          <button type="button" id="auditQueryBtn" class="primary" onclick="renderAudit()">查询</button>
          <button type="button" id="auditRecentBtn" onclick="closeAuditFull()">返回最近 100 条</button>
        </div>
      </div>
      <div class="audit-list drawer-list table-scroll"><table><thead><tr><th>时间</th><th>账号</th><th>来源 IP</th><th>操作</th><th>结果</th>${detail ? '<th>详情</th>' : ''}</tr></thead>
        <tbody id="auditTbody"></tbody></table></div>
      <div id="auditFoot" class="d-note audit-foot" role="status"></div>`;
    kept.forEach(([id, value]) => { document.getElementById(id).value = value; });
    document.getElementById('auditFilter').addEventListener('compositionend', () => auditFilterChanged());
    drawAuditRows();
  }
  document.getElementById('auditFullBtn').hidden = auditFull;
  document.getElementById('auditFullBar').hidden = !auditFull;
  const range = auditField('auditFrom') + '|' + auditField('auditTo');
  wrap.querySelectorAll('[data-audit-days]').forEach(button => button.setAttribute('aria-pressed', String(auditQuickRange(+button.dataset.auditDays).join('|') === range)));
}

function drawAuditRows() {
  const body = document.getElementById('auditTbody');
  if (!body) return;
  const searched = !!(auditShown && auditShown.full); // already filtered by the Server
  body.innerHTML = auditRowsHtml(searched ? '' : auditField('auditFilter').trim())
    || `<tr class="audit-none"><td colspan="${auditDetailShown() ? 6 : 5}">${!auditShown ? (auditError ? '没有读取到记录' : '加载中…')
      : searched ? '未找到符合条件的操作记录' : auditEntries.length ? '最近 100 条里没有匹配的记录，可点“查询全量记录”在全部历史中查找' : '暂无记录'}</td></tr>`;
}

function drawAuditFoot() {
  const foot = document.getElementById('auditFoot');
  if (!foot) return;
  foot.classList.toggle('err-text', !auditLoading && !!auditError);
  foot.textContent = auditLoading ? (auditFull ? '正在查询全部操作记录…' : '正在读取最近 100 条…')
    : auditError ? auditError + (auditShown ? '（列表仍是此前的内容）' : '')
    : auditShown && auditShown.full ? (auditShown.truncated
      ? `全量查询：共匹配 ${auditShown.total} 条记录，当前显示最新 ${auditEntries.length} 条；请缩小时间范围或补充过滤关键字`
      : `全量查询：共匹配 ${auditShown.total} 条记录（已检索 ${auditShown.days} 天日志，含归档 zip）`)
    : '最近 100 条，过滤框只在这 100 条里查找；点上方“查询全量记录”可按时间范围和过滤条件检索全部历史记录（含按月归档的 audit-YYYY-MM.zip）。完整记录保存在控制端数据目录的 audit 文件夹：最近 30 天每天一个文件（如 audit-2026-11-27.log），更早的按月打包成 zip';
}

// Reads what the drawer is set to: the latest entries, or a search with the
// times and the filter as they are now. What is on show stays until the
// answer is there, and if there is none. editing: a time is being changed.
async function renderAudit(editing = false) {
  const ticket = ++auditReadSeq;
  stopAuditQuery();
  const wrap = document.getElementById('auditWrap');
  if (!wrap || !auditOpen) return;
  drawAuditFrame(wrap);
  const failed = (message, silent) => {
    auditLoading = false;
    auditError = message;
    drawAuditFoot();
    if (!auditShown) drawAuditRows();
    // The home page rereads the record too, with the drawer closed.
    if (!silent && document.getElementById('auditDrawer').classList.contains('open')) toast(message, true);
  };
  const invalid = auditFull ? auditRangeError() : '';
  if (invalid) { failed(invalid, editing); return; }
  const full = auditFull;
  auditAbort = new AbortController();
  auditLoading = true;
  auditError = '';
  drawAuditFoot();
  try {
    const path = auditRequestPath();
    const d = await api('GET', path, undefined, auditAbort.signal);
    if (ticket !== auditReadSeq || !auditOpen) return;
    const moved = auditShown && auditShown.path !== path;
    auditEntries = auditMerge(d.entries || []);
    auditShown = { path, full, total: d.total, truncated: d.truncated, days: d.scanned_days };
    auditLoading = false;
    drawAuditRows();
    drawAuditFoot();
    if (moved) wrap.querySelector('.audit-list').scrollTop = 0;
  } catch (e) {
    if (ticket === auditReadSeq) failed((full ? '查询操作记录失败：' : '读取操作记录失败：') + e.message);
  }
}

initBatchUpInput();
refresh();
