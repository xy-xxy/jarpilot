// Run: node scripts/test-machine-web-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.webTest={proxies:[],opened:'',calls:[]};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 const method=opt.method||'GET',body=opt.body?JSON.parse(opt.body):null;webTest.calls.push({url,method,body});
 if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin'});
 if(url==='/api/nodes')return reply([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.62.9',machine_web_proxy:true,encrypted_control:true,services:[]}]);
 if(url==='/api/node-groups')return reply({groups:[]});
 if(url==='/api/server/info')return reply({version:'0.62.9',sysinfo:{},upgrade:{supported:false}});
 if(url==='/api/dial')return reply({endpoints:[]});
 if(url==='/api/nodes/n/web-proxy'&&method==='GET')return reply({proxies:webTest.proxies});
 if(url==='/api/nodes/n/web-proxy'&&method==='POST'){webTest.proxies=[{host:body.host,port:body.port,proxy_port:17800,expires_at:'2026-11-16T20:00:00+08:00'}];return reply({url:'http://192.0.2.1:17800'+body.path,ticket:'0123456789abcdef0123456789abcdef'});}
 if(url==='/api/nodes/n/web-proxy/close'&&method==='POST'){webTest.proxies=[];return reply({closed:true});}
 return reply({});
};
window.open=()=>({location:{replace:url=>{webTest.opened=url}},close(){},opener:null});
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};
 await refresh();selNode('n');await openMachineWebDrawer();
 assert(document.getElementById('machineWebDrawer').classList.contains('open'),'web proxy drawer did not open');
 document.getElementById('machineWebHost').value='127.0.0.1';document.getElementById('machineWebPort').value='8080';document.getElementById('machineWebPath').value='/admin/';
 await machineWebOpen();
 assert(webTest.opened.includes('/_jarpilot/console-login#0123456789abcdef0123456789abcdef'),'one-time ticket did not open browser page');
 assert(document.getElementById('machineWebList').textContent.includes('127.0.0.1:8080'),'proxy list did not refresh');
 await machineWebClose('127.0.0.1',8080);
 assert(!webTest.proxies.length&&document.getElementById('machineWebList').textContent.includes('没有开启'),'proxy did not close');
 closeDrawers();myRole='developer';myRoleMenus=new Set(['monitoring']);myRoleActions=new Set(['machine.web']);renderMain();applyRoleControlVisibility();
 let entry=document.querySelector('#nodeActionsMenu [data-role-action="machine.web"]');
 assert(entry&&!entry.disabled&&entry.dataset.roleHidden!=='1','granted non-admin web proxy entry is unavailable');
 entry.click();await new Promise(resolve=>setTimeout(resolve,0));
 assert(document.getElementById('machineWebDrawer').classList.contains('open')&&getComputedStyle(document.getElementById('machineWebDrawer')).display!=='none','granted non-admin click did not open drawer');
 closeDrawers();nodes.find(node=>node.id==='n').encrypted_control=false;renderMain();applyRoleControlVisibility();
 entry=document.querySelector('#nodeActionsMenu [data-role-action="machine.web"]');
 assert(entry&&!entry.disabled,'web proxy entry was silently disabled for an unsupported connection');
 await openMachineWebDrawer();applyRoleControlVisibility();
 assert(document.getElementById('machineWebDrawer').classList.contains('open')&&getComputedStyle(document.getElementById('machineWebDrawer')).display!=='none'&&document.getElementById('machineWebMessage').textContent.includes('未启用应用层加密')&&document.getElementById('machineWebOpenButton').disabled,'web proxy did not explain why opening is unavailable');
 document.documentElement.dataset.machineWebTest='PASS';
})().catch(e=>{document.documentElement.dataset.machineWebTest='FAIL';const p=document.createElement('pre');p.id='machine-web-error';p.textContent=e.stack;document.body.appendChild(p)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-machine-web-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-machine-web-test="PASS"')){const failures=[...output.matchAll(/<pre id="machine-web-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'machine web test did not finish')}console.log('PASS: machine web proxy open, ticket navigation, list, close')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
