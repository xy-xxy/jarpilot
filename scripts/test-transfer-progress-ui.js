// node scripts/test-transfer-progress-ui.js: browser shows server-to-Agent bytes.
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
window.progressTest={requests:[],xhr:null,tasks:null,pauses:[],pauseError:'',holdPause:null};
window.fetch=async (url,options={})=>{
  progressTest.requests.push(url);
  if(url.startsWith('/api/operations/')&&url.endsWith('/pause')){
    const id=decodeURIComponent(url.split('/')[3]),body=JSON.parse(options.body);
    progressTest.pauses.push({method:options.method,id,body});
    if(progressTest.holdPause)await new Promise(resolve=>progressTest.holdPause=resolve);
    if(progressTest.pauseError)return {ok:false,status:409,text:async()=>JSON.stringify({error:progressTest.pauseError})};
    progressTest.tasks.find(task=>task.id===id).paused=body.paused;
    return {ok:true,status:200,text:async()=>'{"ok":true}'};
  }
  const data=url==='/api/operations'&&progressTest.tasks?{active:progressTest.tasks,recent:[],upgrade:{state:'idle'}}:url==='/api/me'?{role:'developer',username:'dev',csrf:'test'}:
    url.startsWith('/api/operations/mine?')?{active:[{client_id:progressTest.xhr.headers['X-JarPilot-Client-Operation'],phase:'正在分发到 node-a',transfer_node:'node-a',transfer_bytes:50,transfer_total:100,transfer_workers:5,current:0,total:2}]}:
    url==='/api/nodes'?[]:url==='/api/node-groups'?{groups:[]}:url==='/api/dial'?{endpoints:[]}:{sysinfo:{},upgrade:{supported:false}};
  return {ok:true,status:200,text:async()=>JSON.stringify(data)};
};
window.XMLHttpRequest=class {
  constructor(){this.upload={};this.headers={};progressTest.xhr=this;}
  open(method,url){this.method=method;this.url=url;}
  setRequestHeader(name,value){this.headers[name]=value;}
  send(){this.upload.onprogress({lengthComputable:true,loaded:100,total:100});this.upload.onload();}
  respond(){this.status=200;this.responseText='{}';this.onload();}
};
</script>`;
const run = `<script>(async()=>{
  const pending=uploadWithProgress('/api/nodes/n/services/app/jar',new FormData(),'部署 app');
  for(let i=0;i<100 && !document.getElementById('progText').textContent.includes('node-a 50%');i++)await new Promise(resolve=>setTimeout(resolve,20));
  const label=document.getElementById('progText').textContent,pct=document.getElementById('progPct').textContent,hint=document.getElementById('progConcurrency');
  if(!label.includes('node-a 50%')||!pct.includes('25%')||pct.includes('并发')||hint.hidden||!hint.textContent.includes('5 路')||!progressTest.requests.some(url=>url.startsWith('/api/operations/mine?client_id=')))throw new Error('target byte progress or compact concurrency hint missing: '+label+' / '+pct+' / '+hint.textContent);
  progStage('部署 Nacos nacos-main：正在分发到目标机器 node-a 50%',42,'1/1 台 · 155.5 MB / 211.6 MB');
  const width=document.getElementById('prog').getBoundingClientRect().width;
  if(width<=440||width>innerWidth-23)throw new Error('progress panel did not adapt to content and viewport: '+width);
  progressTest.xhr.respond();await pending;
  myRole='admin';svUpgradeRoleReady=true;document.body.insertAdjacentHTML('beforeend','<span id="operationCount"></span><div id="operationWrap"></div>');
  operationState={active:[{id:'1',username:'admin',path:'/api/agents/upgrade',phase:'正在分发',transfer_node:'node-a',transfer_bytes:50,transfer_total:100,transfer_workers:5,total:1,started_at:new Date().toISOString()}],recent:[],upgrade:{state:'idle'}};
  renderOperationTasks();
  if(!document.getElementById('operationWrap').querySelector('th:nth-child(4)')?.textContent.includes('当前并发')||!document.getElementById('operationWrap').querySelector('tbody td:nth-child(4)')?.textContent.includes('5 路'))throw new Error('operation list omitted current concurrency column');
  operationState.active[0].transfer_workers_estimated=true;renderOperationTasks();
  if(!document.getElementById('operationWrap').querySelector('tbody td:nth-child(4)')?.textContent.includes('5 路（估算）'))throw new Error('operation list omitted old Agent concurrency estimate');
  // 操作任务里的分发：暂停、继续，以及不可暂停的任务。
  const check=(ok,message)=>{if(!ok)throw new Error(message)};
  const until=async(test,message)=>{for(let i=0;i<100&&!test();i++)await new Promise(resolve=>setTimeout(resolve,20));check(test(),message)};
  const row=id=>[...document.querySelectorAll('#operationWrap tbody tr')].find(line=>line.cells[0].textContent===id);
  const button=(id,label)=>[...row(id).querySelectorAll('button')].find(item=>item.textContent===label);
  const task=(id,extra)=>Object.assign({id,username:id,path:'/api/agents/upgrade',phase:'正在分发',transfer_node:'node-a',transfer_bytes:50,transfer_total:100,transfer_workers:5,total:2,current:0,cancellable:true,started_at:new Date().toISOString()},extra);
  progressTest.tasks=[task('op/1',{pausable:true}),task('installing',{pausable:false,cancellable:false}),task('ending',{pausable:true,paused:true,cancel_requested:true})];
  await loadOperations(true);await until(()=>row('op/1'),'operation task missing');
  check(button('op/1','暂停分发')&&!button('op/1','继续分发')&&button('op/1','终止操作'),'running distribution must offer pause beside end: '+row('op/1').textContent);
  check(!row('op/1').textContent.includes('已暂停'),'running distribution shown as paused');
  for(const id of ['installing','ending'])check(!button(id,'暂停分发')&&!button(id,'继续分发'),id+' must not offer pause: '+row(id).textContent);
  check(progressTest.pauses.length===0,'paused without a click');
  button('op/1','暂停分发').click();
  await until(()=>button('op/1','继续分发'),'no continue button after pausing');
  check(row('op/1').textContent.includes('已暂停')&&row('op/1').textContent.includes('分发 50%')&&!button('op/1','暂停分发')&&button('op/1','终止操作'),'paused distribution: '+row('op/1').textContent);
  button('op/1','继续分发').click();
  await until(()=>button('op/1','暂停分发'),'no pause button after continuing');
  check(!row('op/1').textContent.includes('已暂停'),'continued distribution still shown as paused');
  check(JSON.stringify(progressTest.pauses)===JSON.stringify([{method:'POST',id:'op/1',body:{paused:true}},{method:'POST',id:'op/1',body:{paused:false}}]),'pause requests: '+JSON.stringify(progressTest.pauses));
  // 文件刚好发完：服务端拒绝，页面说明原因并重新读取任务。
  progressTest.pauseError='当前步骤不能暂停：只有正在向目标机器分发文件时可以暂停';
  const stale=button('op/1','暂停分发');progressTest.tasks[0].pausable=false;stale.click();
  await until(()=>!button('op/1','暂停分发'),'task not read again after a refused pause');
  check(document.body.textContent.includes(progressTest.pauseError),'refused pause not explained');
  // 连点只发一次请求：返回之前这个任务的按钮不可用，别的任务不受影响。
  const toasts=[],showToast=toast;toast=(message,...rest)=>{toasts.push(message);showToast(message,...rest);};
  progressTest.pauseError='';progressTest.pauses=[];progressTest.holdPause=()=>{};
  progressTest.tasks=[task('op/2',{pausable:true}),task('op/3',{pausable:true})];
  await loadOperations(true);await until(()=>row('op/3'),'tasks to click twice missing');
  const twice=button('op/2','暂停分发');twice.click();twice.click();pauseOperation('op/2',true);
  await until(()=>progressTest.pauses.length>0,'pause not requested');
  check(button('op/2','暂停分发').disabled&&!button('op/3','暂停分发').disabled,'buttons while a pause is on its way: '+document.getElementById('operationWrap').innerHTML);
  await loadOperations(true);
  check(button('op/2','暂停分发').disabled,'reading the tasks again let the button be pressed before the answer');
  const answer=progressTest.holdPause;progressTest.holdPause=null;answer();
  await until(()=>button('op/2','继续分发')&&!button('op/2','继续分发').disabled,'no continue button after two quick clicks');
  check(JSON.stringify(progressTest.pauses)===JSON.stringify([{method:'POST',id:'op/2',body:{paused:true}}])&&toasts.join()==='已暂停分发','two quick clicks: '+JSON.stringify(progressTest.pauses)+' '+toasts.join());
  // 被拒绝后按钮恢复，可以再点。
  progressTest.pauseError='控制端忙';button('op/2','继续分发').click();
  await until(()=>toasts.includes('控制端忙')&&button('op/2','继续分发')&&!button('op/2','继续分发').disabled,'button not usable again after a refused request');
  progressTest.pauseError='';button('op/2','继续分发').click();
  await until(()=>button('op/2','暂停分发'),'task did not continue after a refused request');
  toast=showToast;
  document.documentElement.dataset.transferProgressTest='PASS';
})().catch(error=>{document.documentElement.dataset.transferProgressTest='FAIL';document.body.insertAdjacentHTML('beforeend','<pre id="transfer-progress-error">'+error.message+'</pre>')});</script>`;
const page = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-transfer-progress-'));
(async()=>{
  try {
    const file=path.join(temp,'test.html'); fs.writeFileSync(file,page);
    const stdout=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=6000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(error,output,stderr)=>error?reject(new Error(error.message+' '+stderr)):resolve(output)));
    if(!stdout.includes('data-transfer-progress-test="PASS"')){const failures=[...stdout.matchAll(/<pre id="transfer-progress-error">([^<]+)/g)];throw new Error(failures.length?failures[failures.length-1][1]:'progress test did not finish');}
    console.log('PASS: distribution progress shows current target and overall percentage, and tasks pause and continue with one request per click');
  } catch(error){console.error(error.message);process.exitCode=1;}
  finally{fs.rmSync(temp,{recursive:true,force:true})}
})();
