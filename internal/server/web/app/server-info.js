// ---- 主页控制端信息（同款统计块，采集频率可调默认 3 秒）----
let svTimer = null, svBusy = false, svVersion = '';
let svUpgradeInfo = null, svPlatform = '', svUpgradeRoleReady = false;
let svUpgrade = { busy: false, starting: false, phase: 'idle', message: '', id: '', deadline: 0, run: 0 };

function renderServerUpgrade() {
  const wrap = document.getElementById('svUpgradeWrap'), slot = document.getElementById('serverUpgradeButtonSlot');
  if (!wrap || !slot) return;
  const input = document.getElementById('serverUpFile');
  if (!svUpgradeRoleReady || myRole !== 'admin') { wrap.innerHTML = ''; slot.hidden = true; input.disabled = true; return; }
  slot.hidden = false;
  const available = svUpgradeInfo && svUpgradeInfo.supported;
  const busy = svUpgrade.busy || svUpgrade.starting || (svUpgradeInfo && svUpgradeInfo.busy);
  const running = activeOperationCount();
  const reason = !svUpgradeInfo ? '正在检查升级支持…' : (!available ? (svUpgradeInfo.reason || '当前运行环境不支持线上升级') :
    running ? `当前有 ${running} 项操作进行中，请先在下方“操作任务”查看` : '选择对应 ' + (svPlatform || '当前平台') + ' 的 jarpilot-server 二进制文件');
  const bad = ['failed', 'rolled_back', 'unknown'].includes(svUpgrade.phase);
  input.disabled = !available || busy || !!running;
  document.getElementById('serverUpgradeBtn').setAttribute('aria-disabled', String(input.disabled));
  document.getElementById('serverUpgradeBtnText').textContent = busy ? '控制端升级中…' : '升级控制端';
  document.getElementById('serverUpgradeReason').textContent = reason;
  wrap.innerHTML = `<div id="serverUpgradeStatus" role="status" aria-live="polite" style="margin-top:6px;white-space:pre-wrap;word-break:break-word;color:${bad ? 'var(--bad)' : 'var(--muted)'}">${esc(svUpgrade.message || (busy ? '控制端正在处理升级，请等待结果。' : ''))}</div>`;
}

function saveServerUpgradeWatch() {
  try {
    if (svUpgrade.busy && svUpgrade.id) sessionStorage.setItem('jp_server_upgrade', JSON.stringify({ id: svUpgrade.id, deadline: svUpgrade.deadline }));
    else sessionStorage.removeItem('jp_server_upgrade');
  } catch (e) {}
}

function restoreServerUpgradeWatch() {
  if (!svUpgradeRoleReady || myRole !== 'admin' || svUpgrade.busy) return;
  try {
    const saved = JSON.parse(sessionStorage.getItem('jp_server_upgrade') || 'null');
    if (saved && typeof saved.id === 'string' && saved.id && saved.deadline > Date.now()) {
      startServerUpgradeWatch(saved.id, saved.deadline);
    } else sessionStorage.removeItem('jp_server_upgrade');
  } catch (e) {}
}

function serverUpgradeUpload(file) {
  if (file.size > 0) return (async () => {
    const body = new FormData(); body.append('file', file);
    let data;
    try {
      data = await stagedUploadWithProgress('/api/server/upgrade', body, '升级控制端', (bytes, total, paused) => {
        const pct = Math.min(99, Math.floor(bytes / total * 100));
        svUpgrade.message = paused ? `上传已暂停（${pct}%）` : `分片上传控制端文件：${pct}%`;
        renderServerUpgrade();
      });
    } finally { progHide(); }
    if (data && data.result === 'updating' && data.upgrade_id) return data;
    throw new Error('控制端升级响应无效');
  })();
  if (/^https?:$/.test(location.protocol)) return (async () => {
    const body = new FormData(); body.append('file', file);
    const response = await JarPilotCrypto.request('POST', '/api/server/upgrade', {base:appBasePath,body,headers:{'X-JarPilot-CSRF':csrfToken},onUploadProgress:bytes => {
      svUpgrade.message = bytes >= file.size ? '文件已上传，控制端正在校验并准备升级…' : '正在上传控制端文件：' + Math.min(99, Math.floor(bytes / Math.max(1,file.size) * 100)) + '%';
      renderServerUpgrade();
    }});
    const text = await response.text();
    let data; try { data = JSON.parse(text); } catch (_) {}
    if (response.status === 202 && data && data.result === 'updating' && data.upgrade_id) return data;
    throw new Error((data && data.error) || '控制端升级响应无效：HTTP ' + response.status);
  })();
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', appURL('/api/server/upgrade'));
    if (csrfToken) xhr.setRequestHeader('X-JarPilot-CSRF', csrfToken);
    xhr.timeout = 12 * 60 * 60 * 1000;
    xhr.upload.onprogress = e => {
      if (!e.lengthComputable) return;
      const pct = Math.round(e.loaded / e.total * 100);
      svUpgrade.message = pct >= 100 ? '文件已上传，控制端正在校验并准备升级…' : '正在上传控制端文件：' + pct + '%';
      renderServerUpgrade();
    };
    xhr.onload = () => {
      let data;
      try { data = JSON.parse(xhr.responseText); } catch (e) {}
      if (xhr.status === 202 && data && data.result === 'updating' && data.upgrade_id) resolve(data);
      else reject(new Error((data && data.error) || (xhr.status === 202 ? '控制端返回了无效的升级任务' : 'HTTP ' + xhr.status)));
    };
    xhr.onerror = () => reject(new Error('上传连接中断，尚未确认控制端是否受理；请刷新确认升级状态'));
    xhr.ontimeout = () => reject(new Error('上传超时，尚未确认控制端是否受理；请刷新确认升级状态'));
    xhr.onabort = () => reject(new Error('上传已取消'));
    const body = new FormData();
    body.append('file', file);
    xhr.send(body);
  });
}

async function uploadServerUpgrade(file) {
  if (!file || !svUpgradeRoleReady || myRole !== 'admin' || !svUpgradeInfo || !svUpgradeInfo.supported || svUpgradeInfo.busy || svUpgrade.busy || svUpgrade.starting) return;
  svUpgrade.starting = true;
  renderServerUpgrade();
  try {
    operationState = await api('GET', '/api/operations');
    renderOperationTasks();
    if (activeOperationCount()) { toast('仍有操作任务在执行，请等待完成后升级控制端', true); return; }
    if (!confirm('升级控制端？\n\n目标平台：' + (svPlatform || '未知') + '，当前版本：' + (svVersion || '未知') +
      '\n请确认选择对应平台的 jarpilot-server 二进制文件：\n' + file.name + '（' + fmtSize(file.size) + '）\n\n' +
      '控制端将重启，管理页面和连接会短暂中断。Agent 及其业务服务不会因此重启。')) return;
    svUpgrade.busy = true;
    svUpgrade.phase = 'uploading';
    svUpgrade.message = '正在上传控制端文件…';
  } catch (e) { toast('无法确认当前操作任务：' + e.message, true); return; }
  finally { svUpgrade.starting = false; renderServerUpgrade(); }
  try {
    const data = await serverUpgradeUpload(file);
    svUpgrade.message = '升级已受理，新版本 ' + (data.new_version || '待确认') + '；正在准备重启，尚未确认升级成功。';
    startServerUpgradeWatch(data.upgrade_id);
  } catch (e) {
    finishServerUpgrade('failed', '升级请求失败：' + e.message);
  }
}

function finishServerUpgrade(phase, message) {
  svUpgrade.busy = false;
  svUpgrade.phase = phase;
  svUpgrade.message = message;
  if (svUpgradeInfo && phase !== 'unknown') svUpgradeInfo.busy = false;
  saveServerUpgradeWatch();
  renderServerUpgrade();
}

function reloadServerUI() { location.reload(); }

async function serverUpgradeStatus(timeout) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  try {
    const response = /^https?:$/.test(location.protocol)
      ? await JarPilotCrypto.request('GET', '/api/server/upgrade/status', {base:appBasePath,signal:controller.signal})
      : await fetch(appURL('/api/server/upgrade/status'), { signal: controller.signal, cache: 'no-store' });
    const text = await response.text();
    let data;
    try { data = JSON.parse(text); } catch (e) {}
    if (!response.ok) throw new Error((data && data.error) || 'HTTP ' + response.status);
    if (!data || typeof data.state !== 'string') throw new Error('升级状态响应无效');
    return data;
  } finally { clearTimeout(timer); }
}

function startServerUpgradeWatch(id, deadline) {
  svUpgrade.busy = true;
  svUpgrade.id = id;
  svUpgrade.phase = 'preparing';
  svUpgrade.deadline = deadline || Date.now() + 2 * 60 * 1000;
  if (!svUpgrade.message) svUpgrade.message = '正在等待控制端升级结果…';
  const run = ++svUpgrade.run;
  saveServerUpgradeWatch();
  renderServerUpgrade();
  watchServerUpgrade(run);
}

async function watchServerUpgrade(run) {
  while (run === svUpgrade.run && Date.now() < svUpgrade.deadline) {
    try {
      const result = await serverUpgradeStatus(Math.min(5000, svUpgrade.deadline - Date.now()));
      if (run !== svUpgrade.run) return;
      if (svUpgrade.id && result.id !== svUpgrade.id) {
        svUpgrade.message = '控制端已连接，正在等待本次升级任务的状态…';
      } else if (result.state === 'succeeded') {
        finishServerUpgrade('succeeded', '控制端升级成功，当前版本 ' + (result.new_version || '已更新') + '，正在加载新版页面…');
        setTimeout(reloadServerUI, 800);
        return;
      } else if (result.state === 'rolled_back') {
        finishServerUpgrade('rolled_back', '控制端升级未成功，已回滚到 ' + (result.previous_version || '原版本') + '。' + (result.message ? '\n' + result.message : ''));
        return;
      } else if (result.state === 'failed') {
        finishServerUpgrade('failed', '控制端升级失败：' + (result.message || '请查看控制端日志'));
        return;
      } else {
        if (!svUpgrade.id && result.id) { svUpgrade.id = result.id; saveServerUpgradeWatch(); }
        svUpgrade.phase = ['restarting', 'rolling_back'].includes(result.state) ? result.state : 'preparing';
        const progress = { preparing: '控制端正在准备升级…', restarting: '控制端正在重启，等待恢复连接…', rolling_back: '正在回滚并恢复旧版本…' };
        svUpgrade.message = progress[svUpgrade.phase] + (result.message ? '\n' + result.message : '');
      }
    } catch (e) {
      if (run !== svUpgrade.run) return;
      svUpgrade.message = '暂时无法连接控制端，正在等待恢复…\n' + (e.name === 'AbortError' ? '状态查询超时，将继续重试。' : e.message);
    }
    renderServerUpgrade();
    const remaining = svUpgrade.deadline - Date.now();
    if (remaining > 0) await new Promise(resolve => setTimeout(resolve, Math.min(2000, remaining)));
  }
  if (run === svUpgrade.run) finishServerUpgrade('unknown', '等待控制端恢复超时（2 分钟），尚未确认升级结果。请稍后刷新页面检查状态，或查看控制端日志。');
}

function svMs() {
  try {
    const v = localStorage.getItem('jp_sv_ms');
    return v === null ? 3000 : (parseInt(v, 10) || 0);
  } catch (e) { return 3000; }
}

function applySvTimer() {
  if (svTimer) { clearInterval(svTimer); svTimer = null; }
  const ms = svMs();
  if (ms > 0) {
    svTimer = setInterval(() => {
      if (selId === null && document.getElementById('svData') && !selectingIn(document.getElementById('svData'), document.getElementById('svMeta'))) loadServerInfo(true);
    }, ms);
  }
}

function svChanged() {
  const ms = parseInt(document.getElementById('svSel').value, 10);
  try { localStorage.setItem('jp_sv_ms', ms); } catch (e) {}
  applySvTimer();
  if (ms > 0) loadServerInfo();
}

function initSvHome() {
  const sel = document.getElementById('svSel');
  if (!sel) return;
  const ms = svMs();
  if ([...sel.options].some(o => parseInt(o.value, 10) === ms)) sel.value = String(ms);
  applySvTimer();
  loadServerInfo();
}

const serverMetricsKey = '@server'; // 节点 ID 是十六进制，不会与它重名

function serverMetaFacts(d) {
  const s = d.sysinfo || {}, facts = [];
  // 证书文件夹里的文件没能用上时控制端仍按 HTTP 运行，原因写在这里。
  if (d.tls_error) facts.push(`<span class="err-text" title="改好后重启控制端">HTTPS 未启用：${esc(d.tls_error)}</span>`);
  if (d.process_mem > 0) facts.push(`<span title="控制端进程占用的内存">进程内存 ${fmtGB(d.process_mem)}</span>`);
  if (s.disk_total > 0) {
    const free = Math.max(0, s.disk_total - (s.disk_used || 0)), percent = free / s.disk_total * 100;
    facts.push(`<span class="${percent < 10 ? 'err-text' : percent < 20 ? 'warn-text' : ''}" title="${esc('数据目录 ' + (d.data_dir || ''))}">数据目录剩余 ${fmtGB(free)}（${percent.toFixed(0)}%）</span>`);
  }
  if (Number.isFinite(d.online_users)) facts.push(`<span title="最近 2 分钟有请求的账号；会话 ${Number(d.online_sessions) || 0} 个">在线账号 ${d.online_users} 个</span>`);
  if (d.tls_expires_at) {
    const days = Math.floor((new Date(d.tls_expires_at) - Date.now()) / 86400000);
    if (Number.isFinite(days)) facts.push(`<span class="${days < 7 ? 'err-text' : days < 30 ? 'warn-text' : ''}" title="${esc('控制端正在使用的 TLS 证书' + (d.tls_cert_file ? ' ' + d.tls_cert_file : '') + '，到期时间 ' + fmtDateTime(d.tls_expires_at))}">TLS 证书${days < 0 ? '已过期' : '剩余 ' + days + ' 天'}</span>`);
  }
  return facts.map(fact => ' · ' + fact).join('');
}

// 只统计当前账号能看到的机器；点开是全部机器的基本信息。
function machineLinkTile() {
  const online = nodes.filter(node => node.online), measured = online.filter(node => node.latency_probe && !node.latency_error && Number.isFinite(node.latency_ms));
  const slowest = measured.slice().sort((a, b) => b.latency_ms - a.latency_ms)[0], timeouts = online.filter(node => node.latency_probe && node.latency_error).length;
  const average = measured.length ? measured.reduce((sum, node) => sum + node.latency_ms, 0) / measured.length : 0;
  const offline = nodes.length - online.length, mismatched = online.filter(node => nodeExpectedVersion(node) && node.version !== nodeExpectedVersion(node)).length;
  const lines = [
    measured.length ? `<span>平均延迟 ${average < 10 ? average.toFixed(1) : average.toFixed(0)} ms${timeouts ? ` · <span class="err-text">${timeouts} 台超时</span>` : ''}</span>` : timeouts ? `<span class="err-text">${timeouts} 台测延迟超时</span>` : '',
    slowest && measured.length > 1 ? `<span class="sit-slowest" title="${esc('延迟最高的机器：' + (slowest.label || slowest.name))}">最慢 <button type="button" class="sit-link" onclick="event.stopPropagation();selNode(${jsArg(slowest.id)})">${esc(slowest.label || slowest.name)}</button> ${slowest.latency_ms} ms</span>` : '',
    mismatched ? `<span class="warn-text" title="Agent 与控制端版本不同，可在下方批量升级">${mismatched} 台版本不一致</span>` : online.length && svVersion ? '<span>版本全部一致</span>' : ''
  ].filter(Boolean);
  return openTile('svMachinesTile', '机器连接', `<span class="cpu-summary"><b>${online.length} / ${nodes.length}</b><span class="lbl">在线${offline ? ` · <span class="err-text">${offline} 离线</span>` : ''}</span></span><span class="sit-lines">${lines.join('')}</span>`, 'openMachinesDrawer()', '查看所有节点机器的基本信息');
}

async function loadServerInfo(periodic = false) {
  const box = document.getElementById('svData');
  if (!box || svBusy) return;
  svBusy = true;
  try {
    const d = await api('GET', '/api/server/info');
    if (periodic && selectingIn(box, document.getElementById('svMeta'))) return; // selected while the reading was on its way
    const versionChanged = svVersion !== (d.version || '');
    svVersion = d.version || '';
    if (versionChanged) renderBatchUp();
    const s = d.sysinfo || {};
    svPlatform = s.os && s.arch ? s.os + '/' + s.arch : '';
    svUpgradeInfo = d.upgrade || { supported: false, reason: '当前控制端版本未提供线上升级能力', busy: false };
    if (!transferLimitBusy) setTransferLimitState(d.transfer_limit || { upload_bytes_per_second: 0, send_bytes_per_second: 0 });
    renderServerUpgrade();
    if (svUpgradeRoleReady && myRole === 'admin' && svUpgradeInfo.busy && !svUpgrade.busy && svUpgrade.phase === 'idle') startServerUpgradeWatch('');
    rememberMachineMetrics(serverMetricsKey, s);
    box.removeAttribute('aria-busy');
    const focusedTile = box.contains(document.activeElement) ? document.activeElement.closest('.sit-open') : null, inside = focusedTile && focusedTile !== document.activeElement;
    box.innerHTML =
      cpuTile(s) +
      siTile('内存', memoryMiniView(s), null) +
      siTile('物理磁盘', fullestMountLine(s) + physicalDisksInline(s), null) +
      machineIOTiles(s, serverMetricsKey) + machineLinkTile() +
      siTile('系统信息', systemInfoTile(s), null) + homeTilesHtml();
    if (focusedTile) { const tile = document.getElementById(focusedTile.id); (inside && tile?.querySelector('button') || tile)?.focus({ preventScroll: true }); }
    const meta = document.getElementById('svMeta');
    if (meta) {
      meta.innerHTML = `<div class="d-note" style="margin:2px 0 0 2px">
        主机名 ${esc(s.hostname)} · ${esc(s.os)}/${esc(s.arch)}
        · 服务端 v${esc(d.version)} · 监听 ${esc(d.listen_addr)}
        · 启动于 ${esc(d.started_at)}${serverMetaFacts(d)}</div>`;
    }
  } catch (e) {
    box.removeAttribute('aria-busy');
    box.innerHTML = '<span class="lbl">读取失败: ' + esc(e.message) + '</span>';
    const meta = document.getElementById('svMeta');
    if (meta && meta.querySelector('.sv-meta-skeleton')) meta.innerHTML = '';
  } finally { svBusy = false; }
}
