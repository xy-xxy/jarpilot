// ---- 操作任务与操作记录（仅管理员可见）----
let operationState = { active: [], recent: [], upgrade: { state: 'idle' } };
let operationReadBusy = false, operationReadAt = 0;

function activeOperationCount() {
  const upgrade = operationState.upgrade || {};
  return (operationState.active || []).length + (['preparing', 'restarting', 'rolling_back'].includes(upgrade.state) ? 1 : 0);
}

function renderOperationTasks() {
  const wrap = document.getElementById('operationWrap'), count = document.getElementById('operationCount');
  if (!wrap || !count || !canManage()) return;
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
    const cancel = task.cancel_requested ? '<span class="d-note">终止已请求</span>' : task.cancellable
      ? `<button class="btn-sm btn-danger" onclick="cancelOperation(${jsArg(task.id)})">终止操作</button>`
      : '<span class="d-note" title="当前步骤已下发，无法安全终止">不可终止</span>';
    return `<tr><td>${esc(task.username || task.role)}</td><td>${esc(auditLabel(task))}</td><td>${esc(task.phase || '执行中')}${esc(step + upload + transfer)}${task.cancel_requested ? ' · 等待当前节点结束' : ''}${bar}</td><td>${esc(concurrency)}</td><td>${elapsed} 秒</td><td>${cancel}</td></tr>`;
  });
  if (upgrade.id && ['preparing', 'restarting', 'rolling_back'].includes(upgrade.state)) {
    const labels = { preparing: '准备重启', restarting: '正在重启', rolling_back: '正在回滚', succeeded: '已完成', failed: '失败', rolled_back: '已回滚', unknown: '状态未知' };
    rows.push(`<tr><td>${esc(upgrade.username || '管理员')}</td><td>控制端升级</td><td>${esc(labels[upgrade.state] || upgrade.state)} · ${esc(upgrade.message || '')}</td><td>—</td><td>—</td><td>不可终止</td></tr>`);
  }
  const recent = (operationState.recent || []).slice(0, 10).map(entry => {
    const status = entry.status < 400 ? '完成' : `失败（HTTP ${entry.status}）`;
    return `<tr><td>${esc(entry.time)}</td><td>${esc(entry.username || entry.role)}</td><td>${esc(auditLabel(entry))}</td><td>${esc(status)}${entry.duration_ms ? ` · ${(entry.duration_ms / 1000).toFixed(1)} 秒` : ''}</td></tr>`;
  }).join('');
  const completedUpgrade = upgrade.id && !['idle', 'preparing', 'restarting', 'rolling_back'].includes(upgrade.state)
    ? `<tr><td>${esc(upgrade.updated_at ? new Date(upgrade.updated_at).toLocaleString() : '')}</td><td>${esc(upgrade.username || '管理员')}</td><td>控制端升级</td><td>${esc(upgrade.state)} · ${esc(upgrade.message || '')}</td></tr>` : '';
  wrap.innerHTML = `<div style="font-weight:600;margin:5px 0">进行中</div>` +
    (rows.length ? `<div class="table-scroll"><table><thead><tr><th>账号</th><th>操作</th><th>进度</th><th>当前并发</th><th>已运行</th><th>管理</th></tr></thead><tbody>${rows.join('')}</tbody></table></div>` : '<div class="d-note">当前没有进行中的用户操作</div>') +
    `<div style="font-weight:600;margin:12px 0 5px">最近完成</div>` +
    (recent || completedUpgrade ? `<div class="table-scroll operation-recent-scroll"><table><thead><tr><th>时间</th><th>账号</th><th>操作</th><th>结果</th></tr></thead><tbody>${completedUpgrade}${recent}</tbody></table></div><div class="d-note">更早记录可展开下方“操作记录”查看。</div>` : '<div class="d-note">暂无已完成操作</div>');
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

async function loadOperations(force = false) {
  if (!canManage() || !document.getElementById('operationWrap') || operationReadBusy || (!force && Date.now() - operationReadAt < 2500)) return operationState;
  operationReadBusy = true;
  try {
    operationState = await api('GET', '/api/operations');
    operationReadAt = Date.now();
    renderOperationTasks();
  } catch (e) {
    const wrap = document.getElementById('operationWrap');
    if (wrap) wrap.innerHTML = '<div class="d-note" style="color:var(--bad)">读取操作任务失败：' + esc(e.message) + '</div>';
  } finally { operationReadBusy = false; }
  return operationState;
}

setInterval(() => { if (!selId && canManage()) loadOperations(true); }, 3000);

// ---- 操作记录（审计，管理身份可见）----
let auditOpen = false;

function nodeNameOf(id) {
  const n = nodes.find(x => x.id === id);
  return n ? (n.label || n.name) : (id || '').slice(0, 6);
}

function auditLabel(e) {
  const p = e.path, m = e.method;
  const roleChange = p.match(/^\/api\/users\/([^/]+)\/role$/);
  if (roleChange) return `修改账号角色 ${decodeURIComponent(roleChange[1])}`;
  const passwordReset = p.match(/^\/api\/users\/([^/]+)\/reset$/);
  if (passwordReset) return `重置账号密码 ${decodeURIComponent(passwordReset[1])}`;
  const childAction = { '/api/children': '添加或修改下级控制端', '/api/children/remove': '移除下级控制端', '/api/children/reconnect': '重新连接下级控制端',
    '/api/children/retrust': '重新信任下级控制端', '/api/children/upgrade': '升级下级控制端' }[p];
  if (childAction && m === 'POST') return childAction;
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
    [/^\/api\/nodes\/([^/]+)\/machine-env$/, () => '修改机器环境变量'],
    [/^\/api\/nodes\/([^/]+)\/system-time$/, () => '同步时间与时区'],
    [/^\/api\/nodes\/([^/]+)\/reboot$/, () => '重启机器'],
    [/^\/api\/nodes\/([^/]+)\/reboot\/cancel$/, () => '取消重启机器'],
    [/^\/api\/nodes\/([^/]+)\/web-proxy$/, () => '开启机器网页代理'],
    [/^\/api\/nodes\/([^/]+)\/web-proxy\/close$/, () => '关闭机器网页代理'],
    [/^\/api\/nodes\/([^/]+)\/tomcat$/, () => '添加 Tomcat'],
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
    if (x) return `[${nodeNameOf(decodeURIComponent(x[1]))}] ${fn(x)}`;
  }
  return m + ' ' + p;
}

let auditEntries = [];

function auditRowsHtml(q) {
  const ql = (q || '').toLowerCase();
  return auditEntries
    .map(e => ({ e, label: auditLabel(e) }))
    .filter(x => !ql || `${x.e.time} ${x.e.username || ''} ${x.e.role} ${x.e.ip} ${x.label}`.toLowerCase().includes(ql))
    .map(x => {
      const st = x.e.status < 400
        ? `<span class="tag ok">${x.e.status}</span>`
        : `<span class="tag FAIL">${x.e.status}</span>`;
      return `<tr><td>${esc(x.e.time)}</td><td>${esc(x.e.username ? x.e.username + '（' + x.e.role + '）' : x.e.role)}</td><td>${esc(x.e.ip)}</td>
        <td>${esc(x.label)}</td><td>${st}</td></tr>`;
    }).join('');
}

function auditFilterChanged() {
  const tb = document.getElementById('auditTbody');
  if (tb) tb.innerHTML = auditRowsHtml(document.getElementById('auditFilter').value.trim());
}

let auditClearBusy = false, auditReadSeq = 0;

async function clearAuditLog() {
  if (!svUpgradeRoleReady || myRole !== 'admin' || auditClearBusy) return;
  if (!confirm('确认清空全部操作审计（含轮转记录）？\n\n历史记录无法恢复。清空后仍会保留本次清空操作的审计记录。')) return;
  auditClearBusy = true; auditReadSeq++;
  const button = document.getElementById('clearAuditBtn');
  if (button) button.disabled = true;
  let cleared = false;
  try {
    await api('POST', '/api/audit/clear', {});
    cleared = true;
    auditEntries = [];
    toast('审计记录已清空，本次清空操作已记录');
  } catch (e) { toast('清空审计失败：' + e.message, true); }
  finally {
    auditClearBusy = false;
    const currentButton = document.getElementById('clearAuditBtn');
    if (currentButton) currentButton.disabled = false;
  }
  if (cleared) await renderAudit();
}

async function renderAudit() {
  const ticket = ++auditReadSeq;
  const arrow = document.getElementById('auditArrow');
  const wrap = document.getElementById('auditWrap');
  if (!wrap) return;
  arrow.textContent = auditOpen ? '▾' : '▸';
  if (!auditOpen) { wrap.innerHTML = ''; return; }
  wrap.innerHTML = '<div class="empty">加载中…</div>';
  try {
    const d = await api('GET', '/api/audit?n=100');
    if (ticket !== auditReadSeq || wrap !== document.getElementById('auditWrap') || !auditOpen) return;
    auditEntries = d.entries || [];
    const controls = svUpgradeRoleReady && myRole === 'admin' ? `<button id="clearAuditBtn" class="danger" onclick="clearAuditLog()" ${auditClearBusy ? 'disabled' : ''} style="margin:0 8px 8px 0">清空审计记录</button>` : '';
    wrap.innerHTML = controls + (auditEntries.length
      ? `<input id="auditFilter" placeholder="过滤（机器/操作/IP…）" oninput="auditFilterChanged()"
           style="width:220px;padding:4px 8px;font-size:12px;border:1px solid var(--border);border-radius:6px;margin-bottom:8px">
         <div class="table-scroll"><table><thead><tr><th>时间</th><th>账号</th><th>来源 IP</th><th>操作</th><th>结果</th></tr></thead>
         <tbody id="auditTbody">${auditRowsHtml('')}</tbody></table></div>
         <div class="d-note" style="margin-top:6px">最近 100 条；完整记录在控制端数据目录 audit.log（10MB 自动轮转）</div>`
      : '<div class="d-note">暂无记录</div>');
  } catch (e) {
    if (ticket !== auditReadSeq || wrap !== document.getElementById('auditWrap') || !auditOpen) return;
    wrap.innerHTML = '<div class="d-note" style="color:var(--bad)">' + esc(e.message) + '</div>';
  }
}

initBatchUpInput();
refresh();
