let nodes = [], selId = null, showAdd = false;
let csrfToken = '', myUsername = '';

const themeMedia = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;
function themeChoice() {
  try { const choice = localStorage.getItem('jp_theme'); return ['light', 'dark'].includes(choice) ? choice : 'system'; }
  catch (e) { return 'system'; }
}
function applyTheme(choice, save = false) {
  if (!['system', 'light', 'dark'].includes(choice)) choice = 'system';
  document.documentElement.dataset.theme = choice === 'dark' || choice === 'system' && themeMedia && themeMedia.matches ? 'dark' : 'light';
  const select = document.getElementById('themeSel');
  if (select) select.value = choice;
  if (save) { try { localStorage.setItem('jp_theme', choice); } catch (e) {} }
}
function themeChanged() { applyTheme(document.getElementById('themeSel').value, true); }
applyTheme(themeChoice());
if (themeMedia) {
  const onSystemTheme = () => { if (themeChoice() === 'system') applyTheme('system'); };
  if (themeMedia.addEventListener) themeMedia.addEventListener('change', onSystemTheme);
  else if (themeMedia.addListener) themeMedia.addListener(onSystemTheme);
}
window.addEventListener('storage', event => { if (event.key === 'jp_theme') applyTheme(themeChoice()); });

function toast(msg, isErr, sticky) {
  const t = document.getElementById('toast');
  t.textContent = msg;
  t.style.background = isErr ? '#b91c1c' : '#111827';
  t.style.display = 'block';
  clearTimeout(t._h);
  if (!sticky) t._h = setTimeout(() => t.style.display = 'none', isErr ? 5000 : 2500);
}

const appBasePath = /^https?:$/.test(location.protocol) && location.pathname.startsWith('/') ? location.pathname.replace(/\/$/, '') : '';
function appURL(path) { return path && path.startsWith('/') ? appBasePath + path : path; }

async function api(method, path, body, signal) {
  if (!['GET','HEAD','OPTIONS'].includes(method)) {
    const match = /^\/api\/nodes\/([^/]+)/.exec(path);
    const node = match && nodes.find(item => item.id === decodeURIComponent(match[1]));
    if (node?.agent_upgrading && path !== `/api/nodes/${match[1]}/agent`) throw new Error('该机器 Agent 正在升级，请等待重新上线后再操作');
  }
  const opt = { method, headers: {}, signal };
  if (!['GET','HEAD','OPTIONS'].includes(method) && csrfToken) opt.headers['X-JarPilot-CSRF'] = csrfToken;
  if (body instanceof FormData) opt.body = body;
  else if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = JSON.stringify(body); }
  const r = /^https?:$/.test(location.protocol)
    ? await JarPilotCrypto.request(method, path, { base: appBasePath, headers: opt.headers, body: opt.body, signal })
    : await fetch(appURL(path), opt);
  if (r.status === 401) { location.replace(appURL('/login')); throw new Error('登录已过期'); }
  const text = await r.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (e) {}
  if (!r.ok) throw Object.assign(new Error((data && data.error) || ('HTTP ' + r.status)), { status: r.status });
  return data;
}

function esc(s) { return String(s == null ? '' : s).replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c])); }
// Quoted JavaScript string literal safe to embed in a double-quoted inline event handler.
function jsArg(s) { return esc(JSON.stringify(String(s == null ? '' : s))); }

const drawerActionIcons = [
  [/^(关闭|取消|删除|移除|清空)/, '×'], [/^(保存|确认|检测|测试)/, '✓'],
  [/^(上传|导入|发布)/, '⇧'], [/^(下载|导出)/, '⇩'], [/^(添加|新建|创建)/, '＋'],
  [/^(刷新|重新读取|读取)/, '↻'], [/^启动/, '▶'], [/^停止/, '■'], [/^(重启|重载|回滚)/, '↻'],
  [/^(修改|编辑|重命名)/, '✎'], [/^日志/, '≡'], [/^执行/, '▶'], [/^选择/, '…']
];
function decorateDrawerButtons(drawer) {
  // A link button carries a name, such as a machine called “测试”, not an action.
  drawer.querySelectorAll('button:not(.sit-link)').forEach(button => {
    if (button.dataset.icon && !button.dataset.autoIcon) return;
    const rule = drawerActionIcons.find(([pattern]) => pattern.test(button.textContent.trim()));
    if (rule) { button.dataset.icon = rule[1]; button.dataset.autoIcon = '1'; }
    else if (button.dataset.autoIcon) { delete button.dataset.icon; delete button.dataset.autoIcon; }
  });
}
const drawerButtonObserver = new MutationObserver(records => {
  const drawers = new Set();
  for (const record of records) {
    const target = record.target.nodeType === 1 ? record.target : record.target.parentElement;
    const drawer = target && target.closest('.drawer');
    if (drawer) drawers.add(drawer);
  }
  drawers.forEach(decorateDrawerButtons);
});
document.querySelectorAll('.drawer').forEach(drawer => { decorateDrawerButtons(drawer); drawerButtonObserver.observe(drawer, {childList:true,subtree:true,characterData:true}); });

function svcBase(name) { return `/api/nodes/${selId}/services/${encodeURIComponent(name)}`; }

function navigateToServiceConsole(opened, data) {
  if (!data.ticket) { opened.location.replace(data.url); return; } // Older Server versions.
  const bridge = new URL('/_jarpilot/console-login', data.url);
  bridge.hash = data.ticket;
  opened.opener = null;
  opened.location.replace(bridge.href);
}

async function openServiceConsole(name) {
  const opened = window.open('about:blank', '_blank');
  if (!opened) { toast('浏览器阻止了新窗口，请允许 JarPilot 打开弹窗后重试', true); return; }
  try {
    const data = await api('POST', svcBase(name) + '/console');
    navigateToServiceConsole(opened, data);
  } catch (e) { opened.close(); toast('打开中间件页面失败：' + e.message, true); }
}

async function openCrestConsole() {
  const node = nodes.find(item => item.id === selId);
  if (!node || !node.online || !node.crest_console || !canProxyOperate()) return;
  const opened = window.open('about:blank', '_blank');
  if (!opened) { toast('浏览器阻止了新窗口，请允许 JarPilot 打开弹窗后重试', true); return; }
  try {
    const data = await api('POST', `/api/nodes/${encodeURIComponent(node.id)}/nginx/console`);
    navigateToServiceConsole(opened, data);
  } catch (e) { opened.close(); toast('打开 Crest 页面失败：' + e.message, true); }
}

function baseName(p) { return (p || '').split(/[\\/]/).filter(Boolean).pop() || p; }

function fmtUptime(sec) {
  if (!sec || sec <= 0) return '-';
  const d = Math.floor(sec/86400), h = Math.floor(sec%86400/3600), m = Math.floor(sec%3600/60), s = sec%60;
  if (d) return d + 'd' + h + 'h';
  if (h) return h + 'h' + m + 'm';
  if (m) return m + 'm' + s + 's';
  return s + 's';
}

function fmtSize(n) {
  if (n >= 1099511627776) return (n / 1099511627776).toFixed(1) + ' TB';
  if (n >= 1073741824) return (n / 1073741824).toFixed(1) + ' GB';
  if (n >= 1048576) return (n / 1048576).toFixed(1) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return (Number.isInteger(n) ? n : n.toFixed(1)) + ' B';
}

let nodeGroups = [], nodeGroupsError = '', nodeGroupsLoading = false, nodeGroupsRead = 0, nodeGroupsAppliedRead = 0, nodeGroupsReadEpoch = 0, nodeGroupsLoaded = false;
let nodeGroupEditor = null, nodeGroupWriteBusy = false, nodesReadTicket = 0, nodesAppliedRead = 0, nodesReadEpoch = 0, nodeDrag = null, nodeOrderSaving = false, nodeOrderSyncing = false, nodeOrderNeedsRefresh = false;
let nodeGroupDrag = null, nodeGroupOrderSaving = false, nodeGroupOrderSyncing = false, nodeGroupOrderNeedsRefresh = false;
const nodeGroupsCollapsed = (() => {
  try { const values = JSON.parse(localStorage.getItem('jp_node_groups_collapsed') || '[]'); return new Set(Array.isArray(values) ? values.filter(value => typeof value === 'string') : []); }
  catch (e) { return new Set(); }
})();

function assignedRoleAction(id, fallback = false) { return svUpgradeRoleReady && (myRoleActions === null ? fallback : myRoleActions.has(id)); }
function assignedAnyRoleAction(ids) { return svUpgradeRoleReady && (myRoleActions === null ? false : ids.some(id => myRoleActions.has(id))); }
function canManage() { return svUpgradeRoleReady && (myRole === 'admin' || myRole === 'manager' || assignedAnyRoleAction(['accounts.manage','machine.reboot','machine.terminal','machine.files','machine.web','agent.upgrade','machine.group','jdk.manage','operations.cancel'])); }
function canMachineWeb() { return assignedRoleAction('machine.web', myRole === 'admin' || myRole === 'manager'); }
function canMachineFiles() { return assignedRoleAction('machine.files', myRole === 'admin' || myRole === 'manager'); }
// One operation per kind of service that can be added (each button of "添加服务").
const serviceAddActionIDs = ['service.add','service.add.nacos','service.add.cache','service.add.storage','service.add.container','service.add.tomcat','service.add.existing'];
function canServiceOperate() { return svUpgradeRoleReady && (myRole === 'admin' || myRole === 'manager' || myRole === 'operator' || myRole === 'developer' || assignedAnyRoleAction([...serviceAddActionIDs,'service.edit','service.control','service.jar','service.file','service.backup','service.logs','service.console'])); }
// Any kind, or the given one.
function canAddService(kind) {
  if (kind) return assignedRoleAction(kind, canServiceOperate());
  return svUpgradeRoleReady && (myRoleActions === null ? canServiceOperate() : serviceAddActionIDs.some(id => myRoleActions.has(id)));
}
function canAddMachine() { return assignedRoleAction('machine.add', canOperate() || myRole === 'developer'); }
function canProxyOperate() { return roleMenuAllowed('proxy') && assignedRoleAction('proxy.manage', canManage() || myRole === 'developer'); }
function canManageFilesAndBackups() { return assignedRoleAction('service.file', canServiceOperate()) || assignedRoleAction('service.backup', canServiceOperate()); }
function canRebootMachine() { return assignedRoleAction('machine.reboot', canManage()); }
function canManageAccounts() { return roleMenuAllowed('accounts') && assignedRoleAction('accounts.manage', canManage()); }
function nodeGroupsAdmin() { return assignedRoleAction('machine.group', canManage()) && (myRole === 'admin' || myAllNodes); }
// The task list and the operation record follow the "操作任务与审计" menu,
// as the server decides; cancelling needs its own operation. (Helpers the home
// page uses live here: /api/me may answer before later scripts load.)
function canReadOperations() { return svUpgradeRoleReady && roleMenuAllowed('operations'); }
// Child servers are listed to the administrator and managers who see every
// machine, as the server decides.
function canSeeChildren() { return svUpgradeRoleReady && (myRole === 'admin' || myRole === 'manager' && myAllNodes); }
// The controller that owns a machine: "" here, or the child path before its
// last "~". Cross-machine work stays within one controller.
function nodeOwner(id) { const text = String(id || ''), at = text.lastIndexOf('~'); return at < 0 ? '' : text.slice(0, at); }
// Deploying a JAR to other machines at once is done by this controller for its
// own machines only, and only between machines of one group: ungrouped
// machines are deployed one by one.
function jarSyncTarget(node, sourceId) {
  const source = nodes.find(item => item.id === sourceId);
  return !!source && !!source.group_id && node.id !== sourceId && node.online && !nodeOwner(sourceId) && !nodeOwner(node.id) && node.group_id === source.group_id;
}
// The name shown for a group; "" while the groups are not read yet.
function nodeGroupLabel(groupId) {
  const group = groupId && nodeGroups.find(item => item.id === groupId);
  return group ? group.name : '';
}
// Deleting a service: the developer role edits services but may not delete them.
function canRemoveService() { return assignedRoleAction('service.edit', canOperate()) && myRole !== 'developer'; }
// Downloading a service's file, as the server allows it: the 文件与备份 menu
// together with uploading files or managing backups.
function canDownloadServiceFiles() { return roleMenuAllowed('files') && canManageFilesAndBackups(); }
function canOperate() { return svUpgradeRoleReady && (myRole === 'admin' || myRole === 'manager' || myRole === 'operator' || assignedAnyRoleAction(['machine.add','machine.remove',...serviceAddActionIDs,'service.edit','service.control','service.jar','service.file','service.backup'])); }

async function refreshNodeGroups(force = false) {
  if ((nodeGroupsLoading || nodeGroupOrderSyncing) && !force) return false;
  const ticket = ++nodeGroupsRead, epoch = nodeGroupsReadEpoch;
  let applied = false;
  nodeGroupsLoading = true;
  try {
    const result = await api('GET', '/api/node-groups');
    if (!result || !Array.isArray(result.groups)) throw new Error('分组数据格式不正确');
    if (epoch !== nodeGroupsReadEpoch) return false;
    if (ticket < nodeGroupsAppliedRead) return true;
    nodeGroupsAppliedRead = ticket; applied = true; nodeGroupsLoaded = true; nodeGroupOrderNeedsRefresh = false;
    nodeGroups = result.groups.filter(group => group && typeof group.id === 'string' && group.id && typeof group.name === 'string');
    nodeGroupsError = '';
    return true;
  } catch (e) {
    if (epoch === nodeGroupsReadEpoch && ticket >= nodeGroupsAppliedRead) { nodeGroupsError = e.message; applied = true; }
    return false;
  } finally {
    if (ticket === nodeGroupsRead) nodeGroupsLoading = false;
    if (epoch === nodeGroupsReadEpoch && (applied || ticket === nodeGroupsRead)) renderNodes();
  }
}

function storeNodeGroupCollapsed() {
  try { localStorage.setItem('jp_node_groups_collapsed', JSON.stringify([...nodeGroupsCollapsed])); } catch (e) {}
}

function updateNodeGroupOptions(initial) {
  if (!nodeGroupEditor || nodeGroupEditor.mode !== 'move') return;
  const select = document.getElementById('nodeMoveGroupSelect'), value = initial === undefined ? select.value : initial;
  const signature = JSON.stringify(nodeGroups.map(group => [group.id, group.name]));
  if (select.dataset.groups !== signature || initial !== undefined) {
    const oldLabel = select.selectedOptions.length ? select.selectedOptions[0].textContent : '原分组';
    select.innerHTML = '<option value="">未分组（根目录）</option>' + nodeGroups.map(group => `<option value="${esc(group.id)}">${esc(group.name)}</option>`).join('');
    if (value && !nodeGroups.some(group => group.id === value)) {
      const option = document.createElement('option'); option.value = value; option.textContent = oldLabel + '（已不可用，请重新选择）'; option.disabled = true; select.appendChild(option);
    }
    select.value = value;
    select.dataset.groups = signature;
  }
}

function renderNodeGroupControls() {
  const admin = nodeGroupsAdmin();
  document.getElementById('sidebarTools').hidden = !canAddMachine() && !admin;
  document.getElementById('addNodeBtn').hidden = !canAddMachine();
  document.getElementById('newNodeGroupBtn').hidden = !admin;
  document.getElementById('newNodeGroupBtn').disabled = nodeGroupWriteBusy;
  const reset = document.getElementById('resetNodeGroupOrderBtn');
  reset.hidden = !admin || nodeGroups.length < 2; reset.disabled = !!nodeGroupOrderUnavailable(); reset.title = nodeGroupOrderUnavailable() || '恢复自定义分组的默认名称顺序；根目录始终在顶部';
  const error = document.getElementById('nodeGroupError');
  error.hidden = !nodeGroupsError;
  error.textContent = nodeGroupsError ? '读取分组失败：' + nodeGroupsError + '。已知分组保留，其余机器显示在未分组中。' : '';
  const form = document.getElementById('nodeGroupEditor');
  form.hidden = !admin || !nodeGroupEditor;
  ['nodeGroupSaveBtn', 'nodeGroupCancelBtn', 'nodeGroupNameInput', 'nodeMoveGroupSelect'].forEach(id => { document.getElementById(id).disabled = nodeGroupWriteBusy || !admin; });
  document.getElementById('nodeGroupSaveBtn').textContent = nodeGroupWriteBusy ? '正在保存…' : '保存';
  if (nodeGroupEditor) updateNodeGroupOptions();
}

function openNodeGroupEditor(mode, id = '') {
  if (!nodeGroupsAdmin()) { toast('仅管理账号可管理节点分组。', true); return; }
  if (nodeGroupWriteBusy) { toast('分组修改正在进行，请稍候。', true); return; }
  const group = nodeGroups.find(item => item.id === id), node = nodes.find(item => item.id === id);
  if (mode === 'rename' && !group || mode === 'move' && !node) return;
  nodeGroupEditor = { mode, id };
  document.getElementById('nodeGroupEditorTitle').textContent = mode === 'create' ? '新建分组' : mode === 'rename' ? '重命名分组' : '移动机器：' + (node.label || node.name || id);
  document.getElementById('nodeGroupNameField').hidden = mode === 'move';
  document.getElementById('nodeMoveGroupField').hidden = mode !== 'move';
  document.getElementById('nodeGroupNameInput').value = mode === 'rename' ? group.name : '';
  document.getElementById('nodeGroupMessage').textContent = '';
  if (mode === 'move') updateNodeGroupOptions(node.group_id || '');
  renderNodeGroupControls();
  const input = document.getElementById(mode === 'move' ? 'nodeMoveGroupSelect' : 'nodeGroupNameInput');
  input.focus(); input.scrollIntoView({ block: 'nearest' });
}

function closeNodeGroupEditor() {
  if (nodeGroupWriteBusy) return;
  nodeGroupEditor = null; renderNodeGroupControls();
}

function invalidateNodeGroupReads() {
  nodeGroupsReadEpoch++; nodesReadEpoch++;
  // Requests from the previous generation may never complete; do not let their
  // loading flag suppress reads for the state after a successful mutation.
  nodeGroupsLoading = false;
}

async function saveNodeGroupEditor() {
  if (!nodeGroupsAdmin()) { toast('仅管理账号可管理节点分组。', true); return; }
  if (!nodeGroupEditor || nodeGroupWriteBusy) return;
  const target = nodeGroupEditor, name = document.getElementById('nodeGroupNameInput').value.trim(), groupId = document.getElementById('nodeMoveGroupSelect').value;
  const fail = message => { document.getElementById('nodeGroupMessage').textContent = message; toast(message, true); };
  if (target.mode !== 'move' && !name) { fail('请填写分组名称。'); document.getElementById('nodeGroupNameInput').focus(); return; }
  if (target.mode === 'move' && (groupId && !nodeGroups.some(group => group.id === groupId))) { fail('目标分组已不可用，请重新选择。'); return; }
  if (target.mode === 'move' && !nodes.some(node => node.id === target.id)) { fail('目标机器已不在列表中，请重新选择。'); return; }
  nodeGroupWriteBusy = true; invalidateNodeGroupReads(); renderNodes();
  try {
    const path = target.mode === 'create' ? '/api/node-groups' : target.mode === 'rename' ? '/api/node-groups/' + encodeURIComponent(target.id) + '/rename' : '/api/nodes/' + encodeURIComponent(target.id) + '/group';
    const result = await api('POST', path, target.mode === 'move' ? { group_id: groupId } : { name });
    if (target.mode === 'create' && result && result.group && !nodeGroups.some(group => group.id === result.group.id)) nodeGroups.push(result.group);
    if (nodeGroupEditor === target) nodeGroupEditor = null;
    toast(target.mode === 'move' ? '机器分组已更新' : target.mode === 'create' ? '分组已创建' : '分组名称已更新');
    invalidateNodeGroupReads();
    await Promise.all([refreshNodeGroups(true), refresh()]);
  } catch (e) { invalidateNodeGroupReads(); if (nodeGroupEditor === target) fail('保存失败：' + e.message); }
  finally { nodeGroupWriteBusy = false; renderNodes(); }
}

async function deleteNodeGroup(id) {
  if (!nodeGroupsAdmin()) { toast('仅管理账号可管理节点分组。', true); return; }
  if (nodeGroupWriteBusy) return;
  const group = nodeGroups.find(item => item.id === id);
  if (!group) return;
  const count = nodes.filter(node => node.group_id === id).length;
  if (!confirm(`删除分组“${group.name}”？\n组内 ${count} 台机器将返回未分组（根目录），不会删除机器或影响正在运行的服务。`)) return;
  nodeGroupWriteBusy = true; invalidateNodeGroupReads(); renderNodes();
  try {
    await api('POST', '/api/node-groups/' + encodeURIComponent(id) + '/delete', {});
    nodeGroups = nodeGroups.filter(item => item.id !== id); nodeGroupsCollapsed.delete(id); storeNodeGroupCollapsed();
    toast('分组已删除，机器已返回未分组');
    invalidateNodeGroupReads();
    await Promise.all([refreshNodeGroups(true), refresh()]);
  } catch (e) { invalidateNodeGroupReads(); toast('删除分组失败：' + e.message, true); }
  finally { nodeGroupWriteBusy = false; renderNodes(); }
}

function nodeOrderMembers(groupId) {
  return nodes.filter(node => !node.child && (node.group_id || '') === groupId).map(node => node.id);
}

function nodeOrderUnavailable(groupId) {
  const known = new Set(nodeGroups.map(group => group.id));
  return !nodeGroupsAdmin() ? '仅管理账号可调整机器顺序。'
    : document.getElementById('nodeSearch').value.trim() ? '搜索期间不能调整顺序，请先清空搜索。'
    : nodeGroupWriteBusy ? '分组修改或排序正在保存，请稍候。'
    : nodeOrderNeedsRefresh ? '尚未读到控制端最新顺序，请先刷新后重试。'
    : groupId && !known.has(groupId) ? '分组信息已变化，请刷新后重试。'
    : !groupId && nodes.some(node => node.group_id && !known.has(node.group_id)) ? '分组信息未同步完整，暂不能调整根目录顺序。' : '';
}

function updateNodeOrderHint() {
  const hint = document.getElementById('nodeOrderHint');
  hint.hidden = !nodeGroupsAdmin() || !(nodeGroupOrderSaving || nodeOrderSaving || document.getElementById('nodeSearch').value.trim());
  hint.textContent = nodeGroupOrderSaving ? '正在保存分组顺序…' : nodeOrderSaving ? '正在保存机器顺序…' : document.getElementById('nodeSearch').value.trim()
    ? '搜索期间不能调整顺序，请先清空搜索。'
    : '拖动 ↕ 手柄或按 Alt+↑/↓ 调整顺序。';
}

function clearNodeDropMarks() {
  document.querySelectorAll('#nodeList .node-drop-before,#nodeList .node-drop-after').forEach(row => row.classList.remove('node-drop-before', 'node-drop-after'));
}

function finishNodeDrag(render = true) {
  if (!nodeDrag) return;
  nodeDrag = null; clearNodeDropMarks();
  document.querySelectorAll('#nodeList .node-dragging').forEach(row => row.classList.remove('node-dragging'));
  if (render) renderNodes();
}

function startNodeDrag(event) {
  const handle = event.currentTarget, id = handle.dataset.nodeId, group = handle.dataset.groupId;
  const reason = nodeOrderUnavailable(group), order = nodeOrderMembers(group);
  if (reason || handle.disabled || order.length < 2 || !order.includes(id)) { event.preventDefault(); if (reason) toast(reason, true); return; }
  finishNodeGroupDrag(false);
  nodeDrag = { id, group, order };
  handle.closest('.node').classList.add('node-dragging');
  event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('application/x-jarpilot-node', id);
  event.dataTransfer.setData('text/plain', id);
}

function nodeDragOver(event) {
  if (!nodeDrag || nodeOrderUnavailable(nodeDrag.group)) return;
  const row = event.target.closest('.node[data-node-id]');
  clearNodeDropMarks();
  if (!row || row.dataset.groupId !== nodeDrag.group || row.dataset.nodeId === nodeDrag.id) return;
  event.preventDefault(); event.dataTransfer.dropEffect = 'move';
  const bounds = row.getBoundingClientRect();
  row.classList.add(event.clientY < bounds.top + bounds.height / 2 ? 'node-drop-before' : 'node-drop-after');
}

async function submitNodeOrder(group, order, focusId, snapshot) {
  const reason = nodeOrderUnavailable(group);
  if (reason) { toast(reason, true); return; }
  if (snapshot && JSON.stringify(nodeOrderMembers(group)) !== JSON.stringify(snapshot)) {
    toast('分组成员或机器顺序已变化，请刷新后重新排序。', true); await refresh(); return;
  }
  const selected = selId, name = group ? (nodeGroups.find(item => item.id === group) || {}).name || group : '根目录';
  nodeGroupWriteBusy = true; nodeOrderSaving = true; nodesReadEpoch++;
  renderNodes();
  let error = null;
  try {
    await api('POST', '/api/node-groups/order', { group_id: group, node_ids: order });
  } catch (e) { error = e; }
  // Read the authoritative order on both success and failure; never leave a local guess applied.
  nodesReadEpoch++; nodeOrderSyncing = true;
  const refreshed = await refresh(true);
  nodeOrderSyncing = false; nodeOrderNeedsRefresh = !refreshed;
  nodeGroupWriteBusy = false; nodeOrderSaving = false; renderNodes();
  if (error) toast('保存“' + name + '”顺序失败：' + error.message + (refreshed ? '。已刷新控制端实际顺序，请重试。' : '。读取最新顺序失败，请刷新后重试。'), true);
  else toast((order.length ? '已保存“' + name + '”的机器顺序' : '“' + name + '”已恢复默认名称顺序') + (refreshed ? '' : '；读取最新顺序失败，请刷新。'), !refreshed);
  const active = document.activeElement;
  if (focusId && selected === selId && (active === document.body || active && active.matches('.node-drag-handle'))) {
    const handle = [...document.querySelectorAll('.node-drag-handle')].find(button => button.dataset.nodeId === focusId && button.dataset.groupId === group);
    if (handle && !handle.disabled) handle.focus({ preventScroll: true });
  }
}

async function dropNode(event) {
  if (!nodeDrag) return;
  event.preventDefault(); event.stopPropagation();
  const drag = nodeDrag, row = event.target.closest('.node[data-node-id]');
  const group = event.target.closest('.node-group');
  const after = row && event.clientY >= row.getBoundingClientRect().top + row.getBoundingClientRect().height / 2;
  finishNodeDrag(false);
  if (!row || row.dataset.groupId !== drag.group) {
    renderNodes(); if (group && group.dataset.groupId !== drag.group) toast('只能在同一分组内排序；跨组请使用机器旁的“分组”按钮。', true); return;
  }
  if (row.dataset.nodeId === drag.id) { renderNodes(); return; }
  const order = drag.order.filter(id => id !== drag.id), at = order.indexOf(row.dataset.nodeId);
  if (at < 0) { renderNodes(); return; }
  order.splice(at + (after ? 1 : 0), 0, drag.id);
  if (JSON.stringify(order) === JSON.stringify(drag.order)) { renderNodes(); return; }
  await submitNodeOrder(drag.group, order, drag.id, drag.order);
}

async function nodeOrderKey(event) {
  if (!event.altKey || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return;
  event.preventDefault(); event.stopPropagation();
  const handle = event.currentTarget, group = handle.dataset.groupId, id = handle.dataset.nodeId, reason = nodeOrderUnavailable(group);
  if (reason || handle.disabled) { if (reason) toast(reason, true); return; }
  const snapshot = nodeOrderMembers(group), index = snapshot.indexOf(id), next = index + (event.key === 'ArrowUp' ? -1 : 1);
  if (index < 0 || next < 0 || next >= snapshot.length) return;
  const order = snapshot.slice(); [order[index], order[next]] = [order[next], order[index]];
  await submitNodeOrder(group, order, id, snapshot);
}

function nodeGroupOrderUnavailable() {
  return !nodeGroupsAdmin() ? '仅管理账号可调整分组顺序。'
    : document.getElementById('nodeSearch').value.trim() ? '搜索期间不能调整分组顺序，请先清空搜索。'
    : nodeGroupWriteBusy ? '分组修改或排序正在保存，请稍候。'
    : !nodeGroupsLoaded || nodeGroupsError || nodeGroupOrderNeedsRefresh ? '尚未读到完整分组信息，请先刷新后重试。' : '';
}

function finishNodeGroupDrag(render = true) {
  if (!nodeGroupDrag) return;
  nodeGroupDrag = null;
  document.querySelectorAll('#nodeList .group-dragging,#nodeList .group-drop-before,#nodeList .group-drop-after').forEach(group => group.classList.remove('group-dragging', 'group-drop-before', 'group-drop-after'));
  if (render) renderNodes();
}

function startNodeGroupDrag(event) {
  const handle = event.currentTarget, id = handle.dataset.groupId, reason = nodeGroupOrderUnavailable(), order = nodeGroups.map(group => group.id);
  if (reason || handle.disabled || !id || !order.includes(id) || order.length < 2) { event.preventDefault(); if (reason) toast(reason, true); return; }
  finishNodeDrag(false); nodeGroupDrag = { id, order };
  handle.closest('.node-group').classList.add('group-dragging');
  event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('application/x-jarpilot-node-group', id); event.dataTransfer.setData('text/plain', id);
}

function nodeGroupDragOver(event) {
  if (!nodeGroupDrag || nodeGroupOrderUnavailable()) return;
  document.querySelectorAll('#nodeList .group-drop-before,#nodeList .group-drop-after').forEach(group => group.classList.remove('group-drop-before', 'group-drop-after'));
  const target = event.target.closest('.node-group');
  if (!target || !target.dataset.groupId || target.dataset.groupId === nodeGroupDrag.id) return;
  event.preventDefault(); event.dataTransfer.dropEffect = 'move';
  const bounds = target.querySelector('.node-group-head').getBoundingClientRect();
  target.classList.add(event.clientY < bounds.top + bounds.height / 2 ? 'group-drop-before' : 'group-drop-after');
}

async function submitNodeGroupOrder(order, focusId, snapshot) {
  const reason = nodeGroupOrderUnavailable();
  if (reason) { toast(reason, true); return; }
  if (snapshot && JSON.stringify(nodeGroups.map(group => group.id)) !== JSON.stringify(snapshot)) {
    toast('分组列表或顺序已变化，请刷新后重新排序。', true); await refreshNodeGroups(true); renderNodes(); return;
  }
  const selected = selId;
  nodeGroupWriteBusy = true; nodeGroupOrderSaving = true; nodeGroupsReadEpoch++; renderNodes();
  let error = null;
  try { await api('POST', '/api/node-groups/group-order', { group_ids: order }); }
  catch (e) { error = e; }
  nodeGroupsReadEpoch++; nodeGroupOrderSyncing = true;
  const refreshed = await refreshNodeGroups(true);
  nodeGroupOrderSyncing = false; nodeGroupOrderNeedsRefresh = !refreshed;
  nodeGroupWriteBusy = false; nodeGroupOrderSaving = false; renderNodes();
  if (error) toast('保存分组顺序失败：' + error.message + (refreshed ? '。已刷新控制端实际顺序，请重试。' : '。读取最新分组失败，请刷新后重试。'), true);
  else toast((order.length ? '分组顺序已保存' : '分组已恢复默认名称顺序') + (refreshed ? '' : '；读取最新分组失败，请刷新。'), !refreshed);
  const active = document.activeElement;
  if (focusId && selected === selId && (active === document.body || active && active.matches('.node-group-drag-handle'))) {
    const handle = [...document.querySelectorAll('.node-group-drag-handle')].find(button => button.dataset.groupId === focusId);
    if (handle && !handle.disabled) handle.focus({ preventScroll: true });
  }
}

async function dropNodeGroup(event) {
  if (!nodeGroupDrag) return;
  event.preventDefault(); event.stopPropagation();
  const drag = nodeGroupDrag, target = event.target.closest('.node-group');
  const bounds = target && target.querySelector('.node-group-head').getBoundingClientRect(), after = bounds && event.clientY >= bounds.top + bounds.height / 2;
  finishNodeGroupDrag(false);
  if (!target || !target.dataset.groupId) { renderNodes(); if (target) toast('根目录固定在顶部，不能参与分组排序。', true); return; }
  if (target.dataset.groupId === drag.id) { renderNodes(); return; }
  const order = drag.order.filter(id => id !== drag.id), index = order.indexOf(target.dataset.groupId);
  if (index < 0) { renderNodes(); return; }
  order.splice(index + (after ? 1 : 0), 0, drag.id);
  if (JSON.stringify(order) === JSON.stringify(drag.order)) { renderNodes(); return; }
  await submitNodeGroupOrder(order, drag.id, drag.order);
}

async function nodeGroupOrderKey(event) {
  if (!event.altKey || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return;
  event.preventDefault(); event.stopPropagation();
  const id = event.currentTarget.dataset.groupId, reason = nodeGroupOrderUnavailable();
  if (reason || event.currentTarget.disabled) { if (reason) toast(reason, true); return; }
  const snapshot = nodeGroups.map(group => group.id), index = snapshot.indexOf(id), next = index + (event.key === 'ArrowUp' ? -1 : 1);
  if (index < 0 || next < 0 || next >= snapshot.length) return;
  const order = snapshot.slice(); [order[index], order[next]] = [order[next], order[index]];
  await submitNodeGroupOrder(order, id, snapshot);
}

document.getElementById('nodeList').addEventListener('dragover', nodeDragOver);
document.getElementById('nodeList').addEventListener('drop', dropNode);
document.getElementById('nodeList').addEventListener('dragover', nodeGroupDragOver);
document.getElementById('nodeList').addEventListener('drop', dropNodeGroup);
document.addEventListener('dragend', () => finishNodeDrag());
document.addEventListener('dragend', () => finishNodeGroupDrag());
document.addEventListener('keydown', event => { if (event.key === 'Escape' && nodeDrag) finishNodeDrag(); });
document.addEventListener('keydown', event => { if (event.key === 'Escape' && nodeGroupDrag) finishNodeGroupDrag(); });
window.addEventListener('blur', () => finishNodeDrag());
window.addEventListener('blur', () => finishNodeGroupDrag());

document.getElementById('nodeList').addEventListener('click', event => {
  const action = event.target.closest('[data-group-action], [data-node-action]');
  if (!action) return;
  event.preventDefault(); event.stopPropagation();
  if (action.disabled) return;
  const id = action.dataset.groupId;
  if (action.dataset.groupAction === 'toggle') {
    if (document.getElementById('nodeSearch').value.trim()) return;
    if (nodeGroupsCollapsed.has(id)) nodeGroupsCollapsed.delete(id); else nodeGroupsCollapsed.add(id);
    storeNodeGroupCollapsed(); renderNodes();
  } else if (action.dataset.groupAction === 'rename') openNodeGroupEditor('rename', id);
  else if (action.dataset.groupAction === 'delete') deleteNodeGroup(id);
  else if (action.dataset.groupAction === 'reset-order') submitNodeOrder(id, []);
  else if (action.dataset.nodeAction === 'move') openNodeGroupEditor('move', action.dataset.nodeId);
  else if (action.dataset.nodeAction === 'label') editNodeLabel(action.dataset.nodeId);
  else if (action.dataset.nodeAction === 'remove') { const node = nodes.find(item => item.id === action.dataset.nodeId); if (node) removeNode(node.id, node.name); }
}, true);

// While text is selected in a region, the periodic refreshes leave that
// region alone, so that what is being copied is not replaced under the
// selection; the next tick after it is cleared catches up. Refreshes after an
// action the user took still run.
function selectingIn(...elements) {
  const selection = window.getSelection && window.getSelection();
  if (!selection || selection.isCollapsed || !selection.rangeCount || !String(selection).trim()) return false;
  return elements.some(element => {
    if (!element || !element.isConnected) return false;
    for (let i = 0; i < selection.rangeCount; i++) {
      try { if (selection.getRangeAt(i).intersectsNode(element)) return true; } catch (e) { /* detached */ }
    }
    return false;
  });
}

async function refresh(forceNodeOrder = false, periodic = false) {
  if (nodeOrderSyncing && !forceNodeOrder) return false;
  const ticket = ++nodesReadTicket, epoch = nodesReadEpoch;
  refreshNodeGroups();
  try {
    const result = await api('GET', '/api/nodes');
    if (epoch !== nodesReadEpoch) return false;
    if (ticket < nodesAppliedRead) return true;
    nodesAppliedRead = ticket;
    nodes = result;
    rememberServiceMetrics(result);
    if (selId && !nodes.some(n => n.id === selId)) { closeDrawers(); selId = null; builtFor = null; }
    nodeOrderNeedsRefresh = false;
    const online = nodes.filter(n => n.online).length;
    document.getElementById('summary').textContent = `节点 ${nodes.length} 台，在线 ${online} 台`;
    const keepList = periodic && selectingIn(document.getElementById('nodeList'));
    const keepMain = periodic && selectingIn(document.getElementById('main'));
    if (!keepList) renderNodes();
    if (keepMain) return true;
    renderMain();
    if (selId && nodes.some(n => n.id === selId && n.online && n.reboot_control)) loadMachineRebootStatus(selId);
    // 选中节点时顺带刷新反代运行状态（PID/端口）
    if (selId && nodes.find(x => x.id === selId && x.online)) loadNgRow(true);
    return true;
  } catch (e) {
    if (epoch === nodesReadEpoch && ticket >= nodesAppliedRead) document.getElementById('summary').textContent = '连接失败: ' + e.message;
    return false;
  }
}

function renderNodes() {
  const el = document.getElementById('nodeList');
  renderNodeGroupControls();
  updateNodeOrderHint();
  if (nodeGroupDrag) {
    if (!nodeGroupOrderUnavailable()) return;
    finishNodeGroupDrag(false);
  }
  if (nodeDrag) {
    if (!nodeOrderUnavailable(nodeDrag.group)) return;
    finishNodeDrag(false);
  }
  const focusedNode = document.activeElement && document.activeElement.matches('.node-drag-handle') ? document.activeElement.dataset.nodeId : null;
  const focusedGroup = document.activeElement && document.activeElement.matches('.node-group-drag-handle') ? document.activeElement.dataset.groupId : null;
  const nq = (document.getElementById('nodeSearch') ? document.getElementById('nodeSearch').value.trim().toLowerCase() : '');
  const known = new Set(nodeGroups.map(group => group.id)), admin = nodeGroupsAdmin();
  const nodeHTML = (n, groupId) => {
    const svcs = n.services || [];
    const run = svcs.filter(s => s.state === 'running').length;
    const badList = svcs.filter(s => s.state === 'failed' || s.healthy === false).map(s => s.name);
    const warn = n.online && badList.length
      ? `<span title="异常服务: ${esc(badList.join('、'))}" style="color:var(--bad);margin-left:2px">⚠</span>` : '';
    const rm = n.online || !assignedRoleAction('machine.remove', canOperate()) || (n.child && !n.child.server_online) ? '' :
      `<span class="rmnode" title="从列表移除该离线节点" data-node-action="remove" data-node-id="${esc(n.id)}">✕</span>`;
    const ed = assignedRoleAction('machine.add', canOperate()) ? `<span class="ednode" title="设置中文名/备注" data-node-action="label" data-node-id="${esc(n.id)}">✎</span>` : '';
    const move = admin && !n.child ? `<button class="node-move-btn" type="button" data-node-action="move" data-node-id="${esc(n.id)}" ${nodeGroupWriteBusy ? 'disabled' : ''}>分组</button>` : '';
    const orderReason = nodeOrderUnavailable(groupId) || (nodeOrderMembers(groupId).length < 2 ? '当前分组至少需要两台机器才能调整顺序。' : '');
    const drag = admin && !n.child ? `<button class="node-drag-handle" type="button" data-node-action="order-handle" data-node-id="${esc(n.id)}" data-group-id="${esc(groupId)}" draggable="${!orderReason}" ${orderReason ? 'disabled' : ''} title="${esc(orderReason || '拖动在本组内排序；Alt+↑/↓调整顺序')}" aria-label="${esc('调整机器 ' + n.name + ' 的顺序')}" ondragstart="startNodeDrag(event)" ondragend="finishNodeDrag()" onkeydown="nodeOrderKey(event)">↕</button>` : '';
    const inlineID = esc(JSON.stringify(String(n.id)).slice(1, -1).replace(/'/g, "\\'"));
    const displayName = n.label || n.name;
    return `<div class="node ${n.id === selId ? 'sel' : ''}" data-node-id="${esc(n.id)}" data-group-id="${esc(groupId)}" title="节点 ID：${esc(n.id)}" onclick="selNode('${inlineID}')">
      <div class="node-top">${drag}<div class="node-title"><span class="dot ${n.online ? 'on' : ''}" title="${n.online ? '在线' : '离线'}"></span><span class="node-name" title="${n.label ? '备注：' + esc(n.label) + '；主机名：' : '主机名：'}${esc(n.name)}">${esc(displayName)}</span></div><div class="node-actions">${ed}${rm}${move}</div></div>
      <div class="node-facts">
        <span class="node-fact" title="IP：${esc(n.ip || '未知')}">${esc(n.ip || 'IP 未知')}</span>
        <span class="node-latency ${nodeLatencyClass(n)}" title="${esc(nodeLatencyText(n))}；控制通道请求往返时间，每 10 秒测量一次">${esc(nodeLatencyText(n))}</span>
        <span class="node-fact" title="系统：${esc(n.os)}/${esc(n.arch)}">${esc(n.os)}/${esc(n.arch)}</span>
        <span title="${warn ? '异常服务：' + esc(badList.join('、')) : '运行中的服务 / 服务总数'}" style="white-space:nowrap">服务 ${run}/${svcs.length}${warn}</span>
      </div>
      ${!n.child && n.group_id && !known.has(n.group_id) ? '<div class="node-group-note">分组信息待同步</div>' : ''}
      ${n.child && (n.child.path.length > 1 || n.child.group) ? `<div class="node-group-note" title="所属下级控制端与分组">${esc([n.child.path.slice(1).join(' / '), n.child.group].filter(Boolean).join(' · '))}</div>` : ''}
    </div>`;
  };
  const localNodes = nodes.filter(node => !node.child);
  const localHTML = [{ id: '', name: '根目录' }, ...nodeGroups].map(group => {
    const members = localNodes.filter(node => (known.has(node.group_id) ? node.group_id : '') === group.id);
    const groupMatch = nq && group.name.toLowerCase().includes(nq);
    const shown = nq && !groupMatch ? members.filter(node => [node.name, node.label, node.ip].join(' ').toLowerCase().includes(nq)) : members;
    if (nq && !groupMatch && !shown.length) return '';
    const expanded = !!nq || !nodeGroupsCollapsed.has(group.id);
    const orderReason = nodeOrderUnavailable(group.id);
    const groupOrderReason = nodeGroupOrderUnavailable() || (nodeGroups.length < 2 ? '至少需要两个自定义分组才能调整分组顺序。' : '');
    const groupDrag = group.id && admin ? `<button class="node-group-drag-handle" type="button" data-group-action="order-handle" data-group-id="${esc(group.id)}" draggable="${!groupOrderReason}" ${groupOrderReason ? 'disabled' : ''} title="${esc(groupOrderReason || '拖动调整分组顺序；Alt+↑/↓也可移动，根目录固定在顶部')}" aria-label="${esc('调整分组 ' + group.name + ' 的顺序')}" ondragstart="startNodeGroupDrag(event)" ondragend="finishNodeGroupDrag()" onkeydown="nodeGroupOrderKey(event)">↕</button>` : '';
    const actions = admin ? `<span class="node-group-actions"><button type="button" data-group-action="reset-order" data-group-id="${esc(group.id)}" title="${esc(orderReason || '恢复默认机器名称顺序')}" aria-label="恢复默认机器名称顺序" ${orderReason ? 'disabled' : ''}>↺</button>${group.id ? `<button type="button" data-group-action="rename" data-group-id="${esc(group.id)}" title="重命名分组" ${nodeGroupWriteBusy ? 'disabled' : ''}>✎</button><button type="button" class="danger" data-group-action="delete" data-group-id="${esc(group.id)}" title="删除分组" ${nodeGroupWriteBusy ? 'disabled' : ''}>×</button>` : ''}</span>` : '';
    return `<section class="node-group" data-group-id="${esc(group.id)}"><div class="node-group-head">${groupDrag}
      <button type="button" class="node-group-toggle" data-group-action="toggle" data-group-id="${esc(group.id)}" aria-expanded="${expanded}"><span>${expanded ? '▾' : '▸'}</span><span class="node-group-name" title="${esc(group.name)}">${esc(group.name)}</span><span class="node-group-count">${nq ? shown.length + '/' : ''}${members.length}</span></button>${actions}</div>
      <div class="node-group-body" ${expanded ? '' : 'hidden'}>${shown.map(node => nodeHTML(node, group.id)).join('') || '<div class="node-group-note">暂无节点</div>'}</div></section>`;
  }).join('');
  el.innerHTML = (localHTML + childNodeSectionsHtml(nq, nodeHTML)) || '<div class="node-group-note">没有匹配的机器或分组</div>';
  if (focusedNode) { const handle = [...el.querySelectorAll('.node-drag-handle')].find(button => button.dataset.nodeId === focusedNode); if (handle && !handle.disabled) handle.focus({ preventScroll: true }); }
  else if (focusedGroup) { const handle = [...el.querySelectorAll('.node-group-drag-handle')].find(button => button.dataset.groupId === focusedGroup); if (handle && !handle.disabled) handle.focus({ preventScroll: true }); }
}

// Machines of child controllers: one collapsible section per child, after the
// local groups. Their order and groups belong to the child controller.
function childNodeSections() {
  const sections = new Map();
  for (const node of nodes) {
    if (!node.child) continue;
    if (!sections.has(node.child.id)) sections.set(node.child.id, { id: node.child.id, name: node.child.name, online: !!node.child.server_online, members: [] });
    sections.get(node.child.id).members.push(node);
  }
  return [...sections.values()];
}

function childNodeSectionsHtml(nq, nodeHTML) {
  return childNodeSections().map(section => {
    const key = 'child:' + section.id;
    const groupMatch = nq && section.name.toLowerCase().includes(nq);
    const shown = nq && !groupMatch ? section.members.filter(node => [node.name, node.label, node.ip, node.child.group, node.child.path.join(' ')].join(' ').toLowerCase().includes(nq)) : section.members;
    if (nq && !groupMatch && !shown.length) return '';
    const expanded = !!nq || !nodeGroupsCollapsed.has(key);
    const state = section.online ? '' : '<span class="tag failed" title="上级暂时连不上这个下级控制端，显示的是最后一次读到的状态">未连接</span>';
    return `<section class="node-group node-group-child" data-group-id="${esc(key)}"><div class="node-group-head">
      <button type="button" class="node-group-toggle" data-group-action="toggle" data-group-id="${esc(key)}" aria-expanded="${expanded}" title="下级控制端「${esc(section.name)}」的机器，操作经本控制端转发"><span>${expanded ? '▾' : '▸'}</span><span class="node-group-name">⇲ 下级 · ${esc(section.name)}</span>${state}<span class="node-group-count">${nq ? shown.length + '/' : ''}${section.members.length}</span></button></div>
      <div class="node-group-body" ${expanded ? '' : 'hidden'}>${shown.map(node => nodeHTML(node, key)).join('') || '<div class="node-group-note">暂无节点</div>'}</div></section>`;
  }).join('');
}

function childPathText(node) { return node.child ? node.child.path.join(' / ') : ''; }

// The Agent version a machine should run: its own controller's version.
function nodeExpectedVersion(node) { return node.child ? (node.child.owner_version || '') : svVersion; }

function nodeLatencyText(node) {
  if (!node.online) return '—';
  if (!node.latency_probe) return '待升级';
  if (node.latency_error) return '超时';
  if (node.latency_ms == null) return '测量中';
  return `${node.latency_ms}ms`;
}

function nodeLatencyClass(node) {
  if (!node.online || !node.latency_probe || node.latency_ms == null) return node.latency_error ? 'bad' : '';
  return node.latency_ms >= 500 ? 'bad' : node.latency_ms >= 100 ? 'slow' : 'good';
}

function selNode(id) {
  if (selId && selId !== id) serviceView(selId).reorderMode = false;
  if (selId !== id && (document.getElementById('serviceDrawer').classList.contains('open') || document.getElementById('updDrawer').classList.contains('open') || document.getElementById('ngDrawer').classList.contains('open') || document.getElementById('dbDrawer').classList.contains('open') || document.getElementById('nacosManageDrawer').classList.contains('open') || document.getElementById('machineEnvDrawer').classList.contains('open') || document.getElementById('systemTimeDrawer').classList.contains('open') || document.getElementById('terminalDrawer').classList.contains('open') || document.getElementById('diskDrawer').classList.contains('open') || document.getElementById('sysPkgDrawer').classList.contains('open') || document.getElementById('resourceTuneDrawer').classList.contains('open') || document.getElementById('machineFilesDrawer').classList.contains('open') || document.getElementById('machineWebDrawer').classList.contains('open') || document.getElementById('serviceMetricsDrawer').classList.contains('open'))) closeDrawers();
  selId = id; renderNodes(); renderMain();
  if (nodes.some(n => n.id === id && n.online && n.reboot_control)) loadMachineRebootStatus(id);
}

function goHome() {
  if (selId) serviceView(selId).reorderMode = false;
  closeDrawers();
  selId = null;
  builtFor = null;
  renderNodes();
  renderMain();
}

function openAddNode() {
  if (!canAddMachine()) return;
  goHome();
  dialOpen = true;
  renderDial();
  const input = document.getElementById('dialEp');
  if (input) input.focus();
}

async function editNodeLabel(id) {
  const n = nodes.find(x => x.id === id);
  const cur = (n && n.label) || '';
  const label = prompt(`设置机器 ${n ? n.name : id} 的中文名/备注（留空清除）`, cur);
  if (label === null) return;
  try {
    await api('POST', `/api/nodes/${id}/label`, { label: label.trim() });
    toast(label.trim() ? '已设置中文名' : '已清除中文名');
    refresh();
  } catch (e) { toast(e.message, true); }
}

async function removeNode(id, name) {
  if (!confirm(`将离线节点 ${name} 从列表移除？\n该机器的 agent 再次上线时会重新出现。`)) return;
  try {
    await api('DELETE', `/api/nodes/${id}`);
    if (selId === id) selId = null;
    toast(`已移除节点 ${name}`);
    refresh();
  } catch (e) { toast(e.message, true); }
}

// 主区域骨架只在切换节点时重建；定时刷新只更新表格和头部，避免清空用户正在填写的表单
let builtFor = null;

function renderMain() {
  if (serviceColumnResize) {
    if (serviceColumnResize.nodeId === selId && nodes.some(n => n.id === selId)) return;
    finishServiceColumnResize(false, false);
  }
  // A refresh must not replace the drag source before the browser delivers drop/dragend.
  if (serviceDrag) {
    if (serviceDrag.nodeId === selId && nodes.some(n => n.id === selId)) return;
    finishServiceDrag(false);
  }
  const focusedService = builtFor === selId && document.activeElement && document.activeElement.matches('#svcTbody .svc-drag-handle')
    ? document.activeElement.dataset.service : null;
  const focusedSelection = builtFor === selId && document.activeElement && document.activeElement.matches('#svcTbody .svc-select')
    ? document.activeElement.dataset.service : null;
  rememberDialDraft();
  rememberExistingDraft();
  syncExistingNode();
  syncServiceDrawerNode();
  if (eventsDrawerOpen()) renderHomeProblems();
  if (machinesDrawerOpen()) renderMachines(true);
  const el = document.getElementById('main');
  const n = nodes.find(x => x.id === selId);
  if (!n) {
    // 主页：单页展示，控制端信息在最上面
    if (builtFor !== '__home__') {
      builtFor = '__home__';
      el.innerHTML = homeHtml();
      watchServiceTableScroll(null);
      initSvHome();
      renderEvents();
      loadEvents();
      if (auditOpen) renderAudit();
      if (operationReadAt) renderOperationTasks();
    }
    renderHomeProblems();
    renderServerUpgrade();
    renderServerBackupSlot();
    renderBatchUp();
    renderDial();
    renderChildServers();
    renderMCP();
    if (canReadOperations()) loadOperations();
    return;
  }
  if (builtFor !== selId) {
    showAdd = false;
    el.innerHTML = `
    <div class="card node-info-island">
      <div class="node-info-head">
        <div class="node-info-title"><h2 id="nodeHead"></h2><div id="nodeMeta" class="node-meta"></div></div>
        <div class="machine-control-actions"><span id="nodeActions" class="node-actions-bar"></span>
          <span class="machine-sample-controls" data-role-menu="monitoring">
          <span class="lbl">采集频率</span>
          <select id="siSel" aria-label="采集频率" onchange="siChanged()">
            <option value="1000">1秒</option>
            <option value="3000">3秒</option>
            <option value="5000">5秒</option>
            <option value="10000">10秒</option>
            <option value="0">暂停</option>
          </select>
          <button id="siRefreshBtn" data-icon="↻" type="button" onclick="refreshSelectedMachine()" title="立即刷新这台机器的服务状态和 CPU、内存、磁盘信息">刷新</button>
          </span>
        </div>
      </div>
      <div class="sibar">
        <span id="siData" data-role-menu="monitoring" style="display:flex;flex-wrap:wrap;gap:6px 18px" aria-busy="true">${n.online ? infoTilesSkeleton(machineInfoTiles, '机器信息采集中…') : '<span class="lbl">节点离线，无法采集机器信息</span>'}</span>
      </div>
    </div>
    <div id="nodeTabs" class="page-tabs" role="tablist" aria-label="机器管理"></div>
    <div id="nodePanelServices" class="card service-list-island" role="tabpanel" data-role-menu="services">
      <div class="service-list-controls">
        <div class="service-filter">
          <input id="svcSearch" placeholder="搜索服务名或备注" aria-label="过滤服务" oninput="renderMain()">
          <span id="svcStateFilter" class="seg" role="group" aria-label="按状态筛选"></span>
        </div>
        <div class="service-order-controls">
          <span id="svcOrderHint" role="status" aria-live="polite" title="拖动服务名前的手柄可调整顺序，也能聚焦手柄后按 Alt + ↑ / ↓；显示顺序按机器保存在当前浏览器"></span>
          <button id="svcResetOrder" data-icon="↺" type="button" onclick="resetServiceOrder()">恢复默认顺序</button>
          <button id="svcResetWidths" data-icon="⇤" type="button" onclick="resetServiceColumnWidths()">恢复列宽</button>
          <button id="svcManualSort" data-icon="↕" type="button" onclick="setManualServiceOrder()">手动排序</button>
        </div>
      </div>
      <div id="svcSelectionBar" class="service-selection-toolbar" hidden>
        <span id="svcSelectedCount" role="status" aria-live="polite">已选 0 项</span>
        <button id="svcSelectedStart" data-icon="▶" onclick="batchAct('start', true)">启动所选</button>
        <button id="svcSelectedStop" data-icon="■" onclick="batchAct('stop', true)">停止所选</button>
        <button id="svcSelectedRestart" data-icon="↻" onclick="batchAct('restart', true)">重启所选</button>
        <button id="svcClearSelection" data-icon="×" onclick="clearServiceSelection()">清空选择</button>
      </div>
      <div class="service-table-scroll" tabindex="0" role="region" aria-label="服务列表，可横向滚动">
      <table id="serviceTable">
        <colgroup>${serviceColumns.map(column => `<col data-col="${column.key}">`).join('')}</colgroup>
        <thead><tr><th class="svc-check-column"><input id="svcSelectAll" type="checkbox" aria-label="全选当前筛选结果中的服务" onchange="toggleVisibleServiceSelection(this.checked)"></th>
          <th class="sortable" data-sort="name" tabindex="0" onclick="setSort('name')" onkeydown="serviceSortKey(event, 'name')">服务<span class="sind" id="si_name"></span></th>
          <th class="sortable" data-sort="state" tabindex="0" onclick="setSort('state')" onkeydown="serviceSortKey(event, 'state')"><span style="pointer-events:none">状态</span><span class="sind" id="si_state"></span><span class="help" title="等待重试：进程异常退出，稍后自动重启
已失败：连续多次重启失败，已放弃（可点“启动”重试）">?</span></th>
          <th>健康<span class="help" title="健康检查结果；未配置健康检查时显示 —">?</span></th>
          <th class="sortable" data-sort="pid" tabindex="0" onclick="setSort('pid')" onkeydown="serviceSortKey(event, 'pid')">PID<span class="sind" id="si_pid"></span></th>
          <th class="sortable" data-sort="port" tabindex="0" onclick="setSort('port')" onkeydown="serviceSortKey(event, 'port')"><span style="pointer-events:none">端口</span><span class="sind" id="si_port"></span><span class="help" title="健康检查使用的端口，悬停单元格看完整地址；未配置健康检查时显示 —">?</span></th>
          <th class="sortable" data-sort="mem_rss" tabindex="0" onclick="setSort('mem_rss')" onkeydown="serviceSortKey(event, 'mem_rss')">内存<span class="sind" id="si_mem_rss"></span></th>
          <th class="sortable" data-sort="uptime_sec" tabindex="0" onclick="setSort('uptime_sec')" onkeydown="serviceSortKey(event, 'uptime_sec')">运行时长<span class="sind" id="si_uptime_sec"></span></th>
          <th class="sortable" data-sort="restarts" tabindex="0" onclick="setSort('restarts')" onkeydown="serviceSortKey(event, 'restarts')"><span style="pointer-events:none">重启</span><span class="sind" id="si_restarts"></span><span class="help" title="被 Agent 自动拉起的次数（进程崩溃后自动重启会 +1）">?</span></th>
          <th>文件<span class="help" title="JAR 与前端目录，悬停查看完整路径">?</span></th>
          <th class="sortable" data-sort="updated_at" tabindex="0" onclick="setSort('updated_at')" onkeydown="serviceSortKey(event, 'updated_at')"><span style="pointer-events:none">最后更新</span><span class="sind" id="si_updated_at"></span><span class="help" title="后端程序与前端目录的最后修改时间，悬停查看精确到秒的时间与路径">?</span></th>
          <th class="svc-actions">操作</th></tr></thead>
        <tbody id="svcTbody" ondragover="serviceDragOver(event)" ondrop="serviceDrop(event)"></tbody>
      </table>
      </div>
    </div>
    <div id="nodePanelProxy" class="card" role="tabpanel" data-role-menu="proxy" hidden></div>
    <div id="dbWrap" role="tabpanel" data-role-menu="database" hidden></div>
    <div id="nodePanelHistory" class="card" role="tabpanel" data-role-menu="monitoring" hidden>${historyBoxHtml()}</div>`;
    builtFor = selId;
    initSiBar();
    renderNodeTabs(n);
    if (visibleNodeTab() === 'history') loadHistory();
    loadNgRow();
    loadJdks();
    if (roleMenuAllowed('database')) loadDBs();
  }
  const svcSort = serviceView(n.id);
  document.querySelector('.service-list-island')?.classList.toggle('reordering', !!svcSort.reorderMode);
  const selectedServices = selectedServiceNames(n.id);
  let svcs = orderedServices(n);
  const sq = (document.getElementById('svcSearch') ? document.getElementById('svcSearch').value.trim().toLowerCase() : '');
  if (sq) svcs = svcs.filter(s => (s.name + ' ' + (s.label || '')).toLowerCase().includes(sq));
  const filtered = sq || serviceFilterOf(n.id) !== 'all';
  svcs = svcs.filter(s => serviceFilterMatches(n.id, s));
  serviceSortKeys.forEach(k => {
    const el = document.getElementById('si_' + k);
    if (el) el.textContent = svcSort.key === k ? (svcSort.dir > 0 ? '▲' : '▼') : '';
    const heading = document.querySelector('#serviceTable th[data-sort="' + k + '"]');
    if (heading) heading.setAttribute('aria-sort', svcSort.key === k ? (svcSort.dir > 0 ? 'ascending' : 'descending') : 'none');
  });
  const dragBlocked = !svcSort.reorderMode ? '点击“手动排序”后可拖动。' : filtered ? '清空服务筛选后可拖动排序。' : svcSort.key ? '点击“手动排序”后可拖动排序。' : '';
  const manualButton = document.getElementById('svcManualSort');
  manualButton.setAttribute('aria-pressed', String(!!svcSort.reorderMode));
  manualButton.textContent = svcSort.reorderMode ? '完成' : '手动排序';
  manualButton.dataset.icon = svcSort.reorderMode ? '✓' : '↕';
  document.getElementById('svcOrderHint').textContent = svcSort.reorderMode && !svcSort.key ? '拖动“↕ 拖动”调整顺序 · Alt + ↑ / ↓ · 点击“完成”退出' : svcSort.key ? '当前按列排序' : '';
  document.getElementById('svcResetOrder').hidden = !svcSort.reorderMode && !svcSort.key && !svcSort.order.length;
  document.getElementById('svcResetWidths').hidden = !serviceColumnWidths;
  const rows = svcs.map(s => serviceRowHtml(n, s, selectedServices.has(s.name), dragBlocked)).join('');
  const nodeActionsOpen = document.getElementById('nodeActionsMenu')?.open && document.getElementById('nodeActionsMenu')?.dataset.node === n.id;
  document.getElementById('nodeHead').innerHTML = `<span>${esc(n.label || n.name)}</span>
    <span class="tag ${n.online ? 'running' : 'failed'}">${n.online ? '在线' : '离线'}</span>
    ${n.child ? `<span class="tag" title="这台机器由下级控制端管理，操作经本控制端转发，并受下级账号权限限制">下级 · ${esc(childPathText(n))}</span>${n.child.server_online ? '' : '<span class="tag failed" title="显示的是最后一次读到的状态">下级控制端未连接</span>'}` : ''}
    ${n.agent_upgrading ? '<span class="tag FAIL" title="此机器的 Agent 正在升级，程序更新等操作已暂停">Agent 升级中 · 操作暂停</span>' : ''}
    ${canRebootMachine() ? `<span id="machineRebootCountdown" class="warn-text" style="font-size:12px;font-weight:400"></span>` : ''}`;
  const meta = [n.label ? ['主机名', n.name] : null, n.child ? ['下级控制端', childPathText(n) + (n.child.owner_version ? ' · ' + n.child.owner_version : '')] : null, n.child && n.child.group ? ['下级分组', n.child.group] : null, ['IP', n.ip || '未知'], ['延迟', nodeLatencyText(n)], ['系统', `${n.os}/${n.arch}`], ['Agent', n.version || '未知'], ['ID', n.id], ['数据目录', n.data_dir]].filter(item => item && item[1]);
  document.getElementById('nodeMeta').innerHTML = meta.map(([label, value]) => `<span title="${esc(label + '：' + value)}"><i>${label}</i>${esc(value)}</span>`).join('');
  document.getElementById('nodeActions').innerHTML = `
    <button class="node-head-action node-head-log" data-icon="≡" ${n.online ? '' : 'disabled'} onclick="openLogs('@agent')">Agent 日志</button>
    <details id="nodeActionsMenu" class="node-more" data-node="${esc(n.id)}" ${nodeActionsOpen ? 'open' : ''}><summary class="node-head-action node-head-machine" data-icon="⚙">机器操作</summary><div class="node-more-menu">
      ${canMachineFiles() ? `<button data-role-action="machine.files" ${n.online && n.machine_files ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openMachineFiles()">机器文件</button>` : ''}
      ${assignedRoleAction('machine.terminal', canManage()) ? `<button id="terminalBtn" ${n.online && n.terminal_exec ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openTerminal()">终端</button>` : ''}
      ${assignedRoleAction('machine.terminal', canManage()) && n.os === 'linux' ? `<button data-role-action="machine.terminal" ${n.online && n.disk_mount ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openDisks()">磁盘与挂载</button>` : ''}
      ${assignedRoleAction('machine.terminal', canManage()) && n.os === 'linux' ? `<button id="sysPkgBtn" data-role-action="machine.terminal" ${n.online && n.system_packages ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openSystemPackages()">安装系统包</button>` : ''}
      ${canMachineWeb() ? `<button data-role-action="machine.web" onclick="closeNodeActionsMenu();openMachineWebDrawer()">网页代理</button>` : ''}
      ${assignedRoleAction('machine.env', canOperate()) ? `<button id="machineEnvBtn" ${n.online && n.machine_env ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openMachineEnv()">机器环境变量</button>` : ''}
      <button id="nodeExportConfig" class="node-config-action" type="button" onclick="closeNodeActionsMenu();exportNode()" title="下载该机器全部服务定义（JSON）">导出配置</button>
      ${canOperate() ? '<button id="nodeImportConfig" class="node-config-action" data-role-action="service.edit" type="button" onclick="closeNodeActionsMenu();pickImport()" title="上传导出的 JSON，在本机批量恢复服务定义（同名覆盖）">导入配置</button>' : ''}
      ${assignedRoleAction('machine.time', canManage()) ? `<button id="systemTimeBtn" ${n.online && n.system_time ? '' : 'disabled title="请先升级并连接目标 Agent"'} onclick="closeNodeActionsMenu();openSystemTime()">同步时间/时区</button>` : ''}
      ${canRebootMachine() ? `<button id="machineRebootBtn" class="danger" onclick="closeNodeActionsMenu();rebootMachine()">重启机器</button>
        <button id="machineRebootCancelBtn" onclick="closeNodeActionsMenu();cancelMachineReboot()" hidden>取消重启</button>` : ''}
    </div></details>
    <button class="node-head-action node-head-jdk" data-icon="▣" ${n.online ? '' : 'disabled'} onclick="openJdk()">JDK 管理</button>
    ${serviceAddActionIDs.some(id => id !== 'service.add.container' && canAddService(id))
      ? `<button id="existingServiceBtn" class="node-head-action node-head-add" data-icon="＋" ${n.online ? '' : 'disabled'} onclick="openAddService()">添加服务</button>` : ''}
    ${canAddService('service.add.container')
      ? `<button id="containerServiceBtn" class="node-head-action node-head-container" data-icon="▤" ${!n.online ? 'disabled' : n.containers ? 'title="用 Docker（或 Podman）部署容器服务"' : 'disabled title="目标 Agent 需升级到 0.65.0 后才能部署容器"'} onclick="toggleContainer(true, true)">部署容器（Docker）</button>` : ''}
    ${svUpgradeRoleReady && canManage() && n.online && nodeExpectedVersion(n) && n.version !== nodeExpectedVersion(n)
      ? `<button class="node-head-action node-head-upgrade" data-icon="⇧" onclick="pickAgentUp()"
           title="${n.preserve_upgrade ? '保留受管 JAR 进程与 PID，重启 Agent' : '旧版 Agent 首次迁移需要安排维护，暂不支持保留进程升级'}${n.child ? '；请上传与下级控制端同版本的 Agent' : ''}">升级 Agent ${esc(n.version)}→${esc(nodeExpectedVersion(n))}</button>`
      : ''}`;
  document.getElementById('nodeExportConfig').disabled = !n.online;
  const importConfig = document.getElementById('nodeImportConfig');
  if (importConfig) importConfig.disabled = !n.online;
  updateMachineRebootUI();
  const services = n.services || [];
  document.getElementById('svcTbody').innerHTML = rows || `<tr><td colspan="${serviceColumns.length - (svcSort.reorderMode ? 1 : 0)}" class="empty">${services.length
    ? '没有符合条件的服务 <button type="button" onclick="clearServiceFilters()">清除筛选</button>'
    : `这台机器还没有受管服务${canAddService() && n.online ? '，点击右上角“添加服务”部署或登记' : ''}`}</td></tr>`;
  renderServiceFilter(n);
  renderNodeTabs(n);
  renderProxyPanel(n);
  updateServiceSelectionUI();
  initServiceColumns();
  applyServiceColumnWidths();
  if (focusedService !== null) focusServiceHandle(focusedService);
  if (focusedSelection !== null) {
    const checkbox = [...document.querySelectorAll('#svcTbody .svc-select')].find(input => input.dataset.service === focusedSelection);
    if (checkbox) checkbox.focus({ preventScroll: true });
  }
  renderServiceMetrics(n);
  const trendTile = document.getElementById('serviceTrendTile');
  if (trendTile) trendTile.outerHTML = serviceMetricTile(n);
  renderExistingService();
  if (n.agent_upgrading) {
    document.querySelectorAll('#svcTbody .svc-actions button:not(.svc-action-log), #existingServiceBtn, #containerServiceBtn, #nodeImportConfig, #nodeActionsMenu button, #nodeHead .node-head-upgrade').forEach(button => {
      button.disabled = true;
      button.title = '该机器 Agent 正在升级，请等待重新上线';
    });
  }
}

// nginx 行的状态缓存（切换节点时拉取一次）
let ngRowData = null, ngRowFor = null;

let ngRowBusy = false;
async function loadNgRow(quiet) {
  const n = nodes.find(x => x.id === selId);
  ngRowFor = selId;
  if (!quiet) ngRowData = null;   // 手动/切换时清空显示加载；定时刷新保留旧值避免闪烁
  if (!n || !n.online) { ngRowData = null; return; }
  if (quiet && ngRowBusy) return;
  ngRowBusy = true;
  try {
    ngRowData = await api('GET', `${nodeBase()}/nginx`);
  } catch (e) {
    ngRowData = { error: e.message };
  } finally { ngRowBusy = false; }
  if (ngRowFor === selId) renderMain();
}

function proxyKind() {
  return (ngRowData && ngRowData.config && ngRowData.config.type) ||
    (ngInfo && ngInfo.config && ngInfo.config.type) || '反向代理';
}

async function ngQuick(op) {
  const k = proxyKind();
  toast(op === 'test' ? `正在检测 ${k} 配置…` : `正在重载 ${k}…`, false, true);
  try {
    const d = await api('POST', `${nodeBase()}/nginx/exec`, { op });
    if (d.ok) toast(op === 'test' ? `${k} 配置检测通过` : `${k} 已重载`);
    else toast('执行失败: ' + ((d.output || d.error || '')).slice(0, 150), true);
  } catch (e) { toast(e.message, true); }
}

async function ngQuickReload() {
  if (!confirm(`确认重载 ${proxyKind()}？\n建议先"检测"通过后再重载。`)) return;
  await ngQuick('reload');
}

async function openNginxLogs() {
  try {
    const d = await api('GET', `${nodeBase()}/nginx/logs`);
    const files = d.files || [];
    if (!files.length) { toast(`未找到反代日志文件（目录 ${d.dir || '?'}，crest 在 log/，nginx 在 logs/）`, true); return; }
    const sel = document.getElementById('logNgSel');
    sel.innerHTML = files.map(f => `<option value="${esc(f.name)}">${esc(f.name)}（${fmtSize(f.size)}）</option>`).join('');
    // 先选正在写入的 error.log/console.log，再选 Agent 启动 crest 时记录输出的 stdio.log；
    // 都没有时才按包含匹配，因为 console-<时间>.log 这类轮转旧文件排在 console.log 前面
    const pref = files.find(f => /^(error|console)\.log$/i.test(f.name))
      || files.find(f => /^stdio\.log$/i.test(f.name))
      || files.find(f => /error|console/i.test(f.name))
      || files.find(f => /stdio/i.test(f.name));
    if (pref) sel.value = pref.name;
    await openLogs('@nginx');
  } catch (e) { toast('读取反代日志失败: ' + e.message, true); }
}

async function ngQuickOp(op) {
  const label = { start: '启动', stop: '停止' }[op];
  if (op === 'stop' && !confirm('确认停止反向代理进程？')) return;
  toast(`正在${label}反向代理…`, false, true);
  try {
    const d = await api('POST', `${nodeBase()}/nginx/exec`, { op });
    if (d.ok) toast(`反向代理${label}完成` + (d.output ? '：' + d.output.slice(0, 60) : ''));
    else toast(`${label}失败：` + ((d.output || d.error || '')).slice(0, 150), true);
  } catch (e) { toast(e.message, true); }
  await loadNgRow(true);
}

// Column widths apply to this browser's service tables, independent of node ordering.
const serviceColumns = [
  { key: 'select', label: '选择', width: 38, min: 38 },
  { key: 'name', label: '服务', width: 138, min: 110 },
  { key: 'state', label: '状态', width: 82, min: 76 },
  { key: 'healthy', label: '健康', width: 72, min: 66 },
  { key: 'pid', label: 'PID', width: 76, min: 60 },
  { key: 'port', label: '端口', width: 72, min: 60 },
  { key: 'mem_rss', label: '内存', width: 76, min: 66 },
  { key: 'uptime_sec', label: '运行时长', width: 90, min: 84 },
  { key: 'restarts', label: '重启次数', width: 66, min: 62 },
  { key: 'jar', label: '文件', width: 108, min: 90 },
  { key: 'updated_at', label: '最后更新', width: 152, min: 132 },
  { key: 'actions', label: '操作', width: 280, min: 200 }
];
let serviceColumnWidths = loadServiceColumnWidths(), serviceColumnResize = null;

function loadServiceColumnWidths() {
  try {
    const saved = JSON.parse(localStorage.getItem('jp_service_column_widths') || 'null');
    if (!saved || typeof saved !== 'object' || Array.isArray(saved)) return null;
    const widths = {};
    for (const column of serviceColumns) {
      if (!Number.isFinite(saved[column.key])) return null;
      widths[column.key] = column.key === 'select' ? 38 : Math.max(column.min, Math.min(1200, saved[column.key]));
    }
    return widths;
  } catch (e) { return null; }
}

function storeServiceColumnWidths() {
  try {
    if (serviceColumnWidths) localStorage.setItem('jp_service_column_widths', JSON.stringify(serviceColumnWidths));
    else localStorage.removeItem('jp_service_column_widths');
  } catch (e) { toast('列宽已应用，但浏览器无法保存设置。', true); }
}

function initServiceColumns() {
  const headings = document.querySelectorAll('#serviceTable thead th');
  serviceColumns.forEach((column, i) => {
    const heading = headings[i];
    if (!heading) return;
    heading.dataset.col = column.key;
    if (column.key === 'select' || heading.querySelector('.svc-col-resizer')) return;
    const handle = document.createElement('button');
    handle.type = 'button'; handle.className = 'svc-col-resizer'; handle.dataset.col = column.key;
    handle.title = '拖动调整“' + column.label + '”列宽，也可按左右方向键调整';
    handle.setAttribute('aria-label', '调整' + column.label + '列宽');
    handle.addEventListener('click', event => event.stopPropagation());
    handle.addEventListener('mousedown', startServiceColumnResize);
    handle.addEventListener('keydown', serviceColumnKey);
    heading.appendChild(handle);
  });
}

// Default widths give the room left in the card to these two columns.
const serviceFlexColumns = ['name', 'jar'];
let serviceTableObserver = null, serviceTableScroll = null, serviceTableScrollWidth = -1;

// The card changes width without a window resize: a tab or container shows, the sidebar hides, a scrollbar appears.
function watchServiceTableScroll(scroll, again = false) {
  if (typeof ResizeObserver !== 'function' || (scroll === serviceTableScroll && !again)) return;
  if (!serviceTableObserver) serviceTableObserver = new ResizeObserver(() => {
    const target = serviceTableScroll;
    if (!target) return;
    if (!target.isConnected) { watchServiceTableScroll(null); return; }
    const width = target.clientWidth;
    // Widths already applied for this width are not applied again, so sizing the table cannot loop.
    if (width <= 0 || width === serviceTableScrollWidth || serviceColumnResize) return;
    applyServiceColumnWidths();
  });
  if (serviceTableScroll) serviceTableObserver.unobserve(serviceTableScroll);
  serviceTableScroll = scroll; serviceTableScrollWidth = -1;
  if (scroll) serviceTableObserver.observe(scroll);
}

function applyServiceColumnWidths(widths = serviceColumnWidths) {
  const table = document.getElementById('serviceTable');
  if (!table) return;
  const scroll = table.parentElement, parentWidth = scroll ? scroll.clientWidth : 0;
  // The observer reports a size only when it differs from the last one it reported, and a table sized
  // while hidden can show again at that same size. Observing afresh makes it report the first shown size.
  watchServiceTableScroll(scroll, !widths && parentWidth <= 0);
  serviceTableScrollWidth = parentWidth;
  const reorder = !!(selId && serviceView(selId).reorderMode);
  const cols = table.querySelectorAll('col[data-col]');
  if (!widths) {
    if (parentWidth <= 0) {
      // Hidden or not laid out yet: the width is unknown, so the stylesheet sizes the table until it shows.
      cols.forEach(col => {
        const column = serviceColumns.find(c => c.key === col.dataset.col);
        col.style.width = serviceFlexColumns.includes(column.key) ? '' : (column.key === 'select' && reorder ? 0 : column.width) + 'px';
      });
      table.style.minWidth = '';
      table.style.width = '100%';
      return;
    }
    widths = Object.fromEntries(serviceColumns.map(column => [column.key, column.width]));
    const baseTotal = serviceColumns.reduce((sum, column) => sum + (column.key === 'select' && reorder ? 0 : column.width), 0);
    const extra = Math.max(0, parentWidth - baseTotal);
    for (const key of serviceFlexColumns) widths[key] += extra / serviceFlexColumns.length;
  }
  let total = 0;
  cols.forEach(col => { const width = col.dataset.col === 'select' ? (reorder ? 0 : 38) : widths[col.dataset.col]; col.style.width = width + 'px'; total += width; });
  // The stylesheet minimum is for the hidden case only; columns dragged narrower must stay narrower.
  table.style.minWidth = '0px';
  table.style.width = total + 'px';
}

function measuredServiceColumnWidths() {
  return Object.fromEntries([...document.querySelectorAll('#serviceTable th[data-col]')].map(th => [th.dataset.col, th.dataset.col === 'select' ? 38 : th.getBoundingClientRect().width]));
}

function startServiceColumnResize(event) {
  if (event.button !== 0) return;
  event.preventDefault(); event.stopPropagation();
  finishServiceDrag(false);
  const key = event.currentTarget.dataset.col;
  serviceColumnResize = { nodeId: selId, key, startX: event.clientX, widths: measuredServiceColumnWidths(), changed: false };
  serviceColumnResize.initial = serviceColumnResize.widths[key];
  document.body.classList.add('service-column-resizing');
  document.addEventListener('mousemove', moveServiceColumnResize);
  document.addEventListener('mouseup', finishServiceColumnMouse);
  window.addEventListener('blur', finishServiceColumnMouse);
}

function moveServiceColumnResize(event) {
  if (!serviceColumnResize) return;
  const resize = serviceColumnResize, column = serviceColumns.find(c => c.key === resize.key);
  resize.widths[resize.key] = Math.max(column.min, Math.min(1200, resize.initial + event.clientX - resize.startX));
  resize.changed = resize.widths[resize.key] !== resize.initial;
  applyServiceColumnWidths(resize.widths);
}

function finishServiceColumnMouse() { finishServiceColumnResize(true); }

function finishServiceColumnResize(save = true, render = true) {
  if (!serviceColumnResize) return;
  const resize = serviceColumnResize;
  serviceColumnResize = null;
  document.removeEventListener('mousemove', moveServiceColumnResize);
  document.removeEventListener('mouseup', finishServiceColumnMouse);
  window.removeEventListener('blur', finishServiceColumnMouse);
  document.body.classList.remove('service-column-resizing');
  if (save && resize.changed) { serviceColumnWidths = resize.widths; storeServiceColumnWidths(); }
  if (render) renderMain();
}

function serviceColumnKey(event) {
  if (event.key === 'Escape') {
    if (serviceColumnResize) { event.preventDefault(); event.stopPropagation(); finishServiceColumnResize(false); }
    return;
  }
  // Do not let a resizer's keyboard action reach the sortable column heading.
  event.stopPropagation();
  if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
  event.preventDefault();
  const key = event.currentTarget.dataset.col, column = serviceColumns.find(c => c.key === key);
  let widths;
  if (serviceColumnWidths) widths = {...serviceColumnWidths};
  else {
    // A column the stylesheet is sizing has no width of its own; start from what is on screen.
    const measured = measuredServiceColumnWidths();
    widths = Object.fromEntries([...document.querySelectorAll('#serviceTable col[data-col]')].map(col => [col.dataset.col, col.dataset.col === 'select' ? 38 : (parseFloat(col.style.width) || measured[col.dataset.col])]));
  }
  const visibleWidth = document.querySelector('#serviceTable th[data-col="' + key + '"]').getBoundingClientRect().width;
  widths[key] = Math.max(column.min, Math.min(1200, visibleWidth + (event.key === 'ArrowRight' ? 16 : -16)));
  serviceColumnWidths = widths;
  storeServiceColumnWidths(); applyServiceColumnWidths();
}

function resetServiceColumnWidths() {
  finishServiceColumnResize(false, false);
  serviceColumnWidths = null;
  storeServiceColumnWidths(); applyServiceColumnWidths();
}

window.addEventListener('resize', () => { finishServiceColumnResize(false, false); applyServiceColumnWidths(); });
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && serviceColumnResize) { event.preventDefault(); finishServiceColumnResize(false); }
});

// Selection is per node for this open page, independent of display order and filters.
const serviceSelections = new Map();

function selectedServiceNames(id) {
  if (!serviceSelections.has(id)) serviceSelections.set(id, new Set());
  const selected = serviceSelections.get(id), node = nodes.find(n => n.id === id);
  if (node && Array.isArray(node.services)) {
    const existing = new Set(node.services.map(s => s.name));
    for (const name of selected) { if (!existing.has(name)) selected.delete(name); }
  }
  return selected;
}

function toggleServiceSelection(input) {
  const node = nodes.find(n => n.id === selId);
  if (!node || !(node.services || []).some(s => s.name === input.dataset.service)) return;
  const selected = selectedServiceNames(selId);
  if (input.checked) selected.add(input.dataset.service);
  else selected.delete(input.dataset.service);
  updateServiceSelectionUI();
}

function toggleVisibleServiceSelection(checked) {
  if (!selId) return;
  const selected = selectedServiceNames(selId);
  document.querySelectorAll('#svcTbody .svc-select').forEach(input => {
    if (checked) selected.add(input.dataset.service);
    else selected.delete(input.dataset.service);
  });
  updateServiceSelectionUI();
}

function clearServiceSelection() {
  if (!selId) return;
  selectedServiceNames(selId).clear();
  updateServiceSelectionUI();
}

function updateServiceSelectionUI() {
  const all = document.getElementById('svcSelectAll'), node = nodes.find(n => n.id === selId);
  if (!all || !node) return;
  const selected = selectedServiceNames(selId), checkboxes = [...document.querySelectorAll('#svcTbody .svc-select')];
  let visibleSelected = 0;
  checkboxes.forEach(input => {
    input.checked = selected.has(input.dataset.service);
    input.closest('tr').classList.toggle('svc-selected', input.checked);
    if (input.checked) visibleSelected++;
  });
  all.checked = checkboxes.length > 0 && visibleSelected === checkboxes.length;
  all.indeterminate = visibleSelected > 0 && visibleSelected < checkboxes.length;
  all.disabled = checkboxes.length === 0;
  all.title = '全选或取消当前筛选结果中的 ' + checkboxes.length + ' 项服务';
  const hidden = selected.size - visibleSelected, busy = serviceBatchBusy.has(selId);
  document.getElementById('svcSelectedCount').textContent = '已选 ' + selected.size + ' 项'
    + (hidden > 0 ? '（其中 ' + hidden + ' 项不在当前筛选结果中）' : '')
    + (busy ? ' · 批量操作进行中…' : '');
  document.getElementById('svcSelectionBar').hidden = selected.size === 0 && !busy;
  document.getElementById('svcClearSelection').disabled = selected.size === 0;
  const ready = canServiceOperate() && node.online && !node.agent_upgrading && !busy;
  for (const [action, suffix] of [['start', 'Start'], ['stop', 'Stop'], ['restart', 'Restart']]) {
    const eligible = (node.services || []).filter(s => {
      const active = s.state === 'running' || s.state === 'starting' || s.state === 'backoff';
      return action === 'start' ? !active : active;
    });
    const button = document.getElementById('svcSelected' + suffix);
    button.disabled = !ready || !eligible.some(s => selected.has(s.name));
    button.title = !selected.size ? '请先勾选要操作的服务。' : '对已勾选且符合当前状态的服务执行操作，包含筛选隐藏的勾选项。';
  }
}

// Display order is local to this browser and node; it never changes Agent startup order.
const serviceSortKeys = ['name', 'state', 'pid', 'port', 'mem_rss', 'uptime_sec', 'restarts', 'updated_at'];
const serviceViews = new Map();
let serviceDrag = null;

function serviceView(id) {
  if (!serviceViews.has(id)) {
    const view = { order: [], key: null, dir: 1, reorderMode: false };
    try {
      const saved = JSON.parse(localStorage.getItem('jp_service_view_' + encodeURIComponent(id)) || 'null');
      if (saved && typeof saved === 'object') {
        if (Array.isArray(saved.order)) view.order = [...new Set(saved.order.filter(name => typeof name === 'string'))];
        if (serviceSortKeys.includes(saved.key)) view.key = saved.key;
        if (saved.dir === -1) view.dir = -1;
      }
    } catch (e) {}
    serviceViews.set(id, view);
  }
  return serviceViews.get(id);
}

function saveServiceView(id) {
  try {
    const view = serviceView(id);
    localStorage.setItem('jp_service_view_' + encodeURIComponent(id), JSON.stringify({order:view.order,key:view.key,dir:view.dir}));
    return true;
  } catch (e) {
    toast('排序已应用，但浏览器无法保存设置；关闭页面后可能丢失。', true);
    return false;
  }
}

function orderedServices(node, manualOnly) {
  const view = serviceView(node.id), ranks = new Map(view.order.map((name, i) => [name, i]));
  const manualCompare = (a, b) => {
    const ar = ranks.has(a.name) ? ranks.get(a.name) : view.order.length;
    const br = ranks.has(b.name) ? ranks.get(b.name) : view.order.length;
    return ar - br || String(a.name).localeCompare(String(b.name), undefined, { numeric: true });
  };
  return [...(node.services || [])].sort((a, b) => {
    if (manualOnly || !view.key) return manualCompare(a, b);
    const key = view.key;
    const compared = key === 'name' || key === 'state'
      ? String(a[key] || '').localeCompare(String(b[key] || ''), undefined, { numeric: true })
      : key === 'port' ? (Number(servicePort(a.health_target)) || 0) - (Number(servicePort(b.health_target)) || 0)
      : key === 'updated_at' ? serviceUpdatedAt(a) - serviceUpdatedAt(b)
      : (Number(a[key]) || 0) - (Number(b[key]) || 0);
    return compared * view.dir || manualCompare(a, b);
  });
}

// A last-update time in Unix milliseconds, or 0 when it is missing, not a
// finite positive number, or outside the range a Date can show.
function validUpdatedAt(ms) {
  const n = Number(ms);
  return Number.isFinite(n) && n > 0 && !Number.isNaN(new Date(n).getTime()) ? n : 0;
}

// Newest of a service's backend and frontend last-update times (ms), 0 if unknown.
function serviceUpdatedAt(s) {
  return Math.max(validUpdatedAt(s.backend_updated_at), validUpdatedAt(s.frontend_updated_at));
}

function setSort(key) {
  if (!selId || !serviceSortKeys.includes(key)) return;
  finishServiceDrag(false);
  const view = serviceView(selId);
  view.reorderMode = false;
  if (view.key === key) {
    if (view.dir === 1) view.dir = -1;
    else { view.key = null; view.dir = 1; }
  } else { view.key = key; view.dir = 1; }
  saveServiceView(selId);
  renderMain();
  const heading = document.querySelector('#serviceTable th[data-sort="' + key + '"]');
  if (heading) heading.focus({ preventScroll: true });
}

function serviceSortKey(event, key) {
  if (event.key !== 'Enter' && event.key !== ' ') return;
  event.preventDefault();
  setSort(key);
}

function setManualServiceOrder() {
  if (!selId) return;
  finishServiceDrag(false);
  const view = serviceView(selId);
  if (!view.reorderMode) {
    view.key = null; view.dir = 1; view.reorderMode = true;
    const search = document.getElementById('svcSearch');
    if (search) search.value = '';
    serviceFilterByNode.delete(selId);
  } else view.reorderMode = false;
  saveServiceView(selId);
  renderMain();
}

function resetServiceOrder() {
  if (!selId) return;
  finishServiceDrag(false);
  serviceViews.set(selId, { order: [], key: null, dir: 1, reorderMode: serviceView(selId).reorderMode });
  const saved = saveServiceView(selId);
  renderMain();
  if (saved) toast('已恢复按服务名排列。');
}

function serviceReorderAllowed() {
  const search = document.getElementById('svcSearch');
  return !!selId && serviceView(selId).reorderMode && !serviceView(selId).key && !(search && search.value.trim());
}

function focusServiceHandle(name) {
  const handle = [...document.querySelectorAll('#svcTbody .svc-drag-handle')].find(el => el.dataset.service === name);
  if (handle) handle.focus({ preventScroll: true });
}

function moveService(source, target, after) {
  const node = nodes.find(n => n.id === selId);
  if (!node || !serviceReorderAllowed() || source === target) return;
  const order = orderedServices(node, true).map(s => s.name);
  if (!order.includes(source) || !order.includes(target)) return;
  const before = order.join('\n');
  order.splice(order.indexOf(source), 1);
  order.splice(order.indexOf(target) + (after ? 1 : 0), 0, source);
  if (order.join('\n') === before) return;
  serviceView(selId).order = order;
  const saved = saveServiceView(selId);
  renderMain();
  focusServiceHandle(source);
  if (saved) toast('服务显示顺序已保存。');
}

function serviceOrderKey(event) {
  if (!event.altKey || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') || !serviceReorderAllowed()) return;
  event.preventDefault();
  const node = nodes.find(n => n.id === selId);
  if (!node) return;
  const order = orderedServices(node, true).map(s => s.name), source = event.currentTarget.dataset.service;
  const index = order.indexOf(source), delta = event.key === 'ArrowUp' ? -1 : 1;
  if (index >= 0 && index + delta >= 0 && index + delta < order.length) moveService(source, order[index + delta], delta > 0);
}

function startServiceDrag(event) {
  if (!serviceReorderAllowed() || !event.dataTransfer) { event.preventDefault(); return; }
  serviceDrag = { nodeId: selId, name: event.currentTarget.dataset.service };
  event.dataTransfer.effectAllowed = 'move';
  event.dataTransfer.setData('text/plain', serviceDrag.name);
  event.currentTarget.closest('tr').classList.add('svc-dragging');
}

function clearServiceDropMarks() {
  document.querySelectorAll('#svcTbody .svc-drop-before, #svcTbody .svc-drop-after').forEach(row => row.classList.remove('svc-drop-before', 'svc-drop-after'));
}

function serviceDragOver(event) {
  if (!serviceDrag || serviceDrag.nodeId !== selId || !serviceReorderAllowed()) return;
  clearServiceDropMarks();
  const row = event.target.closest('tr[data-service]');
  if (!row || row.dataset.service === serviceDrag.name) return;
  event.preventDefault();
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  const box = row.getBoundingClientRect();
  row.classList.add(event.clientY < box.top + box.height / 2 ? 'svc-drop-before' : 'svc-drop-after');
  // Keep long lists usable while dragging near the edge of the scrollable content.
  const main = document.getElementById('main'), viewport = main.getBoundingClientRect();
  if (event.clientY < viewport.top + 48) main.scrollTop -= 18;
  else if (event.clientY > viewport.bottom - 48) main.scrollTop += 18;
}

function serviceDrop(event) {
  if (!serviceDrag) return;
  event.preventDefault();
  const drag = serviceDrag, row = event.target.closest('tr[data-service]');
  const allowed = drag.nodeId === selId && serviceReorderAllowed();
  const target = row && row.dataset.service, box = row && row.getBoundingClientRect();
  const after = box && event.clientY >= box.top + box.height / 2;
  finishServiceDrag(false);
  if (allowed && target) moveService(drag.name, target, after);
  renderMain();
  if (allowed) focusServiceHandle(drag.name);
}

function finishServiceDrag(render = true) {
  if (!serviceDrag) return;
  serviceDrag = null;
  clearServiceDropMarks();
  document.querySelectorAll('#svcTbody .svc-dragging').forEach(row => row.classList.remove('svc-dragging'));
  if (render) renderMain();
}

document.addEventListener('dragend', () => finishServiceDrag());
document.addEventListener('keydown', event => { if (event.key === 'Escape' && serviceDrag) finishServiceDrag(); });
window.addEventListener('blur', () => finishServiceDrag());

let serviceDrawerNode = null, serviceDrawerMode = null;
const serviceCreateBusy = new Set();

function serviceDrawerIs(mode, nodeId = selId) {
  return serviceDrawerNode === nodeId && serviceDrawerMode === mode && document.getElementById('serviceDrawer').classList.contains('open');
}

function serviceDrawerAllowed(nodeId) {
  const node = nodes.find(n => n.id === nodeId);
  const message = !svUpgradeRoleReady ? '账号权限尚未加载，请稍后重试。'
    : !canAddService() ? '当前账号权限不足，无法添加服务。'
    : !node ? '请先选择要添加服务的节点。'
    : !node.online ? '节点已离线，请等待 Agent 重新连接后重试。' : '';
  if (message) toast(message, true);
  return !message;
}

function closeServiceDrawer() {
  rememberExistingDraft();
  if (serviceDrawerNode && existingDrafts.has(serviceDrawerNode)) {
    const draft = existingDraft(serviceDrawerNode);
    draft.open = false;
    draft.seq++;
    draft.processSeq++;
    draft.processLoading = false;
    draft.processLoaded = false;
    draft.processes = [];
    draft.inspecting = false;
    draft.inspected = null;
    if (draft.mode === 'process') { draft.message = '重新打开后请读取 PID，确认当前进程。'; draft.messageError = false; }
  }
  document.getElementById('serviceDrawer').classList.remove('open');
  for (const id of ['nacos_admin_password','nacos_token','nacos_identity_key','nacos_identity_value','nacos_db_password','ct_password']) {
    const input = document.getElementById(id); if (input) input.value = '';
  }
  document.getElementById('nacosWrap').innerHTML = '';
  document.getElementById('existingWrap').innerHTML = '';
  showAdd = false;
  showTomcat = false;
  tomcatMode = null;
}

function syncServiceDrawerNode() {
  if (serviceDrawerNode === null || serviceDrawerNode === selId) return;
  closeServiceDrawer();
  ['addWrap', 'tcWrap', 'nacosWrap', 'cacheWrap', 'storageWrap', 'containerWrap', 'existingWrap'].forEach(id => { document.getElementById(id).innerHTML = ''; });
  serviceDrawerNode = null;
  serviceDrawerMode = null;
}

// solo hides the kind picker: the machine header's "部署容器" opens only that form.
function openServiceDrawer(mode, solo = false) {
  const id = selId;
  if (!serviceDrawerAllowed(id) || (mode === 'existing' && !existingActionAllowed(id))) return false;
  syncServiceDrawerNode();
  if (serviceDrawerMode === 'existing' && mode !== 'existing') closeServiceDrawer();
  if (serviceDrawerNode !== id) {
    ['addWrap', 'tcWrap', 'nacosWrap', 'cacheWrap', 'storageWrap', 'containerWrap', 'existingWrap'].forEach(wrapId => { document.getElementById(wrapId).innerHTML = ''; });
  }
  serviceDrawerNode = id;
  serviceDrawerMode = mode;
  showAdd = mode === 'add';
  showTomcat = mode === 'tomcat';
  const node = nodes.find(n => n.id === id), labels = { add: '添加服务', existing: '添加服务', tomcat: '添加 Tomcat', nacos: '部署 Nacos', cache: '缓存服务', storage: '文件服务', container: '部署容器' };
  document.getElementById('serviceDrawerTitle').textContent = labels[mode] + ' · ' + (node.label || node.name || id);
  document.getElementById('serviceDrawerTabs').hidden = !!solo;
  syncServiceKindGroups();
  for (const [key, wrapId, tabId] of [['add', 'addWrap', 'serviceTabAdd'], ['existing', 'existingWrap', 'serviceTabExisting'], ['tomcat', 'tcWrap', 'serviceTabTomcat'], ['nacos', 'nacosWrap', 'serviceTabNacos'], ['cache', 'cacheWrap', 'serviceTabCache'], ['storage', 'storageWrap', 'serviceTabStorage'], ['container', 'containerWrap', 'serviceTabContainer']]) {
    document.getElementById(wrapId).hidden = key !== mode;
    const tab = document.getElementById(tabId);
    tab.classList.toggle('primary', key === mode);
    tab.setAttribute('aria-pressed', String(key === mode));
  }
  document.getElementById('serviceTabExisting').disabled = !node.existing_services;
  document.getElementById('serviceTabExisting').title = node.existing_services ? '' : '需升级 Agent 至 0.21.0 或更新版本';
  document.getElementById('serviceTabMiddleware').disabled = !node.existing_services || !node.managed_processes;
  document.getElementById('serviceTabMiddleware').title = node.existing_services && node.managed_processes ? '' : '目标 Agent 需支持中间件 PID 接管';
  document.getElementById('serviceTabMiddleware').classList.toggle('primary', mode === 'existing' && !!existingDrafts.get(id)?.middlewareOnly);
  document.getElementById('serviceTabMiddleware').setAttribute('aria-pressed', String(mode === 'existing' && !!existingDrafts.get(id)?.middlewareOnly));
  document.getElementById('serviceTabNacos').disabled = !node.nacos_install;
  document.getElementById('serviceTabNacos').title = node.nacos_install ? '' : '目标 Agent 需升级后才能部署 Nacos';
  document.getElementById('serviceTabContainer').disabled = !node.containers;
  document.getElementById('serviceTabContainer').title = node.containers ? '' : '目标 Agent 需升级到 0.65.0 后才能部署容器';
  for (const id of ['serviceTabCache', 'serviceTabStorage']) {
    document.getElementById(id).disabled = !node.binary_service_install;
    document.getElementById(id).title = node.binary_service_install ? '' : '目标 Agent 需升级后才能部署缓存/文件服务';
  }
  openDrawer('serviceDrawer');
  return true;
}

function toggleAdd(open) {
  const shouldOpen = open === undefined ? !serviceDrawerIs('add') : open;
  if (!shouldOpen) { if (serviceDrawerIs('add')) closeDrawers(); return; }
  if (!openServiceDrawer('add')) return;
  const wrap = document.getElementById('addWrap');
  if (!document.getElementById('addFields')) wrap.innerHTML = '<fieldset id="addFields" class="plain-fieldset">' + addForm() + '</fieldset>';
  document.getElementById('addFields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'add']));
}

// 已有服务表单按节点保存；常规状态刷新仅更新按钮和提示，不替换输入框。
const existingDrafts = new Map();
let existingActiveNode = null;
const existingFieldNames = ['name', 'label', 'jar', 'java', 'workdir', 'depends', 'jvm', 'args', 'env', 'pid', 'nacosMajor', 'nacosPort'];

function existingDraft(id) {
  if (!existingDrafts.has(id)) existingDrafts.set(id, { open: false, mode: 'file', middlewareOnly: false, name: '', label: '', jar: '', java: '', workdir: '', depends: '', jvm: '', args: '', env: '', pid: '', nacosMajor: '', nacosPort: '', redisNoConfig: false, auto: false, restart: false, inspected: null, lastInspectedPID: 0, original: {}, suggestedName: '', suggestedWorkdir: '', suggestedLabel: '', inspecting: false, saving: false, seq: 0, processSeq: 0, processes: [], processLoaded: false, processLoading: false, processError: '', message: '', messageError: false });
  return existingDrafts.get(id);
}

function rememberExistingDraft() {
  const form = document.getElementById('existingForm');
  if (!form) return;
  const draft = existingDraft(form.dataset.node);
  existingFieldNames.forEach(key => { draft[key] = document.getElementById('ex_' + key).value; });
  draft.auto = document.getElementById('ex_auto').checked;
  draft.restart = document.getElementById('ex_restart').checked;
  draft.redisNoConfig = document.getElementById('ex_redis_no_config').checked;
}

function syncExistingNode() {
  if (existingActiveNode === selId) return;
  if (existingActiveNode && existingDrafts.has(existingActiveNode)) {
    const previous = existingDraft(existingActiveNode);
    previous.seq++;
    previous.processSeq++;
    previous.processLoading = false;
    previous.processLoaded = false;
    previous.processes = [];
    previous.inspecting = false;
    previous.inspected = null;
    previous.messageError = false;
    if (previous.mode === 'process') previous.message = '切换节点后请重新读取 PID，确认当前进程。';
  }
  existingActiveNode = selId;
}

// The header's "添加服务" opens the first kind this account may add: the
// existing-service form as before, then a new JAR, then the others.
function openAddService() {
  const node = nodes.find(n => n.id === selId);
  if (!node) return;
  const kinds = [['service.add.existing', node.existing_services, () => toggleExistingService()], ['service.add', true, () => toggleAdd(true)],
    ['service.add.nacos', node.nacos_install, () => toggleNacos(true)], ['service.add.cache', node.binary_service_install, () => toggleBinaryService('cache', true)],
    ['service.add.storage', node.binary_service_install, () => toggleBinaryService('storage', true)], ['service.add.tomcat', true, () => toggleTomcat(true)],
    ['service.add.container', node.containers, () => toggleContainer(true)]].filter(([id]) => canAddService(id));
  const kind = kinds.find(([, supported]) => supported);
  if (kind) kind[2]();
  else if (kinds.length) toast('这台机器的 Agent 需要升级后，才能添加当前账号可添加的服务类型。', true);
}
// A heading of the kind picker hides with all of its buttons.
function syncServiceKindGroups() {
  let heading = null, shown = false;
  const close = () => { if (heading) heading.hidden = !shown; };
  for (const element of document.getElementById('serviceDrawerTabs').children) {
    if (element.classList.contains('kind-group')) { close(); heading = element; shown = false; }
    else if (!element.dataset.roleHidden) shown = true;
  }
  close();
}

function existingNodeAllowed(id) {
  const node = nodes.find(n => n.id === id);
  return !!(canAddService('service.add.existing') && node && node.online && node.existing_services);
}

function existingActionAllowed(id) {
  if (existingNodeAllowed(id)) return true;
  const node = nodes.find(n => n.id === id);
  const message = !svUpgradeRoleReady ? '账号权限尚未加载，请刷新页面后重试。'
    : !canAddService() ? '当前账号权限不足，无法添加服务。'
    : !node ? '请先选择要添加服务的节点。'
    : !node.online ? '节点已离线，请等待 Agent 重新连接后重试。'
    : '该节点需先升级到支持已有服务的 Agent（0.21.0 或更新版本）。';
  toast(message, true);
  return false;
}

function existingFailure(id, message, field) {
  const draft = existingDraft(id);
  draft.message = message;
  draft.messageError = true;
  if (selId !== id || !serviceDrawerIs('existing', id)) return;
  renderExistingService();
  toast(message, true);
  const input = field && document.getElementById('ex_' + field);
  if (input) { input.focus(); input.scrollIntoView({ block: 'center' }); }
}

function toggleExistingService(open, middlewareOnly = false) {
  if (!existingActionAllowed(selId)) return;
  if (middlewareOnly && !(nodes.find(n => n.id === selId) || {}).managed_processes) { toast('目标 Agent 需升级后才能按 PID 接手中间件。', true); return; }
  const shouldOpen = open === undefined ? !serviceDrawerIs('existing') : open;
  if (!shouldOpen) { if (serviceDrawerIs('existing')) closeDrawers(); return; }
  rememberExistingDraft();
  if (!openServiceDrawer('existing')) return;
  const draft = existingDraft(selId);
  draft.open = true;
  draft.middlewareOnly = middlewareOnly;
  if (middlewareOnly) draft.mode = 'process';
  if (middlewareOnly && draft.inspected && !['nacos','tomcat','redis','minio','rustfs'].includes(draft.inspected.kind)) { draft.inspected = null; draft.pid = ''; const pidInput = document.getElementById('ex_pid'); if (pidInput) pidInput.value = ''; }
  document.getElementById('serviceTabExisting').classList.toggle('primary', !middlewareOnly);
  document.getElementById('serviceTabExisting').setAttribute('aria-pressed', String(!middlewareOnly));
  document.getElementById('serviceTabMiddleware').classList.toggle('primary', middlewareOnly);
  document.getElementById('serviceTabMiddleware').setAttribute('aria-pressed', String(middlewareOnly));
  document.getElementById('serviceDrawerTitle').textContent = (middlewareOnly ? '接手现有中间件' : '添加服务') + ' · ' + (nodes.find(n => n.id === selId)?.label || nodes.find(n => n.id === selId)?.name || selId);
  renderExistingService();
  if (draft.mode === 'process' && !draft.processLoading) loadExistingJavaProcesses();
}

function renderExistingService() {
  const wrap = document.getElementById('existingWrap');
  if (!wrap) return;
  if (!serviceDrawerIs('existing')) return;
  if (!existingNodeAllowed(selId)) { wrap.innerHTML = ''; return; }
  const draft = existingDraft(selId);
  if (!draft.open) { wrap.innerHTML = ''; return; }
  if (!document.getElementById('existingForm')) {
    wrap.innerHTML = `<div id="existingForm"><h2 id="ex_heading" class="sr-only">登记或接管</h2>
      <fieldset id="ex_fields" class="plain-fieldset" oninput="existingInputChanged(event)">
        <section class="form-sec"><h3>来源</h3><div class="form-grid">
          <div><label for="ex_mode">添加方式</label>
            <select id="ex_mode" onchange="existingModeChanged()"><option value="file">已有 JAR 文件（只登记）</option><option value="process">接管运行中的进程</option></select></div>
          <div id="ex_pidrow" class="f-wide"><label for="ex_processes">选择运行中的进程</label>
            <div class="f-inline"><select id="ex_processes" aria-label="运行中的可接管进程" onchange="selectExistingJavaProcess(this)" style="flex:1 1 auto;min-width:0"></select><button id="ex_process_refresh" type="button" onclick="loadExistingJavaProcesses()">刷新进程</button></div>
            <div class="f-inline" style="margin-top:6px"><label for="ex_pid" style="margin:0;white-space:nowrap">或输入 PID</label><input id="ex_pid" type="text" inputmode="numeric" onkeydown="existingPIDKey(event)" class="f-num" style="flex-basis:120px"><button id="ex_inspect" onclick="inspectExistingService()">读取进程</button></div>
            <div id="ex_process_note" class="f-hint" role="status"></div></div>
        </div></section>
        <section class="form-sec"><h3>服务</h3><div class="form-grid">
          <div><label for="ex_name">服务名 *</label><input id="ex_name" placeholder="order-api"></div>
          <div><label for="ex_label">中文名称 / 备注</label><input id="ex_label"></div>
          <div class="f-wide"><label id="ex_jar_label" for="ex_jar">目标机器已有 JAR 的绝对路径 *</label><input id="ex_jar"></div>
          <div class="f-wide"><label id="ex_workdir_label" for="ex_workdir">工作目录（绝对路径）</label><input id="ex_workdir"></div>
          <div id="ex_nacos_wrap" hidden><label for="ex_nacosMajor">Nacos 版本与主服务端口</label><div class="f-inline"><select id="ex_nacosMajor"><option value="">请选择版本</option><option value="2">2.x</option><option value="3">3.x</option></select><input id="ex_nacosPort" type="number" min="1" max="65535" placeholder="8848" class="f-num" style="flex-basis:110px"></div><div class="f-hint">用于健康检查和页面管理</div></div>
          <div id="ex_java_wrap"><label for="ex_java">JDK 目录</label><input id="ex_java"><div class="f-hint">留空使用 Agent 默认</div></div>
          <div><label for="ex_depends">启动依赖</label><input id="ex_depends" placeholder="service-b, service-c"><div class="f-hint">同一机器的服务名，逗号分隔</div></div>
        </div></section>
        <section class="form-sec"><h3>启动参数</h3><div class="form-grid">
          <div id="ex_jvm_wrap"><label for="ex_jvm">JVM 参数</label><textarea id="ex_jvm" rows="4" style="width:100%"></textarea><div class="f-hint">每行一个参数，空格保留</div></div>
          <div><label id="ex_args_label" for="ex_args">程序参数（每行一个参数，空行表示空参数）</label><textarea id="ex_args" rows="4" style="width:100%"></textarea></div>
          <div class="f-wide"><label for="ex_env">环境变量</label><textarea id="ex_env" rows="3" style="width:100%"></textarea><div class="f-hint">每行 KEY=VALUE，请核对原启动环境</div></div>
          <div id="ex_redis_no_config_wrap" class="chk f-wide" hidden><input id="ex_redis_no_config" type="checkbox" onchange="rememberExistingDraft()"><label for="ex_redis_no_config">确认原 Redis 未使用配置文件和额外启动参数（下次按默认参数启动）</label></div>
          <div class="chk"><input type="checkbox" id="ex_auto"><label for="ex_auto">以后 Agent 启动时自动拉起</label></div>
          <div class="chk"><input type="checkbox" id="ex_restart"><label for="ex_restart">进程退出后自动重启</label></div>
        </div></section>
      </fieldset>
      <div id="ex_note" class="d-note" style="white-space:pre-wrap"></div>
      <div id="ex_message" role="status" aria-live="polite" style="white-space:pre-wrap;margin:8px 0"></div>
      <div class="form-actions"><button id="ex_save" class="primary" onclick="saveExistingService()"></button></div></div>`;
    document.getElementById('existingForm').dataset.node = selId;
    existingFieldNames.forEach(key => { document.getElementById('ex_' + key).value = draft[key]; });
    document.getElementById('ex_auto').checked = draft.auto;
    document.getElementById('ex_restart').checked = draft.restart;
    document.getElementById('ex_redis_no_config').checked = draft.redisNoConfig;
  }
  document.getElementById('ex_mode').value = draft.mode;
  document.getElementById('ex_heading').textContent = draft.middlewareOnly ? '接手现有中间件' : '登记或接管';
  document.getElementById('ex_mode').parentElement.hidden = draft.middlewareOnly;
  document.getElementById('ex_pidrow').hidden = draft.mode !== 'process';
  document.getElementById('ex_fields').disabled = draft.saving;
  document.getElementById('ex_inspect').disabled = draft.inspecting || draft.saving;
  document.getElementById('ex_inspect').textContent = draft.inspecting ? '正在读取…' : '读取进程';
  const processes = document.getElementById('ex_processes');
  const shownProcesses = draft.middlewareOnly ? draft.processes.filter(p => ['nacos','tomcat','redis','minio','rustfs'].includes(p.kind)) : draft.processes;
  const listKey = JSON.stringify(shownProcesses);
  if (processes.dataset.listKey !== listKey) {
    processes.innerHTML = '<option value="">选择进程（或手动输入 PID）</option>' + shownProcesses.map(p => `<option value="${p.pid}">PID ${p.pid} · ${esc((p.kind && p.kind !== 'java' ? p.kind.toUpperCase() + ' · ' : '') + (p.jar || p.name))}</option>`).join('');
    processes.dataset.listKey = listKey;
  }
  if (document.activeElement !== processes) processes.value = shownProcesses.some(p => String(p.pid) === draft.pid) ? draft.pid : '';
  processes.disabled = draft.processLoading || draft.saving;
  document.getElementById('ex_process_refresh').disabled = draft.processLoading || draft.saving;
  document.getElementById('ex_process_refresh').textContent = draft.processLoading ? '正在读取…' : '刷新进程';
  const managedProcesses = (nodes.find(n => n.id === selId) || {}).managed_processes;
  document.getElementById('ex_process_note').textContent = draft.processError || (draft.processLoaded ? (shownProcesses.length ? `找到 ${shownProcesses.length} 个可接管进程；选择后会读取详情。` : '未找到可读取的进程，仍可手动输入 PID。') : '点击“刷新进程”读取目标机器的进程列表。') + (managedProcesses ? '' : ' 该 Agent 尚未支持 Redis/MinIO/RustFS PID 接管，请先升级。');
  // Keep validation actionable: a missing inspection must explain the next step on click.
  document.getElementById('ex_save').disabled = draft.saving || draft.inspecting;
  document.getElementById('ex_save').title = draft.inspecting ? '正在读取进程，请稍候。' : '';
  document.getElementById('ex_save').textContent = draft.saving ? '正在保存…' : (draft.mode === 'process' ? '确认接管并保存' : '只登记，不启动');
  const binary = draft.mode === 'process' && ['redis', 'minio', 'rustfs'].includes(draft.inspected?.kind);
  const nacos = draft.mode === 'process' && draft.inspected?.kind === 'nacos';
  const pendingMiddleware = draft.middlewareOnly && !draft.inspected;
  document.getElementById('ex_jar_label').textContent = pendingMiddleware ? '目标程序路径 *（读取 PID 后自动填写）' : binary ? '进程可执行文件绝对路径 *' : '目标机器已有 JAR 的绝对路径 *';
  document.getElementById('ex_java_wrap').hidden = binary || pendingMiddleware;
  document.getElementById('ex_jvm_wrap').hidden = binary || pendingMiddleware;
  document.getElementById('ex_nacos_wrap').hidden = !nacos;
  document.getElementById('ex_redis_no_config_wrap').hidden = draft.inspected?.kind !== 'redis';
  document.getElementById('ex_args_label').textContent = binary ? '重启时使用的程序参数（每行一个，需核对）' : '程序参数（每行一个参数，空行表示空参数）';
  document.getElementById('ex_env').placeholder = draft.inspected?.kind === 'minio' ? 'MINIO_ROOT_USER=原账号\nMINIO_ROOT_PASSWORD=原密码' : draft.inspected?.kind === 'rustfs' ? 'RUSTFS_ACCESS_KEY=原账号\nRUSTFS_SECRET_KEY=原密码' : '';
  document.getElementById('ex_workdir_label').textContent = pendingMiddleware ? '工作目录 *（读取 PID 后自动填写）' : draft.mode === 'process' ? (binary ? '工作目录 *（需核对原进程目录）' : nacos ? 'Nacos 安装目录 *（需核对）' : '工作目录 *（默认 JAR 所在目录，需核对）') : '工作目录（绝对路径）';
  document.getElementById('ex_note').textContent = draft.mode === 'process'
    ? (pendingMiddleware ? '先从列表选择 Nacos、Redis、MinIO 或 RustFS PID，或手动输入后读取。接管保留当前进程和日志；保存前请核对重启参数并停用原系统服务的自动拉起。' : binary ? '接管保留原 PID 和日志输出位置。请先停用原系统服务的自动拉起，避免重复启动。\n下次通过 Agent 重启会使用这里的可执行文件、参数、工作目录和环境变量；Redis 使用配置文件时请将绝对路径放在第一行，无配置文件时保留原命令行选项。MinIO/RustFS 必须补齐原管理员账号和密码环境变量。' : nacos ? '接管保留当前 Nacos PID 和日志输出。请核对安装目录、2.x/3.x 版本及主服务端口；下次由 Agent 重启时读取安装包 startup.sh 的默认 MODE。先停用原系统服务的自动拉起，避免重复启动。' : '接管保留原 PID 和日志输出位置，不重定向已有日志。请避免原启动脚本或系统服务再次自动拉起。\n工作目录默认取 JAR 所在目录；若原进程实际工作目录不同，请改为实际目录。下次通过 Agent 重启将使用这里的工作目录、环境变量和参数。')
    : '登记目标机器上的现有 JAR，不上传文件，也不会立即启动进程。以后通过 Agent 启动时使用这里的配置。';
  if (draft.inspected?.kind === 'redis' && draft.inspected.args_recovered === false) document.getElementById('ex_note').textContent += '\nRedis 已改写原进程命令行，Agent 无法可靠还原 redis.conf 路径。请手动填写原配置文件绝对路径，或确认原进程确实未使用配置文件及额外参数。';
  document.getElementById('ex_message').textContent = draft.message;
  document.getElementById('ex_message').style.color = draft.messageError ? 'var(--bad)' : 'var(--text)';
}

function existingInputChanged(event) {
  rememberExistingDraft();
  const draft = existingDraft(selId);
  if (event.target.id === 'ex_pid') {
    draft.seq++; draft.inspecting = false; draft.inspected = null;
    draft.message = 'PID 已修改，请重新读取进程。';
    draft.messageError = false;
    renderExistingService();
  }
}

function existingModeChanged() {
  rememberExistingDraft();
  const draft = existingDraft(selId);
  if (draft.middlewareOnly) { draft.mode = 'process'; renderExistingService(); return; }
  draft.mode = document.getElementById('ex_mode').value;
  draft.processSeq++; draft.processLoading = false;
  draft.seq++; draft.inspecting = false; draft.inspected = null; draft.messageError = false;
  draft.message = draft.mode === 'process' ? '请先选择 Java/Nacos/Redis/MinIO/RustFS 进程，或填写实际 PID，再点击“读取进程”。' : '';
  renderExistingService();
  if (draft.mode === 'process' && !draft.processLoading) loadExistingJavaProcesses();
}

async function loadExistingJavaProcesses() {
  const id = serviceDrawerNode;
  if (!existingActionAllowed(id) || !serviceDrawerIs('existing', id)) return;
  const draft = existingDraft(id);
  if (draft.mode !== 'process' || draft.processLoading || draft.saving) return;
  const seq = ++draft.processSeq;
  draft.processLoading = true; draft.processError = '';
  renderExistingService();
  try {
    const result = await api('GET', '/api/nodes/' + encodeURIComponent(id) + '/existing-service/processes');
    if (seq !== draft.processSeq || !serviceDrawerIs('existing', id)) return;
    if (!Array.isArray(result)) throw new Error('进程列表格式无效');
    draft.processes = result.filter(p => p && Number.isSafeInteger(p.pid) && p.pid > 0 &&
      (['java', 'nacos', 'tomcat', 'redis', 'minio', 'rustfs'].includes(p.kind) || ['java', 'javaw', 'java.exe', 'javaw.exe'].includes(p.name)));
    draft.processLoaded = true;
  } catch (e) {
    if (seq === draft.processSeq) draft.processError = '读取进程失败：' + e.message + '；可手动输入 PID。' + ((nodes.find(n => n.id === id) || {}).managed_processes ? '' : ' 接管非 Java 进程需先升级 Agent。');
  } finally {
    if (seq === draft.processSeq) { draft.processLoading = false; if (serviceDrawerIs('existing', id)) renderExistingService(); }
  }
}

function selectExistingJavaProcess(select) {
  const pid = select.value;
  if (!pid) return;
  const draft = existingDraft(selId);
  draft.pid = pid; draft.inspected = null; draft.seq++;
  document.getElementById('ex_pid').value = pid;
  inspectExistingService();
}

function existingJarDefaults(jar, node, pid) {
  const windows = node && node.os === 'windows';
  const last = windows ? Math.max(jar.lastIndexOf('/'), jar.lastIndexOf('\\')) : jar.lastIndexOf('/');
  const filename = jar.slice(last + 1).replace(/\.jar$/i, '');
  const clean = filename.replace(/[^A-Za-z0-9_.-]+/g, '-').replace(/^[^A-Za-z0-9]+/, '');
  const name = clean || 'java-' + pid;
  let workdir = last < 0 ? '' : jar.slice(0, last);
  if (last === 0) workdir = jar[0];
  if (windows && /^[A-Za-z]:[\\/]$/.test(jar.slice(0, last + 1))) workdir = jar.slice(0, last + 1);
  return { name, workdir };
}

async function inspectExistingService() {
  const id = serviceDrawerNode;
  if (!existingActionAllowed(id)) return;
  if (selId !== id || !serviceDrawerIs('existing', id)) return;
  rememberExistingDraft();
  const draft = existingDraft(id);
  if (draft.mode !== 'process' || draft.saving || draft.inspecting) return;
  const pid = Number(draft.pid);
  if (!/^\d+$/.test(draft.pid.trim()) || !Number.isSafeInteger(pid) || pid <= 0) { existingFailure(id, '请填写有效的正整数 PID。', 'pid'); return; }
  const seq = ++draft.seq;
  draft.inspecting = true; draft.inspected = null; draft.messageError = false; draft.message = '正在读取运行进程…';
  renderExistingService();
  try {
    const result = await api('POST', '/api/nodes/' + encodeURIComponent(id) + '/existing-service/inspect', { pid });
    if (seq !== draft.seq || selId !== id || !serviceDrawerIs('existing', id) || !existingNodeAllowed(id)) return;
    const kind = result && result.kind || 'java', binary = ['tomcat', 'redis', 'minio', 'rustfs'].includes(kind);
    if (draft.middlewareOnly && !['nacos','tomcat','redis','minio','rustfs'].includes(kind)) throw new Error('请选择 Nacos、Redis、MinIO 或 RustFS 进程');
    if (!result || result.pid !== pid || typeof result.identity !== 'string' || !result.identity ||
      (binary ? typeof result.executable !== 'string' || !result.executable : typeof result.jar !== 'string' || !result.jar) ||
      !Array.isArray(result.jvm_opts) || !Array.isArray(result.args) || !result.jvm_opts.concat(result.args).every(x => typeof x === 'string')) throw new Error('进程信息不完整，请重新读取');
    if (draft.lastInspectedPID && draft.lastInspectedPID !== pid) { draft.env = ''; draft.redisNoConfig = false; document.getElementById('ex_env').value = ''; document.getElementById('ex_redis_no_config').checked = false; }
    draft.lastInspectedPID = pid;
    draft.inspected = result;
    const target = binary ? result.executable : result.jar;
    const defaults = existingJarDefaults(target, nodes.find(n => n.id === id), pid);
    if (binary) { defaults.name = (kind + '-' + pid).replace(/[^A-Za-z0-9_.-]/g, '-'); defaults.workdir = result.workdir || defaults.workdir; }
    if (kind === 'nacos') defaults.workdir = result.nacos_home || result.workdir || defaults.workdir;
    const values = { jar: target, java: binary ? '' : result.java_home || '', jvm: binary ? '' : result.jvm_opts.join('\n'), args: result.args.join('\n') };
    if (kind === 'nacos') { values.nacosMajor = result.nacos_major ? String(result.nacos_major) : ''; values.nacosPort = String(result.nacos_port || 8848); }
    if (binary && (!draft.label || draft.label === draft.suggestedLabel)) values.label = ({redis:'Redis',minio:'MinIO',rustfs:'RustFS'})[kind];
    if (kind === 'nacos' && (!draft.label || draft.label === draft.suggestedLabel)) values.label = 'Nacos' + (result.nacos_major ? ' ' + result.nacos_major + '.x' : '');
    if (!draft.name || draft.name === draft.suggestedName) values.name = defaults.name;
    if (!draft.workdir || draft.workdir === draft.suggestedWorkdir) values.workdir = defaults.workdir;
    Object.keys(values).forEach(key => { draft[key] = values[key]; const input = document.getElementById('ex_' + key); if (input) input.value = values[key]; });
    draft.suggestedName = defaults.name;
    draft.suggestedWorkdir = defaults.workdir;
    if (values.label !== undefined) draft.suggestedLabel = values.label;
    ['jvm', 'args'].forEach(key => { const input = document.getElementById('ex_' + key); draft.original[key] = { text: input ? input.value : draft[key].replace(/\r\n/g, '\n'), values: (key === 'jvm' ? result.jvm_opts : result.args).slice() }; });
    const filled = [values.name !== undefined ? '服务名' : '', values.workdir !== undefined ? '工作目录' : ''].filter(Boolean);
    draft.message = '已读取 PID ' + pid + (filled.length ? '，已按' + (binary ? '可执行文件' : 'JAR') + '路径自动填写' + filled.join('、') : '，保留已手动填写的服务名和工作目录') + '；请核对后确认接管。' +
      (!result.workdir ? '\n未能读取原进程工作目录，请核对自动填写的目录。' : result.workdir !== defaults.workdir ? '\n原进程工作目录为 ' + result.workdir + '，与' + (kind === 'nacos' ? 'Nacos 安装目录' : 'JAR 所在目录') + '不同；首次重启前请核对并按需修改。' : '');
  } catch (e) {
    if (seq === draft.seq && selId === id) existingFailure(id, '读取失败：' + e.message, 'pid');
  } finally {
    if (seq === draft.seq) draft.inspecting = false;
    if (selId === id) renderExistingService();
  }
}

function existingPIDKey(event) {
  if (event.key !== 'Enter' || event.isComposing || event.keyCode === 229) return;
  event.preventDefault();
  inspectExistingService();
}

function existingArgumentLines(draft, key) {
  const original = draft.original[key];
  if (original && original.text === draft[key]) return original.values.slice();
  return draft[key] === '' ? [] : draft[key].replace(/\r\n/g, '\n').split('\n');
}

function existingAbsolutePath(path, node) {
  return node.os === 'windows' ? /^[A-Za-z]:[\\/]/.test(path) || /^\\\\[^\\]+\\[^\\]+/.test(path) : path.startsWith('/');
}

async function saveExistingService() {
  const id = serviceDrawerNode;
  if (!existingActionAllowed(id)) return;
  if (selId !== id || !serviceDrawerIs('existing', id)) return;
  rememberExistingDraft();
  const draft = existingDraft(id), node = nodes.find(n => n.id === id);
  if (draft.saving || draft.inspecting) return;
  const fail = (text, field) => existingFailure(id, text, field);
  const jar = draft.jar.trim(), workdir = draft.workdir.trim();
  const kind = draft.inspected && draft.inspected.kind || 'java';
  const binary = draft.mode === 'process' && ['tomcat', 'redis', 'minio', 'rustfs'].includes(kind);
  const nacos = draft.mode === 'process' && kind === 'nacos';
  if (!draft.name.trim()) { fail('请填写服务名，例如 yx-sso。', 'name'); return; }
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(draft.name.trim())) { fail('服务名只允许字母、数字、_ . -，且以字母或数字开头。中文请填写在“中文名称 / 备注”。', 'name'); return; }
  const process = draft.mode === 'process';
  if (process && (!draft.inspected || Number(draft.pid) !== draft.inspected.pid)) { fail('请先点击“读取进程”，成功读取当前 PID 后再确认接管。', 'pid'); return; }
  if (!existingAbsolutePath(jar, node)) { fail(binary ? '请填写目标机器上可执行文件的绝对路径。' : '请填写目标机器上已有 JAR 的绝对路径。', 'jar'); return; }
  if (workdir && !existingAbsolutePath(workdir, node)) { fail('工作目录必须是绝对路径。', 'workdir'); return; }
  if (process && !workdir) { fail('接管前请填写并核对原进程的绝对工作目录。', 'workdir'); return; }
  if (draft.middlewareOnly && !nacos && !binary) { fail('请选择 Nacos、Redis、MinIO 或 RustFS PID。', 'pid'); return; }
  const nacosMajor = Number(draft.nacosMajor), nacosPort = Number(draft.nacosPort);
  if (nacos && (![2,3].includes(nacosMajor) || !Number.isInteger(nacosPort) || nacosPort < 1 || nacosPort > 65535)) { fail('请确认 Nacos 版本和主服务端口（1–65535）。', 'nacosMajor'); return; }
  const depends = parseServiceDependencies(draft.depends);
  if (depends.length && !node.start_dependencies) { fail('启动依赖需要先升级目标 Agent。', 'depends'); return; }
  const env = Object.create(null);
  for (const line of draft.env.replace(/\r\n/g, '\n').split('\n')) {
    if (!line.trim()) continue;
    const equals = line.indexOf('=');
    if (equals <= 0 || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(line.slice(0, equals))) { fail('环境变量请按每行 KEY=VALUE 填写。', 'env'); return; }
    env[line.slice(0, equals)] = line.slice(equals + 1);
  }
  if (binary && ((kind === 'minio' && (!env.MINIO_ROOT_USER || !env.MINIO_ROOT_PASSWORD)) ||
    (kind === 'rustfs' && (!env.RUSTFS_ACCESS_KEY || !env.RUSTFS_SECRET_KEY)))) {
    fail('请填写原文件服务的管理员账号与密码环境变量，确保下次重启不会使用默认凭据。', 'env'); return;
  }
  const args = existingArgumentLines(draft, 'args');
  if (binary && kind === 'redis' && args.length === 0 && !draft.redisNoConfig) {
    fail('无法从 PID 确认 Redis 原启动配置。请在程序参数第一行填写原 redis.conf 的绝对路径，或勾选确认无配置文件和额外参数。', 'args'); return;
  }
  if (binary && kind === 'redis' && args.length && !args[0].startsWith('--') && !existingAbsolutePath(args[0], node)) {
    fail('Redis 配置文件参数必须是绝对路径；无配置文件时请保留原命令行选项。', 'args'); return;
  }
  const body = { spec: { name: draft.name.trim(), label: draft.label.trim(), kind: kind === 'nacos' || binary ? kind : undefined, nacos_major: nacos ? nacosMajor : undefined,
    jar: binary ? '' : jar, exec: binary ? [jar, ...args] : undefined, java_home: binary ? undefined : draft.java.trim(), workdir,
    depends_on: depends, jvm_opts: binary ? undefined : existingArgumentLines(draft, 'jvm'), args: binary ? undefined : args, env, auto_start: draft.auto,
    health_check: nacos ? { type: 'tcp', target: String(nacosPort), startup_grace_seconds: 45 } : undefined,
    restart: { enabled: draft.restart, max_retries: 10, backoff_seconds: 3 } }, pid: process ? draft.inspected.pid : 0, identity: process ? draft.inspected.identity : '', redis_no_config: binary && kind === 'redis' && args.length === 0 && draft.redisNoConfig };
  if (process && !confirm('确认接管 ' + (node.label || node.name) + ' 的 PID ' + body.pid + '？\n保留当前进程和日志输出，不会现在重启。\n请确认原启动方式不会再次拉起，下次重启将使用填写的工作目录、环境变量和参数。')) {
    draft.message = '已取消接管，尚未保存。'; draft.messageError = false;
    renderExistingService(); toast(draft.message); return;
  }
  draft.saving = true; draft.messageError = false; draft.message = '正在保存…'; renderExistingService();
  try {
    if (!process) await preflightExistingJar(id, body.spec);
    const result = await api('POST', '/api/nodes/' + encodeURIComponent(id) + '/existing-service', body);
    draft.message = result && result.adopted ? '已接管运行进程，原 PID 和日志输出保持不变。' : '已登记服务，未启动进程。';
    draft.inspected = null;
    if (selId === id) { toast(draft.message); refresh(); }
  } catch (e) {
    let message = '保存失败：' + e.message;
    if (process) { draft.inspected = null; message += '\n请重新读取 PID 后再确认接管。'; }
    existingFailure(id, message);
  }
  finally { draft.saving = false; if (selId === id) renderExistingService(); }
}

let showTomcat = false;
// 'install' uploads an official package; 'existing' registers one already on the machine.
let tomcatMode = null;
function toggleTomcat(open) {
  const shouldOpen = open === undefined ? !serviceDrawerIs('tomcat') : open;
  if (!shouldOpen) { if (serviceDrawerIs('tomcat')) closeDrawers(); return; }
  if (!openServiceDrawer('tomcat')) return;
  const wrap = document.getElementById('tcWrap');
  if (!wrap) return;
  if (document.getElementById('tomcatFields')) {
    document.getElementById('tomcatFields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'tomcat']));
    return;
  }
  renderTomcatForm(wrap);
}

function tomcatModeChanged(mode) {
  if (serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'tomcat']))) return;
  tomcatMode = mode;
  const wrap = document.getElementById('tcWrap');
  wrap.innerHTML = '';
  renderTomcatForm(wrap);
}

function renderTomcatForm(wrap) {
  const n = nodes.find(x => x.id === serviceDrawerNode) || {};
  const win = n.os === 'windows', installable = !!n.tomcat_install;
  if (!tomcatMode || tomcatMode === 'install' && !installable) tomcatMode = installable ? 'install' : 'existing';
  const startButton = label => assignedRoleAction('service.control', canServiceOperate()) ? `<button class="primary" onclick="${tomcatMode === 'install' ? 'deployTomcat' : 'addTomcat'}(true)">${label}</button>` : '';
  const modes = `<section class="form-sec"><h3>部署方式</h3><div class="ng-modes" role="radiogroup" aria-label="部署方式">
      <label class="choice"><input type="radio" name="tc_mode" value="install" ${tomcatMode === 'install' ? 'checked' : ''} ${installable ? '' : 'disabled'} onchange="tomcatModeChanged('install')"><span><b>上传安装包部署</b><small>${installable ? '上传 Apache Tomcat 官方安装包，自动解压、设好端口并托管' : '这台机器的 Agent 需要升级后才能使用'}</small></span></label>
      <label class="choice"><input type="radio" name="tc_mode" value="existing" ${tomcatMode === 'existing' ? 'checked' : ''} onchange="tomcatModeChanged('existing')"><span><b>使用机器上已有的</b><small>Tomcat 已经放在目标机器上：填写安装目录</small></span></label>
    </div></section>`;
  if (tomcatMode === 'install') {
    wrap.innerHTML = `<fieldset id="tomcatFields" class="plain-fieldset">${modes}
    <section class="form-sec"><h3>安装包</h3><div class="form-grid">
      <div><label for="tci_name">服务名 *</label><input id="tci_name" placeholder="tomcat-order" autocomplete="off"><div class="f-hint">安装到 Agent 数据目录的 apps/服务名/tomcat</div></div>
      <div><label>官方安装包 *</label>${fileBox('tci_file', '.zip,.tar.gz,.tgz', false, '未选择')}<div class="f-hint">apache-tomcat-版本${win ? '.zip（Windows 版）' : '.tar.gz'}，不是 -src 源码包；也可以是连同应用一起打包的 Tomcat，最大 2 GB</div></div>
      <div class="f-wide"><label>JDK</label>${jdkSelectHtml('tci_java')}<div class="f-hint">Tomcat 8.5 需 Java 7+，9 需 Java 8+，10.1 需 Java 11+，11 需 Java 17+；不选时用机器环境变量里的 JAVA_HOME</div></div>
      <div><label for="tci_port">HTTP 端口</label><input type="number" id="tci_port" min="1" max="65535" value="8080"><div class="f-hint">写入 conf/server.xml，也用于健康检查</div></div>
      <div><label for="tci_jvm">JVM 参数</label><input id="tci_jvm" value="-Xms512m -Xmx1024m"><div class="f-hint">写入 CATALINA_OPTS</div></div>
      <div class="chk f-wide"><input type="checkbox" id="tci_samples" checked><label for="tci_samples">删除自带的示例和管理应用（docs、examples、manager、host-manager），保留 ROOT</label></div>
      <div class="chk f-wide"><input type="checkbox" id="tci_auto" checked><label for="tci_auto">Agent 启动时自动拉起</label></div>
    </div></section>
    <div class="d-note">以 catalina run 前台方式托管，由 Agent 启停；关机端口（8005）会关闭，同一台机器可以部署多个 Tomcat。部署后在该服务“修改 → 前端与 WAR”里上传 war 包到 webapps。</div>
    <div class="d-note" id="tomcatInstallMessage" role="status" aria-live="polite"></div>
    <div class="form-actions"><button onclick="deployTomcat(false)">只部署</button>${startButton('部署并启动')}</div>
  </fieldset>`;
    document.getElementById('tomcatFields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'tomcat']));
    return;
  }
  wrap.innerHTML = `<fieldset id="tomcatFields" class="plain-fieldset">${modes}
    <section class="form-sec"><h3>Tomcat</h3><div class="form-grid">
      <div><label for="tc_name">服务名 *</label><input id="tc_name" placeholder="tomcat-order"></div>
      <div><label for="tc_home">安装目录 CATALINA_HOME *</label><input id="tc_home" placeholder="${win ? 'D:\\apache-tomcat-9.0.85' : '/opt/tomcat'}"><div class="f-hint">Tomcat 需已放在目标机器上</div></div>
      <div class="f-wide"><label>JDK</label>${jdkSelectHtml('tc_java')}</div>
      <div><label for="tc_port">端口</label><input type="number" id="tc_port" value="8080"><div class="f-hint">用于健康检查</div></div>
      <div><label for="tc_jvm">JVM 参数</label><input id="tc_jvm" placeholder="-Xms512m -Xmx2g"><div class="f-hint">写入 CATALINA_OPTS</div></div>
      <div class="chk"><input type="checkbox" id="tc_auto" checked><label for="tc_auto">Agent 启动时自动拉起</label></div>
    </div></section>
    <div class="d-note">以 catalina ${win ? 'run（catalina.bat）' : 'run（catalina.sh）'} 前台方式托管。war 包在该服务“修改 → 前端”里上传到 webapps。</div>
    <div class="form-actions"><button onclick="addTomcat(false)">只添加</button>${startButton('添加并启动')}</div>
  </fieldset>`;
  document.getElementById('tomcatFields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'tomcat']));
}

async function deployTomcat(start) {
  const nodeId = serviceDrawerNode;
  if (!serviceDrawerAllowed(nodeId) || selId !== nodeId || !serviceDrawerIs('tomcat', nodeId)) return;
  const busyKey = JSON.stringify([nodeId, 'tomcat']);
  if (serviceCreateBusy.has(busyKey)) return;
  const node = nodes.find(x => x.id === nodeId) || {};
  if (!node.tomcat_install) { toast('这台机器的 Agent 需要升级后，才能上传安装包部署 Tomcat。', true); return; }
  const form = document.getElementById('tomcatFields');
  const name = v('tci_name'), file = document.getElementById('tci_file').files[0], port = Number(v('tci_port'));
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(name)) { toast('请填写服务名（字母、数字、点、横线、下划线）。', true); return; }
  if (!file || !/\.(zip|tar\.gz|tgz)$/i.test(file.name)) { toast('请选择 Tomcat 官方安装包（.zip 或 .tar.gz）。', true); return; }
  if (/-src\./i.test(file.name)) { toast('这是 Tomcat 源码包，请改选 apache-tomcat-版本.zip 或 .tar.gz。', true); return; }
  // The upload limit, checked here rather than after sending the whole file.
  if (file.size > 2 * 1024 * 1024 * 1024) { toast(`安装包 ${(file.size / 1073741824).toFixed(1)} GB，超过 2 GB 的上传上限。`, true); return; }
  if (!Number.isInteger(port) || port < 1 || port > 65535) { toast('HTTP 端口应为 1–65535。', true); return; }
  if ((node.services || []).some(s => s.name === name)) { toast(`服务名 ${name} 已存在`, true); return; }
  const fd = new FormData();
  fd.append('name', name); fd.append('port', String(port));
  fd.append('java_home', document.getElementById('tci_java').value.trim()); fd.append('jvm_opts', v('tci_jvm'));
  fd.append('remove_samples', document.getElementById('tci_samples').checked ? '1' : '0');
  fd.append('auto_start', document.getElementById('tci_auto').checked ? '1' : '0'); fd.append('start', start ? '1' : '0');
  fd.append('file', file);
  serviceCreateBusy.add(busyKey); form.disabled = true;
  const message = document.getElementById('tomcatInstallMessage');
  message.textContent = '';
  try {
    const result = await uploadWithProgress('/api/nodes/' + encodeURIComponent(nodeId) + '/tomcat/install', fd, '部署 Tomcat ' + name);
    if (result && result.start_error) {
      if (serviceDrawerIs('tomcat', nodeId) && document.getElementById('tomcatInstallMessage') === message) message.textContent = 'Tomcat 已部署，但启动失败：' + result.start_error;
      toast('Tomcat 已部署，但启动失败：' + result.start_error, true); refresh(); return;
    }
    toast(start ? `Tomcat 已部署并开始启动（端口 ${port}）` : 'Tomcat 已部署');
    if (serviceDrawerNode === nodeId && document.getElementById('tomcatFields') === form) {
      if (serviceDrawerIs('tomcat', nodeId)) closeDrawers();
      document.getElementById('tcWrap').innerHTML = '';
    }
    refresh();
  } catch (e) {
    if (serviceDrawerIs('tomcat', nodeId) && document.getElementById('tomcatInstallMessage') === message) message.textContent = '部署失败：' + e.message;
    toast(e.message, true);
  } finally {
    progHide();
    serviceCreateBusy.delete(busyKey); form.disabled = false;
    const current = document.getElementById('tomcatFields');
    if (serviceDrawerNode === nodeId && current) current.disabled = false;
  }
}

async function addTomcat(start) {
  const nodeId = serviceDrawerNode;
  if (!serviceDrawerAllowed(nodeId) || selId !== nodeId || !serviceDrawerIs('tomcat', nodeId)) return;
  const busyKey = JSON.stringify([nodeId, 'tomcat']);
  if (serviceCreateBusy.has(busyKey)) return;
  const form = document.getElementById('tomcatFields');
  const name = v('tc_name'), home = v('tc_home');
  if (!name || !home) { toast('服务名和 CATALINA_HOME 必填', true); return; }
  const cur = (nodes.find(x => x.id === nodeId) || {}).services || [];
  if (cur.some(s => s.name === name)) { toast(`服务名 ${name} 已存在`, true); return; }
  const base = '/api/nodes/' + encodeURIComponent(nodeId);
  const payload = {
    name, home,
    java_home: document.getElementById('tc_java').value.trim(),
    port: parseInt(v('tc_port'), 10) || 8080,
    jvm_opts: v('tc_jvm'),
    auto_start: document.getElementById('tc_auto').checked,
  };
  serviceCreateBusy.add(busyKey);
  form.disabled = true;
  try {
    await api('POST', `${base}/tomcat`, payload);
    if (start) await api('POST', `${base}/services/${encodeURIComponent(name)}/start`);
    toast(start ? 'Tomcat 已添加并启动' : 'Tomcat 已添加');
    if (serviceDrawerNode === nodeId && document.getElementById('tomcatFields') === form) {
      if (serviceDrawerIs('tomcat', nodeId)) closeDrawers();
      document.getElementById('tcWrap').innerHTML = '';
    }
    refresh();
  } catch (e) { toast(e.message, true); }
  finally {
    serviceCreateBusy.delete(busyKey); form.disabled = false;
    const current = document.getElementById('tomcatFields');
    if (serviceDrawerNode === nodeId && current) current.disabled = false;
  }
}

function toggleNacos(open) {
  const shouldOpen = open === undefined ? !serviceDrawerIs('nacos') : open;
  if (!shouldOpen) { if (serviceDrawerIs('nacos')) closeDrawers(); return; }
  const node = nodes.find(n => n.id === selId);
  if (!node || !node.nacos_install || !openServiceDrawer('nacos')) return;
  const wrap = document.getElementById('nacosWrap');
  if (!document.getElementById('nacosFields')) {
    wrap.innerHTML = `<fieldset id="nacosFields" class="plain-fieldset">
      <section class="form-sec"><h3>安装包</h3><div class="form-grid">
        <div><label for="nacos_name">服务名 *</label><input id="nacos_name" placeholder="nacos-main"><div class="f-hint">安装到 Agent 数据目录的 apps/服务名/nacos</div></div>
        <div><label>官方离线安装包 *</label>${fileBox('nacos_file', '.zip,.tar.gz,.tgz', false, '未选择')}<div class="f-hint">nacos-server 的 zip 或 tar.gz</div></div>
        <div><label for="nacos_major">Nacos 版本 *</label><select id="nacos_major"><option value="2">2.x（JDK 8+）</option><option value="3">3.x（JDK 17+）</option></select><div class="f-hint">选择安装包后按文件名自动识别</div></div>
        <div><label for="nacos_port">服务端口</label><input id="nacos_port" type="number" min="1" max="65535" value="8848"></div>
        <div><label for="nacos_memory">堆内存 MB</label><input id="nacos_memory" type="number" min="512" max="32768" value="512"><div class="f-hint">最少 512</div></div>
        <div class="f-wide"><label>JDK</label>${jdkSelectHtml('nacos_java')}</div>
        <div class="chk f-wide"><input id="nacos_auto" type="checkbox" checked><label for="nacos_auto">Agent 启动时自动拉起</label></div>
      </div></section>
      <section class="form-sec"><h3>运行模式</h3>${nacosModeHtml(node)}</section>
      <section class="form-sec"><h3>鉴权</h3>
        <label class="check-line"><input id="nacos_auth" type="checkbox" checked> 启用 Nacos 默认鉴权</label>
        <div class="form-grid">
          <div><label for="nacos_admin_user">管理员用户名</label><input id="nacos_admin_user" value="nacos" readonly><div class="f-hint">Nacos 固定为 nacos</div></div>
          <div><label for="nacos_admin_password">初始管理员密码</label><div class="f-inline"><input id="nacos_admin_password" type="password" autocomplete="new-password" oninput="nacosPasswordChanged()" placeholder="可手填或生成"><button type="button" onclick="nacosGenerateSecret('nacos_admin_password','hex')">随机生成</button></div><div class="f-hint">填写后会启动 Nacos 并初始化管理员，不保存到配置文件</div></div>
        </div>
        <details class="sub-details"><summary>密钥与服务身份（已自动生成）</summary><div class="form-grid">
          <div class="f-wide"><label for="nacos_token">Token 签名密钥</label><div class="f-inline"><input id="nacos_token" autocomplete="off"><button type="button" onclick="nacosGenerateSecret('nacos_token','base64')">随机生成</button></div><div class="f-hint">Base64，解码后至少 32 字节</div></div>
          <div><label for="nacos_identity_key">服务身份 Key</label><div class="f-inline"><input id="nacos_identity_key" autocomplete="off"><button type="button" onclick="nacosGenerateSecret('nacos_identity_key','identity')">随机生成</button></div></div>
          <div><label for="nacos_identity_value">服务身份 Value</label><div class="f-inline"><input id="nacos_identity_value" autocomplete="off"><button type="button" onclick="nacosGenerateSecret('nacos_identity_value','hex')">随机生成</button></div></div>
          <div class="f-wide f-hint">集群各节点要使用相同的三项参数。</div>
        </div></details>
      </section>
      <div id="nacosInstallMessage" class="err-text" role="status"></div>
      <div class="form-actions"><button id="nacosDeployBtn" onclick="addNacos(false)">只部署</button><button class="primary" onclick="addNacos(true)">部署并启动</button></div>
    </fieldset>`;
    document.getElementById('nacos_file').addEventListener('change', nacosFileChanged);
    nacosModeChanged();
    nacosGenerateAllAuth();
  }
  document.getElementById('nacosFields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, 'nacos']));
  nacosPasswordChanged();
}

// The official package defaults to cluster mode, which cannot start without an
// external database, so the mode is an explicit choice.
function nacosModeHtml(node) {
  if (!node.nacos_mode) return '<div class="d-note warn-text">当前 Agent 版本按安装包 bin/startup.sh 的默认模式启动（官方包默认集群，没有外部数据库时无法启动）。请先升级 Agent 到 0.64.0，或部署后把 bin/startup.sh 里的 MODE 改为 standalone。</div>';
  const choice = (value, title, text, checked, enabled = true) => `<label class="choice"><input type="radio" name="nacos_mode" value="${value}" ${checked ? 'checked' : ''} ${enabled ? '' : 'disabled'} onchange="nacosModeChanged()"><span><b>${title}</b><small>${text}</small></span></label>`;
  return `<div class="choice-list" style="margin-top:0">
      ${choice('standalone', '单机，内置数据库', '不需要外部数据库，数据存在安装目录的 data/ 下。测试或单台使用选这个。', true)}
      ${choice('standalone-db', '单机，外部数据库', '单个节点，数据存到 MySQL、PostgreSQL、Oracle、SQL Server 或达梦。', false, node.nacos_database)}
      ${choice('cluster', '集群', '多个节点共用一个外部数据库，每台机器都要部署，成员列表保持一致。')}
    </div>
    <div id="nacos_db" hidden>${node.nacos_database ? nacosDbFields('nacos_') : '<div class="d-note warn-text">请先升级 Agent，再配置外部数据库。</div>'}
      ${node.nacos_database ? `<div class="responsive-toolbar"><button type="button" id="nacosTestDatabaseBtn" onclick="testNacosDeployDatabase()">测试连接</button><span class="d-note" style="margin:0">从目标机器发起</span></div><div id="nacos_db_result" class="db-test-result" role="status"></div>` : ''}
      <div id="nacos_members_wrap" class="form-grid" hidden><div class="f-wide"><label for="nacos_members">集群成员 *</label><textarea id="nacos_members" rows="3" style="width:100%" placeholder="192.168.1.11:8848&#10;192.168.1.12:8848&#10;192.168.1.13:8848"></textarea><div class="f-hint">每行一个 IP:端口，写入 conf/cluster.conf</div></div></div>
      <div class="d-note">数据库要先有 Nacos 的表：先“只部署”，到“修改 → 概览 → 数据库设置”测试连接并点“建表”（或自己执行建表脚本），然后再启动。</div>
    </div>`;
}

function nacosModeValue() { return document.querySelector('input[name="nacos_mode"]:checked')?.value || ''; }

function nacosModeChanged() {
  const mode = nacosModeValue(), db = document.getElementById('nacos_db');
  if (!db) return;
  db.hidden = mode === 'standalone';
  document.getElementById('nacos_members_wrap').hidden = mode !== 'cluster';
}

function nacosFileChanged() {
  const file = document.getElementById('nacos_file').files[0], match = file && /nacos-server[-_.]v?([23])\./i.exec(file.name);
  if (match) document.getElementById('nacos_major').value = match[1];
}

// Returns the mode fields of the deploy form, or null after reporting a problem.
function nacosModeFields(start) {
  const mode = nacosModeValue();
  if (!mode) return {};
  const fields = { mode: mode === 'cluster' ? 'cluster' : 'standalone' };
  if (mode === 'standalone') return fields;
  const filled = !!document.getElementById('nacos_db_type') && !!(v('nacos_db_host') || v('nacos_db_url'));
  const members = mode === 'cluster' ? document.getElementById('nacos_members').value.split(/[\s,;]+/).filter(Boolean) : [];
  if (filled || mode !== 'cluster' || start) {
    const db = nacosDbRead('nacos_');
    if (!db) return null;
    for (const [field, value] of Object.entries(db)) fields['db_' + field] = String(value);
  }
  if (mode === 'cluster') {
    if (start && !members.length) { toast('请填写集群成员，每行一个 IP:端口。', true); return null; }
    fields.members = members.join('\n');
  }
  return fields;
}

function nacosPasswordChanged() {
  const button = document.getElementById('nacosDeployBtn');
  if (button) button.hidden = !!document.getElementById('nacos_admin_password').value;
}

function nacosGenerateSecret(id, format) {
  if (!window.crypto || !crypto.getRandomValues) { toast('当前浏览器不支持安全随机数，请手动填写。', true); return; }
  const bytes = new Uint8Array(format === 'base64' ? 32 : format === 'identity' ? 12 : 24);
  crypto.getRandomValues(bytes);
  document.getElementById(id).value = format === 'base64' ? btoa(String.fromCharCode(...bytes))
    : (format === 'identity' ? 'jarpilot-' : '') + [...bytes].map(byte => byte.toString(16).padStart(2, '0')).join('');
  if (id === 'nacos_admin_password') nacosPasswordChanged();
}

function nacosGenerateAllAuth() {
  for (const [id, format] of [['nacos_token','base64'],['nacos_identity_key','identity'],['nacos_identity_value','hex']]) {
    if (!document.getElementById(id).value) nacosGenerateSecret(id, format);
  }
}

async function addNacos(start) {
  const nodeId = serviceDrawerNode, node = nodes.find(n => n.id === nodeId);
  if (!serviceDrawerAllowed(nodeId) || !node || !node.nacos_install || selId !== nodeId || !serviceDrawerIs('nacos', nodeId)) return;
  const key = JSON.stringify([nodeId, 'nacos']);
  if (serviceCreateBusy.has(key)) return;
  const form = document.getElementById('nacosFields'), name = v('nacos_name'), file = document.getElementById('nacos_file').files[0];
  const port = parseInt(v('nacos_port'), 10), memory = parseInt(v('nacos_memory'), 10);
  const adminPassword = document.getElementById('nacos_admin_password').value;
  const authEnabled = document.getElementById('nacos_auth').checked;
  const effectiveStart = start || !!adminPassword;
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(name) || !file || !/\.(zip|tar\.gz|tgz)$/i.test(file.name) || !Number.isInteger(port) || port < 1 || port > 65535 || !Number.isInteger(memory) || memory < 512 || memory > 32768) {
    toast('请填写有效的服务名、Nacos 安装包、端口和内存。', true); return;
  }
  if ((node.services || []).some(s => s.name === name)) { toast('服务名已存在，请换一个名称。', true); return; }
  if (adminPassword && !authEnabled) { toast('已填写初始管理员密码，请先勾选“启用 Nacos 默认鉴权”；也可清空密码，仅部署服务。', true); return; }
  if (adminPassword && !node.nacos_manage) { toast('目标 Agent 不支持初始化管理员密码，请先升级 Agent。', true); return; }
  if (adminPassword && (adminPassword.length < 12 || adminPassword.length > 128)) { toast('初始管理员密码须为 12–128 位。', true); return; }
  const modeFields = nacosModeFields(effectiveStart);
  if (!modeFields) return;
  const jars = modeFields.db_type ? nacosDbJars('nacos_') : [];
  if (!jars) return;
  // Uploading drivers, the start that follows them and the password set-up are
  // separate requests with their own operations: check before deploying.
  const missing = jars.length && !assignedRoleAction('service.file', canServiceOperate()) ? '“上传与编辑文件”权限，不能随部署上传数据库驱动和插件 JAR'
    : jars.length && effectiveStart && !assignedRoleAction('service.control', canServiceOperate()) ? '“启动、停止、重启服务”权限；带数据库驱动部署后需要单独启动，请选“只部署”'
    : adminPassword && effectiveStart && !assignedRoleAction('service.edit', canServiceOperate()) ? '“修改与删除服务”权限，不能初始化管理员密码；请留空初始管理员密码' : '';
  if (missing) { toast('当前账号没有' + missing + '。', true); return; }
  const fd = new FormData();
  fd.append('name', name); fd.append('major', v('nacos_major'));
  for (const [field, value] of Object.entries(modeFields)) fd.append(field, value);
  fd.append('java_home', v('nacos_java')); fd.append('port', String(port)); fd.append('memory_mb', String(memory));
  fd.append('auto_start', document.getElementById('nacos_auto').checked ? '1' : '0'); fd.append('start', effectiveStart && !jars.length ? '1' : '0');
  fd.append('auth_configured', '1'); fd.append('auth_enabled', authEnabled ? '1' : '0');
  fd.append('token_secret', v('nacos_token')); fd.append('identity_key', v('nacos_identity_key')); fd.append('identity_value', v('nacos_identity_value'));
  fd.append('file', file);
  serviceCreateBusy.add(key); form.disabled = true;
  document.getElementById('nacosInstallMessage').textContent = '';
  try {
    const result = await uploadWithProgress('/api/nodes/' + encodeURIComponent(nodeId) + '/nacos', fd, '部署 Nacos ' + name);
    if (jars.length) {
      // Plugins and drivers must be in place before the first start.
      const base = `/api/nodes/${encodeURIComponent(nodeId)}/services/${encodeURIComponent(name)}`;
      try { for (const jar of jars) await pushFile(base, jar, 'plugins/' + jar.name); }
      catch (e) { throw new Error(`Nacos 已部署但没有启动，上传 JAR 失败（${e.message}）。请到“修改 → 概览 → 数据库设置”重新上传后启动`); }
      if (effectiveStart) {
        try { await api('POST', base + '/start'); result.started = true; } catch (e) { result.start_error = e.message; }
      }
    }
    if (effectiveStart && adminPassword && result && result.started) {
      progIndet('等待 Nacos 就绪并初始化管理员密码…');
      try {
        await api('POST', '/api/nodes/' + encodeURIComponent(nodeId) + '/services/' + encodeURIComponent(name) + '/nacos',
          { op:'admin_init', major:Number(v('nacos_major')), port, new_password:adminPassword });
        toast('Nacos 已部署，管理员密码已初始化。');
      } catch (e) {
        if (serviceDrawerIs('nacos', nodeId)) document.getElementById('nacosInstallMessage').textContent = 'Nacos 已部署，但管理员密码未初始化：' + e.message + '。服务启动后可到“修改 → 命名空间、配置”重试。';
        toast('Nacos 已部署，但管理员密码未初始化：' + e.message, true); refresh(); return;
      }
    }
    if (result && result.start_error) {
      if (serviceDrawerIs('nacos', nodeId)) document.getElementById('nacosInstallMessage').textContent = 'Nacos 已部署，但启动失败：' + result.start_error + '。管理员密码尚未初始化；请修复启动问题后到“修改 → 命名空间、配置”初始化。';
      toast('Nacos 已部署，但启动失败：' + result.start_error, true); refresh(); return;
    }
    else toast(effectiveStart ? 'Nacos 已部署并开始启动' : 'Nacos 已部署');
    if (serviceDrawerIs('nacos', nodeId)) closeDrawers();
    refresh();
  } catch (e) {
    if (serviceDrawerIs('nacos', nodeId)) document.getElementById('nacosInstallMessage').textContent = '部署失败：' + e.message;
    toast('部署失败：' + e.message, true);
  }
  finally { serviceCreateBusy.delete(key); form.disabled = false; progHide(); }
}

let nacosManageState = null;
function nacosManagerCurrent(state = nacosManageState) {
  const node = state && nodes.find(item => item.id === state.node);
  return !!(state && nacosManageState === state && selId === state.node && node && node.online && node.nacos_manage &&
    (node.services || []).some(item => item.name === state.service && item.kind === 'nacos') && canServiceOperate() &&
    document.getElementById('nacosManageDrawer').classList.contains('open'));
}

function openNacosManager(service) {
  const node = nodes.find(item => item.id === selId), svc = node && (node.services || []).find(item => item.name === service);
  if (!node || !node.online || !node.nacos_manage || !svc || svc.kind !== 'nacos' || !canServiceOperate()) return;
  const port = Number(String(svc.health_target || '').match(/(\d+)$/)?.[1]) || 8848;
  nacosManageState = { node: node.id, service, major: svc.nacos_major || (/^Nacos 2/i.test(svc.label || '') ? 2 : 3), port, username: 'nacos', password: '',
    view: 'login', namespaces: [], namespace: 'public', configs: [], total: 0, page: 1, dataFilter: '', groupFilter: '', editor: null, nsEditor: null, busy: false };
  document.getElementById('nacosManageTitle').textContent = 'Nacos 命名空间与配置 · ' + service;
  openDrawer('nacosManageDrawer');
  renderNacosManager();
}

async function nacosManagerCall(op, fields = {}, state = nacosManageState) {
  if (!nacosManagerCurrent(state)) throw new Error('目标 Nacos 服务已变化，请重新打开。');
  return api('POST', '/api/nodes/' + encodeURIComponent(state.node) + '/services/' + encodeURIComponent(state.service) + '/nacos',
    { op, major: state.major, port: state.port, username: state.username, password: state.password, ...fields });
}

function renderNacosManager() {
  const s = nacosManageState, body = document.getElementById('nacosManageBody');
  if (!body || !nacosManagerCurrent(s)) return;
  if (s.view === 'login') {
    body.innerHTML = `<div class="card"><h3>Nacos 账号鉴权</h3><div class="form-grid">
      <div><label>版本</label><select id="nacMajor"><option value="2" ${s.major === 2 ? 'selected' : ''}>2.x</option><option value="3" ${s.major === 3 ? 'selected' : ''}>3.x</option></select></div>
      <div><label>本机 Nacos API 端口</label><input id="nacPort" type="number" min="1" max="65535" value="${s.port}"></div>
      <div><label>Nacos 用户名</label><input id="nacUser" value="${esc(s.username)}" autocomplete="username"></div>
      <div><label>Nacos 密码</label><input id="nacPassword" type="password" autocomplete="current-password"></div></div>
      <button class="primary" id="nacConnectBtn" onclick="nacosManagerConnect()">鉴权并读取命名空间</button>
      <h3 class="d-sec">首次初始化管理员密码</h3>
      <div class="responsive-toolbar"><input value="nacos" readonly aria-label="Nacos 初始管理员用户名" style="max-width:110px">
        <input id="nacAdminInitPassword" type="password" autocomplete="new-password" placeholder="至少 12 位"><button type="button" onclick="nacosGenerateSecret('nacAdminInitPassword','hex')">随机生成</button>
        <button type="button" onclick="nacosInitializeAdmin()">初始化密码</button></div>
      <div class="d-note">使用 Nacos 自己的账号权限。凭据仅保存在当前打开的抽屉中，关闭后清除；3.x 的命名空间管理需要 Nacos 管理员权限。</div></div>`;
    return;
  }
  const tabs = `<div class="responsive-toolbar" style="margin:8px 0"><button class="${s.view === 'namespaces' ? 'primary' : ''}" onclick="nacosManagerSwitch('namespaces')">命名空间</button>
    <button class="${s.view === 'configs' ? 'primary' : ''}" onclick="nacosManagerSwitch('configs')">配置</button>
    <button onclick="nacosManageState=null;closeDrawers()">断开账号</button></div>`;
  const info = `<div class="d-note">${esc(s.service)} · Nacos ${s.major}.x · 127.0.0.1:${s.port} · ${esc(s.username)}</div>`;
  body.innerHTML = info + tabs + (s.view === 'namespaces' ? nacosNamespaceHTML(s) : nacosConfigHTML(s));
}

async function nacosManagerConnect() {
  const s = nacosManageState;
  if (!nacosManagerCurrent(s) || s.busy) return;
  s.major = Number(document.getElementById('nacMajor').value);
  s.port = Number(document.getElementById('nacPort').value);
  s.username = document.getElementById('nacUser').value.trim();
  s.password = document.getElementById('nacPassword').value;
  if (!s.username || !s.password || !Number.isInteger(s.port) || s.port < 1 || s.port > 65535) { toast('请输入有效的 Nacos 账号、密码和端口。', true); return; }
  s.busy = true; document.getElementById('nacConnectBtn').disabled = true;
  try {
    const data = await nacosManagerCall('namespaces', {}, s);
    if (!nacosManagerCurrent(s)) return;
    s.namespaces = data.namespaces || []; s.view = 'namespaces'; renderNacosManager();
  } catch (e) { if (nacosManagerCurrent(s)) { toast('Nacos 鉴权/读取失败：' + e.message, true); document.getElementById('nacConnectBtn').disabled = false; } }
  finally { s.busy = false; }
}

async function nacosInitializeAdmin() {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy || s.view !== 'login') return;
  const password = document.getElementById('nacAdminInitPassword').value;
  if (password.length < 12 || password.length > 128) { toast('Nacos 管理员密码须为 12–128 位。', true); return; }
  s.major = Number(document.getElementById('nacMajor').value); s.port = Number(document.getElementById('nacPort').value);
  s.busy = true;
  try {
    await nacosManagerCall('admin_init', { new_password: password }, s);
    if (nacosManagerCurrent(s)) { document.getElementById('nacPassword').value = password; document.getElementById('nacAdminInitPassword').value = ''; toast('Nacos 初始管理员密码已设置，可直接鉴权。'); }
  } catch (e) { if (nacosManagerCurrent(s)) toast('初始化密码失败：' + e.message, true); }
  finally { s.busy = false; }
}

function nacosNamespaceHTML(s) {
  const rows = s.namespaces.map(item => `<tr><td>${esc(item.id)}</td><td>${esc(item.name)}</td><td>${esc(item.desc)}</td><td>${item.config_count ?? '—'}</td><td>
    ${item.id === 'public' ? '' : `<button data-namespace="${esc(item.id)}" onclick="nacosEditNamespace(this.dataset.namespace)">编辑</button>
    <button class="danger" data-namespace="${esc(item.id)}" onclick="nacosDeleteNamespace(this.dataset.namespace)">删除</button>`}</td></tr>`).join('');
  const editor = s.nsEditor ? `<div class="card"><h3>${s.nsEditor.creating ? '新增' : '编辑'}命名空间</h3><div class="form-grid">
    <div><label>命名空间 ID${s.major === 2 ? ' *' : ''}</label><input id="nacNsID" value="${esc(s.nsEditor.id)}" ${s.nsEditor.creating ? '' : 'readonly'}></div>
    <div><label>显示名称 *</label><input id="nacNsName" value="${esc(s.nsEditor.name)}"></div>
    <div><label>说明</label><input id="nacNsDesc" value="${esc(s.nsEditor.desc)}"></div></div>
    <button class="primary" onclick="nacosSaveNamespace()">保存</button><button onclick="nacosManageState.nsEditor=null;renderNacosManager()">取消</button></div>` : '';
  return `<div class="responsive-toolbar"><button onclick="nacosEditNamespace('')">＋ 新增命名空间</button><button onclick="nacosLoadNamespaces()">刷新</button></div>${editor}
    ${rows ? `<div class="table-scroll"><table><thead><tr><th>ID</th><th>名称</th><th>说明</th><th>配置数</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table></div>` : '<div class="d-note">暂无命名空间</div>'}`;
}

function nacosEditNamespace(id) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  const item = id && s.namespaces.find(entry => entry.id === id);
  s.nsEditor = { creating: !item, id: item ? item.id : '', name: item ? item.name : '', desc: item ? item.desc : '' };
  renderNacosManager();
}

async function nacosLoadNamespaces() {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  s.busy = true;
  try { const data = await nacosManagerCall('namespaces', {}, s); if (nacosManagerCurrent(s)) { s.namespaces = data.namespaces || []; renderNacosManager(); } }
  catch (e) { if (nacosManagerCurrent(s)) toast(e.message, true); }
  finally { s.busy = false; }
}

async function nacosSaveNamespace() {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy || !s.nsEditor) return;
  const id = document.getElementById('nacNsID').value.trim(), name = document.getElementById('nacNsName').value.trim(), desc = document.getElementById('nacNsDesc').value.trim();
  if (!name || s.major === 2 && !id) { toast('命名空间名称和 ID 必填。', true); return; }
  s.busy = true;
  try { await nacosManagerCall(s.nsEditor.creating ? 'namespace_create' : 'namespace_update', { namespace_id: id, namespace_name: name, namespace_desc: desc }, s);
    if (nacosManagerCurrent(s)) { s.nsEditor = null; toast('命名空间已保存'); s.busy = false; await nacosLoadNamespaces(); } }
  catch (e) { if (nacosManagerCurrent(s)) toast('保存命名空间失败：' + e.message, true); }
  finally { s.busy = false; }
}

async function nacosDeleteNamespace(id) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy || !id || id === 'public') return;
  if (!confirm(`确认删除命名空间 ${id}？请先核对其中的配置和服务。`)) return;
  s.busy = true;
  try { await nacosManagerCall('namespace_delete', { namespace_id: id }, s);
    if (nacosManagerCurrent(s)) { if (s.namespace === id) s.namespace = 'public'; toast('命名空间已删除'); s.busy = false; await nacosLoadNamespaces(); } }
  catch (e) { if (nacosManagerCurrent(s)) toast('删除命名空间失败：' + e.message, true); }
  finally { s.busy = false; }
}

function nacosConfigHTML(s) {
  const choices = [{ id: 'public', name: 'public' }, ...s.namespaces.filter(item => item.id !== 'public')];
  const options = choices.map(item => `<option value="${esc(item.id)}" ${item.id === s.namespace ? 'selected' : ''}>${esc(item.name || item.id)} · ${esc(item.id)}</option>`).join('');
  const rows = s.configs.map(item => `<tr><td>${esc(item.data_id)}</td><td>${esc(item.group)}</td><td>${esc(item.type || '—')}</td><td>
    <button data-id="${esc(item.data_id)}" data-group="${esc(item.group)}" onclick="nacosEditConfig(this.dataset.id,this.dataset.group)">编辑</button>
    <button class="danger" data-id="${esc(item.data_id)}" data-group="${esc(item.group)}" onclick="nacosDeleteConfig(this.dataset.id,this.dataset.group)">删除</button></td></tr>`).join('');
  const configTypes = ['yaml','properties','json','text','xml','html'];
  if (s.editor && s.editor.type && !configTypes.includes(s.editor.type)) configTypes.unshift(s.editor.type);
  const editor = s.editor ? `<div class="card"><h3>${s.editor.creating ? '新增配置' : '编辑配置'}</h3>
    <div class="form-grid"><div><label>Data ID *</label><input id="nacDataID" value="${esc(s.editor.dataId)}" ${s.editor.creating ? '' : 'readonly'}></div>
    <div><label>Group *</label><input id="nacGroup" value="${esc(s.editor.group)}" ${s.editor.creating ? '' : 'readonly'}></div>
    <div><label>类型</label><select id="nacConfigType">${configTypes.map(type => `<option value="${esc(type)}" ${type === s.editor.type ? 'selected' : ''}>${esc(type)}</option>`).join('')}</select></div></div>
    <label>配置内容</label><textarea id="nacContent" rows="18" spellcheck="false" style="width:100%;font-family:monospace">${esc(s.editor.content)}</textarea>
    <div class="responsive-toolbar"><button class="primary" onclick="nacosPublishConfig()">发布配置</button><button onclick="nacosManageState.editor=null;renderNacosManager()">取消</button></div>
    <div class="d-note">发布会立即更新 Nacos 中该命名空间、Group 和 Data ID 对应的配置；请核对目标。</div></div>` : '';
  const maxPage = Math.max(1, Math.ceil(s.total / 50));
  return `<div class="responsive-toolbar" style="margin-bottom:8px"><label>命名空间 <select id="nacNamespace" onchange="nacosNamespaceChanged(this.value)">${options}</select></label>
    <button onclick="nacosEditConfig('','')">＋ 新增配置</button><button onclick="nacosLoadConfigs()">刷新</button></div>
    <div class="responsive-toolbar" style="margin-bottom:8px"><input id="nacFilterID" placeholder="按 Data ID 搜索" value="${esc(s.dataFilter)}">
      <input id="nacFilterGroup" placeholder="按 Group 搜索" value="${esc(s.groupFilter)}"><button onclick="nacosSearchConfigs()">查询</button></div>
    ${editor}${rows ? `<div class="table-scroll"><table><thead><tr><th>Data ID</th><th>Group</th><th>类型</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table></div>` : '<div class="d-note">该命名空间暂无匹配配置</div>'}
    <div class="responsive-toolbar"><button onclick="nacosPage(-1)" ${s.page <= 1 ? 'disabled' : ''}>上一页</button><span>第 ${s.page}/${maxPage} 页 · 共 ${s.total} 条</span><button onclick="nacosPage(1)" ${s.page >= maxPage ? 'disabled' : ''}>下一页</button></div>`;
}

async function nacosManagerSwitch(view) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy || !['namespaces','configs'].includes(view)) return;
  s.view = view; s.editor = null; s.nsEditor = null; renderNacosManager();
  if (view === 'configs') await nacosLoadConfigs();
  else await nacosLoadNamespaces();
}

async function nacosLoadConfigs() {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  s.busy = true;
  try {
    const data = await nacosManagerCall('configs', { namespace_id: s.namespace, page_no: s.page, page_size: 50, data_id: s.dataFilter, group: s.groupFilter }, s);
    if (nacosManagerCurrent(s)) { s.configs = data.configs || []; s.total = data.total || 0; renderNacosManager(); }
  } catch (e) { if (nacosManagerCurrent(s)) toast('读取 Nacos 配置失败：' + e.message, true); }
  finally { s.busy = false; }
}

function nacosNamespaceChanged(id) {
  const s = nacosManageState; if (!nacosManagerCurrent(s)) return;
  s.namespace = id; s.page = 1; s.editor = null; nacosLoadConfigs();
}

function nacosSearchConfigs() {
  const s = nacosManageState; if (!nacosManagerCurrent(s)) return;
  s.dataFilter = document.getElementById('nacFilterID').value.trim();
  s.groupFilter = document.getElementById('nacFilterGroup').value.trim(); s.page = 1;
  nacosLoadConfigs();
}

function nacosPage(direction) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  s.page = Math.max(1, Math.min(Math.max(1, Math.ceil(s.total / 50)), s.page + direction));
  nacosLoadConfigs();
}

async function nacosEditConfig(dataId, group) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  if (!dataId) { s.editor = { creating: true, dataId: '', group: 'DEFAULT_GROUP', type: 'yaml', content: '', md5: '' }; renderNacosManager(); return; }
  s.busy = true;
  try {
    const data = await nacosManagerCall('config_get', { namespace_id: s.namespace, data_id: dataId, group }, s);
    if (nacosManagerCurrent(s)) { const row = s.configs.find(item => item.data_id === dataId && item.group === group);
      s.editor = { creating: false, dataId, group, type: data.type || row?.type || 'text', content: data.content || '', md5: data.md5 || '' }; renderNacosManager(); }
  } catch (e) { if (nacosManagerCurrent(s)) toast('读取配置失败：' + e.message, true); }
  finally { s.busy = false; }
}

async function nacosPublishConfig() {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy || !s.editor) return;
  const dataId = document.getElementById('nacDataID').value.trim(), group = document.getElementById('nacGroup').value.trim();
  const content = document.getElementById('nacContent').value, type = document.getElementById('nacConfigType').value;
  if (!dataId || !group || new TextEncoder().encode(content).length > 1<<20) { toast('Data ID、Group 必填，内容不能超过 1 MiB。', true); return; }
  if (!confirm(`发布配置到 ${s.namespace} / ${group} / ${dataId}？`)) return;
  s.busy = true;
  try {
    await nacosManagerCall('config_publish', { namespace_id: s.namespace, data_id: dataId, group, content, config_type: type, expected_md5: s.editor.md5 || '' }, s);
    if (nacosManagerCurrent(s)) { s.editor = null; toast('Nacos 配置已发布'); s.busy = false; await nacosLoadConfigs(); }
  } catch (e) { if (nacosManagerCurrent(s)) toast('发布配置失败：' + e.message, true); }
  finally { s.busy = false; }
}

async function nacosDeleteConfig(dataId, group) {
  const s = nacosManageState; if (!nacosManagerCurrent(s) || s.busy) return;
  if (!confirm(`确认删除 ${s.namespace} / ${group} / ${dataId} 的配置？`)) return;
  const current = s.configs.find(item => item.data_id === dataId && item.group === group);
  s.busy = true;
  try {
    await nacosManagerCall('config_delete', { namespace_id: s.namespace, data_id: dataId, group, expected_md5: current && current.md5 || '' }, s);
    if (nacosManagerCurrent(s)) { toast('Nacos 配置已删除'); s.busy = false; await nacosLoadConfigs(); }
  } catch (e) { if (nacosManagerCurrent(s)) toast('删除配置失败：' + e.message, true); }
  finally { s.busy = false; }
}

function toggleBinaryService(mode, open) {
  if (mode !== 'cache' && mode !== 'storage') return;
  const shouldOpen = open === undefined ? !serviceDrawerIs(mode) : open;
  if (!shouldOpen) { if (serviceDrawerIs(mode)) closeDrawers(); return; }
  const node = nodes.find(n => n.id === selId);
  if (!node || !node.binary_service_install || !openServiceDrawer(mode)) return;
  const wrap = document.getElementById(mode + 'Wrap');
  if (!document.getElementById(mode + 'Fields')) {
    const fileService = mode === 'storage';
    wrap.innerHTML = `<fieldset id="${mode}Fields" class="plain-fieldset">
      <section class="form-sec"><h3>程序</h3><div class="form-grid">
        <div><label for="${mode}_kind">产品 *</label><select id="${mode}_kind" onchange="binaryServiceKindChanged('${mode}')">
          ${fileService ? '<option value="minio">MinIO</option><option value="rustfs">RustFS</option>' : `<option value="redis">Redis</option><option value="cdm" ${node.os === 'linux' && node.binary_packages ? '' : 'disabled'}>达梦新云缓存数据库 CDM${node.os !== 'linux' ? '（仅 Linux）' : node.binary_packages ? '' : '（需升级 Agent）'}</option>`}</select></div>
        <div><label for="${mode}_name">服务名 *</label><input id="${mode}_name" placeholder="${fileService ? 'object-store' : 'cache-main'}"></div>
        <div class="f-wide"><label id="${mode}_file_label"></label>${fileBox(mode + '_file', '', false, '未选择')}<div id="${mode}_file_hint" class="f-hint"></div></div>
        ${fileService ? '' : `<div id="${mode}_license_row" class="f-wide" hidden><label>授权文件 cdm_server.key</label>${fileBox(mode + '_license', '.key', false, '未选择')}<div class="f-hint">可选；留空用安装包自带的</div></div>`}
      </div></section>
      <section class="form-sec"><h3>访问</h3><div class="form-grid">
        <div><label for="${mode}_bind">监听 IP *</label><input id="${mode}_bind" value="127.0.0.1"><div class="f-hint">127.0.0.1 仅本机可连；0.0.0.0 允许远程连接</div></div>
        <div><label for="${mode}_port">${fileService ? 'S3 API' : '服务'}端口 *</label><input id="${mode}_port" type="number" min="1" max="65535" value="${fileService ? '9000' : '6379'}"></div>
        ${fileService ? `<div><label for="${mode}_console">管理控制台端口 *</label><input id="${mode}_console" type="number" min="1" max="65535" value="9001"></div>
        <div><label for="${mode}_user">管理员账号</label><input id="${mode}_user" autocomplete="off"><div class="f-hint">留空自动生成</div></div>` : ''}
        <div><label for="${mode}_password">${fileService ? '管理员密码' : '访问密码'}</label><input id="${mode}_password" type="password" autocomplete="new-password"><div class="f-hint">留空自动生成，部署成功后显示一次</div></div>
      </div></section>
      <section class="form-sec"><h3>数据与监管</h3><div class="form-grid">
        <div><label for="${mode}_data">数据目录</label><input id="${mode}_data" placeholder="${node.os === 'windows' ? 'D:\\data\\' + (fileService ? 'objects' : 'redis') : '/data/' + (fileService ? 'objects' : 'redis')}"><div class="f-hint">绝对路径；留空用 Agent 的独立数据目录，与程序分开</div></div>
        <div class="chk"><input id="${mode}_auto" type="checkbox" checked><label for="${mode}_auto">Agent 启动时自动拉起</label></div>
      </div></section>
      <div id="${mode}Error" class="err-text" role="alert"></div>
      <div id="${mode}Result" class="d-note" role="status"></div>
      <div class="form-actions"><span class="d-foot-note">Agent 直接托管前台进程，不向系统安装软件包。</span><button onclick="addBinaryService('${mode}', false)">只部署</button><button class="primary" onclick="addBinaryService('${mode}', true)">部署并启动</button></div>
    </fieldset>`;
  }
  binaryServiceKindChanged(mode);
  document.getElementById(mode + 'Fields').disabled = serviceCreateBusy.has(JSON.stringify([serviceDrawerNode, mode]));
}

function binaryServiceUploadHelp(kind, node) {
  const windows = node.os === 'windows', program = (kind === 'redis' ? 'redis-server' : kind) + (windows ? '.exe' : '');
  const target = `目标机器：${node.os || '未知系统'} / ${node.arch || '未知 CPU'}，程序须与之一致。`;
  const trial = '部署前会在目标机器上试运行，不能运行则取消部署并说明原因。';
  if (kind === 'cdm') return { label: '达梦官方 CDM 安装包 *（.rpm）', hint: target + '传达梦提供的 cdm-V….rpm，按 CPU 选 x86 或飞腾/鲲鹏版；也可传安装目录打成的 .tar.gz。' + trial };
  const label = node.binary_packages ? `${program} 程序文件，或含它的安装包 *` : `${program} 程序文件 *`;
  const packages = node.binary_packages ? (windows ? '可直接传 .zip，Agent 会取出程序和同目录的 DLL。' : '可直接传 .rpm / .zip / .tar.gz，Agent 会取出程序。') + trial : '当前 Agent 只收程序文件本身，升级后可直接传安装包。';
  const source = kind === 'redis' ? 'redis.io 和 GitHub 上的 tar.gz 是源码，须编译后才能用。' : '';
  return { label, hint: target + packages + source };
}

function binaryServiceKindChanged(mode) {
  const kind = v(mode + '_kind'), node = nodes.find(n => n.id === serviceDrawerNode);
  if (mode === 'storage') {
    const name = document.getElementById(mode + '_name');
    if (!name.value) name.placeholder = kind === 'rustfs' ? 'rustfs-main' : 'minio-main';
  } else document.getElementById(mode + '_license_row').hidden = kind !== 'cdm';
  if (!node) return;
  const help = binaryServiceUploadHelp(kind, node);
  document.getElementById(mode + '_file_label').textContent = help.label;
  document.getElementById(mode + '_file_hint').textContent = help.hint;
}

async function readLicenseBase64(file) {
  if (file.size > 32 * 1024) throw new Error('授权文件超过 32 KB，请确认选择的是 cdm_server.key。');
  const bytes = new Uint8Array(await file.arrayBuffer());
  let text = '';
  for (const byte of bytes) text += String.fromCharCode(byte);
  return btoa(text);
}

// copyText copies text and reports whether it did. navigator.clipboard is
// there only on HTTPS and localhost; on a plain-HTTP controller on the LAN the
// text is selected in a hidden field and copied the old way. Inside a modal
// dialog the field goes into the dialog, since the page behind it is inert.
async function copyText(text) {
  if (window.isSecureContext && navigator.clipboard && navigator.clipboard.writeText) {
    try { await navigator.clipboard.writeText(text); return true; } catch (e) { /* the old way below */ }
  }
  const host = document.querySelector('dialog[open]') || document.body, previous = document.activeElement;
  const field = document.createElement('textarea');
  field.value = text;
  field.setAttribute('readonly', '');
  field.style.cssText = 'position:fixed;top:0;left:0;width:1px;height:1px;padding:0;border:0;opacity:0';
  host.appendChild(field);
  field.focus();
  field.select();
  field.setSelectionRange(0, text.length);
  let copied = false;
  try { copied = document.execCommand('copy'); } catch (e) { copied = false; }
  field.remove();
  if (previous && previous.focus) previous.focus();
  return copied;
}

async function copyBinaryCredential(id) {
  const input = document.getElementById(id); if (!input) return;
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(input.value);
    else { input.select(); document.execCommand('copy'); }
    toast('已复制');
  } catch (e) { input.select(); toast('请按 Ctrl/⌘+C 复制。'); }
}

async function addBinaryService(mode, start) {
  if (mode !== 'cache' && mode !== 'storage') return;
  const nodeId = serviceDrawerNode, node = nodes.find(n => n.id === nodeId);
  if (!serviceDrawerAllowed(nodeId) || !node || !node.binary_service_install || selId !== nodeId || !serviceDrawerIs(mode, nodeId)) return;
  const key = JSON.stringify([nodeId, mode]); if (serviceCreateBusy.has(key)) return;
  const name = v(mode + '_name'), kind = v(mode + '_kind'), file = document.getElementById(mode + '_file').files[0];
  const port = parseInt(v(mode + '_port'), 10), consolePort = mode === 'storage' ? parseInt(v(mode + '_console'), 10) : 0;
  const bind = v(mode + '_bind'), dataDir = v(mode + '_data');
  if (!/^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(name) || !file || !Number.isInteger(port) || port < 1 || port > 65535 || (mode === 'storage' && (!Number.isInteger(consolePort) || consolePort < 1 || consolePort > 65535 || consolePort === port))) {
    toast('请填写有效的服务名、程序文件及端口。', true); return;
  }
  if ((node.services || []).some(s => s.name === name)) { toast('服务名已存在，请换一个名称。', true); return; }
  const packaged = /\.(rpm|zip|tar\.gz|tgz)$/i.test(file.name);
  if (!node.binary_packages && (packaged || kind === 'cdm')) { toast('当前 Agent 只收程序文件本身，请先升级 Agent 再传安装包。', true); return; }
  if (kind === 'cdm' && !packaged) { toast('请选择达梦 CDM 安装包（.rpm，或安装目录打成的 .tar.gz / .zip）。', true); return; }
  const licenseFile = kind === 'cdm' ? document.getElementById(mode + '_license').files[0] : null;
  let license = '';
  if (licenseFile) {
    try { license = await readLicenseBase64(licenseFile); } catch (e) { toast(e.message, true); return; }
    if (!serviceDrawerIs(mode, nodeId) || serviceCreateBusy.has(key)) return;
  }
  const fd = new FormData();
  for (const [field, value] of Object.entries({ name, kind, bind, port: String(port), console_port: consolePort ? String(consolePort) : '', data_dir: dataDir,
    username: mode === 'storage' ? v(mode + '_user') : '', password: document.getElementById(mode + '_password').value, license,
    auto_start: document.getElementById(mode + '_auto').checked ? '1' : '0', start: start ? '1' : '0' })) fd.append(field, value);
  fd.append('file', file);
  const form = document.getElementById(mode + 'Fields'); serviceCreateBusy.add(key); form.disabled = true;
  // Result may still show the previous service's one-time credentials.
  document.getElementById(mode + 'Error').textContent = '';
  try {
    const result = await uploadWithProgress('/api/nodes/' + encodeURIComponent(nodeId) + '/binary-service', fd, '部署 ' + kind + ' ' + name);
    if (serviceDrawerIs(mode, nodeId)) {
      const target = document.getElementById(mode + 'Result');
      target.innerHTML = `<strong>已部署 ${esc(name)}</strong>${result.username ? `<div>管理员账号 <input id="${mode}ResultUser" readonly value="${esc(result.username)}"><button onclick="copyBinaryCredential('${mode}ResultUser')">复制</button></div>` : ''}
        <div>初始密码 <input id="${mode}ResultPassword" readonly value="${esc(result.password || '')}"><button onclick="copyBinaryCredential('${mode}ResultPassword')">复制</button></div>
        <div>数据目录：${esc(result.data_dir || '')}</div>`;
    }
    toast(result.start_error ? '已部署，但启动失败：' + result.start_error : '已部署 ' + name, !!result.start_error);
    refresh();
  } catch (e) {
    // The reason can be long; keep it in the form after the toast has gone.
    if (serviceDrawerIs(mode, nodeId)) document.getElementById(mode + 'Error').textContent = '部署失败：' + e.message;
    toast('部署失败：' + e.message, true);
  }
  finally { serviceCreateBusy.delete(key); form.disabled = false; progHide(); }
}

function addForm() {
  const node = nodes.find(n => n.id === serviceDrawerNode) || {}, win = node.os === 'windows';
  return `<section class="form-sec"><h3>基本信息</h3><div class="form-grid">
    <div><label for="f_name">服务名 *</label><input id="f_name" placeholder="order-api"><div class="f-hint">英文、数字、点、横线或下划线，机器内唯一</div></div>
    <div><label for="f_label">中文名称 / 备注</label><input id="f_label" placeholder="订单服务"></div>
  </div></section>
  <section class="form-sec"><h3>程序</h3><div class="form-grid">
    ${assignedRoleAction('service.jar', canServiceOperate()) ? `<div><label>JAR 文件（上传）</label>${fileBox('f_file', '.jar', false, '未选择')}<div class="f-hint">JAR 已在目标机器上时不用上传，直接填右侧路径</div></div>`
      : '<div><label>JAR 文件</label><div class="f-hint">当前账号没有“更新与回滚 JAR”权限，不能上传 JAR；请填写目标机器上已有 JAR 的路径。</div></div>'}
    <div><label for="f_jar">目标机器上的 JAR 路径</label><input id="f_jar" placeholder="${win ? 'D:\\apps\\order-api\\order-api.jar' : '/opt/apps/order-api/order-api.jar'}"><div class="f-hint">上传时可留空，默认放到 Agent 的 apps/服务名 目录</div></div>
    <div class="f-wide"><label>JDK</label>${jdkSelectHtml('f_java')}</div>
    ${assignedRoleAction('service.file', canServiceOperate()) ? `<div><label>配置文件（上传，可多选）</label>${fileBox('f_cfgs', '', true, '未选择')}<div class="f-hint">放到 JAR 同目录</div></div>` : ''}
    <div><label for="f_jvm">JVM 参数</label><input id="f_jvm" value="-Dfile.encoding=UTF-8 -Xms256m -Xmx512m" placeholder="-Dfile.encoding=UTF-8 -Xms256m -Xmx512m"></div>
    <div><label for="f_args">程序参数</label><input id="f_args" placeholder="--spring.profiles.active=prod"></div>
  </div></section>
  <section class="form-sec"><h3>监管</h3><div class="form-grid">
    <div><label for="f_check">健康检查</label><input id="f_check" placeholder="8080"><div class="f-hint">填端口或 HTTP 地址，留空不检查</div></div>
    <div class="chk"><input type="checkbox" id="f_auto" checked><label for="f_auto">Agent 启动时自动拉起</label></div>
    <div class="f-wide f-inline"><input type="checkbox" id="f_restart" checked onchange="document.getElementById('f_retries').disabled=!this.checked">
      <label for="f_restart" style="margin:0">崩溃自动重启，连续失败</label>
      <input type="number" id="f_retries" class="f-num" value="10" min="0" aria-label="连续失败次数">
      <label for="f_restart" style="margin:0" title="连续失败达到该次数后放弃；稳定运行 5 分钟后计数清零">次后放弃（0 = 不限）</label></div>
  </div></section>
  <details class="form-sec"><summary>更多设置<small>前端目录、启动依赖、发布验收</small></summary><div class="form-grid">
    <div class="f-wide"><label for="f_web">前端目录</label><input id="f_web" placeholder="${win ? 'D:\\web\\order-ui\\dist' : '/data/web/order-ui/dist'}"><div class="f-hint">多个目录用分号分隔</div></div>
    <div><label for="f_depends">启动依赖</label><input id="f_depends" placeholder="service-b, service-c"><div class="f-hint">同一机器上要先启动的服务名，逗号分隔</div></div>
    <div><label for="f_deploy_timeout">发布验收超时（秒）</label><input type="number" id="f_deploy_timeout" value="0" min="0" max="600"><div class="f-hint">0 = 自动</div></div>
    <div><label for="f_hfails">健康检查连续失败几次后重启</label><input type="number" id="f_hfails" value="0" min="0"><div class="f-hint">0 = 不自动重启；约 15 秒检查一次</div></div>
  </div></details>
  <div class="form-actions"><button onclick="addSvc(false)">只添加</button>${assignedRoleAction('service.control', canServiceOperate()) ? '<button class="primary" onclick="addSvc(true)">添加并启动</button>' : ''}</div>`;
}

function v(id) { return document.getElementById(id).value.trim(); }

function parseServiceDependencies(value) {
  return [...new Set(String(value || '').split(/[,;\n]+/).map(name => name.trim()).filter(Boolean))];
}

function retriesVal(id) {
  const n = parseInt(document.getElementById(id).value, 10);
  return isNaN(n) || n < 0 ? 10 : n;
}

function retriesVal0(id) {
  const el = document.getElementById(id);
  const n = el ? parseInt(el.value, 10) : 0;
  return isNaN(n) || n < 0 ? 0 : n;
}

// 自定义样式的文件选择框
function fileBox(id, accept, multiple, placeholder) {
  return `<div class="filebox" onclick="document.getElementById('${id}').click()">
    <span class="fb-btn">选择文件</span>
    <span class="fb-text" id="${id}_text">${placeholder}</span>
    <span class="fb-clear" id="${id}_clear" style="display:none"
      onclick="event.stopPropagation();clearFile('${id}','${placeholder}')" title="清除">✕</span>
    <input type="file" id="${id}" ${accept ? `accept="${accept}"` : ''} ${multiple ? 'multiple' : ''}
      style="display:none" onchange="fileChanged('${id}','${placeholder}')">
  </div>`;
}

function fileChanged(id, placeholder) {
  const el = document.getElementById(id);
  const t = document.getElementById(id + '_text');
  const c = document.getElementById(id + '_clear');
  if (!el || !t || !c) { if (el) el.value = ''; return; }
  const fs = Array.from(el.files);
  if (!fs.length) { clearFile(id, placeholder); return; }
  const total = fs.reduce((a, f) => a + f.size, 0);
  t.textContent = fs.map(f => f.name).join('、') + `（${(total / 1048576).toFixed(1)} MB）`;
  t.classList.add('has');
  c.style.display = '';
}

function clearFile(id, placeholder) {
  const file = document.getElementById(id); if (file) file.value = '';
  const t = document.getElementById(id + '_text');
  if (!t) return;
  t.textContent = placeholder;
  t.classList.remove('has');
  document.getElementById(id + '_clear').style.display = 'none';
}

async function preflightExistingJar(nodeId, spec) {
  const node = nodes.find(item => item.id === nodeId);
  if (!node || !node.jar_preflight) throw new Error('目标 Agent 尚不支持 JAR/JDK 预检，请先升级 Agent');
  const result = await api('POST', `/api/nodes/${encodeURIComponent(nodeId)}/jar-preflight`, spec);
  if (!result.compatible) throw new Error(`JAR 需要 Java ${result.required_java}，当前所选 JDK 为 Java ${result.selected_java}；请先更换 JDK`);
  if (result.warning) toast('JAR/JDK 预检提示：' + result.warning);
  return result;
}

async function addSvc(start) {
  const nodeId = serviceDrawerNode;
  if (!serviceDrawerAllowed(nodeId) || selId !== nodeId || !serviceDrawerIs('add', nodeId)) return;
  const busyKey = JSON.stringify([nodeId, 'add']);
  if (serviceCreateBusy.has(busyKey)) return;
  const form = document.getElementById('addFields');
  const name = v('f_name');
  const fileEl = document.getElementById('f_file');
  const file = fileEl && fileEl.files.length ? fileEl.files[0] : null;
  let jar = v('f_jar');
  if (!name) { toast('服务名必填', true); return; }
  if (!jar && !file) { toast('请选择要上传的 jar 文件，或填写目标机器上已有 jar 的路径', true); return; }
  const cur = (nodes.find(x => x.id === nodeId) || {}).services || [];
  if (cur.some(s => s.name === name)) { toast(`服务名 ${name} 已存在，换一个名称`, true); return; }
  if (jar && cur.some(s => s.jar && s.jar.toLowerCase() === jar.toLowerCase())) { toast('该 jar 路径已被其它服务使用', true); return; }
  if (!jar) {
    const n = nodes.find(x => x.id === nodeId);
    const sep = n.os === 'windows' ? '\\' : '/';
    jar = n.data_dir + sep + 'apps' + sep + name + sep + name + '.jar';
  }
  const depends = parseServiceDependencies(v('f_depends'));
  if (depends.includes(name)) { toast('服务不能依赖自身', true); return; }
  if (depends.length && !(nodes.find(x => x.id === nodeId) || {}).start_dependencies) { toast('启动依赖需要先升级目标 Agent', true); return; }
  const spec = {
    name, jar,
    depends_on: depends,
    label: v('f_label') || undefined,
    web_dirs: v('f_web') ? v('f_web').split(/[;\n]+/).map(s => s.trim()).filter(Boolean) : undefined,
    jvm_opts: v('f_jvm') ? v('f_jvm').split(/\s+/) : undefined,
    args: v('f_args') ? v('f_args').split(/\s+/) : undefined,
    java_home: v('f_java') || undefined,
    deploy_timeout_seconds: retriesVal0('f_deploy_timeout') || undefined,
    auto_start: document.getElementById('f_auto').checked,
    restart: {
      enabled: document.getElementById('f_restart').checked,
      max_retries: retriesVal('f_retries'),
      backoff_seconds: 3,
    },
  };
  const check = v('f_check');
  if (check) {
    spec.health_check = {
      type: check.startsWith('http') ? 'http' : 'tcp',
      target: check,
      startup_grace_seconds: 10,
      restart_after_fails: retriesVal0('f_hfails'),
    };
  }
  const cfgsEl = document.getElementById('f_cfgs');
  const cfgs = cfgsEl ? Array.from(cfgsEl.files) : [];
  const nodeBasePath = '/api/nodes/' + encodeURIComponent(nodeId);
  const base = nodeBasePath + '/services/' + encodeURIComponent(name);
  serviceCreateBusy.add(busyKey);
  form.disabled = true;
  let created = false;
  try {
    const selectedNode = nodes.find(x => x.id === nodeId);
    if (file && (!selectedNode || !selectedNode.safe_deploy)) throw new Error('目标 Agent 尚不支持预检和自动回滚，请先升级 Agent');
    if (!file) await preflightExistingJar(nodeId, spec);
    await api('POST', `${nodeBasePath}/services`, spec);
    created = true;
    for (const cf of cfgs) await pushFile(base, cf, cf.name);
    if (file) {
      await uploadWithProgress(`${base}/jar?restart=${start ? 1 : 0}`, jarForm(file), `部署 ${name}`);
    } else if (start) {
      await api('POST', `${base}/start`);
    }
    toast(start ? '已添加并启动' : '已添加');
    if (serviceDrawerNode === nodeId && document.getElementById('addFields') === form) {
      if (serviceDrawerIs('add', nodeId)) closeDrawers();
      document.getElementById('addWrap').innerHTML = '';
    }
    refresh();
  } catch (e) {
    toast(created ? `服务定义已保存，但部署或启动失败：${e.message}。请在服务列表中修改 JDK 或重试发布。` : e.message, true);
    if (created) refresh();
  }
  finally {
    serviceCreateBusy.delete(busyKey); form.disabled = false; progHide();
    const current = document.getElementById('addFields');
    if (serviceDrawerNode === nodeId && current) current.disabled = false;
  }
}

function jarForm(file, fields = {}) {
  const fd = new FormData();
  for (const [name, value] of Object.entries(fields)) if (value) fd.append(name, value);
  fd.append('file', file);
  return fd;
}

async function pushFile(base, file, path) {
  const fd = new FormData();
  fd.append('path', path);
  fd.append('file', file);
  return uploadWithProgress(`${base}/file`, fd, `上传 ${path}`);
}
