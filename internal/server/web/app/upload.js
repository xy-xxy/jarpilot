// ---- 上传进度条 ----
function progShow(label, pct, loaded, total) {
  document.getElementById('prog').style.display = 'block';
  setProgConcurrency(0);
  document.getElementById('progText').textContent = label;
  const fill = document.getElementById('progFill');
  fill.classList.remove('indet');
  fill.style.width = pct + '%';
  document.getElementById('progPct').textContent =
    `${pct}% · ${(loaded / 1048576).toFixed(1)} / ${(total / 1048576).toFixed(1)} MB`;
}

function progIndet(label) {
  document.getElementById('prog').style.display = 'block';
  setProgConcurrency(0);
  document.getElementById('progText').textContent = label;
  document.getElementById('progPct').textContent = '';
  const fill = document.getElementById('progFill');
  fill.style.width = '30%';
  fill.classList.add('indet');
}

function setProgConcurrency(workers, estimated = false) {
  const hint = document.getElementById('progConcurrency');
  hint.hidden = !workers;
  hint.textContent = workers ? `ⓘ ${workers} 路` : '';
  hint.title = workers ? estimated ? '并发路数由旧版 Agent 估算' : '当前传输并发路数' : '';
}

function progStage(label, pct, detail, workers = 0, estimated = false) {
  document.getElementById('prog').style.display = 'block';
  setProgConcurrency(workers, estimated);
  document.getElementById('progText').textContent = label;
  const fill = document.getElementById('progFill');
  fill.classList.remove('indet');
  fill.style.width = Math.max(0, Math.min(100, pct)) + '%';
  document.getElementById('progPct').textContent = `${pct}%${detail ? ' · ' + detail : ''}`;
}

function progHide() { document.getElementById('prog').style.display = 'none'; setProgConcurrency(0); if (!activeStagedUpload) document.getElementById('progCancel').hidden = true; }

let activeStagedUpload = null;
async function cancelCurrentUpload() {
  const current = activeStagedUpload;
  if (!current || current.cancelled) return;
  if (current.phase === 'transfer') {
    if (!current.operationID) return;
    document.getElementById('progCancel').disabled = true;
    try {
      await api('POST', '/api/operations/mine/cancel', { operation_id:current.operationID, client_id:current.clientID });
      current.cancelled = true;
      progIndet(`${current.label}：正在终止分发…`);
    } catch (error) {
      document.getElementById('progCancel').disabled = false;
      toast('终止分发失败：' + error.message, true);
    }
    return;
  }
  current.cancelled = true;
  current.controller.abort();
  document.getElementById('progCancel').disabled = true;
  progIndet(`${current.label}：正在终止分片上传…`);
}

function uploadClientID() {
  const bytes = new Uint8Array(16);
  if (window.crypto && crypto.getRandomValues) crypto.getRandomValues(bytes);
  else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
  return [...bytes].map(value => value.toString(16).padStart(2, '0')).join('');
}

// 浏览器上传与控制端到 Agent 的分发分别显示真实进度。
function uploadWithProgress(url, fd, label) {
  const match = /^\/api\/nodes\/([^/]+)/.exec(url);
  const node = match && nodes.find(item => item.id === decodeURIComponent(match[1]));
  if (node?.agent_upgrading && url !== `/api/nodes/${match[1]}/agent`) return Promise.reject(new Error('该机器 Agent 正在升级，请等待重新上线后再上传'));
  if (/^https?:$/.test(location.protocol)) {
    const file = fd.get('file');
    if (file instanceof Blob && file.size > 0) return stagedUploadWithProgress(url, fd, label);
    return secureUploadWithProgress(url, fd, label);
  }
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const clientID = uploadClientID();
    let pollTimer = null, polling = false, settled = false;
    const stopPolling = () => { settled = true; if (pollTimer) clearInterval(pollTimer); pollTimer = null; };
    const pollTransfer = async () => {
      if (polling || settled) return;
      polling = true;
      try {
        const data = await api('GET', '/api/operations/mine?client_id=' + clientID);
        if (settled) return;
        const task = (data.active || []).find(item => item.client_id === clientID);
        if (!task) return;
        const targets = Math.max(1, task.total || 1), finished = Math.max(0, Math.min(targets, task.current || 0));
        if (task.transfer_total > 0) {
          const bytes = Math.min(task.transfer_total, task.transfer_bytes || 0);
          const nodePct = Math.floor(bytes / task.transfer_total * 100);
          const overall = Math.min(99, Math.floor((finished + bytes / task.transfer_total) / targets * 100));
          progStage(`${label}：分发到 ${task.transfer_node || '目标机器'} ${nodePct}%`, overall,
            `${Math.min(targets, finished + 1)}/${targets} 台 · ${fmtSize(bytes)} / ${fmtSize(task.transfer_total)}${sendLimitNote(data)}`, task.transfer_workers, task.transfer_workers_estimated);
        } else if (task.total > 0 && task.phase !== '接收上传文件') {
          progStage(`${label}：${task.phase || '正在处理目标机器'}`, Math.min(99, Math.floor(finished / targets * 100)), `已完成 ${finished}/${targets} 台`);
        }
      } catch (e) { /* 进度读取短暂失败不影响正在执行的上传。 */ }
      finally { polling = false; }
    };
    const startPolling = () => { if (pollTimer) return; pollTimer = setInterval(pollTransfer, 700); pollTransfer(); };
    xhr.open('POST', appURL(url));
    if (csrfToken) xhr.setRequestHeader('X-JarPilot-CSRF', csrfToken);
    xhr.setRequestHeader('X-JarPilot-Client-Operation', clientID);
    progShow(label, 0, 0, 0);
    xhr.upload.onprogress = e => {
      if (!e.lengthComputable) return;
      const pct = Math.round(e.loaded / e.total * 100);
      if (pct >= 100) { progIndet(`${label}：已传到控制端，正在分发到目标机器…`); startPolling(); }
      else progShow(label, pct, e.loaded, e.total);
    };
    xhr.upload.onload = () => { progIndet(`${label}：已传到控制端，正在分发到目标机器…`); startPolling(); };
    xhr.onload = () => {
      stopPolling();
      let d = null;
      try { d = JSON.parse(xhr.responseText); } catch (e) {}
      if (xhr.status >= 200 && xhr.status < 300) resolve(d);
      else reject(new Error((d && d.error) || ('HTTP ' + xhr.status)));
    };
    xhr.onerror = () => { stopPolling(); reject(new Error('网络错误，上传中断')); };
    xhr.onabort = () => { stopPolling(); reject(new Error('上传已取消')); };
    xhr.send(fd);
  });
}

// sendLimitNote names the Server's send limit next to distribution progress.
function sendLimitNote(data) { return data && data.send_limit > 0 ? ' · 限速 ' + transferRateLabel(data.send_limit) : ''; }

function uploadStageURL(url, stage) { return url + (url.includes('?') ? '&' : '?') + 'upload_stage=' + stage; }

async function stagedUploadRequest(url, body, headers = {}, signal) {
  const allHeaders = { ...headers };
  if (csrfToken) allHeaders['X-JarPilot-CSRF'] = csrfToken;
  const response = /^https?:$/.test(location.protocol)
    ? await JarPilotCrypto.request('POST', url, { base: appBasePath, body, headers: allHeaders, signal })
    : await fetch(appURL(url), { method:'POST', body, headers:allHeaders, signal });
  if (response.status === 401) { location.replace(appURL('/login')); throw new Error('登录已过期'); }
  const text = await response.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch (_) {}
  if (!response.ok) {
    const error = new Error((data && data.error) || 'HTTP ' + response.status);
    error.status = response.status;
    throw error;
  }
  return data;
}

// Requests upload independent slices of the size the Server gives (512 KiB
// from 0.67.2, so each stays under the 1 MiB that nginx and many port
// forwarders allow). A failed slice is retried without resending the whole
// file; the Server verifies every slice before use.
// At most four at once: a browser opens six connections to one address, and
// the page's own requests need the others.
function uploadWorkerLimit(chunks) { return Math.min(4, chunks); }
// How much longer than the quickest slice a slice may take, on average,
// before the upload sends fewer at once (milliseconds). Past the point where
// the link is full, more slices only wait in queues, and the page's requests
// wait in the same queues. The number in flight is set as the Agent sets its
// own (transferTuner): doubling until the first queue, then one more while
// slices come back quickly, fewer when they queue, and slices sent before a
// back-off do not count.
const uploadQueueTarget = 100;

async function stagedUploadWithProgress(url, fd, label, onProgress) {
  const file = fd.get('file');
  if (!(file instanceof Blob)) throw new Error('缺少上传文件');
  const fields = {};
  for (const [key, value] of fd.entries()) if (key !== 'file') fields[key] = String(value);
  const clientID = uploadClientID();
  const created = await stagedUploadRequest(uploadStageURL(url, 'init'), JSON.stringify({ size:file.size, filename:file.name || 'upload.bin', fields }), { 'Content-Type':'application/json' });
  const uploadID = created.upload_id, chunkSize = created.chunk_size;
  if (!/^[a-f0-9]{16}\.(jar|bin)$/.test(uploadID || '') || !Number.isInteger(chunkSize) || chunkSize < 64 * 1024 || chunkSize > 2 * 1024 * 1024 || created.chunks !== Math.ceil(file.size / chunkSize)) throw new Error('控制端返回了无效的分片上传参数');
  let next = 0, completed = 0, pollTimer = null, stopped = false;
  // With an upload limit set on the Server, slices leave no faster than it
  // allows. The Server holds to it as well, but a forwarder in front of it
  // could take each slice at full speed first.
  const rateLimit = Number(created.rate_limit) > 0 ? Number(created.rate_limit) : 0;
  let paceAt = 0;
  const pace = async bytes => {
    if (!rateLimit) return;
    const now = performance.now(), start = Math.max(now, paceAt);
    paceAt = start + bytes / rateLimit * 1000;
    if (start > now) await new Promise(resolve => setTimeout(resolve, start - now));
  };
  const maxWorkers = uploadWorkerLimit(created.chunks);
  let desiredWorkers = Math.min(2, maxWorkers), successCount = 0, windowBytes = 0, windowLatency = 0, minLatency = 0, windowStarted = performance.now(), previousRate = 0;
  let slowStart = true, settle = 0;
  const resetWindow = () => { successCount = 0; windowBytes = 0; windowLatency = 0; windowStarted = performance.now(); };
  const setWorkers = next => {
    next = Math.max(1, Math.min(maxWorkers, next));
    if (next < desiredWorkers) { slowStart = false; settle = desiredWorkers; }
    desiredWorkers = next;
  };
  const slowDown = () => { setWorkers(Math.ceil(desiredWorkers / 2)); resetWindow(); };
  const recordSuccess = (bytes, latency) => {
    if (latency > 0 && (!minLatency || latency < minLatency)) minLatency = latency;
    if (settle > 0) { if (--settle === 0) resetWindow(); return; }
    successCount++; windowBytes += bytes; windowLatency += latency;
    if (successCount < desiredWorkers) return;
    // A window cannot really be shorter than one slice takes.
    const rate = windowBytes / Math.max(1, minLatency, performance.now() - windowStarted), queued = windowLatency / successCount - minLatency;
    if (queued > 4 * uploadQueueTarget) setWorkers(Math.floor(desiredWorkers / 2));
    else if (queued > uploadQueueTarget) setWorkers(desiredWorkers - Math.ceil(desiredWorkers / 4));
    else if (queued > uploadQueueTarget / 2) { /* a little queue: hold */ }
    else if (!slowStart) setWorkers(desiredWorkers + 1);
    else if (!previousRate || rate >= previousRate * 1.05) setWorkers(desiredWorkers * 2);
    previousRate = rate; resetWindow();
  };
  const control = { label, clientID, phase:'upload', cancelled:false, finished:false, operationID:'', controller:new AbortController() };
  activeStagedUpload = control;
  const cancelButton = document.getElementById('progCancel');
  cancelButton.hidden = false;
  cancelButton.disabled = false;
  const progress = () => {
    const pct = Math.min(99, Math.floor(completed / file.size * 100));
    progShow(label + '：分片上传到控制端' + (rateLimit ? `（限速 ${transferRateLabel(rateLimit)}）` : ''), pct, completed, file.size);
    setProgConcurrency(desiredWorkers);
    if (onProgress) onProgress(completed, file.size);
  };
  const poll = async () => {
    try {
      const data = await api('GET', '/api/operations/mine?client_id=' + clientID);
      const task = (data.active || []).find(item => item.client_id === clientID);
      if (!task || control.finished || activeStagedUpload !== control) return;
      if (task.transfer_total > 0) {
        const bytes = Math.min(task.transfer_total, task.transfer_bytes || 0);
        progStage(`${label}：分发到 ${task.transfer_node || '目标机器'} ${Math.floor(bytes / task.transfer_total * 100)}%`, Math.min(99, Math.floor(bytes / task.transfer_total * 100)), `${fmtSize(bytes)} / ${fmtSize(task.transfer_total)}${sendLimitNote(data)}`, task.transfer_workers, task.transfer_workers_estimated);
      } else if (task.phase && task.phase !== '接收上传文件') progIndet(`${label}：${task.phase}`);
      control.operationID = task.cancellable && task.transfer_total > 0 && (task.transfer_bytes || 0) < task.transfer_total ? task.id : '';
      cancelButton.hidden = !control.operationID || control.cancelled;
    } catch (_) { /* 进度读取失败不影响正在执行的部署。 */ }
  };
  progress();
  try {
    const worker = async workerID => {
      for (;;) {
        if (stopped || next >= created.chunks) return;
        if (workerID >= desiredWorkers) { await new Promise(resolve => setTimeout(resolve, 50)); continue; }
        const index = next++;
        if (stopped || index >= created.chunks) return;
        if (control.cancelled) throw new Error('上传已终止');
        const start = index * chunkSize, end = Math.min(start + chunkSize, file.size);
        const bytes = new Uint8Array(await file.slice(start, end).arrayBuffer());
        let sent = false, latency = 0;
        for (let attempt = 0; attempt < 3; attempt++) {
          try {
            await pace(bytes.length);
            if (control.cancelled) throw new Error('上传已终止');
            const started = performance.now();
            await stagedUploadRequest(uploadStageURL(url, 'chunk'), bytes, { 'Content-Type':'application/octet-stream', 'X-JarPilot-Upload-ID':uploadID, 'X-JarPilot-Chunk-Index':String(index) }, control.controller.signal);
            latency = performance.now() - started;
            sent = true;
            break;
          } catch (error) {
            if (control.cancelled) { stopped = true; throw new Error('上传已终止'); }
            if ((error.status && error.status !== 408 && error.status !== 429 && error.status < 500) || attempt === 2) { stopped = true; throw error; }
            slowDown(); progress();
            await new Promise(resolve => setTimeout(resolve, 500 * (1 << attempt)));
          }
        }
        if (!sent) throw new Error('分片上传失败');
        completed += bytes.length;
        recordSuccess(bytes.length, latency);
        progress();
      }
    };
    const results = await Promise.allSettled(Array.from({ length:maxWorkers }, (_, index) => worker(index)));
    const failure = results.find(result => result.status === 'rejected');
    if (failure) throw failure.reason;
    if (control.cancelled) throw new Error('上传已终止');
    control.phase = 'transfer';
    cancelButton.hidden = true;
    progIndet(`${label}：文件已传到控制端，正在校验和分发…`);
    pollTimer = setInterval(poll, 700);
    const deploy = stagedUploadRequest(url, new Uint8Array(0), { 'X-JarPilot-Staged-Upload':uploadID, 'X-JarPilot-Client-Operation':clientID });
    poll();
    try { return await deploy; }
    catch (error) {
      if (!error.fromProxy || error.status < 502 || error.status > 504) throw error;
      // The forwarder stopped waiting for the reply; the Server carries on.
      // Follow the operation until it ends rather than report a failure.
      progIndet(`${label}：转发工具不再等待，控制端仍在处理…`);
      const done = await waitOwnOperation(clientID);
      control.forwarderGaveUp = true;
      throw new Error(`转发工具没有等到控制端的结果（HTTP ${error.status}）。${done ? '这次操作在控制端已经结束，请刷新页面确认结果后再决定是否重新上传' : '控制端可能仍在处理，请稍后刷新页面确认结果，不要马上重新上传'}。` +
        '请调大转发工具等待响应的时间（如 nginx 的 proxy_read_timeout 600s）');
    }
  } catch (error) {
    if (control.forwarderGaveUp) throw error;
    try { await stagedUploadRequest(uploadStageURL(url, 'cancel'), new Uint8Array(0), { 'X-JarPilot-Upload-ID':uploadID }); } catch (_) {}
    throw control.cancelled ? new Error('上传已终止') : error;
  } finally {
    control.finished = true;
    if (pollTimer) clearInterval(pollTimer);
    if (activeStagedUpload === control) { activeStagedUpload = null; cancelButton.hidden = true; }
  }
}

// waitOwnOperation polls the account's running operations until the one sent
// with clientID is gone (true), or answers keep failing for a minute (false).
async function waitOwnOperation(clientID) {
  let gone = 0, failures = 0;
  while (gone < 3 && failures < 30) {
    await new Promise(resolve => setTimeout(resolve, waitOwnOperation.interval));
    try {
      const data = await api('GET', '/api/operations/mine?client_id=' + clientID);
      gone = (data.active || []).some(item => item.client_id === clientID) ? 0 : gone + 1;
      failures = 0;
    } catch (_) { failures++; }
  }
  return gone >= 3;
}
waitOwnOperation.interval = 2000;

async function secureUploadWithProgress(url, fd, label) {
  const clientID = uploadClientID();
  const approximateSize = [...fd.values()].reduce((sum, value) => sum + (value instanceof Blob ? value.size : new TextEncoder().encode(String(value)).length), 0);
  let pollTimer = null;
  const poll = async () => {
    try {
      const data = await api('GET', '/api/operations/mine?client_id=' + clientID);
      const task = (data.active || []).find(item => item.client_id === clientID);
      if (task && task.transfer_total > 0) {
        const bytes = Math.min(task.transfer_total, task.transfer_bytes || 0);
        progStage(`${label}：分发到 ${task.transfer_node || '目标机器'} ${Math.floor(bytes / task.transfer_total * 100)}%`, Math.min(99, Math.floor(bytes / task.transfer_total * 100)), `${fmtSize(bytes)} / ${fmtSize(task.transfer_total)}${sendLimitNote(data)}`, task.transfer_workers, task.transfer_workers_estimated);
      }
    } catch (_) { /* 进度轮询失败不影响上传。 */ }
  };
  progShow(label, 0, 0, approximateSize);
  try {
    const response = await JarPilotCrypto.request('POST', url, {base:appBasePath,body:fd,headers:{'X-JarPilot-CSRF':csrfToken,'X-JarPilot-Client-Operation':clientID},onUploadProgress:bytes => {
      if (approximateSize > 0 && bytes < approximateSize) progShow(label, Math.min(99, Math.floor(bytes / approximateSize * 100)), bytes, approximateSize);
      else { progIndet(`${label}：已加密，正在上传到控制端…`); if (!pollTimer) { pollTimer = setInterval(poll, 700); poll(); } }
    }});
    const text = await response.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch (_) {}
    if (!response.ok) throw new Error((data && data.error) || 'HTTP ' + response.status);
    return data;
  } finally { if (pollTimer) clearInterval(pollTimer); }
}

// 操作绑定节点快照；同名服务在不同节点上互不阻塞。
const actBusy = new Set();
const serviceBatchBusy = new Set();
const machineRebootBusy = new Set();
const machineRebootStatuses = new Map();
let machineRebootStatusSeq = 0;

function updateMachineRebootUI() {
  const start = document.getElementById('machineRebootBtn'), cancel = document.getElementById('machineRebootCancelBtn'), countdown = document.getElementById('machineRebootCountdown');
  if (!start || !cancel || !countdown) return;
  const node = nodes.find(n => n.id === selId);
  if (!node) return;
  const status = machineRebootStatuses.get(node.id), scheduled = !!(status && status.scheduled), busy = machineRebootBusy.has(node.id);
  start.hidden = scheduled;
  start.disabled = busy || !status || !node.online || !node.reboot_control || !node.reboot_allowed;
  start.title = !node.reboot_control ? '请先升级 Agent' : !node.reboot_allowed ? '请管理员在主动连接节点中开启“可重启机器”' : !status ? '正在读取重启计划' : '约 1 分钟后重启整台机器';
  cancel.hidden = !scheduled;
  cancel.disabled = busy || !node.online;
  const remaining = scheduled ? Math.max(0, Math.ceil((status.localDeadline - Date.now()) / 1000)) : 0;
  countdown.textContent = scheduled ? `计划重启 · 剩余 ${remaining} 秒` : '';
}

async function loadMachineRebootStatus(nodeId) {
  const ticket = ++machineRebootStatusSeq;
  try {
    const status = await api('GET', `/api/nodes/${encodeURIComponent(nodeId)}/reboot`);
    if (ticket !== machineRebootStatusSeq) return;
    status.localDeadline = Date.now() + Math.max(0, Number(status.seconds_remaining) || 0) * 1000;
    machineRebootStatuses.set(nodeId, status);
    if (selId === nodeId) updateMachineRebootUI();
  } catch (e) { if (selId === nodeId) toast('读取重启计划失败：' + e.message, true); }
}

setInterval(updateMachineRebootUI, 1000);

async function rebootMachine() {
  const node = nodes.find(n => n.id === selId);
  if (!canRebootMachine() || !node || !node.online || !node.reboot_control || !node.reboot_allowed || machineRebootBusy.has(node.id)) return;
  if (!confirm(`确认重启机器 ${node.label || node.name}？\n\n整台机器及其运行的服务会中断，约 1 分钟后执行。`)) return;
  machineRebootBusy.add(node.id);
  machineRebootStatusSeq++;
  updateMachineRebootUI();
  try {
    const result = await api('POST', `/api/nodes/${encodeURIComponent(node.id)}/reboot`, {});
    result.localDeadline = Date.now() + Math.max(0, Number(result.seconds_remaining) || 60) * 1000;
    machineRebootStatuses.set(node.id, result);
    toast(`已安排 ${node.label || node.name} 重启，约 ${result.seconds_remaining || 60} 秒后执行`);
  } catch (e) { toast('安排机器重启失败：' + e.message, true); }
  finally { machineRebootBusy.delete(node.id); updateMachineRebootUI(); }
}

async function cancelMachineReboot() {
  const node = nodes.find(n => n.id === selId);
  if (!canRebootMachine() || !node || !node.online || machineRebootBusy.has(node.id)) return;
  machineRebootBusy.add(node.id);
  machineRebootStatusSeq++;
  updateMachineRebootUI();
  try {
    const result = await api('POST', `/api/nodes/${encodeURIComponent(node.id)}/reboot/cancel`, {});
    machineRebootStatuses.set(node.id, result);
    toast(`已取消 ${node.label || node.name} 的机器重启计划`);
  } catch (e) { toast('取消机器重启失败：' + e.message, true); }
  finally { machineRebootBusy.delete(node.id); updateMachineRebootUI(); }
}

function serviceActionError(nodeId, action, name = '') {
  if (!['start', 'stop', 'restart'].includes(action)) return '不支持的服务操作。';
  if (!svUpgradeRoleReady) return '账号权限尚未加载，请稍后重试。';
  if (!canServiceOperate()) return '当前账号无权启动、停止或重启服务。';
  const node = nodes.find(n => n.id === nodeId);
  if (!node) return '请先选择有效节点。';
  if (!node.online) return '节点已离线，无法操作服务。';
  if (node.agent_upgrading) return '该机器 Agent 正在升级，请等待重新上线后再操作。';
  if (name && (node.services || []).some(service => service.name === name && service.frontend_only)) return '纯前端站点没有可启动的进程。';
  return '';
}

async function act(name, action) {
  const nodeId = selId, error = serviceActionError(nodeId, action, name);
  if (error) { toast(error, true); return; }
  if (serviceBatchBusy.has(nodeId)) { toast('该节点的批量操作正在执行，请稍候。', true); return; }
  if (action === 'stop' && !confirm(`确认停止服务 ${name}？`)) return;
  if (action === 'restart' && !confirm(`确认重启服务 ${name}？（重启期间服务会短暂中断）`)) return;
  await doAct(name, action, true, nodeId);
}

async function doAct(name, action, showToast, nodeId = selId) {
  const error = serviceActionError(nodeId, action, name);
  if (error) { if (showToast) toast(error, true); return false; }
  const key = JSON.stringify([nodeId, name]);
  if (actBusy.has(key)) {
    if (showToast) toast(`${name} 上一个操作还在执行中`, true);
    return false;
  }
  actBusy.add(key);
  try {
    await api('POST', `/api/nodes/${encodeURIComponent(nodeId)}/services/${encodeURIComponent(name)}/${action}`);
    if (showToast) {
      toast(`${name}: ${ {start:'启动',stop:'停止',restart:'重启'}[action] }完成`);
      refresh();
    }
    return true;
  } catch (e) {
    if (showToast) toast(`${name}: ` + e.message, true);
    return false;
  } finally { actBusy.delete(key); }
}

// 默认操作全部服务；onlySelected 时包括被筛选隐藏的已选服务。
async function batchAct(action, onlySelected = false) {
  const nodeId = selId, error = serviceActionError(nodeId, action);
  if (error) { toast(error, true); return; }
  if (serviceBatchBusy.has(nodeId)) { toast('该节点的批量操作正在执行，请稍候。', true); return; }
  const node = nodes.find(n => n.id === nodeId);
  const label = { start: '启动', stop: '停止', restart: '重启' }[action];
  const selected = onlySelected ? new Set(selectedServiceNames(nodeId)) : null;
  if (selected && !selected.size) { toast(`请先勾选要${label}的服务。`, true); return; }
  const names = (node.services || []).filter(s => {
    if (selected && !selected.has(s.name)) return false;
    if (s.frontend_only) return false;
    const active = s.state === 'running' || s.state === 'starting' || s.state === 'backoff';
    if (action === 'start') return !active;
    return active;
  }).map(s => s.name);
  if (!names.length) { toast(`${onlySelected ? '所选服务中' : ''}没有需要${label}的服务`); return; }
  const nodeLabel = `${node.name || nodeId}${node.name && node.name !== nodeId ? '（' + nodeId + '）' : ''}`;
  if (!confirm(`确认在节点 ${nodeLabel} 批量${label}以下 ${names.length} 个服务？\n${names.join('、')}`)) return;
  let okc = 0, i = 0;
  const fails = [];
  serviceBatchBusy.add(nodeId);
  try {
    updateServiceSelectionUI();
    for (const name of names) {
      i++;
      progIndet(`${nodeLabel} (${i}/${names.length}) ${label} ${name}…`);
      if (await doAct(name, action, false, nodeId)) okc++;
      else fails.push(name);
    }
  } finally {
    serviceBatchBusy.delete(nodeId);
    if (serviceBatchBusy.size) progIndet(`其余 ${serviceBatchBusy.size} 个节点的批量操作仍在执行…`);
    else progHide();
    updateServiceSelectionUI();
  }
  refresh();
  if (!fails.length) toast(`${nodeLabel}：批量${label}完成（${okc} 个）`);
  else toast(`${nodeLabel}：批量${label}成功 ${okc}，失败 ${fails.length}（${fails.join('、')}）`, true);
}
