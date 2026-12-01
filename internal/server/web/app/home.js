// ---- 主页：控制端信息、升级 Agent、告警、主动连接、操作与发布，全部在一页 ----
const homeProblemLimit = 12;

function homeProblems() {
  const list = [];
  for (const node of nodes) {
    if (!node.online) { list.push({ node, offline: true }); continue; }
    for (const service of node.services || []) if (serviceHasProblem(service)) list.push({ node, service });
  }
  return list;
}

// 告警是历史记录，这一行是此刻的状态；没有异常时整行不显示。
function renderHomeProblems() {
  const box = document.getElementById('homeProblems'), empty = document.getElementById('homeEmpty');
  if (empty) empty.hidden = !nodesAppliedRead || nodes.length > 0;
  if (!box) return;
  const list = homeProblems();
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
        <span id="svData" style="display:flex;flex-wrap:wrap;gap:6px 18px" aria-busy="true">${infoTilesSkeleton(serverInfoTiles, '控制端信息采集中…')}</span>
      </div>
      <div id="svMeta"><div class="sv-meta-skeleton" aria-hidden="true"><span class="skel"></span></div></div>
      <div id="svUpgradeWrap"></div>
    </div>
    <div id="homeEmpty" class="card home-section-card" hidden><div class="empty">${canAddMachine() ? '还没有机器接入。在目标机器安装 Agent 后会出现在左侧；Agent 连不到控制端时，用下方“主动连接节点”。' : '没有可查看的机器，请联系管理员授权。'}</div></div>
    <div id="batchUpWrap" data-role-menu="machines"></div>
    ${eventsCardHtml()}
    <div id="dialWrap" data-role-menu="machines"></div>
    <div id="childrenWrap" data-role-menu="machines"></div>
    <div id="mcpWrap"></div>
    ${canReadOperations() ? `<div class="card home-operation-card" data-role-menu="operations"><h2>操作任务 <span id="operationCount" class="card-count">读取中…</span> <button data-icon="↻" type="button" onclick="loadOperations(true)">刷新</button></h2><div id="operationWrap" class="d-note">正在读取任务…</div></div>
    <div class="card home-section-card" data-role-menu="operations">
      <h2 style="cursor:pointer" onclick="auditOpen=!auditOpen;renderAudit()">操作记录 <span id="auditArrow">▸</span></h2>
      <div id="auditWrap"></div>
    </div>` : ''}
    <div class="card home-section-card" data-role-menu="releases"><h2>发布记录 <button data-icon="≡" type="button" onclick="openReleases()">查看全部</button></h2><div class="d-note">每次 JAR 发布都会记录目标机器与发布前备份，可整批回退到发布前的版本；单个服务的记录也可在“修改”里查看。</div></div>`;
}
