// ---- 服务配置编辑 ----
async function editSpec() {
  try {
    const d = await api('GET', svcBase(updSvc));
    specCache = d.spec;
    editingSpec = true;
    const s = specCache;
    if (s.kind === 'redis') { editRedisSpec(s); return; }
    if (s.kind === 'container') { editContainerSpec(s); return; }
    const nacos = s.kind === 'nacos';
    const middleware = ['nacos', 'minio', 'rustfs'].includes(s.kind);
    document.getElementById('updBody').innerHTML = `
      <h3 class="d-sec">编辑配置 · ${esc(s.name)}</h3>
      <section class="form-sec"><h3>基本</h3><div class="form-grid">
        <div class="f-wide"><label for="e_label">中文名称 / 备注</label><input id="e_label" value="${esc(s.label || '')}"></div>
        ${middleware ? '' : `<div class="f-wide"><label for="e_jar">目标机器 JAR 路径</label><input id="e_jar" value="${esc(s.jar || '')}"></div>`}
        ${nacos ? '' : `<div class="f-wide"><label for="e_workdir">工作目录</label><input id="e_workdir" value="${esc(s.workdir || '')}">${middleware ? '' : '<div class="f-hint">留空用 JAR 所在目录</div>'}</div>`}
        ${middleware ? '' : `<div class="f-wide"><label for="e_web">前端目录</label><input id="e_web" value="${esc((s.web_dirs || []).join('; '))}"><div class="f-hint">多个目录用分号分隔</div></div>`}
      </div></section>
      ${middleware ? '' : `<section class="form-sec"><h3>启动参数</h3><div class="form-grid">
        <div class="f-wide"><label for="e_jvm">JVM 参数</label><input id="e_jvm" value="${esc((s.jvm_opts || []).join(' '))}"><div class="f-hint">空格分隔</div></div>
        <div class="f-wide"><label for="e_args">程序参数</label><input id="e_args" value="${esc((s.args || []).join(' '))}"><div class="f-hint">空格分隔</div></div>
        <div class="f-wide"><label>JDK</label>${jdkSelectHtml('e_java')}</div>
      </div></section>`}
      <section class="form-sec"><h3>监管</h3><div class="form-grid">${specSuperviseHtml(s, !middleware)}</div></section>
      <div class="d-note">${middleware ? '安装路径、启动命令、Nacos 的 JDK/JVM 参数及环境变量在目标机器 services 目录的 yaml 中修改。' : '环境变量等高级项可在目标机器 services 目录的 yaml 中修改。'}</div>
      <div class="form-actions"><span class="d-foot-note">保存后在下次启动或重启服务时生效</span><button onclick="editingSpec=false;renderUpd()">返回</button><button class="primary" onclick="saveSpec()">保存</button></div>`;
    if (!middleware) document.getElementById('e_java').value = s.java_home || '';
  } catch (e) { toast('读取配置失败: ' + e.message, true); }
}

async function saveSpec(restart) {
  if (specCache.kind === 'redis') return saveRedisSpec(!!restart);
  if (specCache.kind === 'container') return saveContainerSpec(!!restart);
  const s = JSON.parse(JSON.stringify(specCache));
  s.label = v('e_label') || undefined;
  const middleware = ['nacos', 'minio', 'rustfs'].includes(s.kind);
  if (!middleware) {
    const jar = v('e_jar');
    if (!jar && !(s.exec && s.exec.length)) { toast('jar 路径不能为空', true); return; }
    s.jar = jar;
    s.web_dirs = v('e_web') ? v('e_web').split(/[;\n]+/).map(x => x.trim()).filter(Boolean) : undefined;
    pruneWebDirNotes(s);
    s.jvm_opts = v('e_jvm') ? v('e_jvm').split(/\s+/) : undefined;
    s.args = v('e_args') ? v('e_args').split(/\s+/) : undefined;
    s.java_home = v('e_java') || undefined;
    s.deploy_timeout_seconds = retriesVal0('e_deploy_timeout') || undefined;
  }
  if (s.kind !== 'nacos') s.workdir = v('e_workdir') || undefined;
  if (!applySpecSupervise(s)) return;
  try {
    await api('PUT', svcBase(updSvc), s);
    toast('配置已保存，重启服务后生效');
    editingSpec = false;
    refresh();
    loadUpdData();
  } catch (e) { toast('保存失败: ' + e.message, true); }
}

// 各类服务共用的监管设置：健康检查、启动顺序与依赖、定时重启、崩溃重启
function specSuperviseHtml(s, deployTimeout, checkLabel = '健康检查') {
  const hc = s.health_check || {};
  return `<div><label for="e_check">${esc(checkLabel)}</label><input id="e_check" value="${esc(hc.target || '')}"><div class="f-hint">端口或 HTTP 地址，留空关闭</div></div>
        <div><label for="e_hfails">连续失败几次后重启</label><input type="number" id="e_hfails" min="0" value="${hc.restart_after_fails || 0}"><div class="f-hint">0 = 不自动重启；约 15 秒检查一次</div></div>
        <div class="f-wide f-inline"><input type="checkbox" id="e_restart" ${s.restart && s.restart.enabled ? 'checked' : ''}
            onchange="document.getElementById('e_retries').disabled=!this.checked">
          <label for="e_restart" style="margin:0">崩溃自动重启，连续失败</label>
          <input type="number" id="e_retries" class="f-num" min="0" aria-label="连续失败次数"
            value="${s.restart && s.restart.max_retries != null ? s.restart.max_retries : 10}"
            ${s.restart && s.restart.enabled ? '' : 'disabled'}>
          <label for="e_restart" style="margin:0" title="连续失败达到该次数后放弃；稳定运行 5 分钟后计数清零">次后放弃（0 = 不限）</label></div>
        <div class="chk f-wide"><input type="checkbox" id="e_auto" ${s.auto_start ? 'checked' : ''}><label for="e_auto">Agent 启动时自动拉起</label></div>
        <div><label for="e_order">自动启动顺序</label><input type="number" id="e_order" value="${s.start_order || 0}"><div class="f-hint">数字小的先启动</div></div>
        <div><label for="e_sdelay">启动后等待（秒）</label><input type="number" id="e_sdelay" min="0" value="${s.start_delay_seconds || 0}"><div class="f-hint">再启动下一个服务，预热用</div></div>
        <div><label for="e_depends">启动依赖</label><input id="e_depends" value="${esc((s.depends_on || []).join(', '))}" placeholder="service-b, service-c"><div class="f-hint">同一机器上要先启动的服务名，逗号分隔</div></div>
        <div><label for="e_daily">每日定时重启</label><input id="e_daily" value="${esc(s.daily_restart || '')}" placeholder="03:30"><div class="f-hint">HH:MM，留空关闭</div></div>
        ${deployTimeout ? `<div><label for="e_deploy_timeout">发布验收超时（秒）</label><input type="number" id="e_deploy_timeout" min="0" max="600" value="${s.deploy_timeout_seconds || 0}"><div class="f-hint">0 = 自动</div></div>` : ''}`;
}

// 把监管表单写入 s；输入无效时提示并返回 false
function applySpecSupervise(s) {
  s.auto_start = document.getElementById('e_auto').checked;
  s.start_order = parseInt(v('e_order'), 10) || 0;
  if (!s.start_order) delete s.start_order;
  s.depends_on = parseServiceDependencies(v('e_depends'));
  if (s.depends_on.includes(s.name)) { toast('服务不能依赖自身', true); return false; }
  if (s.depends_on.length && !(nodes.find(x => x.id === selId) || {}).start_dependencies) { toast('启动依赖需要先升级目标 Agent', true); return false; }
  s.start_delay_seconds = parseInt(v('e_sdelay'), 10) || 0;
  if (!s.start_delay_seconds) delete s.start_delay_seconds;
  const daily = v('e_daily');
  if (daily && !/^([01][0-9]|2[0-3]):[0-5][0-9]$/.test(daily)) { toast('每日定时重启格式应为 HH:MM，如 03:30', true); return false; }
  s.daily_restart = daily || undefined;
  s.restart = s.restart || { backoff_seconds: 3 };
  s.restart.enabled = document.getElementById('e_restart').checked;
  s.restart.max_retries = retriesVal('e_retries');
  const check = v('e_check');
  if (!check) {
    delete s.health_check;
  } else {
    const old = s.health_check || {};
    s.health_check = {
      type: check.startsWith('http') ? 'http' : 'tcp',
      target: check,
      startup_grace_seconds: old.startup_grace_seconds || 10,
      timeout_seconds: old.timeout_seconds || undefined,
      restart_after_fails: retriesVal0('e_hfails'),
    };
  }
  return true;
}

async function deployJar() {
  const el = document.getElementById('u_jar');
  const files = el ? Array.from(el.files) : [];
  if (!files.length) { toast('先选择新版本 JAR 文件', true); return; }
  if (jarUploadBusy) return;
  if (files.some(file => !/\.jar$/i.test(file.name))) { toast('只能选择 .jar 文件', true); return; }
  const nodeId = updNodeId, currentService = updSvc;
  if (!nodeId || nodeId !== selId || !document.getElementById('updDrawer').classList.contains('open')) { toast('目标机器已变化，请重新选择', true); return; }
  if (files.length > 1) {
    const services = new Set(jarBatchServices(nodeId).map(service => service.name));
    const plan = files.map((file, index) => ({ file, service: jarBatchMappings[index]?.service || '', targets: [...(jarBatchMappings[index]?.targets || [])] }));
    if (plan.some(item => !services.has(item.service))) { toast('请为每个 JAR 选择有效的对应服务', true); return; }
    if (new Set(plan.map(item => item.service)).size !== plan.length) { toast('每个服务只能对应一个 JAR，请调整重复的对应关系', true); return; }
    const invalidTargets = plan.flatMap(item => item.targets.filter(id => !nodes.some(node => node.id === id && jarSyncTarget(node, nodeId) &&
      (node.services || []).some(service => service.name === item.service))));
    if (invalidTargets.length) { toast('目标机器、分组或同名服务已变化，请重新选择（只能同时部署到同一分组的机器）', true); return; }
    const unavailable = [...new Set([nodeId, ...plan.flatMap(item => item.targets)])].filter(id => !(nodes.find(node => node.id === id) || {}).safe_deploy);
    if (unavailable.length) { toast('以下机器需要先升级 Agent 才能安全发布：' + unavailable.map(nodeNameOf).join('、'), true); return; }
    const verify = jarVerifyHealth;
    if (!confirm(`将 ${plan.length} 个 JAR 按顺序更新并重启对应服务？\n\n` +
      plan.map(item => `${item.file.name} → ${item.service}：${[nodeId, ...item.targets].map(nodeNameOf).join('、')}`).join('\n') +
      `\n\n每台机器单独备份；${verify ? '等待健康验收，失败自动回滚' : '重启指令下发后即视为完成，不等待健康验收'}。前一项失败时停止后续更新。`)) return;
    jarUploadBusy = true;
    renderUpd();
    const completed = [];
    try {
      for (const [index, item] of plan.entries()) {
        const url = `/api/nodes/${encodeURIComponent(nodeId)}/services/${encodeURIComponent(item.service)}/jar?restart=1&verify=${verify ? 1 : 0}`;
        let result;
        try {
          result = await uploadWithProgress(url, jarForm(item.file, { targets: item.targets.join(',') }), `(${index + 1}/${plan.length}) 部署 ${item.service}`);
        } catch (e) {
          completed.push({ ...item, error: e.message + '；结果可能尚未确认，请先检查操作任务和服务状态' });
          break;
        }
        const failure = (result?.results || []).find(entry => !entry.ok);
        completed.push({ ...item, error: failure ? `${failure.node_name || failure.node || '目标机器'}：${failure.error}` : (!result?.results?.length ? '未收到发布结果，请检查服务状态' : '') });
        if (completed[completed.length - 1].error) break;
      }
      const failures = completed.filter(item => item.error);
      if (failures.length) {
        alert(`批量更新：成功 ${completed.length - failures.length} 项，失败 ${failures.length} 项，未开始 ${plan.length - completed.length} 项。\n\n` +
          failures.map(item => `${item.file.name} → ${item.service}：${item.error}`).join('\n'));
      } else {
        toast(`${plan.length} 个 JAR 已更新，重启指令已发送${verify ? '并完成健康验收' : '；健康状态稍后查看'}`);
      }
      refresh();
      if (updNodeId === nodeId && updSvc === currentService) loadUpdData();
    } finally {
      jarUploadBusy = false;
      progHide();
      if (updNodeId === nodeId && updSvc === currentService && document.getElementById('updDrawer').classList.contains('open')) renderUpd();
    }
    return;
  }
  const file = files[0];
  const targets = [...document.querySelectorAll('.jt:checked')].map(x => x.value);
  if (targets.some(id => !nodes.some(node => node.id === id && jarSyncTarget(node, nodeId)))) { toast('目标机器或分组已变化，请重新选择（只能同时部署到同一分组的机器）', true); renderUpd(); return; }
  const unavailable = [nodeId, ...targets].filter(id => !(nodes.find(n => n.id === id) || {}).safe_deploy);
  if (unavailable.length) { toast('以下机器需要先升级 Agent 才能安全发布：' + unavailable.map(nodeNameOf).join('、'), true); return; }
  const targetNames = targets.map(nodeNameOf);
  const mb = (file.size / 1048576).toFixed(1);
  const scope = targets.length
    ? `本机 + ${targetNames.join('、')}（共 ${targets.length + 1} 台）`
    : '本机';
  const verify = jarVerifyHealth;
  if (!confirm(`上传 ${file.name}（${mb} MB）替换服务 ${currentService} 的 jar 并重启？\n部署范围：${scope}\n各机器旧版本自动备份，可分别回滚。\n${verify ? '等待健康验收，失败自动回滚。' : '重启指令下发后即视为完成，不等待健康验收。'}`)) return;
  jarUploadBusy = true;
  renderUpd();
  try {
    const fd = jarForm(file, { targets: targets.join(',') });
    const d = await uploadWithProgress(`/api/nodes/${encodeURIComponent(nodeId)}/services/${encodeURIComponent(currentService)}/jar?restart=1&verify=${verify ? 1 : 0}`, fd, `部署 ${currentService}`);
    const rs = (d && d.results) || [];
    const fails = rs.filter(x => !x.ok), skipped = fails.filter(x => x.skipped);
    if (!fails.length) {
      toast(`${currentService} 已更新，${rs.length} 台重启指令已发送${verify ? '并完成健康验收' : '；健康状态稍后查看'}`);
    } else {
      alert(`部署结果：成功 ${rs.length - fails.length} 台，失败 ${fails.length - skipped.length} 台，跳过 ${skipped.length} 台\n\n` +
        fails.map(x => `✗ ${x.node_name}: ${x.error}`).join('\n'));
    }
    refresh();
    if (updNodeId === nodeId && updSvc === currentService) loadUpdData();
  } catch (e) { toast('部署失败: ' + e.message, true); }
  finally {
    jarUploadBusy = false;
    progHide();
    if (updNodeId === nodeId && updSvc === currentService && document.getElementById('updDrawer').classList.contains('open')) renderUpd();
  }
}

async function doRollback(file) {
  if (!confirm(`确认将 ${updSvc} 回滚到备份 ${file}？\n当前版本会先备份，回滚后服务自动重启。`)) return;
  toast(`正在回滚 ${updSvc}…`, false, true);
  try {
    const d = await api('POST', `${svcBase(updSvc)}/rollback`, { file });
    toast(`已回滚到 ${d.restored} 并重启`);
    refresh();
    loadUpdData();
  } catch (e) { toast('回滚失败: ' + e.message, true); }
}

function pickFiles() {
  const fi = document.getElementById('pushFiles');
  fi.value = '';
  fi.click();
}

document.getElementById('pushFiles').addEventListener('change', async e => {
  const files = Array.from(e.target.files);
  if (!files.length || !updSvc) return;
  const base = svcBase(updSvc);
  let uploaded = 0;
  try {
    for (const f of files) { await pushFile(base, f, f.name); uploaded++; }
    toast(`已上传 ${files.length} 个文件，如需生效请重启服务`);
    loadUpdData();
  } catch (err) { toast('上传失败: ' + err.message, true); }
  finally {
    progHide();
    // The service list's last-update times follow the uploaded files.
    if (uploaded) refreshServiceTimes();
  }
});

function cfgTargetIsCurrent(target) {
  return !!(target && selId === updNodeId && document.getElementById('updDrawer').classList.contains('open') &&
    (target.web ? webTargetIsCurrent(target.web) && target.node === target.web.node && target.service === target.web.service
      : target.node === updNodeId && target.service === updSvc));
}

function cfgTarget(scope, web) {
  const node = web?.node || updNodeId, service = web?.service || updSvc;
  return { node, service, scope: scope || '', web, base: '/api/nodes/' + encodeURIComponent(node) + '/services/' + encodeURIComponent(service) };
}

async function editCfg(name, scope, web) {
  const target = cfgTarget(scope, web), ticket = ++cfgReadTicket;
  if (!cfgTargetIsCurrent(target)) return;
  try {
    const d = await api('POST', `${target.base}/files/read`, { path: name, scope: target.scope });
    if (ticket !== cfgReadTicket || !cfgTargetIsCurrent(target)) return;
    cfgEditTarget = target;
    editPath = name;
    editScope = scope || '';
    document.getElementById('updBody').innerHTML = `
      <div class="responsive-toolbar" style="justify-content:space-between;margin-bottom:8px">
        <strong style="font-size:13px">${esc(name)}</strong>
        <span>
          <button class="primary" onclick="saveCfg()">保存</button>
          <button onclick="editPath=null;renderUpd()">返回</button>
        </span>
      </div>
      <div id="cfgEd"></div>
      <div class="d-note" style="margin-top:6px">保存后旧文件自动备份为 .bak；配置生效通常需要重启服务（右上角按钮）</div>`;
    initCodeEditor('cfgEd', d.content, edMode(name));
  } catch (e) { toast('读取失败: ' + e.message, true); }
}

async function renameCfg(name, captured = cfgTarget('', null)) {
  if (!cfgTargetIsCurrent(captured)) { toast('目标已变化，请重新打开服务文件列表。', true); return; }
  const newName = prompt(`将 ${name} 重命名为：`, name);
  if (newName === null) return;
  const nn = newName.trim();
  if (!nn || nn === name) return;
  if (!cfgTargetIsCurrent(captured)) { toast('目标已变化，请重新打开服务文件列表。', true); return; }
  try {
    await api('POST', `${captured.base}/files/rename`, { path: name, new_name: nn });
    refreshServiceTimes();
    if (!cfgTargetIsCurrent(captured)) return;
    toast(`已重命名为 ${nn}`);
    loadUpdData();
  } catch (e) { toast('重命名失败: ' + e.message, true); }
}

async function delCfg(name, scope, web) {
  const target = cfgTarget(scope, web);
  if (!cfgTargetIsCurrent(target)) return;
  if (!confirm(`删除目标机器上的文件 ${name}？此操作不可恢复。`)) return;
  try {
    await api('POST', `${target.base}/files/delete`, { path: name, scope: target.scope });
    refreshServiceTimes();
    toast(`已删除 ${name}`);
    if (!cfgTargetIsCurrent(target)) return;
    if (web) {
      removeTreeEntry(webTreeState(web), name);
      renderWebFileTree(web);
    } else {
      const treeTarget = currentServiceFileTarget();
      removeTreeEntry(serviceFileTreeState(treeTarget), name);
      renderServiceFileTree(treeTarget);
    }
  } catch (e) { toast('删除失败: ' + e.message, true); }
}

async function saveCfg() {
  if (!editPath) return;
  const target = cfgEditTarget;
  if (!cfgTargetIsCurrent(target)) { toast('编辑目标已变化，请重新打开目标文件。', true); return; }
  const content = editorValue('cfgEd');
  try {
    await api('POST', `${target.base}/files/write`,
      { path: editPath, content, scope: editScope });
    refreshServiceTimes();
    if (!editScope) redisConfigSaved({ node: updNodeId, service: updSvc }, editPath, content);
    toast('已保存（旧文件已备份为 .bak），重启服务后生效');
  } catch (e) { toast('保存失败: ' + e.message, true); }
}
