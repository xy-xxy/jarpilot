// Run: node scripts/test-jdk-existing-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.jdkTest={list:[],calls:[]};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 const method=opt.method||'GET',body=opt.body?JSON.parse(opt.body):null;jdkTest.calls.push({url,method,body});
 if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin'});
 if(url==='/api/nodes')return reply([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.62.9',jdk_register:true,jdk_cert_import:true,services:[]}]);
 if(url==='/api/node-groups')return reply({groups:[]});
 if(url==='/api/server/info')return reply({version:'0.62.9',sysinfo:{},upgrade:{supported:false}});
 if(url==='/api/dial')return reply({endpoints:[]});
 if(url==='/api/nodes/n/jdks'&&method==='GET')return reply({jdks:jdkTest.list});
 if(url==='/api/nodes/n/jdks/register'&&method==='POST'){jdkTest.list.push({name:body.name,path:body.path,external:true,has_java:true,mod_time:'2026-11-16'});return reply({result:'ok'});}
 if(url.endsWith('/registration')&&method==='DELETE'){jdkTest.list=[];return reply({result:'ok'});}
 return reply({});
};window.confirm=()=>true;
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};
 await refresh();selNode('n');openJdk();await loadJdks(true);
 assert(document.getElementById('jdkExistingPath'),'existing JDK registration input missing');
 document.getElementById('jdkExistingName').value='bisheng25';document.getElementById('jdkExistingPath').value='/opt/bisheng-jdk-25';
 await registerExistingJdk();
 assert(document.getElementById('jdkBody').textContent.includes('机器已有 · 仅登记'),'external JDK source not shown');
 assert(jdkSelectHtml('test_java').includes('/opt/bisheng-jdk-25'),'registered JDK unavailable to service form');
 assert(document.getElementById('jdkBody').querySelector('button[onclick*="unregisterJdk"]'),'external JDK lacked safe unregister action');
 await unregisterJdk('bisheng25');assert(!jdkTest.list.length,'external JDK registration not removed');
 document.documentElement.dataset.jdkExistingTest='PASS';
})().catch(e=>{document.documentElement.dataset.jdkExistingTest='FAIL';const p=document.createElement('pre');p.id='jdk-existing-error';p.textContent=e.stack;document.body.appendChild(p)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-jdk-existing-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-jdk-existing-test="PASS"')){const failures=[...output.matchAll(/<pre id="jdk-existing-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'JDK UI test did not finish')}console.log('PASS: register existing JDK, display source, select in service, unregister')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
