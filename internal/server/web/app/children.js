// ---- 下级控制端：把另一套控制端的机器并入左侧列表，经本控制端转发操作 ----
let childServers = [], childServersLoaded = false, childServersError = '', childServersRequest = 0;
let childEditID = '', childSaving = false;
// 一次只升级一个下级控制端；run 用来作废过期的读取和轮询。
let childUpgrade = { id: '', info: null, loading: false, busy: false, phase: '', message: '', upgradeID: '', run: 0 };

// 表单只在卡片首次挂载时创建；定时刷新只更新列表，不打断输入。
function drawChildServers(w) {
  const admin = myRole === 'admin';
  if (!w.querySelector('#childCard')) {
    w.innerHTML = `<div class="card home-section-card list-fill" id="childCard">
      <h2><span class="card-title-text">下级控制端</span>
        <span id="childCount" style="font-weight:400;color:var(--muted);font-size:12px"></span></h2>
      <div id="childBody" class="list-fill">
        <div class="d-note">接入另一套 JarPilot 控制端后，它的全部机器会出现在左侧“⇲ 下级”分组中，可在这里直接操作；请求由本控制端用下面保存的下级账号转发。下级账号的权限是上限，本控制端账号的角色和机器授权同时生效。建议在下级控制端建一个专用账号；要在这里升级下级控制端，该账号须是下级的超级管理员。首次连接会记录下级的加密公钥指纹，之后指纹变化会拒绝连接。</div>
        ${admin ? `<div id="childForm" class="form-grid" style="margin-top:8px">
          <div><label for="childName">名称</label><input id="childName" maxlength="40" placeholder="如 生产二区"></div>
          <div><label for="childURL">下级控制端地址</label><input id="childURL" placeholder="http://10.0.0.8:7700 或 https://域名/jarpilot" oninput="syncChildCAInput()"></div>
          <div><label for="childUser">下级账号</label><input id="childUser" autocomplete="off" placeholder="下级控制端的登录账号"></div>
          <div><label for="childPassword">下级账号密码</label><input id="childPassword" type="password" autocomplete="new-password"></div>
          <div id="childCAWrap" style="grid-column:1/-1" hidden><label for="childCA">下级 HTTPS 的 CA 证书（PEM，可选；系统已信任时留空）</label><textarea id="childCA" rows="3" spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----"></textarea></div>
          <div class="responsive-toolbar" style="grid-column:1/-1"><button id="childSave" class="primary" data-icon="＋" type="button" onclick="saveChildServer()">添加下级控制端</button><button id="childCancel" type="button" onclick="cancelChildServerEdit()" hidden>取消修改</button><span id="childFormNote" class="d-note"></span></div>
        </div>` : ''}
        <div id="childRows" class="drawer-list"></div>
      </div>
    </div>`;
  }
  const online = childServers.filter(item => item.online).length;
  w.querySelector('#childCount').textContent = childServersLoaded
    ? (childServers.length ? `${childServers.length} 个 · 已连接 ${online} 个` : '把另一套控制端的机器并入本列表')
    : '读取中…';
  const save = w.querySelector('#childSave');
  if (save) {
    save.disabled = childSaving;
    save.textContent = childSaving ? '正在连接下级…' : childEditID ? '保存修改' : '添加下级控制端';
    w.querySelector('#childCancel').hidden = !childEditID;
  }
  syncChildCAInput();
  const signature = JSON.stringify([childServers, childServersError, admin, childUpgrade]);
  const rows = w.querySelector('#childRows');
  if (rows.dataset.renderSignature === signature) return;
  rows.dataset.renderSignature = signature;
  if (childServersError && !childServers.length) { rows.innerHTML = `<div class="d-note" style="color:var(--bad)">读取失败：${esc(childServersError)}</div>`; return; }
  rows.innerHTML = childServers.length ? `<div class="table-scroll"><table style="margin-top:8px"><thead><tr><th>名称</th><th>地址 / 账号</th><th>状态</th><th>机器</th><th>版本</th><th>操作</th></tr></thead><tbody>${childServers.map(item => {
    const state = item.online
      ? `<span class="tag running">已连接</span>${item.latency_ms != null ? ` <span class="d-note">${item.latency_ms}ms</span>` : ''}`
      : `<span class="tag failed">未连接</span>${item.error ? `<div class="d-note" style="color:var(--bad);max-width:320px;overflow-wrap:anywhere">${esc(item.error)}</div>` : ''}`;
    const fingerprint = item.key_fingerprint ? `<div class="d-note" title="下级控制端加密公钥指纹（SHA-256）：${esc(item.key_fingerprint)}">指纹 ${esc(item.key_fingerprint.slice(0, 16))}…</div>` : '';
    const refusal = childUpgradeRefusal(item), upgrading = childUpgrade.busy && childUpgrade.id === item.id;
    const actions = admin ? `<div class="dial-row-actions">
      <button type="button" class="child-upgrade-btn" data-icon="⇧" data-id="${esc(item.id)}" ${refusal && !upgrading ? `disabled title="${esc(refusal)}"` : 'title="上传 jarpilot-server 程序，升级这个下级控制端"'} onclick="openChildUpgrade(this.dataset.id)">${upgrading ? '升级中…' : '升级'}</button>
      <button type="button" data-icon="↻" data-id="${esc(item.id)}" onclick="reconnectChildServer(this.dataset.id)">重新连接</button>
      <button type="button" data-id="${esc(item.id)}" onclick="editChildServer(this.dataset.id)">修改</button>
      ${item.key_changed ? `<button type="button" class="danger" data-id="${esc(item.id)}" onclick="retrustChildServer(this.dataset.id)">重新信任</button>` : ''}
      <button type="button" class="danger" data-id="${esc(item.id)}" onclick="removeChildServer(this.dataset.id)">移除</button></div>` : '<span class="d-note">仅超级管理员可修改</span>';
    return `<tr><td>${esc(item.name)}</td><td style="overflow-wrap:anywhere"><div>${esc(item.url)}${item.has_ca ? ' <span class="tag">CA</span>' : ''}</div><div class="d-note">账号 ${esc(item.username)}</div>${fingerprint}</td>
      <td>${state}</td><td>${item.online_nodes}/${item.nodes} 在线</td><td>${esc(item.version || '0.65 或更早')}</td><td>${actions}</td></tr>${admin && childUpgrade.id === item.id ? `<tr class="child-upgrade-row"><td colspan="6">${childUpgradePanelHtml(item)}</td></tr>` : ''}`;
  }).join('')}</tbody></table></div>` : '';
}

function syncChildCAInput() {
  const wrap = document.getElementById('childCAWrap');
  if (!wrap) return;
  const url = (document.getElementById('childURL')?.value || '').trim().toLowerCase();
  const editing = childServers.find(item => item.id === childEditID);
  wrap.hidden = !url.startsWith('https://');
  const ca = document.getElementById('childCA');
  if (ca) ca.placeholder = editing && editing.has_ca ? '已保存 CA 证书；留空则保持不变' : '-----BEGIN CERTIFICATE-----';
}

async function renderChildServers() {
  const w = document.getElementById('childrenWrap');
  if (!w || !canSeeChildren()) { if (w) w.innerHTML = ''; return; }
  drawChildServers(w);
  const request = ++childServersRequest;
  try {
    const data = await api('GET', '/api/children');
    if (request !== childServersRequest || w !== document.getElementById('childrenWrap')) return;
    childServers = data.children || [];
    childServersLoaded = true;
    childServersError = '';
  } catch (e) {
    if (request !== childServersRequest) return;
    childServersLoaded = true;
    childServersError = e.message;
  }
  drawChildServers(w);
  refreshHomeTiles();
}

function editChildServer(id) {
  const item = childServers.find(entry => entry.id === id);
  if (!item || myRole !== 'admin') return;
  childEditID = id;
  document.getElementById('childName').value = item.name;
  document.getElementById('childURL').value = item.url;
  document.getElementById('childUser').value = item.username;
  const password = document.getElementById('childPassword');
  password.value = '';
  password.placeholder = '留空则保持原密码';
  document.getElementById('childCA').value = '';
  document.getElementById('childFormNote').textContent = '修改地址后会重新记录公钥指纹。';
  drawChildServers(document.getElementById('childrenWrap'));
  document.getElementById('childName').focus();
}

function cancelChildServerEdit() {
  childEditID = '';
  ['childName', 'childURL', 'childUser', 'childPassword', 'childCA'].forEach(id => { const input = document.getElementById(id); if (input) input.value = ''; });
  const password = document.getElementById('childPassword');
  if (password) password.placeholder = '';
  const note = document.getElementById('childFormNote');
  if (note) note.textContent = '';
  drawChildServers(document.getElementById('childrenWrap'));
}

async function saveChildServer() {
  if (childSaving || myRole !== 'admin') return;
  const body = {
    name: document.getElementById('childName').value.trim(),
    url: document.getElementById('childURL').value.trim(),
    username: document.getElementById('childUser').value.trim(),
  };
  const password = document.getElementById('childPassword').value;
  const ca = document.getElementById('childCA').value.trim();
  if (childEditID) body.id = childEditID;
  if (password || !childEditID) body.password = password;
  if (ca) body.ca_pem = ca;
  if (!body.name || !body.url || !body.username || (!childEditID && !password)) { toast('请填写名称、地址、下级账号和密码', true); return; }
  childSaving = true;
  drawChildServers(document.getElementById('childrenWrap'));
  try {
    const saved = await api('POST', '/api/children', body);
    toast(`${childEditID ? '已保存' : '已接入'}下级控制端「${saved.name}」，机器稍后出现在左侧`);
    cancelChildServerEdit();
    refresh();
  } catch (e) {
    document.getElementById('childFormNote').textContent = e.message;
    toast('保存下级控制端失败：' + e.message, true);
  } finally {
    childSaving = false;
    renderChildServers();
  }
}

async function childServerAction(action, id, message) {
  try {
    await api('POST', '/api/children/' + action, { id });
    if (message) toast(message);
    refresh();
  } catch (e) { toast(e.message, true); }
  renderChildServers();
}

function reconnectChildServer(id) { return childServerAction('reconnect', id, '正在重新连接'); }

function retrustChildServer(id) {
  const item = childServers.find(entry => entry.id === id);
  if (!item || !confirm(`确认下级控制端「${item.name}」的加密公钥变化是预期的（例如重装或恢复了它的数据目录）？\n\n确认后会记录新的指纹。如果不确定，请先到下级控制端核对。`)) return;
  return childServerAction('retrust', id, '已重新信任并连接');
}

function removeChildServer(id) {
  const item = childServers.find(entry => entry.id === id);
  if (!item || !confirm(`移除下级控制端「${item.name}」？\n\n它的机器会从左侧列表消失；下级控制端本身及其机器、服务不受影响，以后可以重新接入。`)) return;
  if (childEditID === id) cancelChildServerEdit();
  return childServerAction('remove', id, '已移除下级控制端');
}

// ---- 升级下级控制端：文件先传到本控制端，再分片转给下级，由下级按自身流程升级 ----
function childUpgradeRefusal(item) {
  if (!item.online) return '下级控制端未连接，无法升级';
  if (!item.account_role) return '尚未登录下级控制端，请稍后再试';
  if (item.account_role !== 'admin') return `保存的下级账号 ${item.username} 在下级控制端的角色是“${item.account_role_name || item.account_role}”，只有下级的超级管理员能升级下级控制端。可点“修改”换成下级的超级管理员账号。`;
  if (childUpgrade.busy && childUpgrade.id !== item.id) return '另一个下级控制端正在升级，请等它完成';
  return '';
}

function redrawChildServers() {
  const w = document.getElementById('childrenWrap');
  if (w && w.querySelector('#childCard')) drawChildServers(w);
}

// The release file name of jarpilot-server for the child's platform, or '' when unknown.
function childServerProgramName(info) {
  if (!info || !info.os || !info.arch) return '';
  return `jarpilot-server-${info.os}-${info.arch}${info.os === 'windows' ? '.exe' : ''}`;
}

function childUpgradePanelHtml(item) {
  const u = childUpgrade, info = u.info, program = childServerProgramName(info);
  const platform = info ? `${info.os || '?'}/${info.arch || '?'}` : '';
  const head = u.loading ? '正在读取下级控制端的平台和版本…' : info ? `下级平台 ${platform} · 当前版本 ${info.version || '未知'}` : '';
  const blocked = info && !u.busy ? (!info.supported ? '下级控制端不支持线上升级：' + (info.reason || '当前运行方式不支持') : info.busy ? '下级控制端已有升级正在进行' : '') : '';
  const picker = info && !u.loading && !u.busy && !blocked
    ? `<label class="server-upgrade-picker" data-icon="⇧" title="从发布附件中选择与下级平台对应的控制端程序，不是 Agent，也不是压缩包">选择 ${esc(program || platform + ' 的 jarpilot-server 程序')}<input type="file" id="childUpgradeFile" onchange="const file=this.files[0];this.value='';pickChildUpgrade(file)"></label>` : '';
  const bad = ['failed', 'rolled_back', 'unknown'].includes(u.phase) || !!blocked;
  const message = blocked || u.message;
  return `<div style="display:flex;flex-wrap:wrap;gap:8px;align-items:center"><b>升级「${esc(item.name)}」</b><span class="d-note" style="margin:0">${esc(head)}</span>${picker}${u.busy ? '' : '<button type="button" onclick="closeChildUpgrade()">关闭</button>'}</div>
    <div id="childUpgradeStatus" role="status" aria-live="polite" style="margin-top:6px;white-space:pre-wrap;word-break:break-word;color:${bad ? 'var(--bad)' : 'var(--muted)'}">${esc(message || '')}</div>`;
}

async function openChildUpgrade(id) {
  const item = childServers.find(entry => entry.id === id);
  if (!item || myRole !== 'admin') return;
  if (childUpgrade.id === id) { if (!childUpgrade.busy) closeChildUpgrade(); return; }
  if (childUpgrade.busy) return;
  const refusal = childUpgradeRefusal(item);
  if (refusal) { toast(refusal, true); return; }
  const run = ++childUpgrade.run;
  Object.assign(childUpgrade, { id, info: null, loading: true, busy: false, phase: '', message: '', upgradeID: '' });
  redrawChildServers();
  try {
    const info = await api('GET', '/api/children/upgrade-info?id=' + encodeURIComponent(id));
    if (run === childUpgrade.run) childUpgrade.info = info;
  } catch (e) {
    if (run === childUpgrade.run) Object.assign(childUpgrade, { phase: 'failed', message: '读取下级控制端信息失败：' + e.message });
  } finally {
    if (run === childUpgrade.run) { childUpgrade.loading = false; redrawChildServers(); }
  }
}

function closeChildUpgrade() {
  if (childUpgrade.busy) return;
  childUpgrade = { id: '', info: null, loading: false, busy: false, phase: '', message: '', upgradeID: '', run: childUpgrade.run + 1 };
  redrawChildServers();
}

function finishChildUpgrade(run, phase, message) {
  if (run !== childUpgrade.run) return;
  Object.assign(childUpgrade, { busy: false, phase, message });
  if (childUpgrade.info) childUpgrade.info.busy = false;
  redrawChildServers();
  renderChildServers();
}

async function pickChildUpgrade(file) {
  const item = childServers.find(entry => entry.id === childUpgrade.id), info = childUpgrade.info;
  if (!file || !item || !info || childUpgrade.busy || myRole !== 'admin') return;
  if (!file.size) { toast('选择的文件是空的', true); return; }
  const program = childServerProgramName(info);
  const mismatch = program && file.name !== program ? `\n注意：文件名与应选的不同，请确认它就是 ${program}（不是 Agent，也不是压缩包）。\n` : '';
  if (!confirm(`升级下级控制端「${item.name}」？\n\n下级平台：${info.os}/${info.arch}，当前版本：${info.version || '未知'}\n应选择：${program || '对应平台的 jarpilot-server 程序'}\n已选择：${file.name}（${fmtSize(file.size)}）\n${mismatch}\n下级控制端会重启，期间它的机器在这里暂时显示离线；它的 Agent 和业务服务不会因此重启。`)) return;
  const id = item.id, run = ++childUpgrade.run;
  Object.assign(childUpgrade, { busy: true, phase: 'uploading', message: '正在上传到本控制端…', upgradeID: '' });
  redrawChildServers();
  try {
    const body = new FormData();
    body.append('file', file);
    const onUpload = (bytes, total, paused) => {
      if (run !== childUpgrade.run) return;
      const pct = Math.min(99, Math.floor(bytes / total * 100));
      childUpgrade.message = paused ? `上传已暂停（${pct}%）` : `正在上传到本控制端：${pct}%`;
      redrawChildServers();
    };
    // 上传到本控制端之后，再转发给下级控制端。
    onUpload.onTransfer = (bytes, total, paused, node) => {
      if (run !== childUpgrade.run) return;
      const pct = Math.min(99, Math.floor(bytes / total * 100)), to = node || `下级控制端「${item.name}」`;
      childUpgrade.message = paused ? `分发已暂停（${pct}%）` : bytes >= total ? `已转发到${to}，正在等待它校验并准备升级…` : `正在转发到${to}：${pct}%`;
      redrawChildServers();
    };
    const data = await stagedUploadWithProgress('/api/children/upgrade?id=' + encodeURIComponent(id), body, '升级下级控制端', onUpload);
    if (!data || data.result !== 'updating' || !data.upgrade_id) throw new Error('下级控制端的升级响应无效');
    if (run !== childUpgrade.run) return;
    Object.assign(childUpgrade, { upgradeID: data.upgrade_id, phase: 'preparing', message: `下级已受理，新版本 ${data.new_version || '待确认'}；正在等待它重启，尚未确认升级成功。` });
  } catch (e) {
    finishChildUpgrade(run, 'failed', '升级请求失败：' + e.message);
    return;
  } finally { progHide(); }
  redrawChildServers();
  watchChildUpgrade(run, id);
}

async function watchChildUpgrade(run, id) {
  const deadline = Date.now() + 3 * 60 * 1000;
  const progress = { preparing: '下级控制端正在准备升级…', restarting: '下级控制端正在重启，等待恢复连接…', rolling_back: '下级正在回滚并恢复旧版本…' };
  while (run === childUpgrade.run && Date.now() < deadline) {
    await new Promise(resolve => setTimeout(resolve, 2000));
    if (run !== childUpgrade.run) return;
    try {
      const status = await api('GET', '/api/children/upgrade-status?id=' + encodeURIComponent(id));
      if (run !== childUpgrade.run) return;
      if (status.id !== childUpgrade.upgradeID) childUpgrade.message = '下级控制端已连接，正在等待本次升级的状态…';
      else if (status.state === 'succeeded') { finishChildUpgrade(run, 'succeeded', `下级控制端已升级到 ${status.new_version || '新版本'}。`); refresh(); return; }
      else if (status.state === 'rolled_back') { finishChildUpgrade(run, 'rolled_back', `下级控制端升级未成功，已回滚到 ${status.previous_version || '原版本'}。` + (status.message ? '\n' + status.message : '')); return; }
      else if (status.state === 'failed') { finishChildUpgrade(run, 'failed', '下级控制端升级失败：' + (status.message || '请到下级控制端查看日志')); return; }
      else {
        childUpgrade.phase = progress[status.state] ? status.state : 'preparing';
        childUpgrade.message = progress[childUpgrade.phase] + (status.message ? '\n' + status.message : '');
      }
    } catch (e) {
      if (run !== childUpgrade.run) return;
      childUpgrade.message = '下级控制端正在重启或暂时连不上，继续等待…\n' + e.message;
    }
    redrawChildServers();
  }
  finishChildUpgrade(run, 'unknown', '等待下级控制端恢复超时（3 分钟），尚未确认升级结果；请稍后刷新，或到下级控制端查看。');
}
