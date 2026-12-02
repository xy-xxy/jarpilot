// Run: node scripts/test-jar-batch-ui.js
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const setup = `<script>
window.batchTest = { uploads: [], alerts: [] };
window.confirm = () => true;
window.alert = message => batchTest.alerts.push(message);
const node = { id:'n1', name:'First', online:true, safe_deploy:true, group_id:'g1', services:[
  { name:'alpha', jar:'/apps/alpha.jar', kind:'jar' },
  { name:'beta', jar:'/apps/beta.jar', kind:'jar' },
  { name:'gamma', jar:'/apps/gamma.jar', kind:'jar' }
] };
const other = { id:'n2', name:'Second', online:true, safe_deploy:true, group_id:'g1', services:[{ name:'alpha', jar:'/apps/alpha.jar', kind:'jar' }] };
// The same service in another group and on ungrouped machines.
const elsewhere = { id:'n3', name:'Third', online:true, safe_deploy:true, group_id:'g2', services:[{ name:'alpha', jar:'/apps/alpha.jar', kind:'jar' }] };
const rootA = { id:'n4', name:'RootA', online:true, safe_deploy:true, group_id:'', services:[{ name:'alpha', jar:'/apps/alpha.jar', kind:'jar' }] };
const rootB = { id:'n5', name:'RootB', online:true, safe_deploy:true, group_id:'', services:[{ name:'alpha', jar:'/apps/alpha.jar', kind:'jar' }] };
const response = data => ({ ok:true, status:200, text:async()=>JSON.stringify(data) });
window.fetch = async (url, options={}) => {
  if (url === '/api/me') return response({role:'admin'});
  if (url === '/api/nodes') return response([node, other, elsewhere, rootA, rootB]);
  if (url === '/api/node-groups') return response({groups:[{id:'g1',name:'黑河'},{id:'g2',name:'绥化'}]});
  if (url === '/api/server/info') return response({version:'0.60.2',sysinfo:{},upgrade:{supported:false}});
  if (url === '/api/dial') return response({endpoints:[]});
  if (url.endsWith('/remote-web')) return response({links:[]});
  if (url.endsWith('/nginx')) return response({configured:false});
  if (url.endsWith('/jdks')) return response({jdks:[]});
  if (url.endsWith('/db')) return response({conns:[]});
  if (url.endsWith('/sysinfo')) return response({});
  if (url.endsWith('/backups')) return response({backups:[]});
  if (url.includes('/files')) return response({files:[]});
  throw new Error('unexpected API ' + (options.method || 'GET') + ' ' + url);
};
</script>`;
const run = `<script>
(async () => {
  const assert = (ok, message) => { if (!ok) throw new Error(message); };
  const tick = () => new Promise(resolve => setTimeout(resolve, 0));
  uploadWithProgress = (url, data) => new Promise(resolve => batchTest.uploads.push({url, data, resolve}));
  await refresh(); await tick(); selNode('n1'); await openUpdate('alpha');
  assert(!document.getElementById('jarVerifyHealth').checked,'JAR deployment unexpectedly waits for health by default');
  document.getElementById('jarVerifyHealth').checked=true;document.getElementById('jarVerifyHealth').dispatchEvent(new Event('change'));renderUpd();
  assert(document.getElementById('jarVerifyHealth').checked,'optional health verification was lost on refresh');
  document.getElementById('jarVerifyHealth').checked=false;document.getElementById('jarVerifyHealth').dispatchEvent(new Event('change'));
  const input = document.getElementById('u_jar');
  assert(input.multiple, 'JAR picker is not multiple');
  const transfer = new DataTransfer();
  for (const name of ['alpha-1.2.3.jar', 'unmatched-build.jar', 'gamma.jar']) transfer.items.add(new File(['jar bytes'], name));
  jarPickerTarget = { node:'n1', service:'alpha' };
  input.files = transfer.files; input.dispatchEvent(new Event('change'));
  assert(jarBatchMappings[0].service === 'alpha' && jarBatchMappings[1].service === '' && jarBatchMappings[2].service === 'gamma', 'automatic matching was not conservative');
  const selects = [...document.querySelectorAll('.jar-map-select')];
  assert(selects.length === 3 && !document.querySelector('.jt'), 'mapping rows or multi-node controls incorrect');
  selects[1].value = 'beta'; selects[1].dispatchEvent(new Event('change'));
  renderUpd();
  assert(document.querySelectorAll('.jar-map-select')[1].value === 'beta' && input.files.length === 3, 'refresh lost manual mapping or selected files');
  document.querySelectorAll('.jar-map-select')[1].value = 'alpha';
  document.querySelectorAll('.jar-map-select')[1].dispatchEvent(new Event('change'));
  await deployJar();
  assert(batchTest.uploads.length === 0, 'duplicate service mapping started an upload');
  document.querySelectorAll('.jar-map-select')[1].value = 'beta';
  document.querySelectorAll('.jar-map-select')[1].dispatchEvent(new Event('change'));
  const extraTarget = document.querySelector('.jar-batch-target-row input[value="n2"]');
  assert(extraTarget, 'same-service target on another machine is unavailable');
  assert([...document.querySelectorAll('.jar-batch-target-row input')].map(box => box.value).join() === 'n2', 'batch targets left the source machine group');
  assert(document.getElementById('jar_batch_targets_0').textContent.includes('同组'), 'batch target summary does not say same group');
  extraTarget.checked = true; extraTarget.dispatchEvent(new Event('change'));
  renderUpd();
  assert(document.querySelector('.jar-batch-target-row input[value="n2"]').checked, 'refresh lost per-file machine selection');
  nodes.find(n => n.id === 'n2').group_id = 'g2';
  await deployJar();
  assert(batchTest.uploads.length === 0, 'batch JAR went to a machine that left the group');
  nodes.find(n => n.id === 'n2').group_id = 'g1';
  const pending = deployJar();
  assert(batchTest.uploads.length === 1 && batchTest.uploads[0].url === '/api/nodes/n1/services/alpha/jar?restart=1&verify=0', 'first JAR target incorrect');
  assert(batchTest.uploads[0].data.get('file').name === 'alpha-1.2.3.jar', 'first selected file changed');
  assert(batchTest.uploads[0].data.get('targets') === 'n2', 'first JAR did not include selected same-service machine');
  selNode('n2');
  batchTest.uploads[0].resolve({ results:[{ok:true,node:'n1'},{ok:true,node:'n2'}] }); await tick();
  assert(batchTest.uploads.length === 2 && batchTest.uploads[1].url === '/api/nodes/n1/services/beta/jar?restart=1&verify=0', 'second target followed current node instead of original mapping');
  batchTest.uploads[1].resolve({ results:[{ok:false,error:'验收失败'}] }); await pending;
  assert(batchTest.uploads.length === 2 && batchTest.alerts.some(message => message.includes('未开始 1 项') && message.includes('验收失败')), 'failed batch continued or hid failure');
  selNode('n1');await openUpdate('alpha');
  const one=new DataTransfer();one.items.add(new File(['jar bytes'],'alpha.jar'));jarPickerTarget={node:'n1',service:'alpha'};input.files=one.files;input.dispatchEvent(new Event('change'));
  document.getElementById('jarVerifyHealth').checked=true;document.getElementById('jarVerifyHealth').dispatchEvent(new Event('change'));
  const checked=deployJar();
  assert(batchTest.uploads.length===3&&batchTest.uploads[2].url==='/api/nodes/n1/services/alpha/jar?restart=1&verify=1','optional health check was not submitted');
  batchTest.uploads[2].resolve({results:[{ok:true,verified:true}]});await checked;
  // One JAR: the same-name service is offered only on machines of this group.
  input.files=one.files;input.dispatchEvent(new Event('change'));
  assert([...document.querySelectorAll('.jt')].map(box => box.value).join()==='n2','single JAR targets left the source machine group');
  assert(document.getElementById('updBody').textContent.includes('同时部署到同一分组（黑河）其它机器的同名服务'),'single JAR targets do not name the group');
  // A machine moved to another group meanwhile is not deployed to.
  document.querySelector('.jt[value="n2"]').checked=true;other.group_id='g2';nodes.find(n=>n.id==='n2').group_id='g2';
  await deployJar();
  assert(batchTest.uploads.length===3,'JAR went to a machine that left the group');
  other.group_id='g1';nodes.find(n=>n.id==='n2').group_id='g1';
  // Ungrouped machines are deployed one by one.
  for (const id of ['n4','n5']) {
    selNode(id);await openUpdate('alpha');jarPickerTarget={node:id,service:'alpha'};input.files=one.files;input.dispatchEvent(new Event('change'));
    assert(!document.querySelector('.jt')&&!document.getElementById('updBody').textContent.includes('同时部署到'),'ungrouped machine offered other machines: '+id);
  }
  applyPageRefresh(0); if (svTimer) clearInterval(svTimer); if (updTimer) clearInterval(updTimer);
  document.documentElement.dataset.jarBatchTest='PASS';
})().catch(error => { document.documentElement.dataset.jarBatchTest='FAIL'; const pre=document.createElement('pre'); pre.id='jar-batch-error'; pre.textContent=error.stack; document.body.appendChild(pre); });
</script>`;
const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-jar-batch-'));
(async () => {
  try {
    const page = path.join(temp, 'test.html');
    fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--dump-dom','--virtual-time-budget=5000','file://'+page]);
      let stdout='', stderr=''; const timer=setTimeout(()=>child.kill(),15000);
      child.stdout.on('data', data=>stdout+=data); child.stderr.on('data', data=>stderr+=data);
      child.on('error',reject); child.on('close',()=>{clearTimeout(timer);resolve({stdout,stderr});});
    });
    if (!result.stdout.includes('data-jar-batch-test="PASS"')) {
      const failure=result.stdout.match(/<pre id="jar-batch-error">([\s\S]*?)<\/pre>/);
      throw new Error(failure ? failure[1] : result.stderr || 'JAR batch UI test did not finish');
    }
    console.log('PASS: multiple JAR mapping, refresh, duplicate guard, sequential bound targets, stop on failure');
  } finally { fs.rmSync(temp,{recursive:true,force:true,maxRetries:10,retryDelay:100}); }
})().catch(error=>{console.error(error);process.exitCode=1});
