// ---- 主动连接节点（控制端按 IP 拨号连 agent，用于 agent 回连不通的场景）----
let dialEndpoints = [], dialRebootAllowed = {}, dialTLSCertificates = {}, dialDefaultTLS = false, dialOpen = false, dialDraft = '', dialDraftRevision = 0, dialUseTLS = false, dialCertTarget = '';
let dialRequest = 0, dialAdding = false;
function dialHasPath(endpoint) {
  const plain = String(endpoint || '').replace(/^legacy:\/\//, '').replace(/^tls:\/\//, '').replace(/^via:\/\/[^/]+\//, '').replace(/^wss?:\/\//, '');
  return /^[^/]+\/.+/.test(plain);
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
        <div class="responsive-toolbar" style="margin:8px 0">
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
  w.querySelector('#dialAdd').disabled = dialAdding;
  syncDialCertInput();
  const rowSignature = JSON.stringify([dialEndpoints, dialRebootAllowed, dialTLSCertificates, dialDefaultTLS, myRole]);
  const rowContainer = w.querySelector('#dialRows');
  if (rowContainer.dataset.renderSignature === rowSignature) return;
  const rows = dialEndpoints.map(e => {
    const encrypted = dialDefaultTLS || e.replace(/^legacy:\/\//, '').startsWith('tls://') || e.replace(/^legacy:\/\//, '').startsWith('wss://');
    return `<tr><td class="jar">${esc(e)}${encrypted ? ' <span class="tag">TLS</span>' : ''}${dialTLSCertificates[e] ? ' <span class="tag running">CRT 已上传</span>' : ''}${e.startsWith('legacy://') ? ' <span class="tag FAIL">旧协议</span>' : ''}</td>
    <td><div class="dial-row-actions"><button data-icon="↻" type="button" onclick="reconnectDial(${esc(JSON.stringify(e))})">刷新连接</button><select class="dial-more-select" data-endpoint="${esc(e)}" aria-label="${esc(e)} 更多操作" onchange="dialMoreChanged(this)">
      <option value="">更多</option>
      ${canRebootMachine() ? `<option value="reboot">${dialRebootAllowed[e] ? '禁止重启机器' : '允许重启机器'}</option>` : ''}
      ${encrypted ? '<option value="cert">更新证书</option>' : ''}
      ${myRole === 'admin' && !dialHasPath(e) ? `<option value="legacy">${e.startsWith('legacy://') ? '切回 HMAC' : '连接旧 Agent'}</option>` : ''}
      ${assignedRoleAction('machine.remove', canOperate()) ? '<option value="remove">移除拨号</option>' : ''}
    </select></div></td></tr>`;
  }).join('');
  rowContainer.innerHTML = rows ? `<table style="margin-top:8px"><thead><tr><th>拨号地址</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table>` : '';
  rowContainer.dataset.renderSignature = rowSignature;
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
}

function syncDialCertInput() {
  const wrap = document.getElementById('dialCertWrap');
  if (wrap) wrap.hidden = !(dialUseTLS || dialDefaultTLS || dialDraft.trim().startsWith('tls://') || dialDraft.trim().startsWith('wss://'));
}

async function renderDial() {
  const request = ++dialRequest;
  const w = document.getElementById('dialWrap');
  if (!w || !canAddMachine()) { if (w) w.innerHTML = ''; return; }
  rememberDialDraft();
  drawDial(w);
  try {
    const d = await api('GET', '/api/dial');
    // 旧请求或离开主页前发出的请求，不得覆盖新卡片和较新的地址列表。
    if (request !== dialRequest || w !== document.getElementById('dialWrap') || !canAddMachine()) return;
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
