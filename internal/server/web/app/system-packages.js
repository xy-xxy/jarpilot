// ---- 安装系统包（仅 Linux Agent，复用 machine.terminal 权限）----
let sysPkgState = null;
const sysPkgLogShownLimit = 512 * 1024;
const sysPkgPollRetryLimit = 60;

function canManageSystemPackages(node) {
  return assignedRoleAction('machine.terminal', canManage()) && !!node && node.online && !!node.system_packages;
}

function sysPkgDrawerOpen(state) {
  return !!state && sysPkgState === state && document.getElementById('sysPkgDrawer')?.classList.contains('open');
}

function closeSystemPackagesDrawer() {
  if (!sysPkgState) return;
  sysPkgState.pollTicket++;
  sysPkgState = null;
}

function openSystemPackages() {
  const node = nodes.find(n => n.id === selId);
  if (!canManageSystemPackages(node)) {
    toast(node && !node.system_packages ? '请先升级并连接目标 Agent。' : '当前账号无权安装系统包。', true);
    return;
  }
  sysPkgState = {
    node: node.id,
    info: null,
    error: '',
    busy: false,
    confirmed: false,
    showUploadForm: false,
    guideOpen: false,
    rawPreflightOpen: false,
    pollTicket: 0,
    polling: false,
    streamStatus: '',
    logBatchId: '',
    logOffset: 0,
    logText: '',
    logTruncated: false,
  };
  document.getElementById('sysPkgTitle').textContent = '安装系统包 · ' + (node.label || node.name);
  openDrawer('sysPkgDrawer');
  renderSystemPackages();
  loadSystemPackages();
}

function sysPkgSyncBatchState(state, batch) {
  if (!batch) return;
  if (batch.batch_id !== state.logBatchId) {
    state.confirmed = false;
    state.rawPreflightOpen = false;
    state.logBatchId = batch.batch_id;
    state.logOffset = 0;
    state.logText = '';
    state.logTruncated = false;
    state.streamStatus = '';
  }
  if (batch.state === 'preflight_ready' || batch.state === 'installing') {
    state.showUploadForm = false;
  }
}

async function loadSystemPackages() {
  const state = sysPkgState;
  if (!sysPkgDrawerOpen(state)) return;
  try {
    const info = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/system-packages`);
    if (!sysPkgDrawerOpen(state)) return;
    state.info = info;
    state.error = '';
    sysPkgSyncBatchState(state, info.batch);
    renderSystemPackages();
    if (info.batch && info.batch.state === 'installing') {
      pollSystemPkgOutput(state, info.batch.batch_id);
    } else if (info.batch && (info.batch.state === 'succeeded' || info.batch.state === 'failed') && state.logOffset === 0 && !state.logText) {
      fetchSystemPkgFinishedOutput(state, info.batch.batch_id);
    }
  } catch (e) {
    if (!sysPkgDrawerOpen(state)) return;
    state.error = e.message;
    renderSystemPackages();
  }
}

async function fetchSystemPkgFinishedOutput(state, batchId) {
  try {
    const reply = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/system-packages/output?batch_id=${encodeURIComponent(batchId)}&offset=0&wait=0`);
    if (!sysPkgDrawerOpen(state) || state.logBatchId !== batchId) return;
    if (reply.data) {
      appendSystemPkgLogText(state, reply.data, !!reply.truncated);
      state.logOffset = reply.offset || state.logOffset;
      updateSystemPkgLogDom(state);
    }
  } catch (_) {
    // 历史批次在 Agent 重启后可能不再保留流式输出缓冲，忽略即可。
  }
}

function sysPkgFormatTime(value) {
  if (!value) return '';
  const dt = new Date(value);
  return Number.isNaN(dt.getTime()) ? String(value) : dt.toLocaleString();
}

function sysPkgValidArchiveName(name) {
  return /\.(tar\.gz|tgz|zip)$/i.test(String(name || '').trim());
}

function chooseSystemPkgArchive() {
  const state = sysPkgState;
  if (!state || state.busy) return;
  const input = document.getElementById('sysPkgArchiveInput');
  if (input) input.click();
}

async function submitSystemPkgPreflight(input) {
  const state = sysPkgState;
  const file = input && input.files && input.files[0];
  if (input) input.value = '';
  if (!state || state.busy || !file) return;
  if (!sysPkgValidArchiveName(file.name)) {
    toast('请选择 .tar.gz、.tgz 或 .zip 格式的离线系统包归档文件', true);
    return;
  }
  const fd = new FormData();
  fd.append('filename', file.name);
  fd.append('file', file);
  state.busy = true;
  state.error = '';
  renderSystemPackages();
  try {
    const batch = await uploadWithProgress(`/api/nodes/${encodeURIComponent(state.node)}/system-packages/preflight`, fd, '上传并预检系统包');
    if (sysPkgState !== state) return;
    state.busy = false;
    state.confirmed = false;
    state.showUploadForm = false;
    if (state.info) state.info.batch = batch;
    sysPkgSyncBatchState(state, batch);
    toast(`预检完成：共识别 ${batch.total_packages || 0} 个系统包`);
    if (sysPkgDrawerOpen(state)) renderSystemPackages();
  } catch (e) {
    if (sysPkgState !== state) return;
    state.busy = false;
    toast('系统包预检失败：' + e.message, true);
    if (sysPkgDrawerOpen(state)) renderSystemPackages();
  } finally {
    progHide();
  }
}

function toggleSystemPkgConfirm(checked) {
  const state = sysPkgState;
  if (!state || state.busy) return;
  state.confirmed = !!checked;
  const btn = document.getElementById('sysPkgInstallBtn');
  if (btn) btn.disabled = !state.confirmed || state.busy;
}

async function cancelSystemPkgPreflight(batchId) {
  const state = sysPkgState;
  if (!state || state.busy) return;
  state.busy = true;
  renderSystemPackages();
  try {
    await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/system-packages/cancel`, { batch_id: batchId || '' });
    if (sysPkgState !== state) return;
    state.busy = false;
    state.confirmed = false;
    state.showUploadForm = true;
    toast('已取消待安装批次并清理目标机暂存');
    await loadSystemPackages();
  } catch (e) {
    if (sysPkgState !== state) return;
    state.busy = false;
    toast('取消失败：' + e.message, true);
    await loadSystemPackages();
  }
}

async function confirmSystemPkgInstall(batchId) {
  const state = sysPkgState;
  if (!state || state.busy || !state.confirmed || !batchId) return;
  state.busy = true;
  renderSystemPackages();
  try {
    const batch = await api('POST', `/api/nodes/${encodeURIComponent(state.node)}/system-packages/install`, { batch_id: batchId });
    if (sysPkgState !== state) return;
    state.busy = false;
    state.confirmed = false;
    state.showUploadForm = false;
    state.logBatchId = batch.batch_id;
    state.logOffset = 0;
    state.logText = '';
    state.logTruncated = false;
    state.streamStatus = '正在目标机后台执行安装，实时读取输出…';
    if (state.info) state.info.batch = batch;
    if (sysPkgDrawerOpen(state)) {
      renderSystemPackages();
      pollSystemPkgOutput(state, batch.batch_id);
    }
  } catch (e) {
    if (sysPkgState !== state) return;
    state.busy = false;
    toast('启动系统包安装失败：' + e.message, true);
    await loadSystemPackages();
  }
}

function appendSystemPkgLogText(state, chunk, truncated) {
  if (truncated) state.logTruncated = true;
  if (!chunk) return;
  const clean = String(chunk).replace(/\x1b\[[0-9;?]*[ -\/]*[@-~]/g, '').replace(/\r\n/g, '\n').replace(/\r/g, '\n');
  state.logText += clean;
  if (state.logText.length > sysPkgLogShownLimit * 1.25) {
    const from = state.logText.length - sysPkgLogShownLimit;
    const cut = state.logText.indexOf('\n', from);
    state.logText = state.logText.slice(cut >= 0 ? cut + 1 : from);
    state.logTruncated = true;
  }
}

function sysPkgDisplayLogText(state) {
  const prefix = state.logTruncated ? '…（输出较多，较早的日志已省略）…\n' : '';
  return prefix + (state.logText || (state.info?.batch?.state === 'installing' ? '等待包管理器输出…' : '（无流式输出记录）'));
}

function updateSystemPkgLogDom(state) {
  const box = document.getElementById('sysPkgLogPre');
  if (!box) return;
  const follow = box.scrollTop + box.clientHeight >= box.scrollHeight - 28;
  box.textContent = sysPkgDisplayLogText(state);
  if (follow) box.scrollTop = box.scrollHeight;
  const statusEl = document.getElementById('sysPkgStreamStatus');
  if (statusEl) statusEl.textContent = state.streamStatus || '';
}

async function pollSystemPkgOutput(state, batchId) {
  if (!sysPkgDrawerOpen(state) || !batchId) return;
  if (state.polling && state.logBatchId === batchId) return;
  const ticket = ++state.pollTicket;
  state.polling = true;
  state.logBatchId = batchId;
  try {
    for (let failures = 0; sysPkgDrawerOpen(state) && state.pollTicket === ticket;) {
      let reply;
      try {
        reply = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/system-packages/output?batch_id=${encodeURIComponent(batchId)}&offset=${state.logOffset}&wait=4`);
      } catch (e) {
        if (!sysPkgDrawerOpen(state) || state.pollTicket !== ticket) return;
        if (e.status === 403 || e.status === 404) {
          state.streamStatus = '读取安装日志停止：' + e.message;
          updateSystemPkgLogDom(state);
          return;
        }
        if (++failures > sysPkgPollRetryLimit) {
          state.streamStatus = '读取安装日志失败：' + e.message + '。点击右上角“刷新”可重新连接日志。';
          updateSystemPkgLogDom(state);
          return;
        }
        state.streamStatus = '连接暂时中断，正在重试读取日志：' + e.message;
        updateSystemPkgLogDom(state);
        await new Promise(resolve => setTimeout(resolve, 2000));
        continue;
      }
      if (!sysPkgDrawerOpen(state) || state.pollTicket !== ticket) return;
      failures = 0;
      if (reply.data || reply.truncated) {
        appendSystemPkgLogText(state, reply.data, !!reply.truncated);
      }
      if (typeof reply.offset === 'number' && reply.offset >= 0) {
        state.logOffset = reply.offset;
      }
      if (reply.done) {
        state.streamStatus = '';
        if (reply.batch && state.info) {
          state.info.batch = reply.batch;
        } else if (state.info) {
          const refreshed = await api('GET', `/api/nodes/${encodeURIComponent(state.node)}/system-packages`).catch(() => null);
          if (refreshed && sysPkgDrawerOpen(state)) state.info = refreshed;
        }
        if (sysPkgDrawerOpen(state)) {
          renderSystemPackages();
          const finalBox = document.getElementById('sysPkgLogPre');
          if (finalBox) finalBox.scrollTop = finalBox.scrollHeight;
          const ok = state.info?.batch?.state === 'succeeded';
          toast(ok ? '系统包批量安装完成' : '系统包安装失败，请查看日志与变更清单', !ok);
        }
        return;
      }
      state.streamStatus = '正在后台安装系统包，关闭抽屉不会中断执行，重新打开可继续查看日志…';
      updateSystemPkgLogDom(state);
    }
  } finally {
    if (state.pollTicket === ticket) state.polling = false;
  }
}

function startNewSystemPkgUpload() {
  const state = sysPkgState;
  if (!state || state.busy || state.info?.batch?.state === 'installing') return;
  state.showUploadForm = true;
  state.confirmed = false;
  renderSystemPackages();
}

function showLastSystemPkgResult() {
  const state = sysPkgState;
  if (!state || state.busy) return;
  state.showUploadForm = false;
  renderSystemPackages();
}

async function copySystemPkgPath(path) {
  if (await copyText(path)) toast('已复制可执行文件路径：' + path);
  else toast('复制失败，请手动选中复制', true);
}

function sysPkgHeaderHtml(state, info) {
  const distro = [info.os_name, info.os_version].filter(Boolean).join(' ') || info.os || 'Linux';
  const archText = info.machine_arch && info.machine_arch !== info.arch ? `${info.machine_arch}（${info.arch}）` : (info.machine_arch || info.arch || '—');
  const familyLabel = info.package_family === 'rpm' ? 'RPM 系' : info.package_family === 'deb' ? 'DEB 系' : '';
  const managersText = (info.managers && info.managers.length) ? info.managers.join(' / ') : '未检测到';
  return `<div class="form-sec" style="padding-bottom:12px">
    <h3>目标机系统环境</h3>
    <div class="kv-grid">
      <span>发行版</span><div><b>${esc(distro)}</b>${familyLabel ? ` <span class="tag">${esc(familyLabel)}</span>` : ''}</div>
      <span>内核版本</span><div>${esc(info.kernel_version || '—')}</div>
      <span>系统架构</span><div><code>${esc(archText)}</code></div>
      <span>包管理器</span><div>${esc(managersText)}</div>
    </div>
  </div>
  <details class="form-sec" ${state.guideOpen ? 'open' : ''} ontoggle="if(sysPkgState)sysPkgState.guideOpen=this.open">
    <summary>离线依赖包准备说明<small>同发行版最小化联网环境抓包指引与替代方案</small></summary>
    <div class="syspkg-guide" style="padding-bottom:8px">
      <p><b>1. 务必在与目标机同发行版、同小版本、同架构的最小化联网环境（如官方基础容器）抓取全量依赖包：</b></p>
      <ul>
        <li><b>RPM 系</b>（CentOS / Rocky / Alma / openEuler / Kylin / Anolis 等）：执行 <code>dnf download --resolve --alldeps --destdir ./pkgs &lt;包名&gt;</code> 或 <code>repotrack -p ./pkgs &lt;包名&gt;</code>。</li>
        <li><b>DEB 系</b>（Ubuntu / Debian / UOS / Deepin 等）：在最小化环境中执行 <code>apt-get update &amp;&amp; apt-get install --download-only -y &lt;包名&gt;</code>，随后提取 <code>/var/cache/apt/archives/*.deb</code>（切勿在已装桌面或大量工具库的完整系统抓取，否则会漏掉目标机缺失的底层依赖包）。</li>
      </ul>
      <p><b>2. 打包上传：</b>将全部 <code>.rpm</code> 或 <code>.deb</code> 打包为单个 <code>.tar.gz</code>、<code>.tgz</code> 或 <code>.zip</code> 归档上传（支持最大 2 GiB 分片断点上传，不可混装 RPM 与 DEB）。</p>
      <p class="d-note" style="margin-bottom:0"><b>替代路径提示：</b>若目标机已配好可用内网软件源，直接用「机器文件」+「终端」安装即可；若机器已安装 Docker / Podman 且业务可连接远程浏览器（CDP），可用「部署容器」直接运行浏览器镜像，免改动宿主机系统包。</p>
    </div>
  </details>`;
}

function sysPkgUploadSectionHtml(state) {
  const hasLastResult = state.info?.batch && (state.info.batch.state === 'succeeded' || state.info.batch.state === 'failed');
  return `<div class="form-sec" style="padding-bottom:14px">
    <h3>上传离线系统包归档并预检</h3>
    <p class="d-note">支持 <code>.tar.gz</code>、<code>.tgz</code>、<code>.zip</code> 格式（最大 2 GiB）。上传后 Agent 将自动解压校验架构与包元数据，并在完全离线模式下模拟预检依赖关系，确认无误后才会执行真实安装。</p>
    <input id="sysPkgArchiveInput" type="file" accept=".tar.gz,.tgz,.zip,.gz" hidden onchange="submitSystemPkgPreflight(this)">
    <div class="responsive-toolbar" style="margin-top:10px">
      <button type="button" class="primary" data-role-action="machine.terminal" onclick="chooseSystemPkgArchive()" ${state.busy ? 'disabled' : ''}>${state.busy ? '正在上传并预检…' : '上传离线包归档并预检'}</button>
      ${hasLastResult ? `<button type="button" onclick="showLastSystemPkgResult()" ${state.busy ? 'disabled' : ''}>查看上次安装结果</button>` : ''}
    </div>
  </div>`;
}

function sysPkgPackageTableHtml(items, mode) {
  if (!items || !items.length) return '';
  const isUpgrade = mode === 'upgrade';
  const isChanged = mode === 'changed';
  return `<div class="table-scroll syspkg-pkg-table"><table>
    <thead><tr><th>包名</th><th>${isUpgrade || isChanged ? '版本变更' : '目标版本'}</th><th>架构</th>${mode === 'changed' ? '' : '<th>归档内文件</th>'}</tr></thead>
    <tbody>${items.map(pkg => {
      const verHtml = pkg.current_version
        ? `<span class="d-note">${esc(pkg.current_version)}</span> → <b>${esc(pkg.version)}</b>`
        : `${isChanged ? '<span class="tag ok">新装</span> ' : ''}<b>${esc(pkg.version)}</b>`;
      const coreBadge = pkg.core ? ' <span class="tag FAIL" title="涉及基础系统库变更，不可自动回滚">核心基础包</span>' : '';
      return `<tr class="${pkg.core ? 'syspkg-core' : ''}">
        <td><b>${esc(pkg.name)}</b>${coreBadge}</td>
        <td>${verHtml}</td>
        <td>${esc(pkg.arch || '—')}</td>
        ${mode === 'changed' ? '' : `<td class="d-note">${esc(pkg.file || '—')}</td>`}
      </tr>`;
    }).join('')}</tbody>
  </table></div>`;
}

function sysPkgPreflightReadyHtml(state, batch) {
  const newList = batch.new_packages || [];
  const upgList = batch.upgrade_packages || [];
  const warnings = batch.core_warnings || [];
  const hasCoreWarnings = warnings.length > 0;
  const skippedCount = Math.max(0, (batch.total_packages || 0) - newList.length - upgList.length);
  const confirmText = hasCoreWarnings
    ? '我已确认目标机发行版一致并核对上述包清单，知晓系统包安装不可自动回滚及基础库升级风险'
    : '我已确认目标机发行版一致并核对上述包清单，知晓系统包安装不可自动回滚';

  return `<div class="form-sec" style="padding-bottom:14px">
    <h3>离线预检通过 · 待确认安装</h3>
    <div class="kv-grid" style="margin-bottom:10px">
      <span>归档文件</span><div><b>${esc(batch.archive_name || '—')}</b></div>
      <span>包格式 / 安装器</span><div><span class="tag running">${esc((batch.format || '').toUpperCase() || '—')}</span> · 拟用 <code>${esc(batch.tool || '—')}</code> 离线批量安装</div>
      <span>包数量汇总</span><div>共 <b>${batch.total_packages || 0}</b> 个包（新装 <b>${newList.length}</b> 个、升级已有 <b>${upgList.length}</b> 个${skippedCount ? `、已装同版本跳过 ${skippedCount} 个` : ''}）</div>
      ${batch.expires_at ? `<span>预检暂存有效期</span><div>至 ${esc(sysPkgFormatTime(batch.expires_at))}</div>` : ''}
    </div>

    ${hasCoreWarnings ? `<div class="notice-bad" role="alert">
      <b>高风险告警：检测到核心系统基础库升级（共 ${warnings.length} 项）</b>
      <ul style="margin:6px 0 0;padding-left:18px">${warnings.map(w => `<li>${esc(w)}</li>`).join('')}</ul>
    </div>` : ''}

    <h4 class="d-sec">将新装的软件包（${newList.length}）</h4>
    ${newList.length ? sysPkgPackageTableHtml(newList, 'new') : '<div class="d-note">无新装软件包。</div>'}

    <h4 class="d-sec">将升级的已有软件包（${upgList.length}）</h4>
    ${upgList.length ? sysPkgPackageTableHtml(upgList, 'upgrade') : '<div class="d-note">不会升级目标机上已有的软件包。</div>'}

    ${batch.preflight_output ? `<details class="sub-details" ${state.rawPreflightOpen ? 'open' : ''} ontoggle="if(sysPkgState)sysPkgState.rawPreflightOpen=this.open">
      <summary>展开查看包管理器原始预检输出</summary>
      ${textOutputHtml(batch.preflight_output)}
    </details>` : ''}

    <div class="syspkg-warn-box">
      <div>• 预检清单仅供确认，期间机器状态若变化以包管理器实际执行结果为准。</div>
      <div>• 系统包安装不可自动回滚，包内脚本将以 root 权限执行。</div>
    </div>

    <label class="check-line" style="align-items:flex-start;margin-top:10px">
      <input type="checkbox" id="sysPkgConfirmChk" ${state.confirmed ? 'checked' : ''} ${state.busy ? 'disabled' : ''} onchange="toggleSystemPkgConfirm(this.checked)" style="width:auto;margin-top:3px">
      <span><b>${esc(confirmText)}</b></span>
    </label>

    <div class="dialog-actions" style="margin-top:12px">
      <button type="button" onclick="cancelSystemPkgPreflight(${jsArg(batch.batch_id)})" ${state.busy ? 'disabled' : ''}>取消并清理暂存</button>
      <button type="button" id="sysPkgInstallBtn" class="${hasCoreWarnings ? 'danger' : 'primary'}" data-role-action="machine.terminal" onclick="confirmSystemPkgInstall(${jsArg(batch.batch_id)})" ${!state.confirmed || state.busy ? 'disabled' : ''}>${state.busy ? '正在提交…' : '确认批量安装'}</button>
    </div>
  </div>`;
}

function sysPkgExecutionHtml(state, batch) {
  const installing = batch.state === 'installing';
  const succeeded = batch.state === 'succeeded';
  const failed = batch.state === 'failed';
  const changed = batch.changed_packages || [];
  const exes = batch.executables || [];

  let bannerHtml = '';
  if (installing) {
    bannerHtml = `<div class="svc-strip" role="status">
      <div class="svc-strip-facts"><span class="tag running">安装中</span><span>正在使用 <b>${esc(batch.tool || '包管理器')}</b> 批量安装 <b>${esc(batch.archive_name || '')}</b>（共 ${batch.total_packages || 0} 个包）</span></div>
    </div>`;
  } else if (succeeded) {
    bannerHtml = `<div class="notice-ok" role="status"><b>系统包批量安装成功</b> · 归档 ${esc(batch.archive_name || '—')}（${esc(batch.tool || '')}），实际变更 ${changed.length} 个软件包${batch.finished_at ? ' · 完成于 ' + esc(sysPkgFormatTime(batch.finished_at)) : ''}。</div>`;
  } else if (failed) {
    bannerHtml = `<div class="notice-bad" role="alert"><b>系统包安装未成功</b><div>${esc(batch.error || '包管理器返回非零退出码，请查看下方执行日志排查原因。')}</div></div>`;
  }

  return `<div class="form-sec" style="padding-bottom:14px">
    <h3>${installing ? '正在执行系统包安装' : '系统包安装执行结果'}</h3>
    ${bannerHtml}
    <div id="sysPkgStreamStatus" class="d-note" role="status">${esc(state.streamStatus || (installing ? '正在实时拉取安装输出…' : ''))}</div>
    <div class="output-panel${failed ? ' is-error' : ''}" style="margin:8px 0 12px">
      <button class="output-copy" type="button" title="复制输出" aria-label="复制输出" onclick="copyOutputText(this)">⧉</button>
      <pre id="sysPkgLogPre" class="output-content" data-copy-source style="min-height:120px;max-height:42vh">${esc(sysPkgDisplayLogText(state))}</pre>
    </div>

    ${!installing ? `
      <h4 class="d-sec">实际已变更软件包清单（${changed.length}）</h4>
      ${changed.length ? sysPkgPackageTableHtml(changed, 'changed') : '<div class="d-note" style="margin-bottom:10px">本次执行未检测到系统包版本变化（或全部软件包此前已为相同版本）。</div>'}

      <h4 class="d-sec">新装 / 变更包内可执行文件路径（${exes.length}）</h4>
      ${exes.length ? `<div class="syspkg-exec-list">${exes.map(exePath => `<div class="syspkg-exec-item"><code>${esc(exePath)}</code><button type="button" onclick="copySystemPkgPath(${jsArg(exePath)})">复制路径</button></div>`).join('')}</div>` : '<div class="d-note" style="margin-bottom:10px">未扫描到新的常用可执行程序路径。</div>'}

      <div class="syspkg-warn-box" style="margin-top:10px">
        安装完成后可在「终端」试跑验活，按需到「机器环境变量」配置路径；环境变量仅在服务启动时注入，修改后须重启对应 JAR 服务生效。
      </div>

      <div class="responsive-toolbar" style="margin-top:12px">
        <button type="button" class="primary" data-role-action="machine.terminal" onclick="startNewSystemPkgUpload()" ${state.busy ? 'disabled' : ''}>上传新离线包</button>
      </div>
    ` : ''}
  </div>`;
}

function renderSystemPackages() {
  const body = document.getElementById('sysPkgBody'), state = sysPkgState;
  if (!body || !state) return;
  if (state.error && !state.info) {
    body.innerHTML = `<div class="err-text">读取系统包环境失败：${esc(state.error)}</div><div style="margin-top:10px"><button type="button" onclick="loadSystemPackages()">重试</button></div>`;
    return;
  }
  if (!state.info) {
    body.innerHTML = '<div class="d-note">正在读取目标机发行版与包管理器信息…</div>';
    return;
  }
  const info = state.info;
  let mainHtml = '';
  if (!info.supported) {
    mainHtml = `<div class="empty-guide"><p><b>当前无法安装系统包</b></p><p>${esc(info.reason || '当前机器环境不支持安装系统包。')}</p></div>`;
  } else {
    const batch = info.batch;
    if (!batch || (state.showUploadForm && batch.state !== 'installing' && batch.state !== 'preflight_ready')) {
      mainHtml = sysPkgUploadSectionHtml(state);
    } else if (batch.state === 'preflight_ready') {
      mainHtml = sysPkgPreflightReadyHtml(state, batch);
    } else {
      mainHtml = sysPkgExecutionHtml(state, batch);
    }
  }
  body.innerHTML = sysPkgHeaderHtml(state, info) + mainHtml;
}
