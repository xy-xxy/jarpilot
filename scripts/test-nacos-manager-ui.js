// node scripts/test-nacos-manager-ui.js: authenticated Nacos namespace/config UI.
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const setup = `<script>
window.nacosTest={calls:[],namespaces:[{id:'public',name:'public',desc:'',config_count:1},{id:'test',name:'Testing',desc:'demo',config_count:1}],configs:[{data_id:'app.yml',group:'DEFAULT_GROUP',type:'yaml',md5:'12345678901234567890123456789012'}],opened:''};
window.open=()=>({opener:null,location:{replace:url=>nacosTest.opened=url},close:()=>{}});
window.confirm=()=>true;
const reply=data=>({ok:true,status:200,text:async()=>JSON.stringify(data)});
window.fetch=async(url,options={})=>{
  const body=options.body?JSON.parse(options.body):null;nacosTest.calls.push({url,body,method:options.method||'GET'});
  if(url==='/api/me')return reply({role:'developer',username:'dev',csrf:'token'});
  if(url==='/api/nodes')return reply([{id:'n1',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.49.3',data_dir:'/agent',nacos_manage:true,services:[{name:'registry',kind:'nacos',nacos_major:3,health_target:'8848',state:'running',last_error:'signal: terminated',jar:'/agent/apps/registry/nacos/target/nacos-server.jar'}]}]);
  if(url==='/api/node-groups')return reply({groups:[]});
  if(url==='/api/server/info')return reply({version:'0.48.0',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return reply({endpoints:[]});
  if(url.endsWith('/nginx'))return reply({configured:false});
  if(url.endsWith('/jdks'))return reply({jdks:[]});
  if(url.endsWith('/db'))return reply({conns:[]});
  if(url.endsWith('/sysinfo'))return reply({});
  if(url==='/api/nodes/n1/services/registry/console')return reply({url:'http://console.example:17800/'});
  if(url==='/api/nodes/n1/services/registry/nacos'){
    if(!body||body.username!=='nacos'||body.password!=='secret')throw Error('Nacos credentials missing');
    if(body.op==='namespaces')return reply({namespaces:nacosTest.namespaces});
    if(body.op==='configs')return reply({configs:nacosTest.configs,total:nacosTest.configs.length,page:1});
    if(body.op==='config_get')return reply({content:'a: 1',type:'yaml',md5:'12345678901234567890123456789012'});
    if(body.op==='namespace_update'){nacosTest.namespaces[1].name=body.namespace_name;return reply({result:'ok'});}
    if(body.op==='namespace_delete'){nacosTest.namespaces=nacosTest.namespaces.filter(item=>item.id!==body.namespace_id);return reply({result:'ok'});}
    if(body.op==='config_publish'){nacosTest.configs[0].md5='new';return reply({result:'ok'});}
    if(body.op==='config_delete'){nacosTest.configs=[];return reply({result:'ok'});}
    return reply({result:'ok'});
  }
  throw Error('unexpected API '+url);
};
try{localStorage.clear();sessionStorage.clear()}catch(e){}
</script>`;
const run = `<script>(async()=>{
  const assert=(value,msg)=>{if(!value)throw Error(msg)},tick=()=>new Promise(resolve=>setTimeout(resolve,0)),el=id=>document.getElementById(id);
  await refresh();await tick();selNode('n1');await tick();
  assert(document.querySelector('[data-service="registry"] td[data-label="状态"] .tag')?.title==='signal: terminated','service exit reason was not shown on status hover');
  updNodeId='n1';updSvc='registry';editPath=null;editingSpec=false;editingProxy=false;renderUpd();
  assert(el('updBody').textContent.includes('命名空间、配置')&&!el('updBody').textContent.includes('前端文件'),'Nacos edit drawer still shows frontend files');
  assert(!document.querySelector('[data-nacos-service]'),'duplicate Nacos manager action is still in the service row');
  const consoleButton=document.querySelector('[data-console-service="registry"]');
  assert(consoleButton&&!consoleButton.disabled,'forward Agent without advertised console capability was incorrectly disabled');await openServiceConsole('registry');
  assert(nacosTest.opened==='http://console.example:17800/','native console did not open the Agent proxy URL');
  const button=[...el('updBody').querySelectorAll('button')].find(item=>item.textContent.includes('打开命名空间与配置管理'));
  assert(button,'Nacos manager action missing from edit drawer');button.click();
  el('nacAdminInitPassword').value='new-admin-password-123';await nacosInitializeAdmin();
  assert(nacosTest.calls.some(call=>call.body?.op==='admin_init'&&call.body.new_password==='new-admin-password-123'),'admin initialization was not sent');
  el('nacPassword').value='secret';await nacosManagerConnect();
  assert(nacosManageState.view==='namespaces'&&el('nacosManageBody').textContent.includes('Testing'),'authenticated namespace list missing');
  nacosEditNamespace('test');el('nacNsName').value='Renamed';await nacosSaveNamespace();
  assert(nacosTest.calls.some(call=>call.body?.op==='namespace_update'&&call.body.namespace_name==='Renamed'),'namespace edit not sent');
  await nacosManagerSwitch('configs');
  assert(el('nacosManageBody').textContent.includes('app.yml'),'config list missing');
  await nacosEditConfig('app.yml','DEFAULT_GROUP');el('nacContent').value='a: 2';await nacosPublishConfig();
  assert(nacosTest.calls.some(call=>call.body?.op==='config_publish'&&call.body.content==='a: 2'&&call.body.expected_md5==='12345678901234567890123456789012'),'config publish or revision missing');
  await nacosDeleteConfig('app.yml','DEFAULT_GROUP');
  assert(nacosTest.calls.some(call=>call.body?.op==='config_delete'),'config delete missing');
  await nacosManagerSwitch('namespaces');await nacosDeleteNamespace('test');
  assert(nacosTest.calls.some(call=>call.body?.op==='namespace_delete'&&call.body.namespace_id==='test'),'namespace delete missing');
  closeDrawers();assert(nacosManageState===null&&!el('nacosManageDrawer').classList.contains('open'),'credentials were kept after closing');
  nodes[0].services[0].state='stopped';renderMain();
  assert(document.querySelector('[data-console-service="registry"]')?.disabled && document.querySelector('[data-console-service="registry"]').title.includes('stopped'),'stopped Nacos did not explain why the native page is disabled');
  nodes[0].services[0].state='running';renderMain();
  myRole='viewer';renderMain();assert(!document.querySelector('[data-console-service]'),'viewer can open middleware consoles');
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  document.documentElement.dataset.nacosManagerTest='PASS';
})().catch(error=>{document.documentElement.dataset.nacosManagerTest='FAIL';const p=document.createElement('pre');p.id='nacos-manager-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-nacos-manager-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(chrome, ['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(dir,'profile'),'--virtual-time-budget=8000','--dump-dom','file://'+page], {timeout:25000,maxBuffer:12<<20}, (error,stdout,stderr)=>{
  try {
    if(error||!stdout.includes('data-nacos-manager-test="PASS"'))throw Error((stdout.match(/<pre id="nacos-manager-error">([\s\S]*?)<\/pre>/)||[])[1]||error?.message||stderr||'Nacos test did not finish');
    console.log('PASS: authenticated Nacos namespaces, config edit/publish/delete, and role boundary');
  } catch(failure){console.error(failure.message);process.exitCode=1;}
  finally{fs.rmSync(dir,{recursive:true,force:true});}
});
