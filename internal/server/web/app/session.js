// ---- 页面状态自动刷新（右上角可调频率，浏览器记忆）----
let pageTimer = null;

function pageRefreshMs() {
  try {
    const value = localStorage.getItem('jp_refresh_ms');
    const ms = value === null ? 5000 : parseInt(value, 10);
    return [0, 2000, 5000, 10000, 30000].includes(ms) ? ms : 5000;
  } catch (e) { return 5000; }
}

function applyPageRefresh(ms) {
  if (pageTimer) { clearInterval(pageTimer); pageTimer = null; }
  if (ms > 0) pageTimer = setInterval(() => refresh(false, true), ms);
}

function pageRefreshChanged() {
  const ms = parseInt(document.getElementById('pageRefreshSel').value, 10);
  try { localStorage.setItem('jp_refresh_ms', ms); } catch (e) {}
  applyPageRefresh(ms);
  if (ms > 0) refresh();
}

(function () {
  const ms = pageRefreshMs();
  const sel = document.getElementById('pageRefreshSel');
  if ([...sel.options].some(o => parseInt(o.value, 10) === ms)) sel.value = String(ms);
  applyPageRefresh(ms);
})();

// ESC：编辑视图先返回列表，再按一次关闭抽屉
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  const accountDialog = document.querySelector('.account-dialog[open]');
  if (accountDialog) { e.preventDefault(); closeAccountDialog(accountDialog.id); return; }
  const updOpen = document.getElementById('updDrawer').classList.contains('open');
  if (updOpen) {
    if (editPath !== null) { editPath = null; renderUpd(); return; }
    if (editingSpec) { editingSpec = false; renderUpd(); return; }
    if (editingProxy) { editingProxy = false; renderUpd(); return; }
  }
  if (ngView === 'edit' && document.getElementById('ngDrawer').classList.contains('open')) {
    ngView = 'main';
    ngRender();
    return;
  }
  if (typeof mcpRename !== 'undefined' && mcpRename && document.getElementById('mcpDrawer').classList.contains('open')) {
    e.preventDefault();
    cancelMCPRename();
    return;
  }
  closeDrawers();
});

// 身份与页面操作入口；真正的权限由服务端校验。
let myRole = '', myRoleID = '', myAllNodes = true, myRoleMenus = null, myRoleActions = null;
let accountRoles = [], roleMenuCatalog = [], roleActionCatalog = [];
function roleLabel(role) { return accountRoles.find(item => item.id === role)?.name || ({admin:'超级管理员 admin',manager:'管理员',operator:'运维',developer:'开发',viewer:'只读'})[role] || role; }
function roleMenuAllowed(id) { return myRoleMenus === null || myRoleMenus.has(id); }
function roleActionAllowed(id) { return myRoleActions === null || myRoleActions.has(id); }
// A button's data-role-action names the operation it needs, "" for none (it
// only reads); "a|b" means either. Without it, the onclick decides.
function roleControlAction(button) {
  if (button.hasAttribute('data-role-action')) return button.dataset.roleAction;
  const action = button.getAttribute('onclick') || '';
  for (const [pattern, permission] of [
    [/openAddNode|addDial|reconnectDial|setDialCertificate/, 'machine.add'],
    [/removeDial|saveDialEdit|removeNode/, 'machine.remove'],
    [/NodeGroup|NodeOrder|nodeOrder|moveNodeToGroup|submitNodeGroupOrder/, 'machine.group'],
    [/rebootMachine|cancelMachineReboot/, 'machine.reboot'],
    [/openMachineEnv|saveMachineEnv/, 'machine.env'],
    [/openSystemTime|submitSystemTime/, 'machine.time'],
    [/openTerminal|executeTerminal|stopTerminal/, 'machine.terminal'],
    [/openMachineFiles|machineFiles/, 'machine.files'],
    [/openMachineWeb|machineWeb/, 'machine.web'],
    [/pickAgentUp|pickBatchUp|upgradeBackupAgent|upgradeDBAgent|upgradeNgTreeAgent|upgradeServiceFileAgent|upgradeWebAgent/, 'agent.upgrade'],
    [/toggleAdd\b|addSvc/, 'service.add'],
    [/toggleNacos|addNacos|testNacosDeployDatabase/, 'service.add.nacos'],
    [/(?:toggleBinaryService|addBinaryService)\('cache'/, 'service.add.cache'],
    [/(?:toggleBinaryService|addBinaryService)\('storage'/, 'service.add.storage'],
    [/toggleContainer|addContainer|importDockerRun/, 'service.add.container'],
    [/toggleTomcat|addTomcat|deployTomcat|tomcatModeChanged/, 'service.add.tomcat'],
    [/toggleExistingService|saveExistingService/, 'service.add.existing'],
    [/batchAct|\bact\([^)]*['"](?:start|stop|restart)['"]|restartFromDrawer/, 'service.control'],
    [/doRollback/, 'service.jar|service.backup'],
    [/deployJar|pickUpdateJar|updateContainerImage|rollbackContainerImage/, 'service.jar'],
    [/editSpec|saveSpec|removeSvc|submitRemoveSvc|openNacosManager|nacosSaveNamespace|nacosEdit|nacosDelete|nacosPublishConfig|nacosInitializeAdmin|addWebDir|editWebDirNote/, 'service.edit'],
    [/switchNacosMode/, 'service.file'],
    [/rustfsPasswordForm|saveRustfsPassword/, 'service.edit'],
    [/openNacosDatabase|saveNacosDatabase|testNacosDatabase|initNacosDatabase|uploadNacosJars/, 'service.file'],
    [/pickFiles|pickWebUp|pushFile|uploadWeb|webUpload|serviceFileTree|createServiceFolder|confirmServiceFileMove|saveRemoteWebLink|removeWebDir|renameWebDir|saveCfg|editCfg|compareFile/, 'service.file'],
    [/deleteBackup|editBackupNote|rollbackWebBackup/, 'service.backup'],
    [/rollbackRelease/, 'release.rollback'],
    [/ackEvents/, 'monitoring.ack'],
    [/clearLog|clearCurrentLog/, 'service.logs'],
    [/openServiceConsole/, 'service.console'],
    [/toggleDBAdd|saveDB|dbSave|dbDelete|dbExpire|dbNewRedisKey/, 'database.manage'],
    [/runDBQuery|executeDBQuery|dbQuery/, 'database.query'],
    [/ngUpload|ngSave|ngDelete|ngReload|ngQuick|ngExec|ngTreeAction|ngEditExec|ngUseDiscovered|ngDeployPackage|editProxyCfg|saveProxyCfg|openCrestConsole/, 'proxy.manage'],
    [/pickJdk|delJdk|registerExistingJdk|unregisterJdk|uploadJdkCert|chooseJdkCert/, 'jdk.manage'],
    [/createAccount|saveAccountRole|resetAccountPassword|deleteAccount|saveAccountNodeAccess/, 'accounts.manage'],
    [/cancelOperation|pauseOperation/, 'operations.cancel']
  ]) if (pattern.test(action)) return permission;
  return '';
}
function roleControlMenu(button) {
  const action = button.getAttribute('onclick') || '';
  for (const [pattern, menu] of [
    [/openUpdate|openAddService|toggleAdd|toggleTomcat|toggleNacos|toggleBinaryService|toggleContainer|toggleExistingService/, 'services'],
    [/openReleases|loadReleases/, 'releases'],
    [/openDB|dbOpen|loadDBs|dbSelectTab|dbSearchSQL|dbScanRedis/, 'database'],
    [/openNginx|ngOpen|ngRefreshFiles|ngRender|ngDiscoverRunning/, 'proxy'],
    [/openJdk|loadJdks/, 'jdk'],
    [/openLogs|refreshLogs|downloadLogs/, 'logs'],
    [/loadOperations/, 'operations']
  ]) if (pattern.test(action)) return menu;
  return '';
}
function roleControlElements(root, selector) {
  const elements = Array.from(root.querySelectorAll(selector));
  if (root.matches && root.matches(selector)) elements.unshift(root);
  return elements;
}
function applyRoleControlVisibility(root = document) {
  roleControlElements(root, '[data-role-menu]').forEach(element => {
    const menu = element.dataset.roleMenu;
    const allowed = element.id === 'nodeSidebar' || element.id === 'sidebarToggle' ? ['machines','monitoring','services','files','database','proxy','jdk','logs'].some(roleMenuAllowed) || canMachineFiles() || canMachineWeb() : roleMenuAllowed(menu);
    if (allowed) delete element.dataset.roleHidden;
    else element.dataset.roleHidden = '1';
  });
  roleControlElements(root, 'button[onclick], button[data-role-action]').forEach(button => {
    const permission = roleControlAction(button);
    const menu = roleControlMenu(button);
    if ((!permission || permission.split('|').some(roleActionAllowed)) && (!menu || roleMenuAllowed(menu))) delete button.dataset.roleHidden;
    else button.dataset.roleHidden = '1';
  });
}
// Permissions are loaded once and followed by a full pass, so later DOM changes only need their new subtrees checked.
new MutationObserver(records => {
  for (const record of records) record.addedNodes.forEach(node => { if (node.nodeType === 1) applyRoleControlVisibility(node); });
}).observe(document.body, {childList:true,subtree:true});
api('GET', '/api/me').then(d => {
  svUpgradeRoleReady = !!(d && (d.role === 'admin' || d.role === 'manager' || d.role === 'operator' || d.role === 'developer' || d.role === 'viewer'));
  myRole = d.role || '';
  myRoleID = d.role_id || myRole;
  myRoleMenus = typeof d.menus === 'string' ? new Set(d.menus.split(',').filter(Boolean)) : null;
  myRoleActions = typeof d.actions === 'string' ? new Set(d.actions.split(',').filter(Boolean)) : null;
  myAllNodes = d.all_nodes !== 'false';
  myUsername = d.username || '';
  restoreDownloadHistory();
  csrfToken = d.csrf || '';
  document.getElementById('accountButton').disabled = !svUpgradeRoleReady;
  document.getElementById('logoutButton').disabled = !svUpgradeRoleReady;
  if (d && (d.role === 'operator' || d.role === 'developer' || d.role === 'viewer' || d.role === 'manager')) {
    const badge = document.getElementById('roleBadge');
    badge.textContent = (d.role_name || roleLabel(myRoleID)) + '模式';
    badge.style.display = '';
    // The home page uses every script; /api/me can answer before the last ones load.
    const rerender = () => { if (selId === null) { builtFor = null; renderMain(); } };
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', rerender, { once: true });
    else rerender();
  }
  restoreServerUpgradeWatch();
  renderServerUpgrade();
  updateLogClearButton();
  updateServiceSelectionUI();
  renderNodes();
  applyRoleControlVisibility();
  // Hiding the sidebar for this role widens the main area.
  if (selId) applyServiceColumnWidths();
}).catch(() => {});

function openAccountDrawer() {
  if (!svUpgradeRoleReady) { toast('账号信息尚未加载，请稍后重试', true); return; }
  const roleName = roleLabel(myRoleID);
  document.getElementById('currentAccount').textContent = `当前账号：${myUsername}（${roleName}）`;
  document.getElementById('accountAdminArea').hidden = !canManageAccounts() || !roleMenuAllowed('accounts') || !roleActionAllowed('accounts.manage');
  const adminOption = document.querySelector('#newAccountRole option[value="admin"]');
  if (adminOption) adminOption.hidden = myRole !== 'admin';
  if (myRole === 'manager' && document.getElementById('newAccountRole').value === 'admin') document.getElementById('newAccountRole').value = 'developer';
  updateAccountRoleHint();
  document.getElementById('accountNodeAccess').hidden = true;
  setAccountTab('users');
  openDrawer('accountDrawer');
  if (canManageAccounts() && roleMenuAllowed('accounts') && roleActionAllowed('accounts.manage')) loadAccountUsers();
}

// Accounts and roles are separate tabs; only the super administrator edits roles.
let accountTab = 'users';
function setAccountTab(key) {
  const roles = !document.getElementById('roleAdminCard').hidden;
  accountTab = roles && key === 'roles' ? 'roles' : 'users';
  document.getElementById('accountTabs').hidden = !roles;
  document.querySelectorAll('[data-account-tab]').forEach(tab => tab.setAttribute('aria-selected', String(tab.dataset.accountTab === accountTab)));
  document.getElementById('accountUsersPanel').hidden = accountTab !== 'users';
  document.getElementById('accountRolesPanel').hidden = accountTab !== 'roles';
}

function closeAccountDialog(id) {
  const dialog = document.getElementById(id);
  if (!dialog) return;
  if (dialog.open) dialog.close();
  dialog.querySelector('form')?.reset();
}
function closeAccountDialogs() {
  closeAccountDialog('ownPasswordDialog');
  closeAccountDialog('createAccountDialog');
}
function openOwnPasswordDialog() {
  if (!svUpgradeRoleReady || !document.getElementById('accountDrawer').classList.contains('open')) return;
  const dialog = document.getElementById('ownPasswordDialog');
  if (dialog.open) return;
  dialog.querySelector('form').reset();
  dialog.showModal();
  document.getElementById('ownOldPassword').focus();
}
function openCreateAccountDialog() {
  if (!canManageAccounts() || !document.getElementById('accountDrawer').classList.contains('open')) return;
  const dialog = document.getElementById('createAccountDialog');
  if (dialog.open) return;
  dialog.querySelector('form').reset();
  updateAccountRoleHint();
  dialog.showModal();
  document.getElementById('newAccountName').focus();
}

function updateAccountRoleHint() {
  const select = document.getElementById('newAccountRole'), hint = document.getElementById('accountRoleHint');
  if (!select || !hint) return;
  const descriptions = {
    admin: '超级管理员：管理所有账号与控制端升级，并可操作所有机器、服务和数据库。',
    manager: '管理员：管理非超级管理员账号、机器、服务、数据库、反向代理和 Agent 升级；不能升级控制端。',
    operator: '运维：添加机器、添加与部署服务、管理文件和备份；不能重启机器或管理数据库、反向代理、账号。',
    developer: '开发：新增机器和服务、新增及编辑网络数据库连接（SQLite 本地文件连接仅限管理账号配置），管理文件与备份、清空服务日志、操作反向代理，并可修改数据库数据及执行已配置 SQL 数据库（含 SQLite）查询与写入。',
  };
  const custom = accountRoles.find(item => item.id === select.value);
  hint.textContent = descriptions[select.value] || (custom ? `自定义角色：${custom.name}；菜单和操作权限由超级管理员配置。` : '');
}

async function logout() {
  try { await api('POST', '/api/logout'); } catch (e) { /* 即使连接已过期也退出页面。 */ }
  location.replace(appURL('/login'));
}

async function changeOwnPassword() {
  const oldPassword = document.getElementById('ownOldPassword').value;
  const newPassword = document.getElementById('ownNewPassword').value;
  if (newPassword !== document.getElementById('ownConfirmPassword').value) { toast('两次输入的新密码不一致', true); return; }
  try {
    await api('POST', '/api/users/password', { old_password:oldPassword, new_password:newPassword });
    location.replace(appURL('/login'));
  } catch (e) { toast(e.message, true); }
}

let accountUsers = [], accountNodeCatalog = [], accountNodeGroups = [], accountNodeEditorUser = '';
async function loadAccountUsers() {
  try {
    const [data, nodeData, groupData, roleData] = await Promise.all([api('GET', '/api/users'), myRole === 'admin' ? api('GET', '/api/nodes') : Promise.resolve([]), myRole === 'admin' ? api('GET', '/api/node-groups').catch(() => ({groups:nodeGroups})) : Promise.resolve({groups:[]}), api('GET', '/api/roles').catch(() => null)]);
    const users = data.users || [];
    accountUsers = users;
    accountNodeCatalog = nodeData || [];
    accountNodeGroups = groupData.groups || [];
    accountRoles = roleData?.roles || ['admin', 'manager', 'operator', 'developer', 'viewer'].map(id => ({id, name:roleLabel(id), base:id, menus:[], actions:[]}));
    roleMenuCatalog = roleData?.menus || [];
    roleActionCatalog = roleData?.actions || [];
    const roles = accountRoles.filter(item => !['admin', 'manager', 'viewer'].includes(item.id)).map(item => item.id);
    const createSelect = document.getElementById('newAccountRole'), previousRole = createSelect.value;
    createSelect.innerHTML = roles.map(role => `<option value="${esc(role)}">${esc(roleLabel(role))}</option>`).join('');
    if (roles.includes(previousRole)) createSelect.value = previousRole;
    updateAccountRoleHint();
    document.getElementById('accountList').innerHTML = users.filter(u => u.role !== 'admin').map(u => `<div class="account-row" data-username="${esc(u.username)}" data-role="${esc(u.role)}" style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;padding:8px 0;border-bottom:1px solid var(--border)">
      <span>${esc(u.username)}${u.username === myUsername ? ' <small>（当前账号）</small>' : ''} <small style="color:var(--muted)">· ${u.all_nodes ? '全部机器' : `${(u.node_ids || []).length} 台机器`}</small></span>
      <div class="responsive-toolbar"><select class="account-role-select" aria-label="${esc(u.username)} 的角色">${!roles.includes(u.role) ? `<option value="${esc(u.role)}" selected disabled>${esc(roleLabel(u.role))}（旧角色，请改绑）</option>` : ''}${roles.map(role => `<option value="${esc(role)}" ${role === u.role ? 'selected' : ''}>${roleLabel(role)}</option>`).join('')}</select>
      <button type="button" onclick="saveAccountRole(this)">保存角色</button>
      <details class="account-more"><summary>更多</summary><div class="account-more-menu">
        <button type="button" onclick="this.closest('details').open=false;focusResetAccount(this)">重置密码</button>
        ${myRole === 'admin' ? `<button type="button" data-username="${esc(u.username)}" onclick="this.closest('details').open=false;openAccountNodeAccess(this.dataset.username)">机器权限</button>` : ''}
        ${u.username === myUsername ? '' : `<button type="button" class="danger" onclick="this.closest('details').open=false;deleteAccount(${jsArg(u.username)})">删除</button>`}
      </div></details></div>
      <div class="account-reset-inline" hidden><input type="password" minlength="8" autocomplete="new-password" placeholder="新密码（至少 8 个字符）" aria-label="${esc(u.username)} 的新密码"><button type="button" class="primary" onclick="resetAccountPassword(this)">确认重置</button><button type="button" onclick="this.parentElement.hidden=true">取消</button></div></div>`).join('') || '<div class="empty">暂无可配置账号；超级管理员在上方管理本人密码。</div>';
    document.getElementById('roleAdminCard').hidden = myRoleID !== 'admin' || !roleData;
    setAccountTab(accountTab);
    if (myRoleID === 'admin' && roleData) renderRoleEditorSelect();
  } catch (e) { toast(e.message, true); }
}

function renderRoleEditorSelect() {
  const select = document.getElementById('roleEditorSelect');
  const previous = select.value;
  const editableRoles = accountRoles.filter(role => !['admin', 'manager', 'viewer'].includes(role.id));
  select.innerHTML = editableRoles.map(role =>
    `<option value="${esc(role.id)}">${esc(role.name)} · ${esc(role.id)}</option>`).join('');
  select.insertAdjacentHTML('beforeend', '<option value="__new__">＋ 新建角色</option>');
  if (previous === '__new__' || editableRoles.some(role => role.id === previous)) select.value = previous;
  else select.value = editableRoles.some(role => role.id === 'developer') ? 'developer' : editableRoles[0]?.id || '__new__';
  renderRoleEditor();
}

function renderRoleEditor() {
  const id = document.getElementById('roleEditorSelect').value;
  const role = accountRoles.find(item => item.id === id);
  const locked = id === 'admin';
  document.getElementById('roleEditorMode').textContent = role ? `正在编辑“${role.name}”的权限` : '正在新建角色：填写名称后再选择菜单和操作按钮';
  const idField = document.getElementById('roleEditorID');
  idField.value = role?.id || '';
  idField.disabled = !!role;
  document.getElementById('roleEditorName').value = role?.name || '';
  document.getElementById('roleEditorName').disabled = locked;
  document.getElementById('roleMenuChoices').innerHTML = roleMenuCatalog.map(item => `<label><input type="checkbox" value="${esc(item.id)}" ${(role?.menus || []).includes(item.id) ? 'checked' : ''} ${locked ? 'disabled' : ''}>${esc(item.label)}</label>`).join('');
  renderRoleActionChoices(new Set(role?.actions || []));
  const save = document.querySelector('#roleAdminCard button.primary');
  save.disabled = locked;
  save.textContent = role ? '保存角色权限' : '创建角色';
  document.getElementById('deleteRoleButton').hidden = !role || !!role.builtin;
}

// Operations are listed under their group, in the order the server gives.
function renderRoleActionChoices(selected) {
  if (!selected) selected = new Set([...document.querySelectorAll('#roleActionChoices input:checked')].map(input => input.value));
  const groups = [];
  for (const item of roleActionCatalog) {
    const title = item.group || '其他';
    let group = groups.find(g => g.title === title);
    if (!group) groups.push(group = { title, items: [] });
    group.items.push(item);
  }
  document.getElementById('roleActionChoices').innerHTML = groups.map(group => `<div class="role-action-group"><div class="role-group-title">${esc(group.title)}</div><div class="role-grid">${
    group.items.map(item => `<label><input type="checkbox" value="${esc(item.id)}" ${selected.has(item.id) ? 'checked' : ''}>${esc(item.label)}</label>`).join('')}</div></div>`).join('');
}

async function saveRoleEditor() {
  if (myRoleID !== 'admin') return;
  const current = document.getElementById('roleEditorSelect').value;
  const role = {
    id: document.getElementById('roleEditorID').value.trim(),
    name: document.getElementById('roleEditorName').value.trim(),
    base: accountRoles.find(item => item.id === current)?.base || 'viewer',
    menus: [...document.querySelectorAll('#roleMenuChoices input:checked')].map(input => input.value),
    actions: [...document.querySelectorAll('#roleActionChoices input:checked')].map(input => input.value)
  };
  if (!role.name) { toast('请填写角色名称', true); document.getElementById('roleEditorName').focus(); return; }
  if (current === '__new__' && !role.id) role.id = 'role_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2, 6);
  if (!/^[A-Za-z0-9_.-]{3,32}$/.test(role.id)) { toast('角色标识需为 3–32 位字母、数字、点、下划线或横线', true); document.getElementById('roleEditorID').focus(); return; }
  try {
    await api(current === '__new__' ? 'POST' : 'PUT', current === '__new__' ? '/api/roles' : `/api/roles/${encodeURIComponent(current)}`, role);
    toast(`角色 ${role.name} 已保存；已绑定账号需重新登录`);
    document.getElementById('roleEditorSelect').dataset.next = role.id;
    await loadAccountUsers();
    document.getElementById('roleEditorSelect').value = role.id;
    renderRoleEditor();
  } catch (e) { toast('保存角色失败：' + e.message, true); }
}

async function deleteRoleEditor() {
  if (myRoleID !== 'admin') return;
  const id = document.getElementById('roleEditorSelect').value;
  const role = accountRoles.find(item => item.id === id);
  if (!role || role.builtin || !confirm(`删除角色“${role.name}”？已绑定账号时不能删除。`)) return;
  try {
    await api('DELETE', `/api/roles/${encodeURIComponent(id)}`);
    toast('角色已删除');
    document.getElementById('roleEditorSelect').value = '__new__';
    await loadAccountUsers();
  } catch (e) { toast('删除角色失败：' + e.message, true); }
}

function openAccountNodeAccess(username) {
  if (myRole !== 'admin') return;
  const user = accountUsers.find(item => item.username === username);
  if (!user || user.role === 'admin') return;
  accountNodeEditorUser = username;
  document.getElementById('accountNodeAccessTitle').textContent = `机器查看权限 · ${username}`;
  document.getElementById('accountAllNodes').checked = !!user.all_nodes;
  document.getElementById('accountNodeSearch').value = '';
  const selected = new Set(user.node_ids || []);
  const knownIds = new Set(accountNodeCatalog.map(n => n.id));
  const groupNames = new Map(accountNodeGroups.map(group => [group.id, group.name]));
  const catalogChoices = accountNodeCatalog.map(n => {
    const name = n.label || n.name || n.id, group = n.child ? '下级 · ' + (n.child.path || [n.child.name || n.child.id]).join(' / ') + (n.child.group ? ' · ' + n.child.group : '') : n.group_id ? groupNames.get(n.group_id) || n.group_id : '根目录', meta = [n.ip || n.id, n.online ? '在线' : '离线'].join(' · ');
    const search = [name, n.name, n.ip, n.id, group].filter(Boolean).join(' ').toLocaleLowerCase();
    return `<label class="node-access-item" data-search="${esc(search)}" title="${esc(name)} · ${esc(group)} · ${esc(meta)}"><input class="account-node-choice" type="checkbox" value="${esc(n.id)}" onchange="updateAccountNodeCount()" ${selected.has(n.id) ? 'checked' : ''}><span class="node-access-copy"><span class="node-access-name">${esc(name)}</span><span class="node-access-meta"><span class="node-access-group">${esc(group)}</span> · ${esc(meta)}</span></span></label>`;
  });
  const missingChoices = (user.node_ids || []).filter(id => id && !knownIds.has(id) && knownIds.add(id)).map(id => {
    const group = '已授权机器（下级暂未同步或已移除）', meta = id;
    const search = [id, group].join(' ').toLocaleLowerCase();
    return `<label class="node-access-item" data-search="${esc(search)}" title="${esc(id)} · ${esc(group)}"><input class="account-node-choice" type="checkbox" value="${esc(id)}" onchange="updateAccountNodeCount()" checked><span class="node-access-copy"><span class="node-access-name">${esc(id)}</span><span class="node-access-meta"><span class="node-access-group">${esc(group)}</span> · ${esc(meta)}</span></span></label>`;
  });
  const allChoices = catalogChoices.concat(missingChoices);
  document.getElementById('accountNodeChoices').innerHTML = allChoices.length ? allChoices.join('') : '<div class="d-note">暂无已登记机器</div>';
  accountAllNodesChanged();
  filterAccountNodeChoices();
  const panel = document.getElementById('accountNodeAccess');
  panel.hidden = false;
  panel.scrollIntoView({block:'nearest',behavior:'smooth'});
}

function accountAllNodesChanged() {
  const all = document.getElementById('accountAllNodes').checked;
  document.querySelectorAll('.account-node-choice').forEach(input => { input.disabled = all; });
  document.getElementById('accountNodeChoices').classList.toggle('is-all', all);
  document.querySelectorAll('.node-access-toolbar button').forEach(button => { button.disabled = all; });
  updateAccountNodeCount();
}

function updateAccountNodeCount() {
  const all = document.getElementById('accountAllNodes').checked;
  const selected = document.querySelectorAll('.account-node-choice:checked').length;
  document.getElementById('accountNodeSelectedCount').textContent = all ? '全部机器' : `已选 ${selected} 台`;
}

function filterAccountNodeChoices() {
  const query = document.getElementById('accountNodeSearch').value.trim().toLocaleLowerCase();
  const choices = document.querySelectorAll('#accountNodeChoices .node-access-item');
  let visible = 0;
  choices.forEach(item => { item.hidden = !!query && !item.dataset.search.includes(query); if (!item.hidden) visible++; });
  document.getElementById('accountNodeResultCount').textContent = query ? `找到 ${visible} / ${choices.length} 台` : `共 ${choices.length} 台机器`;
}

function selectAccountNodeChoices(checked) {
  if (document.getElementById('accountAllNodes').checked) return;
  document.querySelectorAll('#accountNodeChoices .node-access-item:not([hidden]) .account-node-choice').forEach(input => { input.checked = checked; });
  updateAccountNodeCount();
}

async function saveAccountNodeAccess() {
  if (myRole !== 'admin' || !accountNodeEditorUser) return;
  const all = document.getElementById('accountAllNodes').checked;
  const ids = all ? [] : [...document.querySelectorAll('.account-node-choice:checked')].map(input => input.value);
  try {
    await api('PUT', `/api/users/${encodeURIComponent(accountNodeEditorUser)}/nodes`, {all_nodes:all,node_ids:ids});
    toast(`${accountNodeEditorUser} 的机器查看权限已保存`);
    document.getElementById('accountNodeAccess').hidden = true;
    await loadAccountUsers();
  } catch (e) { toast('保存机器权限失败：' + e.message, true); }
}

async function saveAccountRole(button) {
  const row = button.closest('.account-row');
  if (!row) return;
  const username = row.dataset.username, oldRole = row.dataset.role, role = row.querySelector('.account-role-select').value;
  if (role === oldRole) { toast('角色未变化'); return; }
  if (!confirm(`将 ${username} 的角色从“${roleLabel(oldRole)}”改为“${roleLabel(role)}”？该账号现有登录会失效。`)) return;
  button.disabled = true;
  try {
    await api('POST', `/api/users/${encodeURIComponent(username)}/role`, {role});
    if (username === myUsername) { location.replace(appURL('/login')); return; }
    toast(`${username} 的角色已改为 ${roleLabel(role)}，需重新登录`);
    await loadAccountUsers();
  } catch (e) { toast('修改角色失败：' + e.message, true); }
  finally { if (button.isConnected) button.disabled = false; }
}

async function createAccount() {
  const username = document.getElementById('newAccountName').value.trim();
  const role = document.getElementById('newAccountRole').value;
  const password = document.getElementById('newAccountPassword').value;
  try {
    await api('POST', '/api/users', {username, role, password});
    document.getElementById('createAccountForm').reset();
    updateAccountRoleHint();
    closeAccountDialog('createAccountDialog');
    toast('账号已添加');
    await loadAccountUsers();
  } catch (e) { toast(e.message, true); }
}

function focusResetAccount(button) {
  const editor = button.closest('.account-row')?.querySelector('.account-reset-inline');
  if (!editor) return;
  editor.hidden = false;
  editor.querySelector('input').focus();
}

async function resetAccountPassword(button) {
  const row = button.closest('.account-row'), input = row?.querySelector('.account-reset-inline input');
  if (!row || !input) return;
  const username = row.dataset.username, password = input.value;
  if (password.length < 8) { toast('新密码至少 8 个字符', true); input.focus(); return; }
  button.disabled = true;
  try {
    await api('POST', `/api/users/${encodeURIComponent(username)}/reset`, {password});
    if (username === myUsername) { location.replace(appURL('/login')); return; }
    input.value = '';
    row.querySelector('.account-reset-inline').hidden = true;
    toast(`${username} 的密码已重置，该账号需重新登录`);
  } catch (e) { toast('重置密码失败：' + e.message, true); }
  finally { if (button.isConnected) button.disabled = false; }
}

async function deleteAccount(username) {
  if (!confirm(`删除账号 ${username}？`)) return;
  try {
    await api('DELETE', `/api/users/${encodeURIComponent(username)}`);
    toast('账号已删除');
    await loadAccountUsers();
  } catch (e) { toast(e.message, true); }
}
