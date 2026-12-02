// node scripts/test-role-buttons-ui.js: every button a role is shown is one the
// server lets that role use (and buttons the server allows are not hidden).
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
const reply=data=>({ok:true,status:200,text:async()=>JSON.stringify(data)});
window.fetch=async(url,options={})=>{
  if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin',csrf:'token',all_nodes:'true'});
  if(url==='/api/nodes')return reply([
    {id:'n1',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.67.1',machine_env:true,system_time:true,terminal_exec:true,disk_mount:true,reboot_control:true,services:[]},
    {id:'n2',name:'Offline',online:false,os:'linux',arch:'amd64',version:'0.67.1',services:[]}]);
  if(url==='/api/node-groups')return reply({groups:[]});
  if(url==='/api/server/info')return reply({version:'0.67.1',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return reply({endpoints:[]});
  if(url.endsWith('/jdks'))return reply({jdks:[]});
  if(url.endsWith('/db'))return reply({conns:[]});
  if(url.endsWith('/nginx'))return reply({configured:false});
  if(url==='/api/operations')return reply({active:[],recent:[],upgrade:{state:'idle'}});
  return reply({});
};
try{localStorage.clear();sessionStorage.clear()}catch(e){}
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)},tick=()=>new Promise(resolve=>setTimeout(resolve,0)),el=id=>document.getElementById(id);
  await refresh();await tick();
  const developer='machine.add,service.add,service.add.nacos,service.add.cache,service.add.storage,service.add.container,service.add.tomcat,service.add.existing,service.edit,service.control,service.jar,service.file,service.backup,service.logs,service.console,release.rollback,monitoring.ack,database.manage,database.query,proxy.manage';
  const as=(role,actions,menus,all=true)=>{myRole=role;myRoleID=role;myRoleActions=new Set(actions.split(',').filter(Boolean));myRoleMenus=menus?new Set(menus.split(',')):null;myAllNodes=all;};
  const button=(onclick,attrs={})=>{const b=document.createElement('button');b.setAttribute('onclick',onclick);for(const [k,v] of Object.entries(attrs))b.setAttribute(k,v);return b;};
  const shown=b=>{const box=document.createElement('div');box.appendChild(b);applyRoleControlVisibility(box);return !b.dataset.roleHidden;};

  // The onclick table: start/stop pass the service name first; reads are not hidden.
  assert(roleControlAction(button('act("svc",\\'stop\\')'))==='service.control','service stop not tied to its operation');
  assert(roleControlAction(button("ngQuick('test')"))==='proxy.manage','proxy test not tied to its operation');
  assert(roleControlAction(button('compareFile("a")'))==='service.file'&&roleControlAction(button("editCfg('conf/a','')"))==='service.file','file reads not tied to uploading files');
  as('viewer','service.control','services,files');
  assert(shown(button('act("svc",\\'stop\\')'))&&!shown(button('removeSvc("svc")')),'stop hidden from service.control, or delete shown without service.edit');
  as('viewer','service.logs','services,files');
  assert(!shown(button('act("svc",\\'start\\')')),'start shown without service.control');
  assert(shown(button('serviceFileTreeAction(this)',{'data-role-action':''})),'browsing a file tree hidden');
  as('viewer','service.backup','services,files');
  assert(shown(button('doRollback("a.jar")')),'JAR rollback hidden from managing backups');
  as('viewer','database.query','database');
  assert(shown(button('dbConnectionAction(this)')),'opening a connection hidden from a query-only role');

  // The developer role edits services and connections but may not delete them, and runs SQL only.
  as('developer',developer,'dashboard,machines,monitoring,services,files,releases,database,proxy,jdk,logs');
  assert(!canRemoveService()&&!dbCanRemoveConnection(),'developer offered deleting');
  assert(!dbCanRunConsole('redis')&&dbCanRunConsole('mysql'),'developer console not limited to SQL');
  // Its machine list: label (adding machines) but not remove.
  renderNodes();
  assert(document.querySelector('.ednode[data-node-id="n1"]')&&!document.querySelector('.rmnode'),'developer node icons wrong');

  // A custom role on the viewer base: granted operations show their buttons.
  as('viewer','monitoring.ack,release.rollback,machine.env,machine.time','dashboard,machines,monitoring,releases,operations');
  assert(canAckEvents()&&canRollbackReleases()&&canReadOperations(),'granted alert, rollback or operations hidden');
  renderNodes();assert(!document.querySelector('.ednode'),'label shown without adding machines');
  selNode('n1');await tick();
  assert(el('machineEnvBtn')&&el('systemTimeBtn')&&!el('machineRebootBtn')&&!el('terminalBtn'),'machine tools do not follow their operations');
  // Rolling back a release that touched machines the account cannot see is not offered.
  releaseItems=[{id:'r1',time:new Date().toISOString(),service:'app',file:'a.jar',size:1024,sha256:'ab',user:'ops',targets:[{node:'n1',ok:true,backup:'b'}],partial:true}];
  renderReleases();
  assert(el('releaseBody').textContent.includes('含无权机器')&&!el('releaseBody').querySelector('[onclick^="rollbackRelease"]'),'partial release offers rollback');
  releaseItems[0].partial=false;renderReleases();
  assert(el('releaseBody').querySelector('[onclick^="rollbackRelease"]'),'full release lost rollback');

  // Child servers: managers seeing every machine only.
  as('manager','','',false);assert(!canSeeChildren(),'limited manager sees child servers');
  as('manager','','',true);assert(canSeeChildren(),'manager lost child servers');
  as('viewer','machine.reboot','machines');assert(!canSeeChildren(),'custom role sees child servers');

  // Cross-machine work stays within one controller.
  assert(nodeOwner('n1')===''&&nodeOwner('c1~n1')==='c1'&&nodeOwner('c1~c2~n1')==='c1~c2','machine owner wrong');
  const shownNodes=nodes;nodes=[{id:'n1',online:true,group_id:'g1'},{id:'c1~n3',online:true,group_id:'g1'}];
  assert(jarSyncTarget({id:'n3',online:true,group_id:'g1'},'n1')&&!jarSyncTarget({id:'c1~n3',online:true,group_id:'g1'},'n1')&&!jarSyncTarget({id:'c1~n4',online:true,group_id:'g1'},'c1~n3'),'JAR sync crosses controllers');
  nodes=shownNodes;
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  document.documentElement.dataset.roleButtonsTest='PASS';
})().catch(error=>{document.documentElement.dataset.roleButtonsTest='FAIL';const p=document.createElement('pre');p.id='role-buttons-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-role-buttons-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(dir,'profile'),'--virtual-time-budget=8000','--dump-dom','file://'+page], {timeout:25000,maxBuffer:12<<20}, (error,stdout,stderr)=>{
  try {
    if(error||!stdout.includes('data-role-buttons-test="PASS"'))throw Error((stdout.match(/<pre id="role-buttons-error">([\s\S]*?)<\/pre>/)||[])[1]||error?.message||stderr||'role buttons test did not finish');
    console.log('PASS: role buttons follow the server: start/stop, file reads, rollback, delete, Redis console, node icons, machine tools, alerts, partial releases, child servers, cross-controller targets');
  } catch(failure){console.error(failure.message);process.exitCode=1;}
  finally{fs.rmSync(dir,{recursive:true,force:true});}
});
