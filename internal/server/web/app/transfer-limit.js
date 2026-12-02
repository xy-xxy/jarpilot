// ---- 传输限速：控制端信息里的卡片，超级管理员点开抽屉修改 ----
// The limits come with each reading of /api/server/info; saving answers with
// the new ones.
// transferLimitEdited: the form has been typed in since it was drawn.
let transferLimitState = null, transferLimitBusy = false, transferLimitEdited = false;
const transferLimitMB = 1048576, transferLimitMin = 0.1, transferLimitMax = 10240;

function transferRateLabel(bytes) {
  if (!(bytes > 0)) return '不限速';
  const mb = bytes / transferLimitMB;
  return (mb >= 100 ? mb.toFixed(0) : String(Math.round(mb * 100) / 100)) + ' MB/s';
}

function transferInputValue(bytes) { return bytes > 0 ? String(Math.round(bytes / transferLimitMB * 100) / 100) : ''; }

function transferTileHtml() {
  const state = transferLimitState;
  const limited = state && (state.upload_bytes_per_second > 0 || state.send_bytes_per_second > 0);
  const main = !state ? '<b>读取中…</b>' : limited ? '<b class="warn-text">已限速</b>' : '<b>不限速</b>';
  const lines = state ? [`<span>上传 ${transferRateLabel(state.upload_bytes_per_second)}</span>`, `<span>发出 ${transferRateLabel(state.send_bytes_per_second)}</span>`] : [];
  const value = `<span class="cpu-summary">${main}</span><span class="sit-lines">${lines.join('')}</span>`;
  if (myRole !== 'admin') return `<div class="sit" id="svTransferTile" title="上传和分发文件的速度上限，超级管理员可以修改"><div class="sit-l">传输限速</div><div class="sit-v">${value}</div></div>`;
  return openTile('svTransferTile', '传输限速', value, 'openTransferDrawer()', '设置上传和分发文件的速度上限');
}

function setTransferLimitState(state) {
  if (!state || typeof state !== 'object') return;
  transferLimitState = { upload_bytes_per_second: Number(state.upload_bytes_per_second) || 0, send_bytes_per_second: Number(state.send_bytes_per_second) || 0 };
}

function openTransferDrawer() {
  if (myRole !== 'admin') return;
  openDrawer('transferDrawer');
  renderTransferDrawer();
  api('GET', '/api/server/transfer-limit').then(state => {
    if (transferLimitBusy) return;
    const before = JSON.stringify(transferLimitState);
    setTransferLimitState(state);
    refreshHomeTiles();
    // A late reading does not wipe what is being typed.
    if (before !== JSON.stringify(transferLimitState) && !transferLimitEdited && document.getElementById('transferDrawer').classList.contains('open')) renderTransferDrawer();
  }).catch(error => { const note = document.getElementById('transferNote'); if (note) note.textContent = '读取失败：' + error.message; });
}

function renderTransferDrawer() {
  const body = document.getElementById('transferBody');
  if (!body) return;
  const state = transferLimitState || { upload_bytes_per_second: 0, send_bytes_per_second: 0 };
  const field = (id, label, bytes, what) => `<div><label for="${id}">${label}（MB/s）</label>
      <input id="${id}" type="number" min="0" max="${transferLimitMax}" step="0.1" inputmode="decimal" placeholder="不限速" value="${esc(transferInputValue(bytes))}" oninput="transferLimitEdited=true;transferLimitHint('${id}')">
      <div class="d-note" id="${id}Hint"></div><div class="d-note">${what}</div></div>`;
  body.innerHTML = `<div class="d-note">限制文件传输占用的带宽，给页面操作和同一条线路上的业务留出余量。同一方向上同时进行的传输共用这个速度；保存后立即生效，正在进行的传输也按新的速度。留空或填 0 表示不限速。</div>
    <div class="form-grid" style="margin-top:12px">
      ${field('transferUpload', '上传到控制端', state.upload_bytes_per_second, '浏览器、MCP 和上级控制端传给本控制端的文件')}
      ${field('transferSend', '控制端发出', state.send_bytes_per_second, '分发到机器（包括经跳板机）和转给下级控制端的文件')}
      <div class="responsive-toolbar" style="grid-column:1/-1"><button id="transferSave" class="primary" data-icon="✓" type="button" onclick="saveTransferLimit()">保存</button><span id="transferNote" class="d-note"></span></div>
    </div>
    <div class="d-note" style="margin-top:12px;line-height:1.7">
      1 MB/s 约等于 8 Mbit/s，常说的“10 兆带宽”约 1.2 MB/s。最小 ${transferLimitMin} MB/s。<br>
      限速后传完一个文件约需“文件大小 ÷ 限速”，如 100 MB 按 2 MB/s 约 50 秒。<br>
      只限制文件传输；页面操作、命令、日志和下载不受影响。下级控制端有它自己的限速设置。
    </div>`;
  transferLimitEdited = false;
  transferLimitHint('transferUpload');
  transferLimitHint('transferSend');
}

// transferLimitValue reads one field: bytes per second, 0 for no limit, or
// null when the number cannot be used.
function transferLimitValue(id) {
  const text = document.getElementById(id).value.trim();
  if (!text) return 0;
  const mb = Number(text);
  if (!Number.isFinite(mb) || mb < 0) return null;
  if (mb === 0) return 0;
  if (mb < transferLimitMin || mb > transferLimitMax) return null;
  return Math.round(mb * transferLimitMB);
}

function transferLimitHint(id) {
  const hint = document.getElementById(id + 'Hint');
  if (!hint) return;
  const bytes = transferLimitValue(id);
  hint.classList.toggle('err-text', bytes === null);
  if (bytes === null) hint.textContent = `请填 ${transferLimitMin}–${transferLimitMax} 之间的数，不限速留空或填 0`;
  else if (!bytes) hint.textContent = '不限速';
  else { const mbit = bytes * 8 / 1e6; hint.textContent = `约 ${mbit >= 10 ? mbit.toFixed(0) : mbit.toFixed(1)} Mbit/s`; }
}

async function saveTransferLimit() {
  if (myRole !== 'admin' || transferLimitBusy) return;
  const upload = transferLimitValue('transferUpload'), send = transferLimitValue('transferSend');
  const note = document.getElementById('transferNote');
  if (upload === null || send === null) { note.textContent = `限速要在 ${transferLimitMin}–${transferLimitMax} MB/s 之间，不限速留空或填 0`; note.classList.add('err-text'); return; }
  transferLimitBusy = true;
  const button = document.getElementById('transferSave');
  button.disabled = true;
  note.classList.remove('err-text');
  note.textContent = '正在保存…';
  try {
    const state = await api('PUT', '/api/server/transfer-limit', { upload_bytes_per_second: upload, send_bytes_per_second: send });
    setTransferLimitState(state);
    refreshHomeTiles();
    renderTransferDrawer();
    document.getElementById('transferNote').textContent = '已保存，立即生效';
    toast(`传输限速已保存：上传 ${transferRateLabel(transferLimitState.upload_bytes_per_second)}，发出 ${transferRateLabel(transferLimitState.send_bytes_per_second)}`);
  } catch (error) {
    const current = document.getElementById('transferNote');
    if (current) { current.textContent = '保存失败：' + error.message; current.classList.add('err-text'); }
  } finally {
    transferLimitBusy = false;
    const current = document.getElementById('transferSave');
    if (current) current.disabled = false;
  }
}
