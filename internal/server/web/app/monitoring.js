// ---- 告警事件、资源历史曲线、发布记录、控制端备份 ----

// ---- 告警事件 ----
let eventState = { events: [], pending: 0, loaded: false, error: '' };
let eventsShowAcked = false;
const eventLevelText = { critical: '严重', warning: '警告', info: '恢复' };
const eventLevelTag = { critical: 'failed', warning: 'backoff', info: 'running' };

function fmtDateTime(value) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? '' : date.toLocaleString('zh-CN', { hour12: false });
}

function canAckEvents() { return svUpgradeRoleReady && myRole !== 'viewer' && roleActionAllowed('service.control'); }

async function loadEvents() {
  if (!svUpgradeRoleReady || !roleMenuAllowed('monitoring')) return;
  try {
    const data = await api('GET', '/api/events?n=300');
    eventState = { events: Array.isArray(data?.events) ? data.events : [], pending: Number(data?.pending) || 0, loaded: true, error: '' };
  } catch (e) { eventState.error = e.message; }
  renderEvents();
  renderAlertBadge();
}

function renderAlertBadge() {
  const badge = document.getElementById('alertBadge');
  if (!badge) return;
  badge.hidden = !eventState.pending;
  badge.textContent = `告警 ${eventState.pending}`;
  badge.title = `${eventState.pending} 条告警待确认，点击查看`;
}

function showEvents() {
  goHome();
  setTimeout(() => document.getElementById('eventsCard')?.scrollIntoView({ behavior: 'smooth', block: 'start' }), 50);
}

function eventsCardHtml() {
  return `<div class="card home-section-card" id="eventsCard" data-role-menu="monitoring">
    <h2>告警事件 <span id="eventsCount" class="card-count"></span>
      <button data-icon="↻" type="button" onclick="loadEvents()">刷新</button>
      <button data-icon="✓" type="button" id="eventsAckAll" data-role-action="service.control" onclick="ackEvents([], true)">全部确认</button>
      <label class="card-option"><input type="checkbox" ${eventsShowAcked ? 'checked' : ''} onchange="eventsShowAcked=this.checked;renderEvents()"> 显示已确认与恢复记录</label>
    </h2>
    <div id="eventsWrap" class="d-note">正在读取告警…</div>
  </div>`;
}

function renderEvents() {
  const wrap = document.getElementById('eventsWrap');
  if (!wrap) return;
  const count = document.getElementById('eventsCount');
  if (count) count.textContent = eventState.loaded ? (eventState.pending ? `${eventState.pending} 条待确认` : '无待确认告警') : '';
  const ackAll = document.getElementById('eventsAckAll');
  if (ackAll) ackAll.disabled = !eventState.pending || !canAckEvents();
  if (eventState.error && !eventState.loaded) { wrap.innerHTML = `<span class="err-text">读取告警失败：${esc(eventState.error)}</span>`; return; }
  const shown = eventState.events.filter(e => eventsShowAcked || (!e.acked_at && e.level !== 'info')).slice(0, 100);
  if (!shown.length) {
    wrap.innerHTML = eventState.loaded ? '<span class="d-note">暂无待处理告警。服务异常退出、多次重启失败、健康检查失败、机器离线超过 30 秒或磁盘使用率超过 90% 时会记录在这里。</span>' : '正在读取告警…';
    return;
  }
  wrap.innerHTML = `<div class="event-list">${shown.map(e => `<div class="event-row${e.acked_at ? ' acked' : ''}">
      <span class="tag ${eventLevelTag[e.level] || 'stopped'}">${eventLevelText[e.level] || esc(e.level)}</span>
      <span class="event-time">${esc(fmtDateTime(e.time))}</span>
      <span class="event-message">${e.node_name ? `<b>${esc(e.node_name)}</b> ` : ''}${esc(e.message)}</span>
      <span class="event-actions">${e.acked_at ? `<span class="d-note">${esc(e.acked_by || '')} 已确认</span>`
        : e.level !== 'info' && canAckEvents() ? `<button type="button" data-role-action="service.control" onclick="ackEvents([${jsArg(e.id)}], false)">确认</button>` : ''}
        ${e.node && nodes.some(n => n.id === e.node) ? `<button type="button" onclick="selNode(${jsArg(e.node)})">查看机器</button>` : ''}</span>
    </div>`).join('')}</div>`;
}

async function ackEvents(ids, all) {
  if (!canAckEvents()) return;
  try {
    await api('POST', '/api/events/ack', all ? { all: true } : { ids });
    await loadEvents();
  } catch (e) { toast('确认告警失败：' + e.message, true); }
}

setInterval(loadEvents, 15000);

// ---- 资源历史曲线 ----
let historyRange = (() => { try { return localStorage.getItem('jp_hist_range') || '24h'; } catch (_) { return '24h'; } })();
let historyOpen = (() => { try { return localStorage.getItem('jp_hist_open') === '1'; } catch (_) { return false; } })();
let historyTicket = 0;
let historyCharts = [];
const historyRanges = [['1h', '1 小时'], ['6h', '6 小时'], ['24h', '24 小时'], ['7d', '7 天']];
const historyRangeSeconds = { '1h': 3600, '6h': 21600, '24h': 86400, '7d': 604800 };

function historyBoxHtml() {
  return `<details id="historyBox" class="history-box" data-role-menu="monitoring" ${historyOpen ? 'open' : ''} ontoggle="historyToggled(this.open)">
    <summary>资源历史曲线</summary>
    <div class="history-toolbar"><span class="lbl">时间范围</span>
      ${historyRanges.map(([id, label]) => `<button type="button" class="history-range${id === historyRange ? ' active' : ''}" data-range="${id}" onclick="setHistoryRange(${jsArg(id)})">${label}</button>`).join('')}
      <button type="button" data-icon="↻" onclick="loadHistory()">刷新</button>
      <span class="d-note">控制端每分钟采样一次，保留 7 天；控制端或机器离线期间没有数据。</span>
    </div>
    <div id="historyWrap" class="d-note">展开后读取…</div>
  </details>`;
}

function historyToggled(open) {
  historyOpen = open;
  try { localStorage.setItem('jp_hist_open', open ? '1' : '0'); } catch (_) {}
  if (open) loadHistory();
}

function setHistoryRange(range) {
  historyRange = range;
  try { localStorage.setItem('jp_hist_range', range); } catch (_) {}
  document.querySelectorAll('#historyBox .history-range').forEach(button => button.classList.toggle('active', button.dataset.range === range));
  loadHistory();
}

async function loadHistory() {
  const wrap = document.getElementById('historyWrap');
  if (!wrap || !selId || !historyOpen) return;
  const node = selId, ticket = ++historyTicket;
  wrap.textContent = '读取中…';
  try {
    const data = await api('GET', `/api/nodes/${encodeURIComponent(node)}/metrics?range=${encodeURIComponent(historyRange)}`);
    if (ticket !== historyTicket || node !== selId) return;
    renderHistory(Array.isArray(data?.points) ? data.points : [], Number(data?.step) || 60);
  } catch (e) {
    if (ticket === historyTicket) wrap.innerHTML = `<span class="err-text">读取历史数据失败：${esc(e.message)}</span>`;
  }
}

function fmtMB(bytes) { return bytes >= 1024 * 1024 * 1024 ? (bytes / 1073741824).toFixed(2) + ' GB' : Math.round(bytes / 1048576) + ' MB'; }

function renderHistory(points, step) {
  const wrap = document.getElementById('historyWrap');
  if (!wrap) return;
  historyCharts = [];
  if (!points.length) { wrap.innerHTML = '<span class="d-note">该时间范围内还没有采样数据。控制端升级到本版本后开始记录，约 1 分钟后出现第一个点。</span>'; return; }
  // Draw in real pixels (viewBox = rendered size) so axis text stays legible,
  // matching the grid's minmax(300px, 1fr) column layout.
  const gap = 12, available = Math.max(280, wrap.clientWidth || 900);
  const columns = Math.max(1, Math.floor((available + gap) / (300 + gap)));
  const width = Math.max(260, Math.floor((available - gap * (columns - 1)) / columns) - 18);
  const t1 = Math.floor(Date.now() / 1000), t0 = t1 - (historyRangeSeconds[historyRange] || 86400);
  const pct = v => (v < 0 ? '未知' : v.toFixed(1) + '%');
  const machine = [
    { title: 'CPU 使用率', key: 'cpu', max: 100, fmt: pct },
    { title: '内存使用率', key: 'mem', max: 100, fmt: pct },
    { title: '磁盘使用率（Agent 数据目录所在分区）', key: 'disk', max: 100, fmt: pct },
  ];
  let html = '<div class="history-grid">';
  for (const chart of machine) {
    html += historyChartHtml(chart.title, points, step, [{ name: chart.title, slot: 1, value: p => (p[chart.key] < 0 ? null : p[chart.key]) }], chart.max, chart.fmt, width, t0, t1);
  }
  const peaks = new Map();
  points.forEach(p => Object.entries(p.svc || {}).forEach(([name, s]) => peaks.set(name, Math.max(peaks.get(name) || 0, s.mem || 0))));
  const top = [...peaks.entries()].filter(([, peak]) => peak > 0).sort((a, b) => b[1] - a[1]).slice(0, 4).map(([name]) => name);
  if (top.length) {
    const max = Math.max(...top.map(name => peaks.get(name)));
    html += historyChartHtml(`服务内存（峰值最高的 ${top.length} 个${peaks.size > top.length ? `，共 ${peaks.size} 个` : ''}）`, points, step,
      top.map((name, i) => ({ name, slot: i + 1, value: p => (p.svc && p.svc[name] ? p.svc[name].mem : null) })), niceCeil(max), fmtMB, width, t0, t1);
  }
  html += '</div>';
  const rows = points.slice().reverse().slice(0, 360).map(p => `<tr><td>${esc(fmtDateTime(p.t * 1000))}</td><td>${pct(p.cpu)}</td><td>${pct(p.mem)}</td><td>${pct(p.disk)}</td>${top.map(name => `<td>${p.svc && p.svc[name] ? fmtMB(p.svc[name].mem) : '-'}</td>`).join('')}</tr>`).join('');
  html += `<details class="history-table"><summary>查看数据表（${points.length} 个点，每点约 ${Math.round(step / 60)} 分钟）</summary>
    <div class="table-scroll"><table><thead><tr><th>时间</th><th>CPU</th><th>内存</th><th>磁盘</th>${top.map(name => `<th>${esc(name)} 内存</th>`).join('')}</tr></thead><tbody>${rows}</tbody></table></div></details>`;
  wrap.innerHTML = html;
}

function niceCeil(value) {
  if (!(value > 0)) return 1;
  const magnitude = Math.pow(10, Math.floor(Math.log10(value)));
  for (const factor of [1, 2, 2.5, 5, 10]) if (factor * magnitude >= value) return factor * magnitude;
  return 10 * magnitude;
}

const HH = 160, HL = 48, HT = 12, HB = 24;

// One-axis line chart over the selected time range [t0, t1]. Gaps longer than
// 2.5 sampling steps break the line so outages are not drawn as flat
// interpolation; isolated samples are drawn as dots.
function historyChartHtml(title, points, step, series, max, fmt, HW, t0, t1) {
  const index = historyCharts.length;
  const HR = series.length > 1 ? 86 : 16;
  const x = t => HL + (t - t0) / (t1 - t0) * (HW - HL - HR);
  const y = v => HT + (1 - Math.min(v, max) / max) * (HH - HT - HB);
  historyCharts.push({ points, series, fmt, x, t0, t1, HW, HR });
  const grid = [0, 0.5, 1].map(f => `<line class="hgrid" x1="${HL}" x2="${HW - HR}" y1="${y(max * f)}" y2="${y(max * f)}"/><text class="haxis" x="${HL - 6}" y="${y(max * f) + 4}" text-anchor="end">${esc(fmt(max * f))}</text>`).join('');
  const times = [t0, (t0 + t1) / 2, t1].map((t, i) => `<text class="haxis" x="${x(t)}" y="${HH - 6}" text-anchor="${['start', 'middle', 'end'][i]}">${esc(new Date(t * 1000).toLocaleString('zh-CN', { hour12: false, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' }))}</text>`).join('');
  const lines = series.map(s => {
    let d = '', prev = null, last = null, run = [];
    const dots = [];
    const endRun = () => { if (run.length === 1) dots.push(run[0]); run = []; };
    for (const p of points) {
      const v = s.value(p);
      if (v == null) { prev = null; endRun(); continue; }
      const joined = prev && p.t - prev.t <= step * 2.5;
      if (!joined) endRun();
      d += `${joined ? 'L' : 'M'}${x(p.t).toFixed(1)},${y(v).toFixed(1)}`;
      run.push({ p, v });
      prev = p; last = { p, v };
    }
    endRun();
    const label = series.length > 1 && last ? `<text class="hlabel" x="${x(last.p.t) + 6}" y="${y(last.v) + 4}">${esc(s.name.length > 12 ? s.name.slice(0, 11) + '…' : s.name)}</text>` : '';
    return `<path class="hline s${s.slot}" d="${d}"/>${dots.map(dot => `<circle class="hdot s${s.slot}" cx="${x(dot.p.t).toFixed(1)}" cy="${y(dot.v).toFixed(1)}" r="4"/>`).join('')}${label}`;
  }).join('');
  const legend = series.length > 1 ? `<div class="hlegend">${series.map(s => `<span><i class="hswatch s${s.slot}"></i>${esc(s.name)}</span>`).join('')}</div>` : '';
  return `<div class="hchart" data-chart="${index}"><div class="htitle">${esc(title)}</div>${legend}
    <svg viewBox="0 0 ${HW} ${HH}" role="img" aria-label="${esc(title)}" onmousemove="historyHover(event, ${index})" onmouseleave="historyHover(null, ${index})">
      ${grid}${times}${lines}
      <line class="hcross" id="hcross${index}" x1="0" x2="0" y1="${HT}" y2="${HH - HB}" visibility="hidden"/>
      <rect x="${HL}" y="${HT}" width="${HW - HL - HR}" height="${HH - HT - HB}" fill="transparent"/>
    </svg><div class="htip" id="htip${index}" hidden></div></div>`;
}

function historyHover(event, index) {
  const chart = historyCharts[index], tip = document.getElementById('htip' + index), cross = document.getElementById('hcross' + index);
  if (!chart || !tip || !cross) return;
  if (!event) { tip.hidden = true; cross.setAttribute('visibility', 'hidden'); return; }
  const svg = event.currentTarget, rect = svg.getBoundingClientRect();
  const vx = (event.clientX - rect.left) / rect.width * chart.HW;
  const t = chart.t0 + (vx - HL) / (chart.HW - HL - chart.HR) * (chart.t1 - chart.t0);
  let nearest = chart.points[0];
  for (const p of chart.points) if (Math.abs(p.t - t) < Math.abs(nearest.t - t)) nearest = p;
  const px = chart.x(nearest.t);
  cross.setAttribute('x1', px); cross.setAttribute('x2', px); cross.setAttribute('visibility', 'visible');
  tip.innerHTML = `<b>${esc(fmtDateTime(nearest.t * 1000))}</b>` + chart.series.map(s => {
    const v = s.value(nearest);
    return `<div>${chart.series.length > 1 ? `<i class="hswatch s${s.slot}"></i>` : ''}${esc(s.name)}：${v == null ? '无数据' : esc(chart.fmt(v))}</div>`;
  }).join('');
  tip.hidden = false;
  const left = px / chart.HW * rect.width;
  tip.style.left = Math.min(Math.max(left + 12, 0), rect.width - tip.offsetWidth) + 'px';
}

// ---- 发布记录与整批回退 ----
let releaseService = '';
let releaseItems = [];
let releaseBusy = false;

function canRollbackReleases() { return svUpgradeRoleReady && myRole !== 'viewer' && roleActionAllowed('service.backup'); }

async function openReleases(service = '') {
  releaseService = service || '';
  document.getElementById('releaseTitle').textContent = releaseService ? `发布记录 - ${releaseService}` : '发布记录';
  openDrawer('releaseDrawer');
  await loadReleases();
}

async function loadReleases() {
  const body = document.getElementById('releaseBody');
  body.innerHTML = '<div class="empty">加载中…</div>';
  try {
    const data = await api('GET', '/api/releases?n=100' + (releaseService ? '&service=' + encodeURIComponent(releaseService) : ''));
    releaseItems = Array.isArray(data?.releases) ? data.releases : [];
    renderReleases();
  } catch (e) { body.innerHTML = `<div class="empty err-text">读取发布记录失败：${esc(e.message)}</div>`; }
}

function releaseRollbackable(release) { return !release.rollback && (release.targets || []).some(t => t.ok && t.backup); }

function renderReleases() {
  const body = document.getElementById('releaseBody');
  if (!releaseItems.length) {
    body.innerHTML = '<div class="empty">暂无发布记录。通过“修改 → 更新 JAR”发布后会记录在这里，包括每台机器生成的发布前备份。</div>';
    return;
  }
  body.innerHTML = `<p class="d-note">整批回退会把本次发布成功的每台机器恢复到发布前的 JAR（使用当时自动生成的备份），服务原本在运行时会重启。备份已被轮换清理的机器会单独提示失败。</p>
  <div class="table-scroll"><table class="release-table"><thead><tr><th>时间</th><th>服务</th><th>文件</th><th>发布人</th><th>结果</th><th>回退</th></tr></thead><tbody>
  ${releaseItems.map(r => {
    const targets = r.targets || [], ok = targets.filter(t => t.ok).length;
    const detail = targets.map(t => `${t.node_name || t.node}：${t.ok ? '成功' : t.skipped ? '跳过' : '失败'}${t.error ? '（' + t.error + '）' : ''}`).join('\n');
    const rollback = r.rollback ? `<span title="${esc((r.rollback.results || []).map(t => `${t.node_name || t.node}：${t.ok ? '已回退' : t.skipped ? '跳过' : '失败'}${t.error ? '（' + t.error + '）' : ''}`).join('\n'))}">${esc(fmtDateTime(r.rollback.time))} 由 ${esc(r.rollback.user || '')} 回退</span>`
      : releaseRollbackable(r) && canRollbackReleases() ? `<button type="button" class="danger" data-role-action="service.backup" ${releaseBusy ? 'disabled' : ''} onclick="rollbackRelease(${jsArg(r.id)})">整批回退</button>` : '<span class="d-note">-</span>';
    return `<tr><td>${esc(fmtDateTime(r.time))}</td><td>${esc(r.service)}</td><td title="SHA256 ${esc(r.sha256)}">${esc(r.file || '-')}<br><span class="d-note">${esc(fmtSize(r.size))}${r.note ? ' · ' + esc(r.note) : ''}</span></td>
      <td>${esc(r.user || '-')}</td><td title="${esc(detail)}"><span class="tag ${ok === targets.length ? 'ok' : ok ? 'backoff' : 'failed'}">${ok}/${targets.length} 台成功</span></td><td>${rollback}</td></tr>`;
  }).join('')}</tbody></table></div>`;
}

async function rollbackRelease(id) {
  const release = releaseItems.find(r => r.id === id);
  if (!release || releaseBusy || !canRollbackReleases()) return;
  const targets = (release.targets || []).filter(t => t.ok && t.backup);
  if (!confirm(`整批回退 ${release.service}？\n\n将把以下 ${targets.length} 台机器恢复到 ${fmtDateTime(release.time)} 发布前的版本：\n${targets.map(t => '· ' + (t.node_name || t.node)).join('\n')}\n\n服务原本在运行时会被重启。`)) return;
  releaseBusy = true; renderReleases();
  try {
    const data = await api('POST', `/api/releases/${encodeURIComponent(id)}/rollback`);
    const results = data?.results || [];
    const failed = results.filter(t => !t.ok && !t.skipped);
    toast(failed.length ? `回退完成，${failed.length} 台失败：${failed.map(t => (t.node_name || t.node) + ' ' + (t.error || '')).join('；')}` : `已回退 ${results.filter(t => t.ok).length} 台机器`, failed.length > 0);
    refresh();
  } catch (e) { toast('整批回退失败：' + e.message, true); }
  finally { releaseBusy = false; await loadReleases(); }
}

// ---- 控制端数据备份与恢复（仅超级管理员）----
function serverBackupHtml() {
  if (myRole !== 'admin') return '';
  return `<div class="server-backup-row"><span class="lbl">控制端数据</span>
    <button type="button" data-icon="⇩" onclick="downloadServerBackup()" title="账号、角色、机器、分组、主动连接、发布记录与 server.yaml（含 Agent token）">下载备份</button>
    <label class="filebox-inline" data-icon="⇧" title="上传备份后需重启控制端才会生效">从备份恢复<input type="file" accept=".zip" onchange="const file=this.files[0];this.value='';restoreServerBackup(file)"></label>
    <span id="serverRestoreState" class="d-note"></span></div>`;
}

function downloadServerBackup() {
  const stamp = new Date().toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15);
  downloadTreeFile('/api/server/backup', `jarpilot-server-backup-${stamp}.zip`);
  toast('备份含 Agent token 与账号密码哈希，请按敏感资料保管');
}

async function restoreServerBackup(file) {
  if (!file || myRole !== 'admin') return;
  if (!confirm(`用 ${file.name} 恢复控制端数据？\n\n备份会先被校验并暂存，重启控制端后才生效；生效前当前数据会自动另存到数据目录的 backups/ 下。`)) return;
  const form = new FormData(); form.append('file', file);
  try {
    const data = await api('POST', '/api/server/restore', form);
    toast(`备份已校验并暂存（${(data?.staged || []).join('、')}），重启控制端后生效`);
    loadServerRestoreState();
  } catch (e) { toast('恢复失败：' + e.message, true); }
}

async function cancelServerRestore() {
  try { await api('DELETE', '/api/server/restore'); loadServerRestoreState(); toast('已取消待恢复的备份'); }
  catch (e) { toast('取消失败：' + e.message, true); }
}

async function loadServerRestoreState() {
  const state = document.getElementById('serverRestoreState');
  if (!state || myRole !== 'admin') return;
  try {
    const data = await api('GET', '/api/server/restore');
    state.innerHTML = data?.pending ? '已暂存一份备份，重启控制端后生效 <button type="button" onclick="cancelServerRestore()">取消恢复</button>' : '';
  } catch (_) { state.textContent = ''; }
}

function renderServerBackupSlot() {
  const slot = document.getElementById('serverBackupSlot');
  if (!slot) return;
  const html = serverBackupHtml();
  if (slot.dataset.rendered !== String(!!html)) {
    slot.innerHTML = html;
    slot.dataset.rendered = String(!!html);
    if (html) loadServerRestoreState();
  }
}
