// ---- 共用的懒加载目录树（服务文件、前端目录、反向代理配置目录、机器文件）----
// Each tree keeps per-target state { expanded: Set, dirs: Map, legacy }. A
// directory is { entries, loaded, busy, error, limited, next, ticket }; the
// ticket discards responses superseded by a newer request or target change.
// Callers describe their tree with:
//   state(target)            per-target state object
//   current(target)          target still open (checked before and after I/O)
//   render(target)           redraw after state changes
//   query(target, path, n)   URLSearchParams for GET {base}/files
//   fetchPage(target, path, n)  optional: fetch one page another way; then
//   acceptPage(dir, data, path, more)  must store it (no tree/path checks)
//   check(data, target)      optional extra validation; throw to reject
//   upgradeHint              error shown when the Agent returns another path
//   errorNeedsCurrent        record errors only while still current
//   clearRootError           a successful root load clears state.error
//   active(target)           refresh-expanded may continue
//   skipLinks                do not descend into symlinked directories

function treeDirectory(state, path) {
  if (!state.dirs.has(path)) state.dirs.set(path, { entries: [], loaded: false, busy: false, error: null, limited: false, next: 0, ticket: 0 });
  return state.dirs.get(path);
}

function sortedWebTreeEntries(entries) {
  return [...new Map(entries.map(entry => [entry.name, entry])).values()].sort((a, b) => Number(!!b.is_dir) - Number(!!a.is_dir) || a.name.localeCompare(b.name, undefined, { numeric: true }));
}

function removeTreeEntry(state, path, directory = false) {
  const parent = path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '';
  const entries = state.dirs.get(parent);
  if (entries) entries.entries = entries.entries.filter(file => file.name !== path);
  if (directory) {
    for (const expanded of state.expanded) if (expanded === path || expanded.startsWith(path + '/')) state.expanded.delete(expanded);
    for (const key of state.dirs.keys()) if (key === path || key.startsWith(path + '/')) state.dirs.delete(key);
  }
}

// treeAcceptPage keeps only direct children of path from one listing page.
function treeAcceptPage(directory, data, path, append) {
  const prefix = path ? path + '/' : '';
  const files = (Array.isArray(data.files) ? data.files : []).filter(file => {
    if (!file || typeof file.name !== 'string' || !file.name.startsWith(prefix)) return false;
    const leaf = file.name.slice(prefix.length);
    return leaf && leaf !== '.' && leaf !== '..' && !leaf.includes('/') && !leaf.includes('\\');
  });
  directory.entries = sortedWebTreeEntries((append ? directory.entries : []).concat(files));
  directory.loaded = true; directory.error = null; directory.limited = !!data.limited;
  directory.next = Number.isSafeInteger(data.next_offset) && data.next_offset >= 0 ? data.next_offset : 0;
  if (directory.limited && directory.next <= (Number(data.offset) || 0)) {
    directory.limited = false; directory.error = '目录分页信息无效，请刷新后重试。';
  }
}

// Older Agents return a depth-limited flat list. Rebuild its known structure,
// and never mistake it for a lazy child response.
function treeAcceptLegacyList(state, files) {
  state.dirs = new Map();
  treeDirectory(state, '').loaded = true;
  for (const file of Array.isArray(files) ? files : []) {
    if (!file || typeof file.name !== 'string') continue;
    const parts = file.name.split('/');
    if (parts.some(part => !part || part === '.' || part === '..' || part.includes('\\'))) continue;
    let parent = '';
    parts.forEach((part, i) => {
      const path = parent ? parent + '/' + part : part, directory = treeDirectory(state, parent);
      directory.loaded = true;
      directory.entries.push(i < parts.length - 1 ? { name: path, is_dir: true } : file);
      parent = path;
    });
  }
  state.dirs.forEach(directory => { directory.entries = sortedWebTreeEntries(directory.entries); });
}

async function loadTreeDirectory(tree, target, path, more = false) {
  if (!tree.current(target)) return;
  const state = tree.state(target), directory = treeDirectory(state, path);
  if (state.legacy || directory.busy) return;
  const offset = more ? directory.next : 0, ticket = ++directory.ticket;
  directory.busy = true; directory.error = null; tree.render(target);
  try {
    const data = await (tree.fetchPage ? tree.fetchPage(target, path, offset) : api('GET', `${target.base}/files?${tree.query(target, path, offset)}`));
    if (ticket !== directory.ticket || !tree.current(target)) return;
    if (tree.acceptPage) tree.acceptPage(directory, data, path, more);
    else {
      if (!data || data.tree !== true || data.path !== path) throw new Error(tree.upgradeHint);
      if (tree.check) tree.check(data, target);
      treeAcceptPage(directory, data, path, more);
    }
    if (!path && tree.clearRootError) state.error = null;
  } catch (e) { if (ticket === directory.ticket && (!tree.errorNeedsCurrent || tree.current(target))) directory.error = e.message; }
  finally { if (ticket === directory.ticket) directory.busy = false; tree.render(target); }
}

async function refreshExpandedTree(tree, target, path = '') {
  if (!tree.active(target)) return;
  const state = tree.state(target);
  if (state.legacy) return;
  for (const file of treeDirectory(state, path).entries) {
    if (!file.is_dir || (tree.skipLinks && file.is_link) || !state.expanded.has(file.name) || !tree.active(target)) continue;
    await loadTreeDirectory(tree, target, file.name);
    await refreshExpandedTree(tree, target, file.name);
  }
}
