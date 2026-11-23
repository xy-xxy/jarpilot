// ---- 带行号 + 语法着色的代码编辑器（透明 textarea 叠加高亮层）----
const codeEditorObservers = new Map();
function edMode(name) {
  const n = (name || '').toLowerCase();
  if (/\.(yml|yaml|properties|ini|env)$/.test(n)) return 'yaml';
  if (/\.conf$|nginx/.test(n)) return 'nginx';
  return 'plain';
}

function hlLine(line, mode) {
  let comment = '';
  const ci = line.indexOf('#');
  if (ci >= 0 && mode !== 'plain') { comment = line.slice(ci); line = line.slice(0, ci); }
  let h = esc(line);
  h = h.replace(/(&quot;[^&]*?&quot;|'[^']*')/g, '<span class="tok-s">$1</span>');
  if (mode === 'yaml') {
    h = h.replace(/^(\s*-?\s*)([\w.\-\[\]]+)(:)/, '$1<span class="tok-k">$2</span>$3');
  } else if (mode === 'nginx') {
    h = h.replace(/^(\s*)([a-z_][a-z_0-9]*)(\s|$)/, '$1<span class="tok-k">$2</span>$3');
  }
  h = h.replace(/(^|[\s:=(\[])(\d+(?:\.\d+)*[kKmMgG]?)(?=[\s;,)\]]|$)/g, '$1<span class="tok-n">$2</span>');
  if (comment) h += '<span class="tok-c">' + esc(comment) + '</span>';
  return h;
}

function initCodeEditor(id, content, mode) {
  const c = document.getElementById(id);
  codeEditorObservers.get(id)?.disconnect();
  c.innerHTML = `<div class="ced">
    <pre class="ced-gut" id="${id}_g"></pre>
    <div class="ced-wrap">
      <pre class="ced-hl" id="${id}_h"></pre>
      <textarea class="ced-ta" id="${id}_t" spellcheck="false" wrap="off"></textarea>
    </div></div>`;
  const ta = document.getElementById(id + '_t');
  const hl = document.getElementById(id + '_h');
  const gut = document.getElementById(id + '_g');
  ta.value = content;
  const syncScroll = () => {
    // The textarea loses usable width/height when native scrollbars appear.
    // Match the highlight viewport to its client box before copying offsets.
    hl.style.right = (ta.offsetWidth - ta.clientWidth) + 'px';
    hl.style.bottom = (ta.offsetHeight - ta.clientHeight) + 'px';
    hl.scrollTop = ta.scrollTop;
    hl.scrollLeft = ta.scrollLeft;
    gut.scrollTop = ta.scrollTop;
  };
  const render = () => {
    const lines = ta.value.split('\n');
    hl.innerHTML = lines.map(l => hlLine(l, mode)).join('\n') + '\n';
    gut.textContent = lines.map((_, i) => i + 1).join('\n');
    syncScroll();
  };
  ta.addEventListener('input', render);
  ta.addEventListener('scroll', syncScroll);
  ta.addEventListener('keyup', syncScroll);
  ta.addEventListener('click', syncScroll);
  const observer = new ResizeObserver(syncScroll);
  observer.observe(ta);
  codeEditorObservers.set(id, observer);
  // Tab 插入两个空格而不是跳出输入框；Shift+Tab 反缩进当前行
  ta.addEventListener('keydown', e => {
    if (e.key !== 'Tab') return;
    e.preventDefault();
    const s = ta.selectionStart, en = ta.selectionEnd, val = ta.value;
    if (!e.shiftKey && s === en) {
      ta.value = val.slice(0, s) + '  ' + val.slice(en);
      ta.selectionStart = ta.selectionEnd = s + 2;
    } else {
      // 选区/Shift：按行加减缩进
      const ls = val.lastIndexOf('\n', s - 1) + 1;
      const seg = val.slice(ls, en);
      let rep;
      if (e.shiftKey) {
        rep = seg.replace(/^( {1,2}|\t)/gm, '');
      } else {
        rep = seg.replace(/^/gm, '  ');
      }
      ta.value = val.slice(0, ls) + rep + val.slice(en);
      ta.selectionStart = ls;
      ta.selectionEnd = ls + rep.length;
    }
    render();
  });
  render();
}

function editorValue(id) { return document.getElementById(id + '_t').value; }

const pageFindState = { target:null, matches:[], index:-1 };
function currentFindTarget() {
  const drawer = [...document.querySelectorAll('.drawer.open')].at(-1);
  if (!drawer) return null;
  const active = document.activeElement;
  if (drawer.contains(active) && active.matches?.('.ced-ta,#machineFilesContent')) return active;
  const preferred = drawer.id === 'terminalDrawer' ? '#terminalOutput' : drawer.id === 'dbDrawer' ? '#dbResult' : '#ngEditOut,#ngExecOutput,[data-copy-source]';
  const output = drawer.querySelector(preferred);
  if (output?.textContent?.trim() && output.getClientRects().length) return output;
  if (drawer.contains(active) && active.matches?.('textarea,input:not([type=checkbox])')) return active;
  return drawer.querySelector('.ced-ta,textarea:not([readonly]),[data-copy-source]') || null;
}
function openPageFind() {
  const bar = document.getElementById('pageFind'), scope = document.getElementById('pageFindScope');
  pageFindState.target = currentFindTarget();
  scope.querySelector('option[value=current]').disabled = !pageFindState.target;
  scope.value = pageFindState.target ? 'current' : 'page';
  bar.hidden = false;
  const input = document.getElementById('pageFindInput'); input.focus(); input.select();
  pageFindChanged();
}
function closePageFind() {
  document.getElementById('pageFind').hidden = true;
  if (pageFindState.target?.isConnected && pageFindState.target.matches?.('textarea,input')) pageFindState.target.focus();
}
function pageFindMatches(text, query) {
  const matches = [], lower = text.toLocaleLowerCase(), needle = query.toLocaleLowerCase();
  for (let offset = 0; offset < lower.length && matches.length < 1000;) {
    const index = lower.indexOf(needle, offset);
    if (index < 0) break;
    matches.push(index); offset = index + Math.max(1, needle.length);
  }
  return matches;
}
function pageFindSelectText(target, start, length) {
  if ('value' in target) { target.focus(); target.setSelectionRange(start, start + length); return; }
  const walker = document.createTreeWalker(target, NodeFilter.SHOW_TEXT);
  const range = document.createRange();
  let offset = 0, first = null, last = null;
  while (walker.nextNode()) {
    const node = walker.currentNode, end = offset + node.textContent.length;
    if (!first && start < end) first = [node, start - offset];
    if (first && start + length <= end) { last = [node, start + length - offset]; break; }
    offset = end;
  }
  if (!first || !last) return;
  range.setStart(...first); range.setEnd(...last);
  const selection = window.getSelection(); selection.removeAllRanges(); selection.addRange(range);
  first[0].parentElement?.scrollIntoView({block:'center',inline:'nearest'});
}
function pageFindChanged() {
  const query = document.getElementById('pageFindInput').value, status = document.getElementById('pageFindStatus');
  pageFindState.index = -1; pageFindState.matches = [];
  if (!query) { status.textContent = ''; return; }
  if (document.getElementById('pageFindScope').value === 'page') { pageFindNext(1, true); return; }
  if (!pageFindState.target?.isConnected) pageFindState.target = currentFindTarget();
  if (!pageFindState.target) { status.textContent = '无内容'; return; }
  pageFindState.matches = pageFindMatches('value' in pageFindState.target ? pageFindState.target.value : pageFindState.target.textContent, query);
  pageFindNext(1, true);
}
function pageFindScopeChanged() {
  if (document.getElementById('pageFindScope').value === 'current') pageFindState.target = currentFindTarget();
  pageFindChanged();
}
function pageFindNext(direction = 1, fresh = false) {
  const query = document.getElementById('pageFindInput').value, status = document.getElementById('pageFindStatus');
  if (!query) { status.textContent = ''; return; }
  if (document.getElementById('pageFindScope').value === 'page') {
    if (fresh) window.getSelection()?.removeAllRanges();
    status.textContent = typeof window.find === 'function' && window.find(query, false, direction < 0, true, false, false, false) ? '已定位' : '未找到';
    return;
  }
  if (!pageFindState.matches.length) { status.textContent = '未找到'; return; }
  pageFindState.index = fresh ? direction < 0 ? pageFindState.matches.length - 1 : 0 : (pageFindState.index + direction + pageFindState.matches.length) % pageFindState.matches.length;
  pageFindSelectText(pageFindState.target, pageFindState.matches[pageFindState.index], query.length);
  status.textContent = `${pageFindState.index + 1}/${pageFindState.matches.length}`;
}
function pageFindKeydown(event) {
  if (event.key !== 'Enter') return;
  event.preventDefault(); pageFindNext(event.shiftKey ? -1 : 1);
}
document.addEventListener('keydown', event => {
  if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 'f') {
    event.preventDefault(); event.stopImmediatePropagation(); openPageFind();
  } else if (event.key === 'Escape' && !document.getElementById('pageFind').hidden) {
    event.preventDefault(); event.stopImmediatePropagation(); closePageFind();
  }
}, true);

// ---- 浏览器端 zip 打包（压缩上传用，无第三方库）----
const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xEDB88320 ^ (c >>> 1) : c >>> 1;
    t[i] = c >>> 0;
  }
  return t;
})();

function crc32(buf) {
  let c = 0xFFFFFFFF;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xFF] ^ (c >>> 8);
  return (c ^ 0xFFFFFFFF) >>> 0;
}

async function buildZip(files, relFn, onProgress) {
  const enc = new TextEncoder();
  const parts = [], central = [];
  let offset = 0, done = 0;
  for (const f of files) {
    const nameBytes = enc.encode(relFn(f).replace(/\\/g, '/'));
    const data = new Uint8Array(await f.arrayBuffer());
    const crc = crc32(data);
    let method = 0, comp = data;
    if (typeof CompressionStream !== 'undefined') {
      try {
        const cs = new Blob([data]).stream().pipeThrough(new CompressionStream('deflate-raw'));
        const c2 = new Uint8Array(await new Response(cs).arrayBuffer());
        if (c2.length < data.length) { comp = c2; method = 8; }
      } catch (e) {}
    }
    const lh = new DataView(new ArrayBuffer(30));
    lh.setUint32(0, 0x04034b50, true);
    lh.setUint16(4, 20, true);
    lh.setUint16(6, 0x0800, true);
    lh.setUint16(8, method, true);
    lh.setUint32(14, crc, true);
    lh.setUint32(18, comp.length, true);
    lh.setUint32(22, data.length, true);
    lh.setUint16(26, nameBytes.length, true);
    parts.push(lh.buffer, nameBytes, comp);
    central.push({ nameBytes, crc, comp: comp.length, uncomp: data.length, method, offset });
    offset += 30 + nameBytes.length + comp.length;
    done++;
    if (onProgress) onProgress(done, files.length);
  }
  const cdParts = [];
  let cdSize = 0;
  for (const c of central) {
    const ch = new DataView(new ArrayBuffer(46));
    ch.setUint32(0, 0x02014b50, true);
    ch.setUint16(4, 20, true);
    ch.setUint16(6, 20, true);
    ch.setUint16(8, 0x0800, true);
    ch.setUint16(10, c.method, true);
    ch.setUint32(16, c.crc, true);
    ch.setUint32(20, c.comp, true);
    ch.setUint32(24, c.uncomp, true);
    ch.setUint16(28, c.nameBytes.length, true);
    ch.setUint32(42, c.offset, true);
    cdParts.push(ch.buffer, c.nameBytes);
    cdSize += 46 + c.nameBytes.length;
  }
  const eocd = new DataView(new ArrayBuffer(22));
  eocd.setUint32(0, 0x06054b50, true);
  eocd.setUint16(8, central.length, true);
  eocd.setUint16(10, central.length, true);
  eocd.setUint32(12, cdSize, true);
  eocd.setUint32(16, offset, true);
  return new Blob([...parts, ...cdParts, eocd.buffer], { type: 'application/zip' });
}

// 文件夹上传方式：zip=打包一次传输后解压；files=逐个上传
function upMode() { try { return localStorage.getItem('jp_up_mode') || 'zip'; } catch (e) { return 'zip'; } }
function setUpMode(v) { try { localStorage.setItem('jp_up_mode', v); } catch (e) {} }
function upModeSel() {
  const m = upMode();
  return `<select onchange="setUpMode(this.value)" title="文件夹上传方式：压缩=打包成 zip 一次传输后在目标机器解压（文件多时快得多）；逐个=每个文件单独传输并各自 .bak">
    <option value="zip" ${m === 'zip' ? 'selected' : ''}>压缩上传</option>
    <option value="files" ${m === 'files' ? 'selected' : ''}>逐个上传</option>
  </select>`;
}

async function zipUpload(url, files, relFn, extraFields, label) {
  progIndet(`正在打包 ${files.length} 个文件…`);
  const blob = await buildZip(files, relFn, (d, t) => progShow(`打包中 ${label}`, Math.round(d / t * 100), 0, 0));
  const fd = new FormData();
  for (const k in extraFields) fd.append(k, extraFields[k]);
  fd.append('extract', '1');
  fd.append('file', new File([blob], 'folder.zip'));
  return uploadWithProgress(url, fd, label);
}
