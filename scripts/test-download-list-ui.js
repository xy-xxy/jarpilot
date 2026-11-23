// Run: node scripts/test-download-list-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.fetch=async url=>({ok:true,status:200,text:async()=>JSON.stringify(url==='/api/me'?{role:'admin',username:'admin'}:url==='/api/nodes'?[{id:'n',name:'Target',online:true,services:[]}]:url==='/api/node-groups'?{groups:[]}:url==='/api/dial'?{endpoints:[]}:{sysinfo:{},upgrade:{supported:false}})});
try{localStorage.clear();sessionStorage.clear()}catch(_){}
</script>`;
const run=`<script>(async()=>{
 const assert=(value,message)=>{if(!value)throw Error(message)};
 const tick=()=>new Promise(resolve=>setTimeout(resolve,0));
 await tick(); await refresh();
 let finish, requests=0, aborted=false;
 JarPilotCrypto={request:async(method,url,options)=>{requests++;options.onDownloadProgress(2,4);return new Promise((resolve,reject)=>{finish=()=>resolve({ok:true,blob:async()=>new Blob(['data'])});options.signal.addEventListener('abort',()=>{aborted=true;reject(Error('aborted'))},{once:true})})}};
 HTMLAnchorElement.prototype.click=function(){};
 const first=runTrackedDownload('/api/nodes/n/machine-files/download?path=%2Ftmp%2Fdemo.txt','demo.txt');await tick();
 assert(!document.getElementById('downloadPanel').hidden&&document.getElementById('downloadItems').textContent.includes('50%')&&document.getElementById('downloadItems').textContent.includes('Target'),'active download did not appear in list');
 document.querySelector('[data-download-cancel]').click();await first;
 assert(aborted&&downloadItems[0].status==='cancelled'&&document.getElementById('downloadItems').textContent.includes('已终止'),'cancel did not abort active download');
 JarPilotCrypto.request=async(method,url,options)=>{requests++;options.onDownloadProgress(4,4);return {ok:true,blob:async()=>new Blob(['data'])}};
 downloadTreeFile=runTrackedDownload;document.querySelector('[data-download-retry]').click();await tick();
 assert(requests===2&&downloadItems[0].status==='completed'&&document.getElementById('downloadItems').textContent.includes('已完成'),'retry did not re-download');
 const saved=JSON.parse(localStorage.getItem(downloadHistoryKey()));assert(saved.length===2&&saved[0].filename==='demo.txt'&&!JSON.stringify(saved).includes('data:application'),'download records were not persisted safely');
 downloadItems=[];restoreDownloadHistory();assert(downloadItems.length===2&&document.querySelectorAll('[data-download-retry]').length===2,'download history did not survive refresh');
 myUsername='other';downloadItems=[];restoreDownloadHistory();assert(downloadItems.length===0,'download history leaked to another account');myUsername='admin';restoreDownloadHistory();
 downloadItems[0].status='downloading';saveDownloadHistory();downloadItems=[];restoreDownloadHistory();assert(downloadItems[0].status==='interrupted','in-progress download did not become interrupted after refresh');
 document.documentElement.dataset.downloadListTest='PASS';
})().catch(error=>{document.documentElement.dataset.downloadListTest='FAIL';const out=document.createElement('pre');out.id='download-list-error';out.textContent=error.stack;document.body.appendChild(out)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-download-list-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(error,stdout,stderr)=>error?reject(Error(error.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-download-list-test="PASS"')){const failures=[...output.matchAll(/<pre id="download-list-error">([\s\S]*?)<\/pre>/g)];throw Error(failures.length?failures.at(-1)[1]:'download list test did not finish')}console.log('PASS: download list, cancel, retry and persisted history')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(error=>{console.error(error);process.exitCode=1});
