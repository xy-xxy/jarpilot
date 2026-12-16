// ---- MCP 接入：局域网里的 AI 助手用令牌连接本控制端，以令牌绑定的账号身份操作 ----
let mcpState = null, mcpError = '', mcpLoadedAt = 0, mcpRequest = 0, mcpBusy = false, mcpIssued = null, mcpRename = null;

function mcpEndpoint() {
  return location.origin + ((mcpState && mcpState.path) || '/mcp');
}

function mcpLocalHost() {
  return ['localhost', '127.0.0.1', '[::1]', '::1'].includes(location.hostname);
}

// 卡片骨架只建一次；首页定时刷新时只更新内容，不打断正在填写的表单。
function drawMCP(w) {
  if (!w.querySelector('#mcpCard')) {
    w.innerHTML = `<div class="card home-section-card list-fill" id="mcpCard">
      <h2><span class="card-title-text">MCP 接入（AI 助手）</span>
        <span id="mcpCount" style="font-weight:400;color:var(--muted);font-size:12px"></span>
        <button type="button" id="mcpGuideBtn" data-icon="?" onclick="openMCPGuide()" title="每个工具的参数和返回、可调用的接口、curl 示例、报错和限制；不需要令牌">调用说明</button></h2>
      <div id="mcpBody" class="list-fill">
        <div class="d-note">局域网里支持 MCP 的 AI 助手（Claude Code、Cursor、Cherry Studio、VS Code 等）可以用令牌连接本控制端，查看和操作机器、服务、文件、数据库等全部功能。每个令牌绑定一个账号，权限、可见机器和网页上登录该账号完全相同；操作记录里会标注“MCP · 令牌名”。只读令牌只能查看。</div>
        <div class="responsive-toolbar" style="margin-top:8px;flex-wrap:wrap;gap:8px 18px">
          <label style="display:inline-flex;align-items:center;gap:6px"><input type="checkbox" id="mcpEnabled" onchange="saveMCPSettings()"> 开启 MCP 接入</label>
          <label style="display:inline-flex;align-items:center;gap:6px" title="只接受本机、10.x、172.16–31.x、192.168.x 和 IPv6 内网地址"><input type="checkbox" id="mcpLAN" onchange="saveMCPSettings()"> 仅允许局域网地址</label>
          <span id="mcpSettingsNote" class="d-note"></span>
        </div>
        <div id="mcpEndpoint" style="margin-top:8px"></div>
        <div class="form-grid" style="margin-top:10px">
          <div><label for="mcpName">令牌名称</label><input id="mcpName" maxlength="40" placeholder="如 张三的 Claude Code"></div>
          <div><label for="mcpUser">绑定账号</label><select id="mcpUser"></select></div>
          <div><label for="mcpScope">权限</label><select id="mcpScope"><option value="rw">与账号相同（可操作）</option><option value="ro">只读</option></select></div>
          <div><label for="mcpExpire">有效期</label><select id="mcpExpire"><option value="0">不过期</option><option value="30">30 天</option><option value="90">90 天</option><option value="365">1 年</option></select></div>
          <div class="responsive-toolbar" style="grid-column:1/-1"><button id="mcpCreate" class="primary" data-icon="＋" type="button" onclick="createMCPToken()">生成令牌</button><span id="mcpFormNote" class="d-note"></span></div>
        </div>
        <div id="mcpIssued"></div>
        <div id="mcpRows" class="drawer-list"></div>
      </div>
    </div>`;
  }
  const count = w.querySelector('#mcpCount');
  if (!mcpState) count.textContent = mcpError ? '读取失败' : '读取中…';
  else count.textContent = (mcpState.enabled ? '已开启' : '未开启') + ` · ${mcpState.tokens.length} 个令牌`;
  if (!mcpState) {
    w.querySelector('#mcpRows').innerHTML = mcpError ? `<div class="d-note" style="color:var(--bad)">读取失败：${esc(mcpError)}</div>` : '';
    return;
  }
  const enabled = w.querySelector('#mcpEnabled'), lan = w.querySelector('#mcpLAN');
  if (!mcpBusy) { enabled.checked = mcpState.enabled; lan.checked = mcpState.lan_only; }
  enabled.disabled = lan.disabled = mcpBusy;
  w.querySelector('#mcpCreate').disabled = mcpBusy;
  const select = w.querySelector('#mcpUser');
  const accounts = JSON.stringify(mcpState.accounts);
  if (select.dataset.accounts !== accounts) {
    const keep = select.value || myUsername;
    select.dataset.accounts = accounts;
    select.innerHTML = mcpState.accounts.map(a => `<option value="${esc(a.username)}">${esc(a.username)}（${esc(roleLabel(a.role))}）</option>`).join('');
    if (mcpState.accounts.some(a => a.username === keep)) select.value = keep;
  }
  const endpoint = w.querySelector('#mcpEndpoint');
  const endpointSig = JSON.stringify([mcpState.path, mcpState.enabled, mcpState.lan_only, mcpState.client_ip, mcpState.client_lan]);
  if (endpoint.dataset.sig !== endpointSig) {
    endpoint.dataset.sig = endpointSig;
    const warnings = [];
    if (location.protocol === 'http:') warnings.push('当前是 HTTP，令牌会在局域网里明文传输；有条件时请给控制端配置 HTTPS。');
    if (mcpLocalHost()) warnings.push('你正用本机地址打开网页；其他电脑上请把地址里的主机名换成这台控制端的局域网 IP。');
    if (mcpState.lan_only && !mcpState.client_lan) warnings.push(mcpState.client_ip
      ? `控制端看到的这台电脑地址是 ${mcpState.client_ip}，不在局域网范围内；“仅允许局域网地址”开着时，这台电脑上的 AI 助手连不上。`
      : '请求经过了未在 server.yaml 的 trusted_proxies 中配置的代理，控制端无法确认客户端地址，“仅允许局域网地址”开着时 MCP 会拒绝连接；请把代理地址加入 trusted_proxies。');
    endpoint.innerHTML = `<div style="display:flex;flex-wrap:wrap;align-items:center;gap:6px"><span class="lbl">MCP 地址</span><code id="mcpURL" style="overflow-wrap:anywhere">${esc(mcpEndpoint())}</code><button type="button" data-icon="⧉" onclick="copyMCPText(document.getElementById('mcpURL').textContent)">复制</button><span class="d-note">传输方式：Streamable HTTP；认证：请求头 Authorization: Bearer 令牌</span></div>${warnings.map(text => `<div class="d-note" style="color:var(--warn)">${esc(text)}</div>`).join('')}`;
  }
  drawMCPIssued(w.querySelector('#mcpIssued'));
  drawMCPRows(w.querySelector('#mcpRows'));
}

const mcpTokensTableHtml = rows => `<div class="table-scroll"><table style="margin-top:8px"><thead><tr><th>令牌</th><th>绑定账号</th><th>权限</th><th>创建</th><th>最近使用</th><th>有效期</th><th>操作</th></tr></thead><tbody>${rows}</tbody></table></div>`;

function mcpTokenMetaCellsHtml(t) {
  return `<td>${esc(t.username)}</td>
    <td>${t.read_only ? '<span class="tag">只读</span>' : '<span class="tag running">可操作</span>'}</td>
    <td>${esc(fmtDateTime(t.created_at))}<div class="d-note">${esc(t.created_by)}</div></td>
    <td>${t.last_used_at ? `${esc(fmtDateTime(t.last_used_at))}<div class="d-note">${esc(t.last_ip || '')}</div>` : '<span class="d-note">未使用</span>'}</td>
    <td>${t.expires_at ? (t.expired ? '<span class="tag failed">已过期</span>' : esc(fmtDateTime(t.expires_at))) : '不过期'}</td>`;
}

function mcpTokenRowHtml(t) {
  const resetAttr = t.expired ? ' disabled title="令牌已过期，请撤销后重新生成"' : '';
  return `<tr data-id="${esc(t.id)}">
    <td>${esc(t.name)}<div class="d-note">…${esc(t.hint)}</div></td>
    ${mcpTokenMetaCellsHtml(t)}
    <td><div class="mcp-row-actions"><button type="button" data-id="${esc(t.id)}" onclick="startMCPRename(this.dataset.id)">改名</button><button type="button" data-id="${esc(t.id)}"${resetAttr} onclick="resetMCPToken(this.dataset.id)">重置密钥</button><button type="button" class="danger" data-id="${esc(t.id)}" onclick="revokeMCPToken(this.dataset.id)">撤销</button></div></td></tr>`;
}

// 没有行在改名时整表重画；有行在改名时保留那一行的 <tr> 原样不动，避免定时刷新打断输入草稿与焦点。
function drawMCPRows(rows) {
  const editRow = mcpRename ? mcpRename.row : null;
  const signature = JSON.stringify([mcpState.tokens, mcpRename ? mcpRename.id : null]);
  if (rows.dataset.renderSignature === signature && (!editRow || rows.contains(editRow))) {
    syncMCPRename();
    return;
  }
  if (!mcpState.tokens.length && !editRow) {
    rows.innerHTML = '<div class="d-note" style="margin-top:8px">还没有令牌。生成后把令牌填进 AI 助手的 MCP 配置。</div>';
  } else if (!editRow) {
    rows.innerHTML = mcpTokensTableHtml(mcpState.tokens.map(mcpTokenRowHtml).join(''));
  } else {
    let body = rows.querySelector('tbody');
    const top = rows.scrollTop, anchor = body && body.contains(editRow) ? editRow.offsetTop : null;
    if (!body) { rows.innerHTML = mcpTokensTableHtml(''); body = rows.querySelector('tbody'); }
    if (!body.contains(editRow)) body.appendChild(editRow);
    for (const r of [...body.children]) if (r !== editRow) r.remove();
    const at = mcpState.tokens.findIndex(t => t.id === mcpRename.id);
    if (at >= 0) {
      editRow.insertAdjacentHTML('beforebegin', mcpState.tokens.slice(0, at).map(mcpTokenRowHtml).join(''));
      editRow.insertAdjacentHTML('afterend', mcpState.tokens.slice(at + 1).map(mcpTokenRowHtml).join(''));
      const t = mcpState.tokens[at], temp = document.createElement('tr');
      temp.innerHTML = mcpTokenMetaCellsHtml(t);
      const cells = [...editRow.children], nextCells = [...temp.children];
      for (let i = 0; i < nextCells.length && i + 1 < cells.length - 1; i++) {
        if (cells[i + 1].innerHTML !== nextCells[i].innerHTML) cells[i + 1].innerHTML = nextCells[i].innerHTML;
      }
      const hintEl = editRow.querySelector('.mcp-rename-hint');
      if (hintEl) hintEl.textContent = '…' + t.hint;
    } else {
      editRow.insertAdjacentHTML('afterend', mcpState.tokens.map(mcpTokenRowHtml).join(''));
    }
    rows.scrollTop = top + (anchor === null ? 0 : editRow.offsetTop - anchor);
  }
  rows.dataset.renderSignature = signature;
  syncMCPRename();
}

function mcpRenameRow(t) {
  const row = document.createElement('tr');
  row.className = 'mcp-edit-row';
  row.dataset.id = t.id;
  row.setAttribute('onkeydown', 'mcpRenameKey(event)');
  row.innerHTML = `<td><div class="mcp-rename"><input class="mcp-rename-input" maxlength="40" aria-label="令牌新名称" autocomplete="off" oninput="mcpRenameInput()"><button type="button" class="primary mcp-rename-save" data-icon="✓" onclick="saveMCPRename()">保存</button><button type="button" class="mcp-rename-cancel" data-icon="×" onclick="cancelMCPRename()">取消</button></div><div class="d-note mcp-rename-note" hidden></div><div class="d-note mcp-rename-hint">…${esc(t.hint)}</div></td>
    ${mcpTokenMetaCellsHtml(t)}
    <td><div class="mcp-row-actions"><button type="button" disabled>改名</button><button type="button" disabled${t.expired ? ' title="令牌已过期，请撤销后重新生成"' : ''}>重置密钥</button><button type="button" class="danger mcp-rename-revoke" data-id="${esc(t.id)}" onclick="revokeMCPToken(this.dataset.id)">撤销</button></div></td>`;
  row.querySelector('.mcp-rename-input').value = t.name;
  return row;
}

function mcpRenameInput() {
  if (mcpRename && mcpRename.error) { mcpRename.error = ''; syncMCPRename(); }
}

function syncMCPRename() {
  if (!mcpRename) return;
  const row = mcpRename.row;
  const save = row.querySelector('.mcp-rename-save'), cancel = row.querySelector('.mcp-rename-cancel'), revoke = row.querySelector('.mcp-rename-revoke');
  const input = row.querySelector('.mcp-rename-input'), note = row.querySelector('.mcp-rename-note');
  const exists = !!(mcpState && mcpState.tokens.some(t => t.id === mcpRename.id));
  if (input) input.disabled = mcpRename.busy || !exists;
  if (save) save.disabled = mcpRename.busy || !exists;
  if (cancel) cancel.disabled = mcpRename.busy;
  if (revoke) revoke.disabled = mcpRename.busy || !exists;
  const msg = !exists ? '该令牌已被撤销，请点取消返回列表' : mcpRename.error;
  if (note) {
    note.hidden = !msg;
    note.textContent = msg || '';
  }
}

function startMCPRename(id) {
  if (mcpRename && mcpRename.busy) { toast('上一处修改正在保存，请稍候', true); return; }
  const item = mcpState && mcpState.tokens.find(t => t.id === id);
  if (!item) return;
  const w = document.getElementById('mcpWrap');
  if (!w || !w.querySelector('#mcpCard')) return;
  if (!mcpRename || mcpRename.id !== id) mcpRename = { id, initialName: item.name, row: mcpRenameRow(item), busy: false, error: '' };
  drawMCP(w);
  const input = mcpRename.row.querySelector('.mcp-rename-input');
  input.focus();
  input.select();
}

function cancelMCPRename() {
  if (!mcpRename || mcpRename.busy) return;
  mcpRename = null;
  renderMCP(true);
}

function mcpRenameKey(event) {
  if (!mcpRename || event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Escape') {
    event.preventDefault();
    event.stopPropagation();
    cancelMCPRename();
  } else if (event.key === 'Enter' && event.target.classList.contains('mcp-rename-input')) {
    event.preventDefault();
    saveMCPRename();
  }
}

async function saveMCPRename() {
  if (!mcpRename || mcpRename.busy) return;
  const id = mcpRename.id, input = mcpRename.row.querySelector('.mcp-rename-input');
  const name = (input ? input.value : '').trim();
  if (!name) {
    mcpRename.error = '令牌名称不能为空';
    syncMCPRename();
    if (input) input.focus();
    return;
  }
  if ([...name].some(ch => { const c = ch.codePointAt(0); return c < 32 || c === 127; })) {
    mcpRename.error = '令牌名称不能包含控制字符';
    syncMCPRename();
    if (input) input.focus();
    return;
  }
  if (name === mcpRename.initialName) {
    mcpRename = null;
    renderMCP(true);
    return;
  }
  mcpRename.busy = true;
  mcpRename.error = '';
  syncMCPRename();
  try {
    const res = await api('PUT', '/api/mcp/tokens/' + encodeURIComponent(id), { name });
    if (mcpState && Array.isArray(mcpState.tokens) && res && res.item) {
      mcpState.tokens = mcpState.tokens.map(t => t.id === id ? res.item : t);
    }
    if (mcpIssued && mcpIssued.item && mcpIssued.item.id === id && res && res.item) {
      mcpIssued = { ...mcpIssued, item: res.item };
    }
    mcpRename = null;
    toast('已修改令牌名称');
    await reloadMCP();
  } catch (e) {
    if (mcpRename && mcpRename.id === id) {
      mcpRename.busy = false;
      mcpRename.error = e.message;
      syncMCPRename();
      if (input) input.focus();
    }
    toast('修改名称失败：' + e.message, true);
  }
}

function mcpConfigs(token) {
  const url = mcpEndpoint(), base = url.replace(/\/mcp$/, '');
  return [
    ['Claude Code', `claude mcp add --transport http jarpilot ${url} --header "Authorization: Bearer ${token}"`],
    ['JSON 配置（Cursor、Cherry Studio、VS Code 等；客户端要求选类型时选 Streamable HTTP）', JSON.stringify({ mcpServers: { jarpilot: { type: 'http', url, headers: { Authorization: 'Bearer ' + token } } } }, null, 2)],
    ['大文件直接上传（例如发布 JAR，令牌同样有效）', `curl -H "Authorization: Bearer ${token}" -F "file=@app.jar" "${base}/api/nodes/机器ID/services/服务名/jar"`],
  ];
}

function drawMCPIssued(box) {
  const sig = mcpIssued ? JSON.stringify([mcpIssued.token, mcpIssued.item && mcpIssued.item.name, !!mcpIssued.reset, mcpState && mcpState.enabled]) : '';
  if (box.dataset.sig === sig) return;
  box.dataset.sig = sig;
  if (!mcpIssued) { box.innerHTML = ''; return; }
  const blocks = mcpConfigs(mcpIssued.token).map(([title, text], i) => `<div style="margin-top:8px"><div class="lbl" style="display:flex;align-items:center;gap:6px">${esc(title)}<button type="button" data-icon="⧉" onclick="copyMCPText(document.getElementById('mcpCfg${i}').textContent)">复制</button></div><pre id="mcpCfg${i}" style="white-space:pre-wrap;overflow-wrap:anywhere;margin:4px 0 0">${esc(text)}</pre></div>`).join('');
  const heading = mcpIssued.reset
    ? `<b>令牌「${esc(mcpIssued.item.name)}」密钥已重置</b>（绑定账号 ${esc(mcpIssued.item.username)}${mcpIssued.item.read_only ? '，只读' : ''}）。原密钥及关联的临时上传凭证已立即失效。<b style="color:var(--bad)">新密钥只显示这一次</b>，关闭后无法再查看；丢失时可点列表中的“重置密钥”或撤销后重新生成。`
    : `<b>令牌「${esc(mcpIssued.item.name)}」已生成</b>（绑定账号 ${esc(mcpIssued.item.username)}${mcpIssued.item.read_only ? '，只读' : ''}）。<b style="color:var(--bad)">令牌只显示这一次</b>，关闭后无法再查看；丢失时可点列表中的“重置密钥”或撤销后重新生成。`;
  box.innerHTML = `<div class="card" style="margin-top:10px;border-color:var(--accent)">
    <div>${heading}${mcpState && !mcpState.enabled ? '<div class="d-note" style="color:var(--warn)">MCP 接入还没开启，勾选上面的“开启 MCP 接入”后令牌才能使用。</div>' : ''}</div>
    <div style="display:flex;flex-wrap:wrap;align-items:center;gap:6px;margin-top:6px"><code id="mcpToken" style="overflow-wrap:anywhere">${esc(mcpIssued.token)}</code><button type="button" data-icon="⧉" onclick="copyMCPText(document.getElementById('mcpToken').textContent)">复制令牌</button></div>
    ${blocks}
    <div class="responsive-toolbar" style="margin-top:8px"><button type="button" onclick="mcpIssued=null;renderMCP(true)">我已保存，关闭</button></div>
  </div>`;
}

async function copyMCPText(text) {
  if (await copyText(text)) toast('已复制');
  else toast('复制失败，请手动选中复制', true);
}

async function renderMCP(redraw) {
  const w = document.getElementById('mcpWrap');
  if (!w || myRole !== 'admin') { if (w) w.innerHTML = ''; return; }
  drawMCP(w);
  // 首页每次刷新都会调用；设置不常变，30 秒内不重复读取。
  if (redraw === true || (mcpState && Date.now() - mcpLoadedAt < 30000)) return;
  const request = ++mcpRequest;
  try {
    const data = await api('GET', '/api/mcp');
    if (request !== mcpRequest) return;
    mcpState = data;
    mcpError = '';
  } catch (e) {
    if (request !== mcpRequest) return;
    mcpError = e.message;
  }
  mcpLoadedAt = Date.now();
  const current = document.getElementById('mcpWrap');
  if (current) drawMCP(current);
  refreshHomeTiles();
}

function reloadMCP() { mcpLoadedAt = 0; return renderMCP(); }

async function saveMCPSettings() {
  const enabled = document.getElementById('mcpEnabled').checked, lanOnly = document.getElementById('mcpLAN').checked;
  if (enabled && !mcpState.enabled && !confirm('开启 MCP 接入后，持有令牌的 AI 助手可以按绑定账号的权限操作机器和服务，包括停止服务和执行命令。\n\n确认开启？')) {
    document.getElementById('mcpEnabled').checked = false;
    return;
  }
  if (!lanOnly && mcpState.lan_only && !confirm('关闭“仅允许局域网地址”后，任何能访问到控制端的网络都可以用令牌连接。\n\n确认关闭？')) {
    document.getElementById('mcpLAN').checked = true;
    return;
  }
  mcpBusy = true;
  renderMCP(true);
  try {
    mcpState = await api('PUT', '/api/mcp', { enabled, lan_only: lanOnly });
    mcpLoadedAt = Date.now();
    toast(enabled ? 'MCP 接入已开启' : 'MCP 接入已关闭');
  } catch (e) {
    toast('保存 MCP 设置失败：' + e.message, true);
  } finally {
    mcpBusy = false;
    renderMCP(true);
  }
}

async function createMCPToken() {
  const name = document.getElementById('mcpName').value.trim();
  const note = document.getElementById('mcpFormNote');
  if (!name) { note.textContent = '请填写令牌名称，便于以后辨认和撤销'; return; }
  mcpBusy = true;
  renderMCP(true);
  try {
    const created = await api('POST', '/api/mcp/tokens', {
      name, username: document.getElementById('mcpUser').value,
      read_only: document.getElementById('mcpScope').value === 'ro',
      expires_days: Number(document.getElementById('mcpExpire').value) || 0,
    });
    mcpIssued = created;
    document.getElementById('mcpName').value = '';
    note.textContent = '';
    mcpBusy = false;
    await reloadMCP();
  } catch (e) {
    note.textContent = e.message;
    toast('生成令牌失败：' + e.message, true);
  } finally {
    mcpBusy = false;
    renderMCP(true);
  }
}

async function resetMCPToken(id) {
  const item = mcpState && mcpState.tokens.find(t => t.id === id);
  if (!item || item.expired) return;
  if (!confirm(`重置令牌「${item.name}」（账号 ${item.username}）的密钥？\n\n重置后原密钥及关联的临时上传凭证立即失效，使用原密钥的 AI 助手将无法继续连接；新密钥只显示一次。`)) return;
  try {
    const res = await api('POST', '/api/mcp/tokens/' + encodeURIComponent(id) + '/reset');
    if (mcpRename && mcpRename.id === id) mcpRename = null;
    mcpIssued = { ...res, reset: true };
    toast('已重置令牌密钥');
    await reloadMCP();
    const box = document.getElementById('mcpIssued');
    if (box && typeof box.scrollIntoView === 'function') box.scrollIntoView({ block: 'nearest' });
  } catch (e) {
    toast('重置密钥失败：' + e.message, true);
    reloadMCP();
  }
}

async function revokeMCPToken(id) {
  const item = mcpState && mcpState.tokens.find(t => t.id === id);
  if (!item || !confirm(`撤销令牌「${item.name}」（账号 ${item.username}）？\n\n撤销后使用这个令牌的 AI 助手立即无法连接。`)) return;
  try {
    await api('DELETE', '/api/mcp/tokens/' + encodeURIComponent(id));
    if (mcpRename && mcpRename.id === id) mcpRename = null;
    if (mcpIssued && mcpIssued.item.id === id) mcpIssued = null;
    toast('已撤销令牌');
  } catch (e) {
    toast('撤销失败：' + e.message, true);
  }
  reloadMCP();
}

// ---- 调用说明：控制端内置的 mcp_guide.md，在页面上渲染；示例命令里的地址换成本控制端的地址 ----
let mcpGuideText = '', mcpGuidePath = '';

async function openMCPGuide() {
  const dialog = document.getElementById('mcpGuideDialog'), body = document.getElementById('mcpGuideBody');
  if (!dialog || !body) return;
  if (!mcpGuideText) body.innerHTML = '<div class="d-note">读取中…</div>';
  if (!dialog.open) dialog.showModal();
  try {
    if (!mcpGuideText) {
      const guide = await api('GET', '/api/mcp/guide');
      mcpGuideText = guide.markdown || '';
      mcpGuidePath = guide.path || '';
    }
    // The address comes with the guide, so it is right before the card's settings have loaded.
    const url = mcpGuidePath ? location.origin + mcpGuidePath : mcpEndpoint(), base = url.replace(/\/mcp$/, '');
    body.innerHTML = `<div class="md-doc"><div class="md-endpoint">本控制端的 MCP 地址：<code>${esc(url)}</code>。下面示例命令里的“控制端IP:7700”已换成当前地址；其他电脑上请确认这个地址能访问到。</div>${renderMCPGuide(mcpGuideText, base)}</div>`;
    body.scrollTop = 0;
  } catch (e) {
    body.innerHTML = `<div class="d-note" style="color:var(--bad)">读取调用说明失败：${esc(e.message)}</div>`;
  }
}

function closeMCPGuide() {
  const dialog = document.getElementById('mcpGuideDialog');
  if (dialog && dialog.open) dialog.close();
}

function mcpGuideTop() {
  const body = document.getElementById('mcpGuideBody');
  if (body) body.scrollTop = 0;
}

// 文内链接在弹窗里跳转；代码块的“复制”按钮复制整段。
function mcpGuideClick(event) {
  const link = event.target.closest('a[data-anchor]');
  if (link) {
    event.preventDefault();
    const target = document.getElementById('mcpg-' + link.dataset.anchor);
    if (target) target.scrollIntoView({ block: 'start' });
    return;
  }
  const copy = event.target.closest('.md-code button');
  if (copy) copyMCPText(copy.parentElement.querySelector('pre').textContent);
}

// 与 GitHub 相同的标题锚点：小写，去掉标点，空白换成连字符。
function mcpGuideSlug(text) {
  return text.replace(/`|\*\*/g, '').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').trim().toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-');
}

// 行内格式只支持说明里用到的：`代码`、**粗体**、[链接](#锚点)。
// 链接到仓库里其他文件的，页面上只显示文字。
function mcpGuideInline(text) {
  return text.split(/(`[^`]+`)/).map((part, i) => {
    if (i % 2) return `<code>${esc(part.slice(1, -1))}</code>`;
    return esc(part)
      .replace(/\*\*([^*]+)\*\*/g, '<b>$1</b>')
      .replace(/\[([^\]]+)\]\(([^)\s]+)\)/g, (_, label, href) => {
        if (href.startsWith('#')) return `<a href="${href}" data-anchor="${href.slice(1)}">${label}</a>`;
        if (/^https?:\/\//.test(href)) return `<a href="${href}" target="_blank" rel="noopener">${label}</a>`;
        return label;
      });
  }).join('');
}

function mcpGuideCells(row) {
  return row.trim().replace(/^\|/, '').replace(/\|$/, '').replace(/\\\|/g, '\u0000').split('|')
    .map(cell => cell.replace(/\u0000/g, '|').trim());
}

function mcpGuideTable(rows) {
  const head = mcpGuideCells(rows[0]);
  let body = rows.slice(1), align = [];
  if (body.length && /^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(body[0])) {
    align = mcpGuideCells(body[0]).map(c => (c.startsWith(':') && c.endsWith(':') ? 'center' : c.endsWith(':') ? 'right' : ''));
    body = body.slice(1);
  }
  const cell = (tag, text, i) => `<${tag}${align[i] ? ` style="text-align:${align[i]}"` : ''}>${mcpGuideInline(text)}</${tag}>`;
  return `<div class="table-scroll"><table><thead><tr>${head.map((c, i) => cell('th', c, i)).join('')}</tr></thead><tbody>${
    body.map(r => `<tr>${mcpGuideCells(r).map((c, i) => cell('td', c, i)).join('')}</tr>`).join('')}</tbody></table></div>`;
}

function renderMCPGuide(md, base) {
  const lines = String(md).replace(/\r\n/g, '\n').split('\n');
  const out = [];
  const isBlockStart = line => /^```|^#{1,4}\s|^\|/.test(line) || /^-{3,}\s*$/.test(line) || /^\s*[-*]\s+/.test(line) || /^\d+\.\s+/.test(line);
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (/^```/.test(line)) {
      const code = [];
      for (i++; i < lines.length && !/^```/.test(lines[i]); i++) code.push(lines[i]);
      i++;
      const text = code.join('\n').split('http://控制端IP:7700').join(base);
      out.push(`<div class="md-code"><button type="button" data-icon="⧉">复制</button><pre><code>${esc(text)}</code></pre></div>`);
      continue;
    }
    const heading = line.match(/^(#{1,4})\s+(.*)$/);
    if (heading) {
      const level = heading[1].length;
      out.push(`<h${level} id="mcpg-${esc(mcpGuideSlug(heading[2]))}">${mcpGuideInline(heading[2])}</h${level}>`);
      i++;
      continue;
    }
    if (/^-{3,}\s*$/.test(line)) { out.push('<hr>'); i++; continue; }
    if (/^\|/.test(line)) {
      const rows = [];
      while (i < lines.length && /^\|/.test(lines[i])) rows.push(lines[i++]);
      out.push(mcpGuideTable(rows));
      continue;
    }
    const bullet = /^\s*[-*]\s+/, number = /^\d+\.\s+/;
    if (bullet.test(line) || number.test(line)) {
      const marker = bullet.test(line) ? bullet : number, tag = marker === bullet ? 'ul' : 'ol';
      const items = [];
      while (i < lines.length) {
        if (marker.test(lines[i])) items.push(lines[i].replace(marker, ''));
        else if (/^\s{2,}\S/.test(lines[i]) && items.length) items[items.length - 1] += ' ' + lines[i].trim();
        else break;
        i++;
      }
      out.push(`<${tag}>${items.map(item => `<li>${mcpGuideInline(item)}</li>`).join('')}</${tag}>`);
      continue;
    }
    if (!line.trim()) { i++; continue; }
    const para = [];
    while (i < lines.length && lines[i].trim() && !isBlockStart(lines[i])) para.push(lines[i++].trim());
    out.push(`<p>${mcpGuideInline(para.join(''))}</p>`);
  }
  return out.join('\n');
}
