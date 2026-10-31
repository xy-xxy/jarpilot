// node scripts/test-file-tree-delete.js
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const fn = name => {
  const match = html.match(new RegExp(`(?:async )?function ${name}\\([\\s\\S]*?\\n}\\n`));
  assert(match, `missing function ${name}`);
  return match[0];
};
const state = {
  expanded: new Set(['conf', 'conf/nested', 'other']),
  dirs: new Map([
    ['', { entries: [{name:'conf',is_dir:true},{name:'other',is_dir:true}] }],
    ['conf', {entries:[{name:'conf/app.yml'},{name:'conf/nested',is_dir:true}]}],
    ['conf/nested', {entries:[{name:'conf/nested/child.yml'}]}],
    ['other', {entries:[{name:'other/stay.yml'}]}]
  ])
};
let renders = 0;
let fullRefreshes = 0;
const target = {base:'/api/nodes/n1/services/app',scope:'',label:'node'};
const context = {
  confirm: () => true,
  api: async () => ({}),
  toast: () => {},
  cfgTarget: () => target,
  cfgTargetIsCurrent: () => true,
  currentServiceFileTarget: () => target,
  serviceFileTreeState: () => state,
  renderServiceFileTree: () => { renders++; },
  webTreeState: () => state,
  renderWebFileTree: () => { renders++; },
  loadUpdData: () => { fullRefreshes++; },
  ngTarget: () => target,
  ngTreeEntry: (_, filePath) => [...state.dirs.values()].flatMap(dir => dir.entries).find(file => file.name === filePath),
  ngCanWrite: () => true,
  ngView: 'main',
  ngTargetIsCurrent: () => true,
  ngTreeState: () => state,
  renderNgFileTree: () => { renders++; },
  ngRefreshFiles: () => { fullRefreshes++; }
};
vm.createContext(context);
vm.runInContext([fn('removeTreeEntry'), fn('delCfg'), fn('ngDelFile')].join('\n'), context);

(async () => {
  await context.delCfg('conf/app.yml', '', null);
  assert(!state.dirs.get('conf').entries.some(file => file.name === 'conf/app.yml'));
  assert(state.expanded.has('conf/nested') && state.expanded.has('other'));
  await context.ngDelFile('conf/nested/child.yml');
  assert(!state.dirs.get('conf/nested').entries.length);
  assert(state.expanded.has('conf/nested') && state.expanded.has('other'));
  context.removeTreeEntry(state, 'conf/nested', true);
  assert(!state.expanded.has('conf/nested') && state.expanded.has('conf') && state.expanded.has('other'));
  assert(state.dirs.has('other') && !state.dirs.has('conf/nested'));
  assert.strictEqual(renders, 2);
  assert.strictEqual(fullRefreshes, 0);
  console.log('PASS: file deletion keeps other tree branches expanded');
})().catch(error => { console.error(error); process.exitCode = 1; });
