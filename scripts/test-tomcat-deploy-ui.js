// node scripts/test-tomcat-deploy-ui.js
// "添加服务 → Tomcat" offers two ways: deploying an official package (the
// default where the Agent supports it) and registering one already on the
// machine (the only way on older Agents).
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
window.tcTest={uploads:[],registers:[],reply:{result:'installed',started:true}};
const reply=data=>({ok:true,status:200,text:async()=>JSON.stringify(data)});
window.fetch=async(url,options={})=>{
  if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin',csrf:'token',all_nodes:'true'});
  if(url==='/api/nodes')return reply([
    {id:'n1',name:'linux',online:true,os:'linux',arch:'amd64',version:'0.67.1',tomcat_install:true,services:[{name:'taken',state:'stopped'}]},
    {id:'n2',name:'old',online:true,os:'windows',arch:'amd64',version:'0.67.1',services:[]}]);
  if(url==='/api/node-groups')return reply({groups:[]});
  if(url==='/api/server/info')return reply({version:'0.67.1',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return reply({endpoints:[]});
  if(url.endsWith('/jdks'))return reply({jdks:[]});
  if(url.endsWith('/db'))return reply({conns:[]});
  if(url.endsWith('/nginx'))return reply({configured:false});
  if(url==='/api/operations')return reply({active:[],recent:[],upgrade:{state:'idle'}});
  if(url.endsWith('/tomcat')&&options.method==='POST'){tcTest.registers.push(JSON.parse(options.body));return reply({result:'created'});}
  return reply({});
};
try{localStorage.clear();sessionStorage.clear()}catch(e){}
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)},tick=()=>new Promise(resolve=>setTimeout(resolve,0)),el=id=>document.getElementById(id);
  await refresh();await tick();
  uploadWithProgress=async(url,fd)=>{const fields={};for(const [k,v] of fd.entries())fields[k]=v instanceof File?v.name:v;tcTest.uploads.push({url,fields});return tcTest.reply;};
  const pick=name=>{const dt=new DataTransfer();dt.items.add(new File(['pkg'],name));el('tci_file').files=dt.files;};

  // A machine whose Agent deploys packages opens on "上传安装包部署".
  selNode('n1');await tick();toggleTomcat(true);
  assert(el('tci_name')&&!el('tc_home')&&document.querySelector('input[name=tc_mode][value=install]').checked,'install mode is not the default');
  assert(document.querySelector('#tomcatFields .form-actions').textContent.includes('部署并启动'),'deploy and start missing');
  el('tci_name').value='shop';pick('apache-tomcat-9.0.98.tar.gz');el('tci_port').value='9080';el('tci_java').value='/opt/jdk17';el('tci_samples').checked=false;
  await deployTomcat(true);
  const sent=tcTest.uploads[0];
  assert(sent&&sent.url==='/api/nodes/n1/tomcat/install','upload went to '+(sent&&sent.url));
  const f=sent.fields;
  assert(f.name==='shop'&&f.port==='9080'&&f.java_home==='/opt/jdk17'&&f.jvm_opts==='-Xms512m -Xmx1024m'&&f.remove_samples==='0'&&f.auto_start==='1'&&f.start==='1'&&f.file==='apache-tomcat-9.0.98.tar.gz','fields: '+JSON.stringify(f));
  assert(!serviceDrawerIs('tomcat','n1'),'drawer stayed open after deploying');

  // Wrong packages and names are refused before uploading.
  toggleTomcat(true);
  for(const [name,file,want] of [['shop2','apache-tomcat-9.0.98-src.zip','源码包'],['shop2','tomcat.exe','官方安装包'],['taken','apache-tomcat-9.0.98.zip','已存在']]){
    el('tci_name').value=name;pick(file);await deployTomcat(false);
    assert(el('toast').textContent.includes(want)&&tcTest.uploads.length===1,file+': '+el('toast').textContent);
  }
  // A package over the upload limit is refused before anything is sent.
  const picker=el('tci_file');Object.defineProperty(picker,'files',{configurable:true,value:[{name:'apache-tomcat-8.5.90.zip',size:3*1024*1024*1024}]});
  el('tci_name').value='big';await deployTomcat(false);
  assert(el('toast').textContent.includes('超过 2 GB')&&tcTest.uploads.length===1,'oversized package: '+el('toast').textContent);
  delete picker.files;
  // A package with the applications in it (hundreds of MB) is accepted.
  Object.defineProperty(picker,'files',{configurable:true,value:[{name:'apache-tomcat-8.5.90.zip',size:805*1024*1024}]});
  const realForm=window.FormData;window.FormData=class{constructor(){this.items=[];}append(k,v){this.items.push([k,v]);}entries(){return this.items[Symbol.iterator]();}get(k){const i=this.items.find(x=>x[0]===k);return i&&i[1];}};
  el('tci_name').value='bundle';await deployTomcat(false);window.FormData=realForm;delete picker.files;
  assert(tcTest.uploads.length===2&&tcTest.uploads[1].fields.name==='bundle','805 MB package refused: '+el('toast').textContent);
  toggleTomcat(true);
  // A start failure after deploying is shown in the form.
  tcTest.reply={result:'installed',started:false,start_error:'port 9080 in use'};
  el('tci_name').value='shop3';pick('apache-tomcat-9.0.98.zip');await deployTomcat(true);
  assert(el('tomcatInstallMessage').textContent.includes('启动失败：port 9080 in use'),'start failure hidden');

  // Switching to "使用机器上已有的" shows the registration form.
  tomcatModeChanged('existing');
  assert(el('tc_home')&&!el('tci_name'),'existing form not shown');
  el('tc_name').value='legacy';el('tc_home').value='/opt/tomcat';await addTomcat(false);
  assert(tcTest.registers.length===1&&tcTest.registers[0].home==='/opt/tomcat','registration not sent');

  // An older Agent only registers, and the package way says why.
  closeDrawers();selNode('n2');await tick();toggleTomcat(true);
  const install=document.querySelector('input[name=tc_mode][value=install]');
  assert(el('tc_home')&&install.disabled&&install.closest('label').textContent.includes('需要升级'),'old Agent offered package deploy');

  // Without starting services, only "只部署" is offered.
  closeDrawers();myRole='operator';myRoleActions=new Set(['service.add.tomcat']);selNode('n1');await tick();toggleTomcat(true);
  assert(el('tci_name')&&!document.querySelector('#tomcatFields .form-actions').textContent.includes('部署并启动'),'start offered without the operation');
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  document.documentElement.dataset.tomcatDeployTest='PASS';
})().catch(error=>{document.documentElement.dataset.tomcatDeployTest='FAIL';const p=document.createElement('pre');p.id='tomcat-deploy-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-tomcat-deploy-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=8000', '--dump-dom', 'file://' + page], { timeout: 25000, maxBuffer: 12 << 20 }, (error, stdout, stderr) => {
  try {
    if (error || !stdout.includes('data-tomcat-deploy-test="PASS"')) throw Error((stdout.match(/<pre id="tomcat-deploy-error">([\s\S]*?)<\/pre>/) || [])[1] || error?.message || stderr || 'Tomcat deploy test did not finish');
    console.log('PASS: Tomcat deploys from an official package or registers an existing one; old Agents only register; start needs its operation');
  } catch (failure) { console.error(failure.message); process.exitCode = 1; }
  finally { fs.rmSync(dir, { recursive: true, force: true }); }
});
