// ---- 日志抽屉（实时模式：轮询；停在底部时自动跟随，上翻时不打扰）----
let logSvc = null, logTimer = null, logBusy = false, logFile = '', logNodeId = null;
let logReadTicket = 0, logClearing = false;

function selectedLog() {
  const system = logSvc === '@server' || logSvc === '@agent';
  return { service:logSvc, node:logNodeId,
    file:logSvc === '@nginx' ? document.getElementById('logNgSel').value : system ? document.getElementById('logSystemSel').value : logFile,
    prev:logSvc !== '@nginx' && !logFile && document.getElementById('logFileSel').value === '1' };
}

// Docker keeps and rotates a container's output; the Agent only notes starts and exits.
function logService(selection) { return ((nodes.find(n => n.id === selection.node) || {}).services || []).find(s => s.name === selection.service) || {}; }
function containerLog(selection) { return !selection.file && !selection.prev && !!logService(selection).container; }

function logEndpoint(selection) {
  if (selection.service === '@server') return '/api/server/logs';
  const base = '/api/nodes/' + encodeURIComponent(selection.node);
  if (selection.service === '@agent') return base + '/agentlog';
  if (selection.service === '@nginx') return base + '/nginx/logs';
  return base + '/services/' + encodeURIComponent(selection.service) + '/logs';
}

function logReadURL(selection, lines) {
  const query = new URLSearchParams({ lines:String(lines), encoding:document.getElementById('logEncSel').value });
  if (selection.file) query.set('file', selection.file);
  if (selection.prev) query.set('prev', '1');
  return logEndpoint(selection) + '?' + query;
}

function updateLogClearButton() {
  const button = document.getElementById('clearLogBtn');
  const s = selectedLog();
  if (containerLog(s)) { button.style.display = 'none'; return; }
  button.style.display = myRole === 'admin' || (canServiceOperate() && s.service && s.service[0] !== '@') ? '' : 'none';
  const custom = s.service && s.service[0] !== '@' && s.file;
  const recognized = !custom || /\.(log|out|err)(\..+)?$/i.test(s.file);
  button.disabled = !s.service || logClearing || !recognized || (s.service === '@nginx' && !s.file);
  button.title = recognized ? '清空所选文件全部内容，保留文件供进程继续写入' : '该文件不是可清空的日志类型';
}

async function clearCurrentLog() {
  if (!canServiceOperate() || !logSvc || (myRole !== 'admin' && logSvc[0] === '@') || logClearing) return;
  updateLogClearButton();
  if (document.getElementById('clearLogBtn').disabled) return;
  const selection = selectedLog(), key = JSON.stringify(selection);
  const label = document.getElementById('logTitle').textContent + ' / ' + (selection.file || '服务日志') + (selection.prev ? '.1' : '');
  if (!confirm('确认清空 ' + label + '？\n\n将清空整个所选文件，不仅是当前筛选或显示的行。内容无法恢复；文件保留，运行中的进程可以继续写日志。')) return;
  logClearing = true; logReadTicket++; logBusy = false; updateLogClearButton();
  let cleared = false;
  try {
    await api('POST', logEndpoint(selection) + '/clear', { file:selection.file || '', prev:selection.prev });
    cleared = true;
    if (key === JSON.stringify(selectedLog())) {
      lastLogTxt = null; lastLogLines = []; renderLogView(false);
    }
    toast('日志已清空；运行中的进程可能继续写入新日志');
  } catch (e) { toast('清空失败：' + e.message, true); }
  finally { logClearing = false; updateLogClearButton(); }
  if (cleared && logSvc) await refreshLogs();
}

async function openLogs(name, file, nodeId) {
  logSvc = name;
  logNodeId = name === '@server' ? null : nodeId || selId;
  logReadTicket++; logBusy = false;
  logFile = file || '';
  lastLogTxt = null;
  lastLogLines = null;
  const lf = document.getElementById('logFilter');
  if (lf) lf.value = '';
  // 查看指定文件时"当前/轮转"切换不适用；@nginx 用独立的文件选择器
  document.getElementById('logFileSel').value = '';
  document.getElementById('logFileSel').options[1].textContent = logService({ node: logNodeId, service: name }).container ? '启停记录' : '轮转旧日志（.1）';
  document.getElementById('logFileSel').style.display = (logFile || name === '@nginx') ? 'none' : '';
  document.getElementById('logNgSel').style.display = name === '@nginx' ? '' : 'none';
  const systemSel = document.getElementById('logSystemSel');
  systemSel.style.display = name === '@server' || name === '@agent' ? '' : 'none';
  systemSel.innerHTML = name === '@server' ? '<option value="server.log">运行日志</option><option value="server-upgrade.log">升级日志</option>'
    : '<option value="agent.log">运行日志</option><option value="agent-upgrade.log">升级日志</option>';
  document.getElementById('logTitle').textContent = name === '@agent' ? 'Agent 运行日志'
    : name === '@server' ? '控制端日志'
    : name === '@nginx' ? '反向代理日志'
    : (logFile ? `日志 · ${logFile}` : `日志 · ${name}`);
  if (logNodeId) document.getElementById('logTitle').textContent += ' · ' + nodeNameOf(logNodeId);
  openDrawer('logDrawer');
  document.getElementById('logBody').textContent = '加载中…';
  updateLogClearButton();
  await refreshLogs();
  logLiveChanged();
}

function logLiveChanged() {
  stopLogTimer();
  const ms = parseInt(document.getElementById('logLiveSel').value, 10);
  if (ms > 0) {
    logTimer = setInterval(() => { if (logSvc && !selectingIn(document.getElementById('logBody'))) refreshLogs(true); }, ms);
  }
}

function stopLogTimer() {
  if (logTimer) { clearInterval(logTimer); logTimer = null; }
}

let lastLogTxt = null, lastLogLines = null, lastLogPrev = '';

function logLineClass(l) {
  if (/\bERROR\b|Exception|Caused by:|\bFATAL\b/.test(l)) return ' err';
  if (/\bWARN(ING)?\b/.test(l)) return ' warn';
  return '';
}

// 关键字高亮（大小写不敏感），先按原文匹配再转义拼接
function hlKeyword(raw, q) {
  if (!q) return esc(raw) || ' ';
  const lower = raw.toLowerCase(), ql = q.toLowerCase();
  let out = '', i = 0;
  for (;;) {
    const j = lower.indexOf(ql, i);
    if (j < 0) { out += esc(raw.slice(i)); break; }
    out += esc(raw.slice(i, j)) + '<mark>' + esc(raw.slice(j, j + q.length)) + '</mark>';
    i = j + q.length;
  }
  return out || ' ';
}

// 按过滤词渲染日志（行号保持原始行号）
function renderLogView(scrollBottom) {
  const body = document.getElementById('logBody');
  if (!body || lastLogLines === null) return;
  const lfEl = document.getElementById('logFilter');
  const q = lfEl ? lfEl.value.trim() : '';
  const ql = q.toLowerCase();
  const ls = lastLogLines;
  if (!ls.length || (ls.length === 1 && !ls[0])) {
    body.innerHTML = `<div class="lgl"><span class="tx">${lastLogPrev ? '（暂无所选轮转日志）' : '（暂无日志）'}</span></div>`;
    return;
  }
  let html = '', shown = 0;
  for (let i = 0; i < ls.length; i++) {
    if (q && ls[i].toLowerCase().indexOf(ql) < 0) continue;
    shown++;
    html += `<div class="lgl${logLineClass(ls[i])}"><span class="no">${i + 1}</span><span class="tx">${hlKeyword(ls[i], q)}</span></div>`;
  }
  if (q) {
    html = `<div class="lgl"><span class="tx" style="color:#7dd3fc">—— 过滤"${esc(q)}"：匹配 ${shown} / ${ls.length} 行 ——</span></div>` + html;
  }
  body.innerHTML = html || `<div class="lgl"><span class="tx">（无匹配行，共 ${ls.length} 行）</span></div>`;
  if (scrollBottom) body.scrollTop = body.scrollHeight;
}

async function refreshLogs(auto) {
  updateLogClearButton();
  if (!logSvc || logBusy || logClearing) return;
  const ticket = ++logReadTicket, selection = selectedLog(), key = JSON.stringify(selection);
  logBusy = true;
  const body = document.getElementById('logBody');
  const lines = document.getElementById('logLinesSel').value;
  const prev = selection.prev;
  const nearBottom = body.scrollHeight - body.scrollTop - body.clientHeight < 60;
  try {
    const d = await api('GET', logReadURL(selection, lines));
    if (ticket !== logReadTicket || key !== JSON.stringify(selectedLog())) return;
    const ls = d.lines || [];
    const txt = ls.join('\n');
    if (auto && selectingIn(body)) return; // selected while the lines were on their way
    if (txt !== lastLogTxt) {
      lastLogTxt = txt;
      lastLogLines = ls;
      lastLogPrev = prev;
      renderLogView(!auto || nearBottom);
    }
  } catch (e) {
    if (ticket === logReadTicket && key === JSON.stringify(selectedLog()) && !auto) { lastLogTxt = null; body.innerHTML = `<div class="lgl err"><span class="tx">读取失败: ${esc(e.message)}</span></div>`; }
  } finally { if (ticket === logReadTicket) logBusy = false; }
}

async function downloadLogs() {
  if (!logSvc) return;
  const selection = selectedLog(), prev = selection.prev;
  toast('正在获取日志（尾部最多 10000 行）…', false, true);
  try {
    const d = await api('GET', logReadURL(selection, 10000));
    const ls = d.lines || [];
    // 带 BOM，Windows 记事本能正确识别 UTF-8
    const blob = new Blob(['﻿' + ls.join('\r\n')], { type: 'text/plain;charset=utf-8' });
    const n = nodes.find(x => x.id === selection.node) || {};
    const t = new Date();
    const pad = x => String(x).padStart(2, '0');
    const ts = `${t.getFullYear()}${pad(t.getMonth() + 1)}${pad(t.getDate())}-${pad(t.getHours())}${pad(t.getMinutes())}${pad(t.getSeconds())}`;
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = `${n.name || 'server'}_${selection.service}${prev ? '_rotated' : ''}_${ts}.log`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    toast(`已下载 ${ls.length} 行日志`);
  } catch (e) { toast('下载失败: ' + e.message, true); }
}

const downloadHistoryLimit = 10;
let downloadItems = [], downloadPanelOpen = false;
function downloadHistoryKey() { return 'jp_download_history_v1_' + encodeURIComponent(myUsername); }
function saveDownloadHistory() {
  if (!myUsername) return;
  const stored = downloadItems.map(item => ({id:item.id,url:item.url,filename:item.filename,source:item.source,started:item.started,status:item.status,loaded:item.loaded,total:item.total}));
  try { localStorage.setItem(downloadHistoryKey(), JSON.stringify(stored)); } catch (_) {}
}
function trimDownloadHistory() {
  let recent = 0;
  downloadItems = downloadItems.filter(item => item.status === 'downloading' || ++recent <= downloadHistoryLimit);
}
function restoreDownloadHistory() {
  if (!myUsername) return;
  try {
    const saved = JSON.parse(localStorage.getItem(downloadHistoryKey()) || '[]');
    if (Array.isArray(saved)) downloadItems = saved.slice(0, downloadHistoryLimit).filter(item => item && typeof item.url === 'string' && item.url.startsWith('/api/') && !item.url.startsWith('//') && item.url.length < 4096 && typeof item.filename === 'string' && item.filename.length < 512 && /^[a-z0-9.-]+$/i.test(item.id || '')).map(item => ({...item, status:item.status === 'downloading' ? 'interrupted' : item.status, loaded:Number(item.loaded) || 0, total:Number(item.total) || 0}));
  } catch (_) { downloadItems = []; }
  saveDownloadHistory(); renderDownloadList();
}
function renderDownloadList() {
  const button = document.getElementById('downloadListButton'), panel = document.getElementById('downloadPanel'), body = document.getElementById('downloadItems');
  if (!button || !panel || !body) return;
  const active = downloadItems.filter(item => item.status === 'downloading').length;
  button.textContent = active ? `下载 ${active}` : '下载';
  panel.hidden = !downloadPanelOpen;
  body.innerHTML = downloadItems.length ? downloadItems.map(item => {
    const status = {downloading:'下载中',completed:'已完成',failed:'失败',interrupted:'已中断',cancelled:'已终止'}[item.status] || '已中断';
    const pct = item.total > 0 ? Math.min(100, Math.floor(item.loaded / item.total * 100)) : 0;
    const speed = item.loaded > 0 ? ` · ${fmtSize(item.loaded / Math.max(1, (Date.now() - item.started) / 1000))}/s` : '';
    const detail = item.total > 0 ? `${pct}% · ${fmtSize(item.loaded)} / ${fmtSize(item.total)}${speed}` : item.loaded ? `已接收 ${fmtSize(item.loaded)}${speed}` : status;
    return `<div class="download-item"><div class="download-item-name">${esc(item.filename)}</div><div class="download-item-meta">${esc(item.source || '控制端')} · ${esc(new Date(item.started).toLocaleString())} · ${status}${item.status === 'downloading' ? ' · ' + detail : item.status === 'completed' ? ' · ' + fmtSize(item.loaded) : ''}</div>${item.status === 'downloading' ? `<progress value="${pct}" max="100" aria-label="下载进度 ${pct}%"></progress><button type="button" data-download-cancel="${esc(item.id)}">终止下载</button>` : `<button type="button" data-download-retry="${esc(item.id)}">重新下载</button>`}${item.status === 'failed' && item.error ? `<div class="download-item-meta" style="color:var(--bad)">${esc(item.error)}</div>` : ''}</div>`;
  }).join('') : '<div class="d-note">暂无下载记录</div>';
}
function toggleDownloadPanel(open = !downloadPanelOpen) { downloadPanelOpen = open; renderDownloadList(); }
function clearDownloadHistory() { downloadItems = downloadItems.filter(item => item.status === 'downloading'); saveDownloadHistory(); renderDownloadList(); }
document.getElementById('downloadPanel').addEventListener('click', event => {
  const cancelButton = event.target.closest('[data-download-cancel]');
  if (cancelButton) { cancelDownload(cancelButton.dataset.downloadCancel); return; }
  const button = event.target.closest('[data-download-retry]');
  if (!button) return;
  const item = downloadItems.find(entry => entry.id === button.dataset.downloadRetry);
  if (item && item.status !== 'downloading') downloadTreeFile(item.url, item.filename);
});
function cancelDownload(id) {
  const item = downloadItems.find(entry => entry.id === id);
  if (!item || item.status !== 'downloading') return;
  item.status = 'cancelled';
  item.controller?.abort();
  trimDownloadHistory(); saveDownloadHistory(); renderDownloadList();
}
async function runTrackedDownload(url, filename) {
  const match = /^\/api\/nodes\/([^/]+)/.exec(url), nodeID = match && decodeURIComponent(match[1]);
  const node = nodeID && nodes.find(item => item.id === nodeID);
  const controller = new AbortController();
  const item = {id:Date.now().toString(36) + '-' + Math.random().toString(36).slice(2),url,filename:baseName(filename),source:node ? node.label || node.name : '控制端',started:Date.now(),status:'downloading',loaded:0,total:0,controller};
  downloadItems.unshift(item); trimDownloadHistory(); saveDownloadHistory(); toggleDownloadPanel(true);
  try {
    const response = await JarPilotCrypto.request('GET', url, {base:appBasePath,signal:controller.signal,onDownloadProgress:(bytes,total) => {
      if (controller.signal.aborted) return;
      item.loaded = bytes; item.total = total;
      renderDownloadList();
    }});
    if (controller.signal.aborted) throw new Error('下载已终止');
    if (!response.ok) { const message = await response.text(); throw new Error(message || 'HTTP ' + response.status); }
    const blob = await response.blob();
    if (controller.signal.aborted) throw new Error('下载已终止');
    const link = document.createElement('a');
    link.href = URL.createObjectURL(blob); link.download = item.filename;
    document.body.appendChild(link); link.click(); link.remove();
    setTimeout(() => URL.revokeObjectURL(link.href), 5000);
    item.status = 'completed'; item.loaded = blob.size; item.total = blob.size;
  } catch (error) { if (controller.signal.aborted) item.status = 'cancelled'; else { item.status = 'failed'; item.error = error.message; toast('下载失败：' + error.message, true); } }
  finally { delete item.controller; trimDownloadHistory(); saveDownloadHistory(); renderDownloadList(); }
}
async function downloadTreeFile(url, filename) {
  if (/^https?:$/.test(location.protocol)) return runTrackedDownload(url, filename);
  const link = document.createElement('a');
  link.href = appURL(url);
  link.download = baseName(filename);
  link.target = '_blank';
  link.rel = 'noopener';
  document.body.appendChild(link);
  link.click();
  link.remove();
}
