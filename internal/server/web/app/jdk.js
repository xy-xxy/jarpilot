// ---- JDK 管理 ----
let jdkList = [], jdkFor = null, jdkErr = null;

async function loadJdks(rerender) {
  jdkFor = selId;
  jdkErr = null;
  const n = nodes.find(x => x.id === selId);
  if (!n || !n.online) { jdkList = []; return; }
  try {
    const d = await api('GET', `${nodeBase()}/jdks`);
    jdkList = d.jdks || [];
  } catch (e) { jdkList = []; jdkErr = e.message; }
  if (rerender || document.getElementById('jdkDrawer').classList.contains('open')) renderJdk();
}

function openJdk() {
  const n = nodes.find(x => x.id === selId) || {};
  document.getElementById('jdkTitle').textContent = `JDK 管理 - ${n.label || n.name || ''}`;
  openDrawer('jdkDrawer');
  document.getElementById('jdkBody').innerHTML = '<div class="empty">加载中…</div>';
  loadJdks(true);
}

function renderJdk() {
  const supportsCertImport = !!nodes.find(n => n.id === selId)?.jdk_cert_import;
  const supportsRegister = !!nodes.find(n => n.id === selId)?.jdk_register;
  const rows = jdkList.map(j => {
    const certs = Array.isArray(j.imported_certs) ? j.imported_certs : [];
    const certificates = j.cert_error ? `<span style="color:var(--bad)" title="${esc(j.cert_error)}">记录读取失败</span>` : certs.length ? `<details><summary>${certs.length} 张</summary>${certs.map(c => `<div style="margin:6px 0;font-size:12px;line-height:1.6"><strong>${esc(c.alias)}</strong><br>名称：${esc(c.subject)}<br>签发者：${esc(c.issuer)}<br>有效期：${esc(c.not_before)} 至 ${esc(c.not_after)}<br>SHA-256：<code style="word-break:break-all">${esc(c.sha256)}</code><br>导入：${esc(c.imported_at)}</div>`).join('')}</details>` : '暂无';
    return `<tr>
    <td><strong>${esc(j.name)}</strong><br><span class="d-note">${j.external ? '机器已有 · 仅登记' : 'JarPilot 安装'}</span></td>
    <td>${j.has_java ? '<span class="tag ok">可用</span>' : '<span class="tag FAIL">缺 bin/java</span>'}</td>
    <td>${esc(j.mod_time)}</td>
    <td class="jar" title="${esc(j.path)}">${esc(j.path)}</td>
    <td>${certificates}</td>
    <td>${canManage() && j.has_java ? `<button data-jdk-name="${esc(j.name)}" ${supportsCertImport ? '' : 'disabled title="请先升级目标 Agent"'} onclick="chooseJdkCert(this.dataset.jdkName)">导入证书</button>` : ''}${canManage() ? j.external ? `<button data-jdk-name="${esc(j.name)}" onclick="unregisterJdk(this.dataset.jdkName)">移除登记</button>` : `<button class="danger" data-jdk-name="${esc(j.name)}" onclick="delJdk(this.dataset.jdkName)">删除</button>` : ''}</td>
  </tr>`; }).join('');
  document.getElementById('jdkBody').innerHTML = `
    <h3 class="d-sec">上传 / 更新 JDK</h3>
    <div style="background:var(--bg);border-radius:8px;padding:10px 12px;margin-bottom:14px">
      <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
        <input id="jdk_name" placeholder="名称，如 jdk8、jdk17"
          style="width:160px;padding:5px 8px;font-size:12.5px;border:1px solid var(--border);border-radius:6px">
        <button class="primary" onclick="pickJdk()">选择压缩包并上传</button>
      </div>
      <div class="d-note" style="margin:8px 0 0">支持 zip / tar.gz（绿色版 JDK 压缩包，自动剥离顶层目录解压到 agent 数据目录 jdk/名称/）；
      名称已存在则整体替换（更新 JDK）。装好后在添加/修改服务时即可下拉选择。</div>
    </div>
    ${canManage() ? `<h3 class="d-sec">登记机器已有 JDK</h3>
    <div style="background:var(--bg);border-radius:8px;padding:10px 12px;margin-bottom:14px">
      <div class="responsive-toolbar"><input id="jdkExistingName" placeholder="显示名称，如 bisheng-25" style="max-width:200px"><input id="jdkExistingPath" placeholder="机器上的 JDK 绝对目录，如 /opt/jdk25" style="flex:1;min-width:220px"><button type="button" onclick="registerExistingJdk()" ${supportsRegister ? '' : 'disabled title="请先升级目标 Agent"'}>登记 JDK</button></div>
      <div class="d-note">Agent 验证 bin/java 后保存登记；移除登记不会删除机器上的 JDK 文件。</div>
    </div>` : ''}
    ${canManage() && supportsCertImport && jdkList.some(j => j.has_java) ? `<h3 class="d-sec">导入 JDK 证书</h3>
      <div style="background:var(--bg);border-radius:8px;padding:10px 12px;margin-bottom:14px">
        <div class="form-grid">
          <div><label>目标 JDK</label><select id="jdkCertName">${jdkList.filter(j => j.has_java).map(j => `<option value="${esc(j.name)}">${esc(j.name)}</option>`).join('')}</select></div>
          <div><label>名称 / 别名</label><input id="jdkCertAlias" placeholder="例如 company-https"></div>
          <div><label>CRT 证书文件</label><div class="jdk-cert-picker"><input id="jdkCertCRT" type="file" accept=".crt,.cer,.pem,.der" style="display:none" onchange="jdkCertFileChanged()"><button type="button" onclick="document.getElementById('jdkCertCRT').click()">📄 选择 CRT</button><span id="jdkCertFileName" class="file-name">未选择文件 · 最大 1 MB</span></div></div>
          <div><label>JDK cacerts 密码（留空使用 changeit）</label><input id="jdkCertPassword" type="password" autocomplete="new-password"></div>
        </div>
        <p class="d-note">将 CRT 导入此 JDK 的 cacerts 信任库，先备份原文件。已运行的 Java 服务需重启后使用新信任设置。</p>
        <button class="primary" type="button" onclick="uploadJdkCert()">上传并导入</button>
      </div>` : ''}
    <h3 class="d-sec">JDK 列表（${jdkList.length}）</h3>
    ${jdkErr
      ? agentTooOld(jdkErr)
      : (rows
        ? `<div class="table-scroll"><table><thead><tr><th>名称</th><th>java</th><th>目录时间</th><th>路径</th><th>手动导入证书</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>`
        : '<div class="d-note">暂无，上传一个吧</div>')}`;
}

function chooseJdkCert(name) {
  const select = document.getElementById('jdkCertName');
  if (!select) return;
  select.value = name;
  select.scrollIntoView({ block: 'center', behavior: 'smooth' });
  document.getElementById('jdkCertAlias').focus();
}

function jdkCertFileChanged() {
  const file = document.getElementById('jdkCertCRT').files[0];
  const label = document.getElementById('jdkCertFileName');
  label.textContent = file ? `${file.name} · ${fmtSize(file.size)}` : '未选择文件 · 最大 1 MB';
  label.title = file ? file.name : '';
}

async function uploadJdkCert() {
  const nodeID = selId, name = v('jdkCertName'), alias = v('jdkCertAlias');
  const crt = document.getElementById('jdkCertCRT').files[0];
  const password = document.getElementById('jdkCertPassword').value;
  if (!name || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(alias)) { toast('请选择 JDK 并填写字母、数字、点、横线或下划线组成的别名', true); return; }
  if (!crt || crt.size < 1 || crt.size > 1048576) { toast('请选择 1 MiB 以内的 CRT 文件', true); return; }
  if (!confirm(`向 ${name} 的 cacerts 导入 CRT 证书「${alias}」？`)) return;
  const fd = new FormData();
  fd.append('alias', alias); fd.append('store_password', password); fd.append('file', crt);
  try {
    const result = await uploadWithProgress(`/api/nodes/${encodeURIComponent(nodeID)}/jdks/${encodeURIComponent(name)}/certs`, fd, `导入 JDK 证书 ${alias}`);
    toast(`证书已导入 ${name}；原信任库备份：${result.backup}`);
    document.getElementById('jdkCertCRT').value = '';
    jdkCertFileChanged();
    document.getElementById('jdkCertPassword').value = '';
    if (selId === nodeID) loadJdks(true);
  } catch (e) { toast('导入证书失败：' + e.message, true); }
  finally { progHide(); }
}

function pickJdk() {
  const name = v('jdk_name');
  if (!name) { toast('先填 JDK 名称（如 jdk8）', true); return; }
  const fi = document.getElementById('jdkFile');
  fi.value = '';
  fi.click();
}

document.getElementById('jdkFile').addEventListener('change', async e => {
  const f = e.target.files[0];
  if (!f) return;
  const name = v('jdk_name');
  const exists = jdkList.some(j => j.name === name);
  const mb = (f.size / 1048576).toFixed(1);
  if (!confirm(`${exists ? '更新' : '安装'} JDK「${name}」？\n上传 ${f.name}（${mb} MB），agent 端解压${exists ? '并整体替换旧版本' : ''}。`)) return;
  const fd = new FormData();
  fd.append('name', name);
  fd.append('file', f);
  try {
    const d = await uploadWithProgress(`${nodeBase()}/jdks`, fd, `安装 JDK ${name}`);
    if (d && d.has_java === false) toast(`已解压，但未找到 bin/java——请确认压缩包结构`, true);
    else toast(`JDK ${name} ${exists ? '已更新' : '已安装'}`);
    loadJdks(true);
  } catch (err) { toast('安装失败: ' + err.message, true); }
  finally { progHide(); }
});

async function delJdk(name) {
  if (!confirm(`删除 JDK「${name}」？（有服务在使用时会被拒绝）`)) return;
  try {
    await api('DELETE', `${nodeBase()}/jdks/${encodeURIComponent(name)}`);
    toast(`已删除 ${name}`);
    loadJdks(true);
  } catch (e) { toast(e.message, true); }
}

async function registerExistingJdk() {
  const nodeID = selId, name = v('jdkExistingName'), path = v('jdkExistingPath');
  if (!name || !path) { toast('请填写显示名称和 JDK 绝对目录', true); return; }
  try {
    await api('POST', `${nodeBase()}/jdks/register`, { name, path });
    toast('已有 JDK 已登记，原目录未修改');
    if (selId === nodeID) await loadJdks(true);
  } catch (error) { toast('登记 JDK 失败：' + error.message, true); }
}

async function unregisterJdk(name) {
  if (!confirm(`移除 JDK「${name}」的登记？机器上的 JDK 文件不会删除。`)) return;
  try { await api('DELETE', `${nodeBase()}/jdks/${encodeURIComponent(name)}/registration`); toast('JDK 登记已移除'); await loadJdks(true); }
  catch (error) { toast('移除登记失败：' + error.message, true); }
}

// 表单里的 JDK 下拉：选择已上传的 JDK 自动填入路径输入框
function jdkSelectHtml(inputId) {
  const opts = jdkList.map(j =>
    `<option value="${esc(j.path)}">${esc(j.name)}${j.has_java ? '' : '（缺java）'}</option>`).join('');
  return `<div class="jdk-select">
    <select onchange="if(this.value){document.getElementById('${inputId}').value=this.value}" style="max-width:160px">
      <option value="">选择已安装/已登记…</option>${opts}
    </select>
    <input id="${inputId}" placeholder="或手填 JDK 目录，留空用默认" style="flex:1">
  </div>`;
}
