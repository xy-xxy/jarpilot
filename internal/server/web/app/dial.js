// ---- 主动连接节点（控制端按 IP 拨号连 agent，用于 agent 回连不通的场景）----
let dialEndpoints = [], dialRebootAllowed = {}, dialTLSCertificates = {}, dialDefaultTLS = false, dialOpen = false, dialDraft = '', dialDraftRevision = 0, dialUseTLS = false, dialCertTarget = '';
let dialRequest = 0, dialAdding = false;
// 正在行内修改的那一行：{ endpoint, row, busy }。row 是点“修改地址”时创建一次的 <tr>，
// 之后刷新列表只重画其他行，不移动也不重建它。
let dialEdit = null;
function dialHasPath(endpoint) {
  const plain = String(endpoint || '').replace(/^legacy:\/\//, '').replace(/^tls:\/\//, '').replace(/^via:\/\/[^/]+\//, '').replace(/^wss?:\/\//, '');
  return /^[^/]+\/.+/.test(plain);
}

// 拨号地址的各段：legacy:// tls:// via://跳板ID/ ws(s):// 目标。
function dialParseEndpoint(endpoint) {
  let rest = String(endpoint || '').trim(), legacy = false, tls = false, via = '', scheme = '';
  if (rest.startsWith('legacy://')) { legacy = true; rest = rest.slice(9); }
  if (rest.startsWith('tls://')) { tls = true; rest = rest.slice(6); }
  const relay = /^via:\/\/[^/]+\//.exec(rest);
  if (relay) { via = relay[0]; rest = rest.slice(via.length); }
  const web = /^wss?:\/\//.exec(rest);
  if (web) { scheme = web[0]; rest = rest.slice(scheme.length); }
  return { legacy, tls, via, scheme, rest };
}

// 与控制端拨号时的判断一致：全局 dial_tls、tls:// 前缀或显式 wss:// 目标。
function dialUsesTLS(endpoint) {
  const part = dialParseEndpoint(endpoint);
  return dialDefaultTLS || part.tls || part.scheme === 'wss://';
}

function dialCanRemove() { return assignedRoleAction('machine.remove', canOperate()); }

function dialCanEdit(endpoint) {
  return dialCanRemove() && (!String(endpoint).startsWith('legacy://') || myRole === 'admin');
}

// 拨号卡片给有“机器”菜单、且能改动拨号的账号看：添加、修改/移除或设置重启开关任一项即可。
// 与控制端一致：读取列表只看菜单，添加/刷新连接/更新证书要“添加机器与拨号”，修改/移除要“移除机器与拨号”。
function canSeeDialCard() {
  return roleMenuAllowed('machines') && (canAddMachine() || dialCanRemove() || canRebootMachine());
}

// 输入框里的地址加上“TLS 证书连接”得到要保存的地址。没改动时与原地址完全相同：
// 原来写成 wss:// 的仍写成 wss://，其余 TLS 地址用 tls:// 前缀；旧协议只保留在无路径的原始 TCP 地址上。
function dialEditedEndpoint(draft, useTLS, original) {
  const typed = dialParseEndpoint(draft), from = dialParseEndpoint(original);
  if (!typed.rest) return '';
  const hasPath = dialHasPath(typed.rest);
  let tls = typed.tls, scheme = typed.scheme;
  if (useTLS && !tls && scheme !== 'wss://') {
    if (scheme === 'ws://' || (hasPath && from.scheme === 'wss://' && !from.tls)) scheme = 'wss://';
    else tls = true;
  }
  const legacy = (typed.legacy || (from.legacy && myRole === 'admin')) && !hasPath;
  return (legacy ? 'legacy://' : '') + (tls ? 'tls://' : '') + typed.via + scheme + typed.rest;
}

function rememberDialDraft() {
  const input = document.getElementById('dialEp');
  if (input && input.value !== dialDraft) {
    dialDraft = input.value;
    dialDraftRevision++;
  }
  syncDialCertInput();
}

function toggleDial() {
  dialOpen = !dialOpen;
  renderDial();
}

// 输入框只在卡片首次挂载时创建；刷新地址列表不会打断输入、选区或中文输入法。
function drawDial(w) {
  if (!w.querySelector('#dialCard')) {
    w.innerHTML = `<div class="card home-section-card" id="dialCard">
      <h2 style="cursor:pointer" onclick="toggleDial()">
        主动连接节点 <span id="dialArrow"></span>
        <span id="dialCount" style="font-weight:400;color:var(--muted);font-size:12px"></span></h2>
      <div id="dialBody">
        <div id="dialAddBar" class="responsive-toolbar" style="margin:8px 0">
          <input id="dialEp" placeholder="IP:端口[/路径]，或 via://跳板ID/目标IP:端口[/路径]" oninput="rememberDialDraft()" style="width:360px;padding:6px 8px;border:1px solid var(--border);border-radius:6px">
          <label style="display:inline-flex;align-items:center;gap:4px;white-space:nowrap"><input id="dialUseTLS" type="checkbox" onchange="dialUseTLS=this.checked;syncDialCertInput()" ${dialUseTLS ? 'checked' : ''}>TLS 证书连接</label>
          <label id="dialCertWrap" style="display:inline-flex;align-items:center;gap:4px;white-space:nowrap">Agent CRT <input id="dialCertFile" type="file" accept=".crt,.pem,.cer" style="max-width:200px"></label>
          <button id="dialAdd" class="primary" data-icon="＋" onclick="addDial()">添加拨号</button>
        </div>
        <div class="d-note">无路径的 IP:端口使用原始 TCP（Agent control_listen）；带路径的地址改用 WebSocket，如 192.168.1.186:7777/jarpilot，Agent 需配置 control_ws_listen，代理转发到其 /ws/control。TLS 可上传 Agent CRT 或使用受信任证书。跳板地址示例 via://跳板ID/172.16.12.22:7777/jarpilot，relay_allow 只需允许目标 IP:端口。${myRole === 'admin' ? '原始 TCP 的旧 Agent 才能切换旧握手协议。' : ''}</div>
        <input id="dialCertUpdateFile" type="file" accept=".crt,.pem,.cer" style="position:absolute;width:1px;height:1px;opacity:0;clip-path:inset(50%)" onchange="updateDialCertificate(this.files[0])">
        <div id="dialRows"></div>
      </div>
    </div>`;
    w.querySelector('#dialEp').value = dialDraft;
  }
  w.querySelector('#dialArrow').textContent = dialOpen ? '▾' : '▸';
  w.querySelector('#dialCount').textContent = '控制端拨号连 agent（agent 回连不通时用）' + (dialEndpoints.length ? ' · ' + dialEndpoints.length + ' 个' : '');
  w.querySelector('#dialBody').hidden = !dialOpen;
  // 添加拨号的输入栏只给能添加机器的账号；卡片本身不重建，草稿留在输入框里。
  const addBar = w.querySelector('#dialAddBar'), canAdd = canAddMachine();
  if (addBar.hidden === canAdd) addBar.hidden = !canAdd;
  w.querySelector('#dialAdd').disabled = dialAdding;
  syncDialCertInput();
  drawDialRows(w.querySelector('#dialRows'));
}

// 每行只画当前账号能用的操作：刷新连接和更新证书要能添加机器；没有任何可选项时不画空的“更多”。
function dialRowHtml(e) {
  const encrypted = dialUsesTLS(e), canAdd = canAddMachine();
  const choices = [
    dialCanEdit(e) ? '<option value="edit">修改地址</option>' : '',
    canRebootMachine() ? `<option value="reboot">${dialRebootAllowed[e] ? '禁止重启机器' : '允许重启机器'}</option>` : '',
    canAdd && encrypted ? '<option value="cert">更新证书</option>' : '',
    myRole === 'admin' && !dialHasPath(e) ? `<option value="legacy">${e.startsWith('legacy://') ? '切回 HMAC' : '连接旧 Agent'}</option>` : '',
    dialCanRemove() ? '<option value="remove">移除拨号</option>' : '',
  ].filter(Boolean);
  const refresh = canAdd ? `<button data-icon="↻" type="button" onclick="reconnectDial(${esc(JSON.stringify(e))})">刷新连接</button>` : '';
  const more = choices.length ? `<select class="dial-more-select" data-endpoint="${esc(e)}" aria-label="${esc(e)} 更多操作" onchange="dialMoreChanged(this)"><option value="">更多</option>${choices.join('')}</select>` : '';
  return `<tr data-endpoint="${esc(e)}"><td class="jar">${esc(e)}${encrypted ? ' <span class="tag">TLS</span>' : ''}${dialTLSCertificates[e] ? ' <span class="tag running">CRT 已上传</span>' : ''}${e.startsWith('legacy://') ? ' <span class="tag FAIL">旧协议</span>' : ''}</td>
    <td><div class="dial-row-actions">${refresh}${more}</div></td></tr>`;
}

const dialTableHtml = rows => `<table style="margin-top:8px"><thead><tr><th>拨号地址</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table>`;

// 没有行在修改时整表重画；有行在修改时保留那一行的 <tr> 原样不动，只重画它前后的其他行，
// 所以 5 秒一次的自动刷新不会打断输入、选区、输入法、勾选状态和已选的 CRT 文件。
function drawDialRows(rowContainer) {
  if (dialEdit && !dialCanEdit(dialEdit.endpoint)) dialEdit = null;
  const editRow = dialEdit ? dialEdit.row : null;
  // 行里的操作跟着权限变：换账号或角色后即使地址没变也要重画。
  const rowSignature = JSON.stringify([dialEndpoints, dialRebootAllowed, dialTLSCertificates, dialDefaultTLS, myRole, canAddMachine(), dialCanRemove(), canRebootMachine(), dialEdit ? dialEdit.endpoint : null]);
  if (rowContainer.dataset.renderSignature === rowSignature && (!editRow || rowContainer.contains(editRow))) { syncDialEdit(); return; }
  if (!editRow) {
    const rows = dialEndpoints.map(dialRowHtml).join('');
    rowContainer.innerHTML = rows ? dialTableHtml(rows) : '';
  } else {
    let body = rowContainer.querySelector('tbody');
    const top = rowContainer.scrollTop, anchor = body && body.contains(editRow) ? editRow.offsetTop : null;
    if (!body) { rowContainer.innerHTML = dialTableHtml(''); body = rowContainer.querySelector('tbody'); }
    if (!body.contains(editRow)) body.appendChild(editRow);
    for (const row of [...body.children]) if (row !== editRow) row.remove();
    const at = dialEndpoints.indexOf(dialEdit.endpoint);
    const before = at >= 0 ? dialEndpoints.slice(0, at) : dialEndpoints.filter(e => e < dialEdit.endpoint);
    const after = at >= 0 ? dialEndpoints.slice(at + 1) : dialEndpoints.filter(e => e > dialEdit.endpoint);
    editRow.insertAdjacentHTML('beforebegin', before.map(dialRowHtml).join(''));
    editRow.insertAdjacentHTML('afterend', after.map(dialRowHtml).join(''));
    // 上方的行增减后，让正在修改的那一行留在原来的位置。
    rowContainer.scrollTop = top + (anchor === null ? 0 : editRow.offsetTop - anchor);
  }
  rowContainer.dataset.renderSignature = rowSignature;
  syncDialEdit();
}

function dialMoreChanged(select) {
  const action = select.value, endpoint = select.dataset.endpoint;
  select.value = '';
  if (action === 'reboot') setDialRebootAllowed(endpoint, !dialRebootAllowed[endpoint]);
  else if (action === 'cert') {
    dialCertTarget = endpoint;
    document.getElementById('dialCertUpdateFile')?.click();
  } else if (action === 'legacy') toggleLegacyDial(endpoint);
  else if (action === 'remove') removeDial(endpoint);
  else if (action === 'edit') editDial(endpoint);
}

// ---- 行内修改拨号地址 ----
function dialEditRow(endpoint) {
  const from = dialParseEndpoint(endpoint), row = document.createElement('tr');
  row.className = 'dial-edit-row';
  row.dataset.endpoint = endpoint;
  row.setAttribute('onkeydown', 'dialEditKey(event)');
  row.innerHTML = `<td colspan="2"><div class="dial-edit">
    <div class="dial-edit-title">修改拨号地址 <span class="dial-edit-old">${esc(endpoint)}</span></div>
    <div class="responsive-toolbar">
      <input class="dial-edit-input" aria-label="${esc(endpoint)} 的新拨号地址" placeholder="IP:端口[/路径]，或 via://跳板ID/目标IP:端口[/路径]" autocomplete="off" spellcheck="false" oninput="syncDialEdit()">
      <label class="dial-edit-check"><input class="dial-edit-tls" type="checkbox" onchange="syncDialEdit()">TLS 证书连接</label>
      <label class="dial-edit-check dial-edit-cert-wrap">Agent CRT <input class="dial-edit-cert" type="file" accept=".crt,.pem,.cer" onchange="syncDialEdit()"></label>
      <label class="dial-edit-check dial-edit-clear-wrap"><input class="dial-edit-clear" type="checkbox" onchange="syncDialEdit()">清除已上传 CRT</label>
      <button class="primary dial-edit-save" data-icon="✓" type="button" onclick="saveDialEdit()">保存</button>
      <button class="dial-edit-cancel" data-icon="×" type="button" onclick="cancelDialEdit()">取消</button>
    </div>
    <div class="d-note dial-edit-note"></div>
  </div></td>`;
  // wss:// 由“TLS 证书连接”表示，输入框里不带，勾选或取消都能生效。
  row.querySelector('.dial-edit-input').value = from.via + (from.scheme === 'ws://' ? from.scheme : '') + from.rest;
  row.querySelector('.dial-edit-tls').checked = from.tls || from.scheme === 'wss://';
  return row;
}

// 打开某一行的修改；同时只修改一行，打开另一行即放弃上一行未保存的内容。
function editDial(endpoint) {
  if (!dialCanEdit(endpoint)) return;
  if (dialEdit && dialEdit.busy) { toast('上一处修改正在保存，请稍候', true); return; }
  const w = document.getElementById('dialWrap');
  if (!w || !w.querySelector('#dialCard')) return;
  if (!dialEdit || dialEdit.endpoint !== endpoint) dialEdit = { endpoint, row: dialEditRow(endpoint), busy: false };
  drawDial(w);
  // 编辑行比原来的行高：尽量把它整行留在列表的可见范围里，但不让它的顶部滚出去。
  const list = w.querySelector('#dialRows'), head = list.querySelector('thead');
  const view = list.getBoundingClientRect(), box = dialEdit.row.getBoundingClientRect(), top = view.top + (head ? head.getBoundingClientRect().height : 0);
  if (box.top < top) list.scrollTop -= top - box.top;
  else if (box.bottom > view.bottom) list.scrollTop += Math.min(box.bottom - view.bottom, box.top - top);
  const input = dialEdit.row.querySelector('.dial-edit-input');
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}

function cancelDialEdit() {
  if (!dialEdit || dialEdit.busy) return;
  dialEdit = null;
  const w = document.getElementById('dialWrap');
  if (w && w.querySelector('#dialCard')) drawDial(w);
}

function dialEditKey(event) {
  if (!dialEdit || event.isComposing || event.keyCode === 229) return; // 输入法选字时的回车和 Esc 不算
  if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); cancelDialEdit(); }
  else if (event.key === 'Enter' && event.target.classList.contains('dial-edit-input')) { event.preventDefault(); saveDialEdit(); }
}

// 只切换显示和提示，不重建任何控件。
function syncDialEdit() {
  if (!dialEdit) return;
  const row = dialEdit.row, part = name => row.querySelector('.dial-edit-' + name);
  const next = dialEditedEndpoint(part('input').value, part('tls').checked, dialEdit.endpoint);
  const tls = next ? dialUsesTLS(next) : part('tls').checked || dialDefaultTLS;
  const pinned = !!dialTLSCertificates[dialEdit.endpoint], file = part('cert').files[0];
  const show = (element, visible) => { if (element.hidden === visible) element.hidden = !visible; };
  show(part('cert-wrap'), tls);
  show(part('clear-wrap'), tls && pinned && !file);
  part('save').disabled = part('cancel').disabled = dialEdit.busy;
  const notes = [];
  if (!dialEndpoints.includes(dialEdit.endpoint)) notes.push('这条拨号地址已不在列表里（可能已被移除或修改），请取消后重新选择。');
  if (pinned) notes.push(file ? '保存后用所选文件替换原 CRT。' : !tls ? '不使用 TLS 时会同时清除已上传的 CRT。'
    : part('clear').checked ? '保存后清除已上传的 CRT，改用控制端信任的 CA 校验。' : '已上传 CRT：不选新文件则保留原 CRT；目标 IP 或域名变了需上传新 CRT 或勾选清除。');
  if (dialParseEndpoint(dialEdit.endpoint).legacy) notes.push('无路径的地址继续使用旧握手协议；改成带路径的 WebSocket 地址会自动改用 HMAC 握手。');
  notes.push('保存后断开原连接并按新地址重连，“允许重启机器”设置保留。Enter 保存，Esc 取消。');
  const text = notes.join(' ');
  if (part('note').textContent !== text) part('note').textContent = text;
}

async function saveDialEdit() {
  const edit = dialEdit;
  if (!edit || edit.busy) return;
  const part = name => edit.row.querySelector('.dial-edit-' + name);
  const next = dialEditedEndpoint(part('input').value, part('tls').checked, edit.endpoint);
  if (!next) { toast('填 agent 的 IP:端口', true); part('input').focus(); return; }
  const tls = dialUsesTLS(next), file = tls ? part('cert').files[0] : null;
  const pinned = !!dialTLSCertificates[edit.endpoint], clear = tls && pinned && !file && part('clear').checked;
  if (next === edit.endpoint && !file && !clear) { toast('拨号地址没有修改'); cancelDialEdit(); return; }
  edit.busy = true;
  syncDialEdit();
  try {
    let result;
    if (file) {
      const form = new FormData(); form.append('old_endpoint', edit.endpoint); form.append('endpoint', next); form.append('file', file);
      result = await api('POST', '/api/dial/edit', form);
    } else result = await api('POST', '/api/dial/edit', { old_endpoint: edit.endpoint, endpoint: next, clear_cert: clear });
    const saved = (result && result.endpoint) || next;
    edit.busy = false;
    if (dialEdit === edit) dialEdit = null;
    // 先按保存结果更新本页列表，随后的读取再与控制端对齐。
    dialEndpoints = dialEndpoints.filter(e => e !== edit.endpoint && e !== saved).concat(saved).sort();
    const reboot = dialRebootAllowed[edit.endpoint];
    delete dialRebootAllowed[edit.endpoint]; delete dialTLSCertificates[edit.endpoint];
    if (reboot) dialRebootAllowed[saved] = true;
    if (file || (pinned && tls && !clear)) dialTLSCertificates[saved] = true; else delete dialTLSCertificates[saved];
    toast('已修改拨号地址，正在连接 ' + saved);
    renderDial();
    refresh();
  } catch (e) {
    edit.busy = false;
    syncDialEdit();
    toast('修改拨号地址失败：' + e.message, true);
  }
}

function syncDialCertInput() {
  const wrap = document.getElementById('dialCertWrap');
  if (wrap) wrap.hidden = !(dialUseTLS || dialDefaultTLS || dialDraft.trim().startsWith('tls://') || dialDraft.trim().startsWith('wss://'));
}

async function renderDial() {
  const request = ++dialRequest;
  const w = document.getElementById('dialWrap');
  // 不能改动任何拨号的账号（如只读）不显示卡片，也不读取拨号列表。
  if (!w || !canSeeDialCard()) { if (w) w.innerHTML = ''; return; }
  rememberDialDraft();
  drawDial(w);
  try {
    const d = await api('GET', '/api/dial');
    // 旧请求或离开主页前发出的请求，不得覆盖新卡片和较新的地址列表。
    if (request !== dialRequest || w !== document.getElementById('dialWrap') || !canSeeDialCard()) return;
    dialEndpoints = d.endpoints || [];
    dialRebootAllowed = d.reboot_allowed || {};
    dialTLSCertificates = d.tls_certificates || {};
    dialDefaultTLS = !!d.default_tls;
    drawDial(w);
  } catch (e) { /* 短暂断线时保留上次列表和正在填写的草稿。 */ }
}

async function addDial() {
  if (dialAdding) return;
  rememberDialDraft();
  const submittedDraft = dialDraft, submittedRevision = dialDraftRevision;
  const rawEp = submittedDraft.trim();
  const ep = dialUseTLS && rawEp.startsWith('ws://') ? 'wss://' + rawEp.slice(5)
    : dialUseTLS && !rawEp.startsWith('wss://') && !rawEp.startsWith('tls://') && !rawEp.startsWith('legacy://tls://') ? 'tls://' + rawEp : rawEp;
  if (!rawEp) { toast('填 agent 的 IP:端口', true); return; }
  dialAdding = true;
  const button = document.getElementById('dialAdd');
  if (button) button.disabled = true;
  try {
    const cert = document.getElementById('dialCertFile').files[0];
    if (cert) {
      const form = new FormData(); form.append('endpoint', ep); form.append('file', cert);
      await api('POST', '/api/dial/cert', form);
    } else await api('POST', '/api/dial', { endpoint: ep });
    rememberDialDraft();
    // 请求期间开始填写的新地址不属于本次提交，成功后也应保留。
    if (dialDraftRevision === submittedRevision && dialDraft === submittedDraft) {
      dialDraft = '';
      dialDraftRevision++;
      const input = document.getElementById('dialEp');
      if (input) input.value = '';
      const certInput = document.getElementById('dialCertFile');
      if (certInput) certInput.value = '';
    }
    toast('已添加拨号地址，正在连接…');
    renderDial();
  } catch (e) { toast(e.message, true); }
  finally {
    dialAdding = false;
    const button = document.getElementById('dialAdd');
    if (button) button.disabled = false;
  }
}

async function updateDialCertificate(file) {
  const endpoint = dialCertTarget, input = document.getElementById('dialCertUpdateFile');
  if (input) input.value = '';
  dialCertTarget = '';
  if (!file || !endpoint) return;
  const form = new FormData(); form.append('endpoint', endpoint); form.append('file', file);
  try {
    await api('POST', '/api/dial/cert', form);
    toast('CRT 已更新，正在重新连接 ' + endpoint);
    renderDial();
  } catch (e) { toast('更新 CRT 失败：' + e.message, true); }
}

async function removeDial(ep) {
  if (!confirm(`移除拨号地址 ${ep}？（会断开对该 agent 的主动连接）`)) return;
  try {
    await api('POST', '/api/dial/remove', { endpoint: ep });
    toast('已移除 ' + ep);
    renderDial();
  } catch (e) { toast(e.message, true); }
}

async function reconnectDial(ep) {
  try {
    await api('POST', '/api/dial/reconnect', {endpoint: ep});
    toast('正在重新连接 ' + ep);
    renderDial();
  } catch (e) { toast('刷新连接失败：' + e.message, true); }
}

async function toggleLegacyDial(ep) {
  const legacy = ep.startsWith('legacy://');
  if (!legacy && !confirm('仅为升级旧 Agent 临时启用旧协议。旧协议会发送原始 Token，确认该链路位于可信内网后继续？')) return;
  try {
    await api('POST', '/api/dial/legacy', {endpoint:ep});
    toast(legacy ? '已切回 HMAC 正向连接' : '已启用旧协议拨号；节点上线后请在线升级 Agent');
    renderDial();
  } catch (e) { toast(e.message, true); }
}

async function setDialRebootAllowed(endpoint, allowed) {
  if (!canRebootMachine()) return;
  try {
    await api('POST', '/api/dial/reboot', {endpoint, allowed});
    if (allowed) dialRebootAllowed[endpoint] = true;
    else delete dialRebootAllowed[endpoint];
    toast(allowed ? '已允许该拨号机器重启' : '已禁止该拨号机器发起新重启；已有计划仍可取消');
    renderDial();
    refresh();
  } catch (e) { toast(e.message, true); }
}
