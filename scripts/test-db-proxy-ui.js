// Run: node scripts/test-db-proxy-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),vm=require('vm');
const {spawn}=require('child_process');
const html=require('./lib/ui-page').indexHtml();
for(const [,script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g))new vm.Script(script);
const browser=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!browser)throw new Error('Chrome/Chromium required');
const setup=`<script>
window.proxyTest={proxies:[],posts:[],next:21000};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 const method=opt.method||'GET',body=opt.body&&typeof opt.body==='string'?JSON.parse(opt.body):null;
 if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin'});
 if(url==='/api/nodes')return reply([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.61.7',services:[],encrypted_control:true}]);
 if(url==='/api/node-groups')return reply({groups:[]});
 if(url==='/api/server/info')return reply({version:'0.61.7',sysinfo:{},upgrade:{supported:false}});
 if(url==='/api/dial')return reply({endpoints:[]});
 if(url==='/api/nodes/n/db')return reply({conns:[{name:'mysql-main',type:'mysql',host:'127.0.0.1',port:3306},{name:'redis-cache',type:'redis',host:'127.0.0.1',port:6379}]});
 if(url==='/api/db-proxy'&&method==='GET')return reply({proxies:proxyTest.proxies});
 if(url==='/api/db-proxy'&&method==='POST'){
   proxyTest.posts.push(body);const item={id:String(++proxyTest.next).padStart(32,'0'),node_id:body.node_id,connection:body.connection,port:proxyTest.next,allowed:body.allowed,idle_seconds:600,expires_at:new Date(Date.now()+2*60*60*1000).toISOString(),clients:0};proxyTest.proxies.push(item);return reply(item,201);
 }
 if(url.startsWith('/api/db-proxy?id=')&&method==='DELETE'){proxyTest.proxies=proxyTest.proxies.filter(item=>item.id!==decodeURIComponent(url.split('=')[1]));return reply({closed:true});}
 if(url.endsWith('/nginx'))return reply({configured:false});
 if(url.endsWith('/jdks'))return reply({jdks:[]});
 if(url.endsWith('/sysinfo'))return reply({});
 if(url==='/api/operations')return reply({active:[],recent:[],upgrade:{state:'idle'}});
 return reply({});
};
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};
 const tick=()=>new Promise(resolve=>setTimeout(resolve,0));
 await refresh();await tick();selNode('n');await loadDBs();
 document.getElementById('dbProxyToggle').click();await tick();
 assert(!document.getElementById('dbProxyPanel').hidden,'proxy panel did not open');
 document.getElementById('dbProxyConnection').value='mysql-main';
 document.getElementById('dbProxyAllowed').value='192.168.2.30';
 await startDBProxy();
 assert(proxyTest.posts.length===1&&proxyTest.posts[0].connection==='mysql-main'&&proxyTest.posts[0].allowed[0]==='192.168.2.30','first proxy request incorrect');
 assert(document.getElementById('dbProxyRows').textContent.includes('21001'),'first random port missing');
 assert(document.getElementById('dbProxyRows').textContent.includes('192.168.2.30'),'active proxy allowed client IP missing');
 assert(document.getElementById('dbProxyRows').textContent.includes('最长剩余'),'proxy lifetime is not visible');
 document.getElementById('dbProxyConnection').value='redis-cache';
 await startDBProxy();
 assert(proxyTest.proxies.length===2&&document.getElementById('dbProxyRows').textContent.includes('redis-cache'),'second connection could not run concurrently');
 await stopDBProxy(proxyTest.proxies[0].id);
 assert(proxyTest.proxies.length===1&&proxyTest.proxies[0].connection==='redis-cache','closing one proxy stopped another');
 myRole='viewer';myRoleMenus=new Set(['database']);myRoleActions=new Set(['database.proxy']);renderDBs();applyRoleControlVisibility();
 assert(!document.getElementById('dbProxyToggle').hidden&&document.getElementById('dbProxyToggle').dataset.roleHidden!=='1','granted custom role cannot see proxy button');
 myRoleActions=new Set();renderDBs();applyRoleControlVisibility();
 assert(document.getElementById('dbProxyToggle').hidden,'ungranted role can see proxy button');
 applyPageRefresh(0);if(svTimer)clearInterval(svTimer);
 document.documentElement.dataset.dbProxyTest='PASS';
})().catch(error=>{document.documentElement.dataset.dbProxyTest='FAIL';const pre=document.createElement('pre');pre.id='db-proxy-error';pre.textContent=error.stack;document.body.appendChild(pre)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-db-proxy-ui-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const result=await new Promise((resolve,reject)=>{const child=spawn(browser,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--dump-dom','--virtual-time-budget=5000','file://'+file]);let stdout='',stderr='';const timer=setTimeout(()=>child.kill(),15000);child.stdout.on('data',d=>stdout+=d);child.stderr.on('data',d=>stderr+=d);child.on('error',reject);child.on('close',()=>{clearTimeout(timer);resolve({stdout,stderr})})});if(!result.stdout.includes('data-db-proxy-test="PASS"')){const failure=[...result.stdout.matchAll(/<pre id="db-proxy-error">([\s\S]*?)<\/pre>/g)];throw new Error(failure.length?failure[failure.length-1][1]:result.stderr||'UI test did not finish')}console.log('PASS: start multiple temporary proxies, show random ports, close one independently')}finally{fs.rmSync(temp,{recursive:true,force:true,maxRetries:10,retryDelay:100})}})().catch(e=>{console.error(e);process.exitCode=1});
