// ---- 批量升级 Agent（主页，版本与控制端不一致的在线节点）----
let batchUpTargets = [];

let batchUpOpen = (() => { try { return localStorage.getItem('jp_batch_open') === '1'; } catch (_) { return false; } })();

function toggleBatchUp() {
  batchUpOpen = !batchUpOpen;
  try { localStorage.setItem('jp_batch_open', batchUpOpen ? '1' : '0'); } catch (_) {}
  renderBatchUp();
}

function renderBatchUp() {
  const w = document.getElementById('batchUpWrap');
  if (!w) return;
  if (!canManage()) { w.innerHTML = ''; delete w.dataset.batchSignature; return; }
  const online = nodes.filter(n => n.online);
  const misCount = online.filter(n => nodeExpectedVersion(n) && n.version !== nodeExpectedVersion(n)).length;
  const signature = JSON.stringify([batchUpOpen, svVersion, online.map(n => [n.id, n.name, n.label, n.os, n.arch, n.version, n.preserve_upgrade, !!n.agent_upgrading, n.child ? [n.child.path, n.child.owner_version] : null])]);
  if (w.dataset.batchSignature === signature) return;
  const scrollPositions = new Map([...w.querySelectorAll('.batch-node-list')].map(list => [list.dataset.plat, list.scrollTop]));
  const focusedID = w.contains(document.activeElement) && document.activeElement.matches('.bu') ? document.activeElement.value : '';
  const saved = [...w.querySelectorAll('.bu:checked')].map(x => x.value);
  const head = `<h2 style="cursor:pointer" onclick="toggleBatchUp()">
      批量升级 Agent <span id="buArrow">${batchUpOpen ? '▾' : '▸'}</span>
      <span style="font-weight:400;color:var(--muted);font-size:12px">
        ${svVersion ? '控制端 ' + esc(svVersion) + ' · ' : ''}在线 ${online.length} 台${misCount ? ` · <span style="color:var(--warn)">${misCount} 台版本不一致</span>` : ''}
      </span></h2>`;
  if (!batchUpOpen) { w.innerHTML = `<div class="card home-section-card">${head}</div>`; w.dataset.batchSignature = signature; return; }
  if (!online.length) { w.innerHTML = `<div class="card home-section-card">${head}<div class="d-note">没有在线机器</div></div>`; w.dataset.batchSignature = signature; return; }
  // 按平台分组（同一次上传只能推一个平台的二进制）
  const groups = {};
  online.forEach(n => { const k = `${n.os}/${n.arch}`; (groups[k] = groups[k] || []).push(n); });
  const groupHtml = Object.keys(groups).sort().map(plat => {
    const mismCount = groups[plat].filter(n => {
      const expected = nodeExpectedVersion(n);
      return expected && n.version !== expected && n.preserve_upgrade && !n.agent_upgrading;
    }).length;
    const mismTitle = mismCount ? `勾选该平台版本不一致的 ${mismCount} 台机器` : '该平台没有可升级的版本不一致机器';
    return `
    <section class="batch-platform">
      <div class="batch-platform-head"><strong>${esc(plat)}</strong><span class="batch-count">${groups[plat].length} 台</span>
        <span class="batch-platform-actions"><button type="button" class="batch-select-mism" onclick="buSelectMism(${jsArg(plat)})" ${mismCount ? '' : 'disabled'} title="${esc(mismTitle)}">选不一致</button><button type="button" onclick="buSelectPlat(${jsArg(plat)},true)">全选</button><button type="button" onclick="buSelectPlat(${jsArg(plat)},false)">清空</button></span>
      </div>
      <div class="batch-node-list" data-plat="${esc(plat)}"><table><thead><tr><th class="batch-select-col"></th><th>机器</th><th class="batch-version-col">Agent 版本</th></tr></thead><tbody>${groups[plat].map(n => {
        const expected = nodeExpectedVersion(n), mism = !!(expected && n.version !== expected);
        const selectable = n.preserve_upgrade && !n.agent_upgrading;
        const display = (n.child ? childPathText(n) + ' / ' : '') + (n.label || n.name);
        return `<tr class="batch-node-card" title="${esc(display)} · ${esc(n.id)}${n.preserve_upgrade ? '' : ' · 首次迁移需安排维护'}${n.agent_upgrading ? ' · Agent 正在升级' : ''}${n.child ? ' · 由下级控制端升级，请选与其同版本的 Agent' : ''}">
          <td class="batch-select-col"><input type="checkbox" class="bu" aria-label="选择 ${esc(n.label || n.name)}" data-plat="${esc(plat)}" data-mismatch="${mism ? '1' : '0'}" value="${esc(n.id)}" onchange="batchUpNodeChanged(this)" ${selectable ? (saved.includes(n.id) ? 'checked' : '') : 'disabled'}></td>
          <td><span class="batch-node-name" title="${esc(display)}">${esc(display)}</span></td>
          <td><span class="batch-node-version${mism ? ' mismatch' : ''}" title="Agent ${esc(n.version)}${mism ? ' · 与' + (n.child ? '下级' : '') + '控制端版本 ' + esc(expected) + ' 不同' : ''}${n.agent_upgrading ? ' · 正在升级' : ''}">${esc(n.version)}${mism ? ' ⚠' : ''}</span></td>
        </tr>`;
      }).join('')}</tbody></table></div>
    </section>`;
  }).join('');
  w.innerHTML = `<div class="card home-section-card">${head}
    <div class="batch-platform-grid">${groupHtml}</div>
    <div class="batch-up-footer">
      <span id="batchSelectedCount" class="batch-selected-count">已选 0 台</span>
      <button class="primary" data-icon="⇧" onclick="pickBatchUp()">选择 Agent 文件并升级</button>
      <span class="d-note">一次只选同一平台；有跳板时先升级下级，待其上线后再升级跳板。</span>
    </div>
  </div>`;
  w.dataset.batchSignature = signature;
  updateBatchUpSelection();
  if (focusedID) [...w.querySelectorAll('.bu')].find(box => box.value === focusedID)?.focus({preventScroll:true});
  w.querySelectorAll('.batch-node-list').forEach(list => { list.scrollTop = scrollPositions.get(list.dataset.plat) || 0; });
}

function batchUpNodeChanged(input) {
  if (input.checked) document.querySelectorAll('#batchUpWrap .bu').forEach(box => { if (box.dataset.plat !== input.dataset.plat) box.checked = false; });
  updateBatchUpSelection();
}

function updateBatchUpSelection() {
  const count = document.getElementById('batchSelectedCount');
  const selected = [...document.querySelectorAll('#batchUpWrap .bu:checked')];
  if (count) count.textContent = '已选 ' + selected.length + ' 台' + (selected.length ? ' · ' + selected[0].dataset.plat : '');
}

function buSelectPlat(plat, on) {
  if (on) document.querySelectorAll('#batchUpWrap .bu').forEach(box => { if (box.dataset.plat !== plat) box.checked = false; });
  document.querySelectorAll('#batchUpWrap .bu').forEach(cb => { if (cb.dataset.plat === plat && !cb.disabled) cb.checked = on; });
  updateBatchUpSelection();
}

function buSelectMism(plat) {
  document.querySelectorAll('#batchUpWrap .bu').forEach(box => {
    if (box.dataset.plat !== plat) box.checked = false;
    else box.checked = !box.disabled && box.dataset.mismatch === '1';
  });
  updateBatchUpSelection();
}

function pickBatchUp() {
  if (!svUpgradeRoleReady || !canManage()) return;
  batchUpTargets = [...document.querySelectorAll('.bu:checked')].map(x => x.value);
  if (!batchUpTargets.length) { toast('先勾选要升级的机器', true); return; }
  if (!agentUpgradeAllowed(batchUpTargets)) return;
  const plats = [...new Set(batchUpTargets.map(id => {
    const n = nodes.find(x => x.id === id) || {};
    return `${n.os}/${n.arch}`;
  }))];
  if (plats.length > 1) { toast(`勾选的机器包含多个平台（${plats.join('、')}），请分批升级`, true); return; }
  const el = document.getElementById('batchUpFile');
  el.value = '';
  el.click();
}

function initBatchUpInput() {
  const el = document.getElementById('batchUpFile');
  el.addEventListener('change', async e => {
    const f = e.target.files[0];
    if (!f || !batchUpTargets.length) return;
    const targets = batchUpTargets.slice();
    if (!agentUpgradeAllowed(targets)) return;
    if (!agentUpgradeFileAllowed(f, targets)) return;
    const names = targets.map(nodeNameOf).join('、');
    const n0 = nodes.find(x => x.id === targets[0]) || {};
    if (!confirm(`批量升级 ${targets.length} 台机器的 agent？\n${names}\n\n` +
      `目标平台: ${n0.os}/${n0.arch} —— 确认文件 ${f.name} 是该平台的 jarpilot-agent 可执行文件\n` +
      `升级将保留受管 JAR 进程与 PID，仅 Agent 短暂离线后重新接管。\n如包含跳板和下级，将先升级下级并等待重新上线，再升级跳板；下级失败则跳过跳板。\n运行状态无法确认时会拒绝升级；失败后请检查 Agent 与业务状态。旧版首次迁移仍需安排维护。`)) return;
    try {
      const fd = new FormData();
      fd.append('targets', targets.join(','));
      fd.append('file', await agentUpgradePayloadFile(f, targets));
      const d = await uploadWithProgress('/api/agents/upgrade', fd, `批量升级 agent（${targets.length} 台）`);
      const rs = (d && d.results) || [];
      const fails = rs.filter(x => !x.ok);
      if (!fails.length) toast(`升级指令已下发到 ${rs.length} 台，稍候各节点将以新版本重新上线`);
      else alert(`结果：成功下发 ${rs.length - fails.length} 台，失败 ${fails.length} 台\n\n` +
        fails.map(x => `✗ ${x.node_name}: ${x.error}`).join('\n'));
      refresh();
    } catch (err) { toast('批量升级失败: ' + err.message, true); }
    finally { progHide(); }
  });
}

// ---- Agent 远程升级 / 配置导出 ----
function exportNode() { downloadTreeFile(`${nodeBase()}/export`, `${nodes.find(n => n.id === selId)?.name || 'node'}-config.json`); }

function pickImport() {
  const el = document.getElementById('importFile');
  el.value = '';
  el.click();
}

document.getElementById('importFile').addEventListener('change', async e => {
  const f = e.target.files[0];
  if (!f) return;
  let specs;
  try {
    const d = JSON.parse(await f.text());
    specs = Array.isArray(d) ? d : d.specs;
    if (!Array.isArray(specs) || !specs.length) throw new Error('empty');
    if (!specs.every(s => s && s.name)) throw new Error('bad');
  } catch (err) { toast('文件格式不对：应为"导出配置"产生的 JSON', true); return; }
  const n = nodes.find(x => x.id === selId) || {};
  if (!confirm(`导入 ${specs.length} 个服务定义到 ${n.label || n.name}？\n${specs.map(s => s.name).join('、')}\n\n同名服务的定义会被覆盖（运行中的进程不受影响，下次重启生效）；\n注意确认定义里的 jar/前端路径在本机存在。`)) return;
  let okc = 0;
  const fails = [];
  for (let i = 0; i < specs.length; i++) {
    const s = specs[i];
    progIndet(`(${i + 1}/${specs.length}) 导入 ${s.name}…`);
    try {
      await api('PUT', svcBase(s.name), s);
      okc++;
    } catch (err) { fails.push(`${s.name}: ${err.message}`); }
  }
  progHide();
  refresh();
  if (!fails.length) toast(`导入完成（${okc} 个服务）`);
  else alert(`导入结果：成功 ${okc}，失败 ${fails.length}\n\n` + fails.join('\n'));
});

let agentUpTarget = null;

function agentUpgradeAllowed(ids) {
  if (!svUpgradeRoleReady || !canManage()) return false;
  const targets = ids.map(id => nodes.find(n => n.id === id));
  if (targets.some(n => !n || !n.online)) { toast('目标 Agent 已离线，请恢复连接后重试', true); return false; }
  if (targets.some(n => !n.preserve_upgrade)) { toast('旧版 Agent 不支持保留进程升级，首次迁移至 0.21.0 需安排维护；暂不允许线上直接升级', true); return false; }
  if (targets.some(n => n.agent_upgrading)) { toast('所选机器的 Agent 已在升级，请等待重新上线', true); return false; }
  return true;
}

function agentUpgradeFileAllowed(file, ids) {
  if (!/\.(zip|tar\.gz|tgz|gz)$/i.test(file.name)) return true;
  toast('请选择原始 Agent 可执行文件，页面会自动压缩上传', true);
  return false;
}

async function agentUpgradePayloadFile(file, ids) {
  const supported = ids.every(id => nodes.find(n => n.id === id)?.agent_compressed_upgrade);
  if (!supported || typeof CompressionStream === 'undefined' || typeof file.stream !== 'function') return file;
  try {
    progIndet('正在压缩 Agent 文件…');
    const compressed = await new Response(file.stream().pipeThrough(new CompressionStream('gzip'))).blob();
    if (compressed.size >= file.size) return file;
    return new File([compressed], file.name + '.gz', {type: 'application/gzip'});
  } catch (err) {
    toast('自动压缩不可用，改为上传原文件：' + err.message, true);
    return file;
  }
}

function pickAgentUp() {
  if (!agentUpgradeAllowed([selId])) return;
  agentUpTarget = selId;
  const el = document.getElementById('agentUpFile');
  el.value = '';
  el.click();
}

document.getElementById('agentUpFile').addEventListener('change', async e => {
  const f = e.target.files[0];
  if (!f) return;
  const id = agentUpTarget;
  if (!id || id !== selId || !agentUpgradeAllowed([id])) return;
  if (!agentUpgradeFileAllowed(f, [id])) return;
  const n = nodes.find(x => x.id === id);
  const mb = (f.size / 1048576).toFixed(1);
  if (!confirm(`远程升级 ${n.child ? childPathText(n) + ' / ' : ''}${n.label || n.name} 的 agent？\n\n` +
    (n.child ? `该机器属于下级控制端，文件会先传到本控制端再转给下级，请选择与下级控制端 ${n.child.owner_version || ''} 同版本的 Agent。\n\n` : '') +
    `目标平台: ${n.os}/${n.arch} —— 请确认选择的是对应平台的 jarpilot-agent 可执行文件\n` +
    `上传文件: ${f.name}（${mb} MB）\n\n` +
    `升级将保留受管 JAR 进程与 PID，仅 Agent 短暂离线后重新接管。\n` +
    `运行状态无法确认时会拒绝升级；失败后请检查 Agent 与业务状态。旧版首次迁移仍需安排维护。`)) return;
  try {
    const fd = new FormData();
    fd.append('file', await agentUpgradePayloadFile(f, [id]));
    const d = await uploadWithProgress(`/api/nodes/${encodeURIComponent(id)}/agent`, fd, `升级 agent ${n.name}`);
    toast(`升级指令已下发（新版本: ${(d && d.new_version) || '?'}）。agent 正在重启，稍候节点会自动重新上线`, false);
  } catch (err) { toast('升级失败: ' + err.message, true); }
  finally { progHide(); }
});
