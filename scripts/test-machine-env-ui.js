// node scripts/test-machine-env-ui.js: node-scoped managed-service environment UI.
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const setup = `<script>
window.envTest={calls:[],saved:null};
const envReply=data=>({ok:true,status:200,text:async()=>JSON.stringify(data)});
window.fetch=async(url,options={})=>{
  const body=options.body?JSON.parse(options.body):null;envTest.calls.push({url,body,method:options.method||'GET'});
  if(url==='/api/me')return envReply({role:'admin',username:'admin',csrf:'token'});
  if(url==='/api/nodes')return envReply([{id:'n1',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.51.0',machine_env:true,services:[]},{id:'n2',name:'Other',online:true,os:'linux',arch:'amd64',version:'0.51.0',machine_env:true,services:[]}]);
  if(url==='/api/node-groups')return envReply({groups:[]});
  if(url==='/api/server/info')return envReply({version:'0.51.0',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return envReply({endpoints:[]});
  if(url==='/api/nodes/n1/machine-env'&&(!options.method||options.method==='GET'))return envReply({values:{APP_PROFILE:'prod',JAVA_HOME:'/opt/jdk17'},revision:'r1'});
  if(url==='/api/nodes/n1/machine-env'&&options.method==='PUT'){envTest.saved=body;return envReply({values:body.values,revision:'r2'});}
  if(url.endsWith('/nginx'))return envReply({configured:false});
  if(url.endsWith('/jdks'))return envReply({jdks:[]});
  if(url.endsWith('/db'))return envReply({conns:[]});
  if(url.endsWith('/sysinfo'))return envReply({});
  throw Error('unexpected API '+url);
};
try{localStorage.clear();sessionStorage.clear()}catch(e){}
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)},tick=()=>new Promise(resolve=>setTimeout(resolve,0)),el=id=>document.getElementById(id);
  await refresh();await tick();selNode('n1');await tick();
  assert(el('machineEnvBtn')&&!el('machineEnvBtn').disabled,'machine environment button is unavailable');
  await openMachineEnv();
  assert(el('machineEnvDrawer').classList.contains('open')&&el('machineEnvText').value.includes('APP_PROFILE=prod'),'machine environment values were not loaded');
  el('machineEnvText').value='APP_PROFILE=staging\\nJAVA_HOME=/opt/jdk21';
  await saveMachineEnv();
  assert(envTest.saved&&envTest.saved.expected==='r1'&&envTest.saved.values.APP_PROFILE==='staging'&&envTest.saved.values.JAVA_HOME==='/opt/jdk21','machine environment save was not versioned');
  const writes=envTest.calls.filter(call=>call.method==='PUT').length;
  el('machineEnvText').value='BAD-NAME=value';await saveMachineEnv();
  assert(envTest.calls.filter(call=>call.method==='PUT').length===writes,'invalid variable name was submitted');
  selNode('n2');assert(!el('machineEnvDrawer').classList.contains('open')&&el('machineEnvText').value==='','switching nodes retained machine secrets');
  myRole='viewer';renderMain();assert(!el('machineEnvBtn'),'viewer can access machine environment');
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  document.documentElement.dataset.machineEnvTest='PASS';
})().catch(error=>{document.documentElement.dataset.machineEnvTest='FAIL';const p=document.createElement('pre');p.id='machine-env-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-machine-env-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(dir,'profile'),'--virtual-time-budget=8000','--dump-dom','file://'+page], {timeout:25000,maxBuffer:12<<20}, (error,stdout,stderr)=>{
  try {
    if(error||!stdout.includes('data-machine-env-test="PASS"'))throw Error((stdout.match(/<pre id="machine-env-error">([\s\S]*?)<\/pre>/)||[])[1]||error?.message||stderr||'machine environment test did not finish');
    console.log('PASS: machine environment role, revision, validation, and node isolation');
  } catch(failure){console.error(failure.message);process.exitCode=1;}
  finally{fs.rmSync(dir,{recursive:true,force:true});}
});
