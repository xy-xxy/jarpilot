// ---- 主页：控制端信息、升级 Agent、主动连接、操作任务与发布，全部在一页；机器连接、传输限速、告警、操作记录、MCP、下级控制端是控制端信息里的卡片，点开是抽屉 ----
const homeProblemLimit = 12;

function homeProblems() {
  const list = [];
  for (const node of nodes) {
    if (!node.online) { list.push({ node, offline: true }); continue; }
    for (const service of node.services || []) if (serviceHasProblem(service)) list.push({ node, service });
  }
  return list;
}

// 告警是历史记录，这一行是此刻的状态，显示在告警抽屉顶部；没有异常时整行不显示。
function renderHomeProblems() {
  const box = document.getElementById('homeProblems'), empty = document.getElementById('homeEmpty');
  if (empty) empty.hidden = !nodesAppliedRead || nodes.length > 0;
  if (!box) return;
  const list = homeProblems();
  refreshHomeTiles();
  box.hidden = !list.length;
  const html = !list.length ? '' : `<span class="home-problems-label">当前异常 ${list.length} 项</span>` + list.slice(0, homeProblemLimit).map(({ node, service, offline }) => {
    const machine = node.label || node.name;
    const state = offline ? '离线' : service.state === 'running' ? '不健康' : serviceStateName(service.state);
    const reason = offline ? 'Agent 未连接' + (node.ip ? ' · ' + node.ip : '')
      : service.state === 'running' ? '健康检查不通过' + (service.health_target ? '（' + service.health_target + '）' : '') : service.last_error || '';
    return `<button type="button" class="home-problem" title="${esc(reason || state)}" onclick="openProblem(${jsArg(node.id)})"><span class="home-problem-name">${esc(offline ? machine : machine + ' · ' + (service.label || service.name))}</span><span class="tag failed">${esc(state)}</span></button>`;
  }).join('') + (list.length > homeProblemLimit ? `<span class="d-note">另有 ${list.length - homeProblemLimit} 项</span>` : '');
  if (box.renderedHtml === html) return;
  box.renderedHtml = html;
  box.innerHTML = html;
}

function openProblem(nodeId) {
  nodeTab = 'services';
  const node = nodes.find(n => n.id === nodeId);
  if (node && (node.services || []).some(serviceHasProblem)) serviceFilterByNode.set(nodeId, 'problem');
  selNode(nodeId);
}

function homeHtml() {
  return `<div class="card home-server-card" data-role-menu="dashboard">
      <h2>控制端信息 ${myAllNodes ? `<button data-icon="≡" onclick="openLogs('@server')">控制端日志</button>` : ''} <span id="serverUpgradeButtonSlot" hidden style="display:inline-flex;align-items:center;flex-wrap:wrap;gap:6px;max-width:100%;vertical-align:middle"><label id="serverUpgradeBtn" class="server-upgrade-picker" data-icon="⇧" aria-disabled="true"><span id="serverUpgradeBtnText">升级控制端</span><input type="file" id="serverUpFile" disabled onchange="const file=this.files[0];this.value='';uploadServerUpgrade(file)"></label><span id="serverUpgradeReason" style="font-size:12px;font-weight:400;color:var(--muted);line-height:1.4"></span></span><span class="home-server-tools"><span class="machine-sample-controls"><span class="lbl">采集频率</span><select id="svSel" aria-label="采集频率" onchange="svChanged()"><option value="1000">1秒</option><option value="3000">3秒</option><option value="5000">5秒</option><option value="10000">10秒</option><option value="0">暂停</option></select></span><span id="serverBackupSlot" class="server-backup-actions"></span></span></h2>
      <div class="sibar">
        <span id="svData" style="display:flex;flex-wrap:wrap;gap:6px 18px" aria-busy="true">${infoTilesSkeleton(serverInfoTiles.concat(homeTileLabels()), '控制端信息采集中…')}</span>
      </div>
      <div id="svMeta"><div class="sv-meta-skeleton" aria-hidden="true"><span class="skel"></span></div></div>
      <div id="svUpgradeWrap"></div>
    </div>
    <div id="homeEmpty" class="card home-section-card" hidden><div class="empty">${canAddMachine() ? '还没有机器接入。在目标机器安装 Agent 后会出现在左侧；Agent 连不到控制端时，用下方“主动连接节点”。' : '没有可查看的机器，请联系管理员授权。'}</div></div>
    <div id="batchUpWrap" data-role-menu="machines"></div>
    <div id="dialWrap" data-role-menu="machines"></div>
    ${canReadOperations() ? `<div class="card home-operation-card" data-role-menu="operations"><h2>操作任务 <span id="operationCount" class="card-count">读取中…</span> <button data-icon="↻" type="button" onclick="loadOperations(true)">刷新</button></h2><div id="operationWrap" class="d-note">正在读取任务…</div></div>
` : ''}
    <div class="card home-section-card" data-role-menu="releases"><h2>发布记录 <button data-icon="≡" type="button" onclick="openReleases()">查看全部</button></h2><div class="d-note">每次 JAR 发布都会记录目标机器与发布前备份，可整批回退到发布前的版本；单个服务的记录也可在“修改”里查看。</div></div>`;
}

// ---- 控制端信息里的传输限速、告警、操作记录、MCP、下级控制端卡片：显示概况，点开是各自的抽屉 ----
function homeTileLabels() {
  return ['传输限速', roleMenuAllowed('monitoring') && '告警事件', canReadOperations() && '操作记录', myRole === 'admin' && 'MCP 接入', canSeeChildren() && '下级控制端'].filter(Boolean);
}

// Keys pressed on a button inside the tile are that button's. The handler is
// written as outerHTML gives it back (&amp;), which refreshHomeTiles compares.
function openTile(id, label, valueHtml, action, title) {
  return `<div class="sit sit-open" id="${id}" role="button" tabindex="0" title="${esc(title)}" onclick="${action}" onkeydown="if(event.target===event.currentTarget&amp;&amp;(event.key==='Enter'||event.key===' ')){event.preventDefault();${action}}"><div class="sit-l">${esc(label)}</div><div class="sit-v">${valueHtml}</div></div>`;
}

function alertTileHtml() {
  if (!roleMenuAllowed('monitoring')) return '';
  const pending = eventState.pending, problems = homeProblems().length;
  const latest = eventState.events.find(e => !e.acked_at && e.level !== 'info');
  const main = !eventState.loaded ? (eventState.error ? '<span class="err-text">读取失败</span>' : '<b>读取中…</b>')
    : pending ? `<b class="err-text">${pending}</b><span class="lbl">条待确认</span>` : '<b>0</b><span class="lbl">无待确认告警</span>';
  const lines = [problems ? `<span class="err-text">当前异常 ${problems} 项</span>` : '<span>没有当前异常</span>',
    latest ? `<span title="${esc((latest.node_name ? latest.node_name + ' ' : '') + latest.message)}">最近：${esc((latest.node_name ? latest.node_name + ' ' : '') + latest.message)}</span>` : ''];
  return openTile('svAlertTile', '告警事件', `<span class="cpu-summary">${main}</span><span class="sit-lines">${lines.join('')}</span>`, 'openEventsDrawer()', '查看告警事件和当前异常');
}

// The latest finished operation, from the operation list the home page
// already reads every few seconds: no reading of its own.
function auditTileHtml() {
  if (!canReadOperations()) return '';
  const latest = auditMerge(operationState.recent || [])[0];
  const main = latest ? `<b>${esc(latest.username || latest.role || '')}</b><span class="lbl">${esc(String(latest.time || '').replace(/^\d{4}-/, ''))}</span>` : operationReadAt ? '<b>暂无记录</b>' : '<b>读取中…</b>';
  const lines = latest ? [`<span title="${esc(auditLabel(latest))}">${esc(auditLabel(latest))}</span>`, `<span>${esc(auditResultText(latest))}</span>`] : [];
  return openTile('svAuditTile', '操作记录', `<span class="cpu-summary">${main}</span><span class="sit-lines">${lines.join('')}</span>`, 'openAuditDrawer()', '查看操作记录，可按时间和关键字查询全部历史');
}

function mcpTileHtml() {
  if (myRole !== 'admin') return '';
  const main = !mcpState ? (mcpError ? '<span class="err-text">读取失败</span>' : '<b>读取中…</b>')
    : `<b${mcpState.enabled ? ' style="color:var(--ok)"' : ''}>${mcpState.enabled ? '已开启' : '未开启'}</b>`;
  const lines = mcpState ? [`<span>${(mcpState.tokens || []).length} 个令牌</span>`, `<span>${mcpState.lan_only ? '仅允许局域网地址' : '允许所有地址'}</span>`] : [];
  return openTile('svMcpTile', 'MCP 接入', `<span class="cpu-summary">${main}</span><span class="sit-lines">${lines.join('')}</span>`, 'openMcpDrawer()', '开启 MCP、管理令牌、查看调用说明');
}

function childTileHtml() {
  if (!canSeeChildren()) return '';
  const online = childServers.filter(item => item.online).length, offline = childServers.length - online;
  const machines = childServers.reduce((sum, item) => sum + (item.nodes || 0), 0), machinesOnline = childServers.reduce((sum, item) => sum + (item.online_nodes || 0), 0);
  const main = !childServersLoaded ? '<b>读取中…</b>' : childServersError && !childServers.length ? '<span class="err-text">读取失败</span>'
    : `<b>${online} / ${childServers.length}</b><span class="lbl">已连接${offline ? ` · <span class="err-text">${offline} 未连接</span>` : ''}</span>`;
  const lines = !childServersLoaded ? [] : childServers.length ? [`<span>机器 ${machinesOnline} / ${machines} 在线</span>`] : ['<span>还没有接入下级控制端</span>'];
  return openTile('svChildTile', '下级控制端', `<span class="cpu-summary">${main}</span><span class="sit-lines">${lines.join('')}</span>`, 'openChildrenDrawer()', '查看和管理下级控制端');
}

function homeTilesHtml() { return transferTileHtml() + alertTileHtml() + auditTileHtml() + mcpTileHtml() + childTileHtml(); }

// The tiles are redrawn with each reading of the Server; between readings
// each is replaced in place when its own data changes.
function refreshHomeTiles() {
  for (const [id, html] of [['svMachinesTile', machineLinkTile], ['svTransferTile', transferTileHtml], ['svAlertTile', alertTileHtml], ['svAuditTile', auditTileHtml], ['svMcpTile', mcpTileHtml], ['svChildTile', childTileHtml]]) {
    const tile = document.getElementById(id);
    if (!tile) continue;
    const next = html();
    if (tile.outerHTML === next) continue;
    const focused = document.activeElement === tile, inside = !focused && tile.contains(document.activeElement);
    tile.outerHTML = next;
    const drawn = document.getElementById(id);
    if (focused) drawn?.focus();
    else if (inside) (drawn?.querySelector('button') || drawn)?.focus();
  }
}

function openAuditDrawer() {
  if (!canReadOperations()) return;
  auditOpen = true;
  resetAudit();
  openDrawer('auditDrawer');
  renderAudit();
}

function openMcpDrawer() {
  if (myRole !== 'admin') return;
  openDrawer('mcpDrawer');
  reloadMCP();
}

function openChildrenDrawer() {
  if (!canSeeChildren()) return;
  openDrawer('childrenDrawer');
  renderChildServers();
}
