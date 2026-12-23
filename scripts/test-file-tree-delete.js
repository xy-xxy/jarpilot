// node scripts/test-file-tree-delete.js
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const html = require('./lib/ui-page').indexHtml();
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
let timeRefreshes = 0;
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
  // The service list re-reads the node list so its last-update times follow the deletion.
  refreshServiceTimes: () => { timeRefreshes++; },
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
  assert.strictEqual(timeRefreshes, 1);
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
  await checkServiceFileUpload();
  console.log('PASS: file deletion keeps other tree branches expanded; service file uploads refresh times');
})().catch(error => { console.error(error); process.exitCode = 1; });

// Uploading files into the service directory re-reads the last-update times
// once at least one file arrived.
async function checkServiceFileUpload() {
  const match = html.match(/document\.getElementById\('pushFiles'\)\.addEventListener\('change', async e => \{[\s\S]*?\n\}\);\n/);
  assert(match, 'missing the service file upload handler');
  let handler = null, refreshes = 0, failAt = -1, sent = 0;
  const upload = {
    updSvc: 'app',
    svcBase: name => '/api/nodes/n1/services/' + name,
    pushFile: async () => { if (sent++ === failAt) throw new Error('disk full'); },
    toast: () => {},
    loadUpdData: () => {},
    progHide: () => {},
    refreshServiceTimes: () => { refreshes++; },
    document: { getElementById: id => ({ addEventListener: (type, fn) => { assert.strictEqual(id + ':' + type, 'pushFiles:change'); handler = fn; } }) }
  };
  vm.createContext(upload);
  vm.runInContext(match[0], upload);
  const pick = count => handler({ target: { files: Array.from({ length: count }, (_, i) => ({ name: 'f' + i })) } });
  await pick(2);
  assert.strictEqual(refreshes, 1, 'a finished upload did not refresh the times');
  sent = 0; failAt = 0; await pick(2);
  assert.strictEqual(refreshes, 1, 'an upload that sent nothing refreshed the times');
  sent = 0; failAt = 1; await pick(2);
  assert.strictEqual(refreshes, 2, 'a partly finished upload did not refresh the times');
  await pick(0);
  assert.strictEqual(refreshes, 2, 'an empty pick refreshed the times');
}
