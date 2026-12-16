// Run: node scripts/test-staged-upload-ui.js
// Reading file slices (Blob.arrayBuffer) is real I/O that headless Chrome's
// virtual time does not wait for: on a busy machine it skips ahead meanwhile
// and uses up the budget. Slices are therefore made up in memory, with their
// real size; nothing here looks at their contents.
// The page runs twice: once for the upload itself (chunks, retry, pausing,
// continuing, ending, several uploads and other work sharing the one bar, and
// the distribution that follows, paused and continued on the Server), and once
// in a 390px frame for where the bar's two buttons go on a phone.
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
Blob.prototype.arrayBuffer=async function(){return new ArrayBuffer(this.size);};
window.stageTest={active:0,maxActive:0,chunks:[],starts:[],tries:{},delivered:{},aborted:0,pausedStarts:0,keepalives:[],keepaliveRate:0,chunkDelay:20,failOnce:true,rateLimit:0,final:null,cancelled:false,hold:false,transferHold:false,transferCancelled:false,finishFinal:null};
// Uploads that run side by side (/services/lane-a/ ...), each with its own
// state on the Server: hold keeps its slices on their way until it is cleared.
const laneState=()=>({active:0,delivered:{},hold:false,chunkDelay:20,keepalives:0,cancelled:false,final:null,transferHold:false,transferBytes:7,transferTotal:5000000,task:null,paused:false,pauses:[],holdPause:null,failPause:'',finishFinal:null,cancelRequest:null,holdCancel:null,holdEnd:false});
stageTest.lanes={a:{id:'aaaaaaaaaaaaaaaa.jar',op:'61',...laneState()},b:{id:'bbbbbbbbbbbbbbbb.jar',op:'62',...laneState()},c:{id:'cccccccccccccccc.jar',op:'63',...laneState()}};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
// A request on its way ends with AbortError as soon as its signal is aborted, as fetch does.
const inFlight=(signal,ms)=>new Promise((resolve,reject)=>{
 let timer=null;
 const abort=()=>{if(timer)clearTimeout(timer);reject(new DOMException('The user aborted a request.','AbortError'));};
 if(signal&&signal.aborted){abort();return;}
 if(signal)signal.addEventListener('abort',abort,{once:true});
 if(ms!==Infinity)timer=setTimeout(()=>{if(signal)signal.removeEventListener('abort',abort);resolve();},ms);
});
// A distribution as GET /api/operations/mine reports it: it can be paused and
// ended until the last byte is out, unless the test says otherwise (task).
const laneTask=(name,lane)=>{
 const moving=lane.transferBytes<lane.transferTotal;
 return {id:lane.op,client_id:lane.final['X-JarPilot-Client-Operation'],phase:'正在分发到 node-'+name,cancellable:moving,pausable:moving,paused:lane.paused,transfer_total:lane.transferTotal,transfer_bytes:lane.transferBytes,transfer_node:'node-'+name,transfer_workers:lane.paused?0:3,current:0,total:1,...lane.task};
};
window.fetch=async(url,opt={})=>{
 if(url==='/api/operations/mine/pause'){
   const request=JSON.parse(opt.body),[name,lane]=Object.entries(stageTest.lanes).find(([,item])=>item.op===request.operation_id)||[];
   if(!lane||request.client_id!==(lane.final||{})['X-JarPilot-Client-Operation'])return reply({error:'上传任务不存在'},404);
   lane.pauses.push(request);
   if(lane.holdPause)await new Promise(resolve=>lane.holdPause=resolve);
   if(lane.failPause)return reply({error:lane.failPause},409);
   if(!laneTask(name,lane).pausable)return reply({error:'当前步骤不能暂停'},409);
   lane.paused=request.paused;
   return reply({ok:true,paused:request.paused});
 }
 if(url==='/api/operations/mine/cancel'){
   const request=JSON.parse(opt.body),lane=Object.values(stageTest.lanes).find(item=>item.op===request.operation_id);
   if(lane){
     lane.cancelRequest=request;lane.paused=false;
     if(lane.holdCancel)await new Promise(resolve=>lane.holdCancel=resolve);
     if(!lane.holdEnd)setTimeout(()=>lane.finishFinal(reply({error:'transfer revoked'},502)),0);
     return reply({message:'cancel requested'},202);
   }
   stageTest.transferCancelled=true;stageTest.cancelRequest=request;
   setTimeout(()=>stageTest.finishFinal(reply({error:'transfer revoked'},502)),0);
   return reply({message:'cancel requested'},202);
 }
 if(url.includes('/api/operations/mine')){
   const active=Object.entries(stageTest.lanes).filter(([,lane])=>lane.transferHold&&lane.final).map(([name,lane])=>laneTask(name,lane));
   if(stageTest.transferHold&&stageTest.final)active.push({id:'42',client_id:stageTest.final['X-JarPilot-Client-Operation'],cancellable:true,transfer_total:5000000,transfer_bytes:7,transfer_node:'node-a'});
   return reply({active});
 }
 const lane=stageTest.lanes[(/\\/services\\/lane-([abc])\\//.exec(url)||[])[1]];
 if(lane){
   if(url.includes('upload_stage=init'))return reply({upload_id:lane.id,chunk_size:65536,chunks:Math.ceil(JSON.parse(opt.body).size/65536)},201);
   if(url.includes('upload_stage=chunk')){
     const index=Number(opt.headers['X-JarPilot-Chunk-Index']);
     lane.active++;
     try { do await inFlight(opt.signal,lane.chunkDelay); while(lane.hold); }
     finally { lane.active--; }
     lane.delivered[index]=(lane.delivered[index]||0)+1;
     return reply({index});
   }
   if(url.includes('upload_stage=keepalive')){lane.keepalives++;return reply({ok:true,rate_limit:0});}
   if(url.includes('upload_stage=cancel')){lane.cancelled=true;return reply({cancelled:true});}
   lane.final=opt.headers;
   return lane.transferHold?new Promise(resolve=>lane.finishFinal=resolve):reply({results:[{ok:true}]});
 }
 // A second file, uploaded while the first is paused.
 if(url.includes('/services/other/'))return url.includes('upload_stage=init')?reply({upload_id:'fedcba9876543210.jar',chunk_size:65536,chunks:Math.ceil(JSON.parse(opt.body).size/65536)},201):reply({results:[{ok:true}]});
 if(url.includes('upload_stage=init'))return reply({upload_id:'0123456789abcdef.jar',chunk_size:65536,chunks:Math.ceil(JSON.parse(opt.body).size/65536),rate_limit:stageTest.rateLimit},201);
 if(url.includes('upload_stage=chunk')){
   const index=Number(opt.headers['X-JarPilot-Chunk-Index']);stageTest.chunks.push(index);stageTest.starts.push(performance.now());stageTest.tries[index]=(stageTest.tries[index]||0)+1;
   if(activeStagedUpload&&activeStagedUpload.paused)stageTest.pausedStarts++;
   stageTest.active++;stageTest.maxActive=Math.max(stageTest.maxActive,stageTest.active);
   try { await inFlight(opt.signal,stageTest.hold?Infinity:stageTest.chunkDelay); }
   catch(error){stageTest.aborted++;throw error;}
   finally { stageTest.active--; }
   if(stageTest.failOnce&&index===1&&stageTest.tries[index]===1)return reply({error:'temporary network failure'},503);
   stageTest.delivered[index]=(stageTest.delivered[index]||0)+1;
   return reply({index});
 }
 if(url.includes('upload_stage=keepalive')){stageTest.keepalives.push(opt.headers['X-JarPilot-Upload-ID']);return reply({ok:true,rate_limit:stageTest.keepaliveRate});}
 if(url.includes('upload_stage=cancel')){stageTest.cancelled=true;return reply({cancelled:true});}
 if(url.startsWith('/api/nodes/n/services/app/jar')){stageTest.final=opt.headers;return stageTest.transferHold?new Promise(resolve=>stageTest.finishFinal=resolve):reply({results:[{ok:true}]});}
 return reply({});
};
</script>`;
const run=`<script>(async()=>{
 const assert=(condition,message)=>{if(!condition)throw new Error(message)};
 const el=id=>document.getElementById(id),sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
 const until=async(check,message)=>{for(let i=0;i<4000&&!check();i++)await sleep(5);assert(check(),message);};
 const target='/api/nodes/n/services/app/jar?restart=1';
 const reset=extra=>Object.assign(stageTest,{active:0,maxActive:0,chunks:[],starts:[],tries:{},delivered:{},aborted:0,pausedStarts:0,keepalives:[],keepaliveRate:0,chunkDelay:20,failOnce:false,rateLimit:0,final:null,cancelled:false,hold:false,transferHold:false},extra);
 const payload=(chunks,name)=>{const data=new Uint8Array(chunks*65536+5);data.fill(66);const form=new FormData();form.append('file',new File([data],name||'app.jar'));return {form,size:data.length,chunks:chunks+1};};
 const sent=()=>Object.keys(stageTest.delivered).length;
 const sentOnce=count=>sent()===count&&Object.values(stageTest.delivered).every(times=>times===1);
 // How an upload ends. It is waited for in small steps, not raced against one
 // long timer: virtual time would jump straight to that timer while file
 // slices are being read.
 const outcome=async(promise,what)=>{let state='';promise.then(()=>{state='completed';},error=>{state=error.message||'failed';});await until(()=>state,what+' neither completed nor failed');return state;};
 // Every worker of the current upload is waiting for it to be continued.
 const parked=()=>activeStagedUpload.paused&&stageTest.active===0&&activeStagedUpload.pauseWaiters.length===4;
 const inside=(node,box)=>{const a=node.getBoundingClientRect(),b=box.getBoundingClientRect();return a.width>0&&a.height>0&&a.left>=b.left-1&&a.right<=b.right+1&&a.top>=b.top-1&&a.bottom<=b.bottom+1;};

 // Uploads side by side: each has its own lane on the mock Server.
 const lanes=stageTest.lanes;
 const laneReset=()=>{for(const lane of Object.values(lanes))Object.assign(lane,laneState());};
 const laneUpload=(name,chunks,label,onProgress)=>{const file=payload(chunks,name+'.jar');return {size:file.size,chunks:file.chunks,done:stagedUploadWithProgress('/api/nodes/n/services/lane-'+name+'/jar',file.form,label,onProgress)};};
 const laneSent=name=>Object.keys(lanes[name].delivered).length;
 const laneSentOnce=(name,count)=>laneSent(name)===count&&Object.values(lanes[name].delivered).every(times=>times===1);
 // What the bar shows, and its two buttons ('' for a hidden one).
 const bar=()=>({shown:el('prog').style.display==='block',text:el('progText').textContent,paused:el('progFill').classList.contains('paused'),indet:el('progFill').classList.contains('indet'),pause:el('progPause').hidden?'':el('progPause').textContent+(el('progPause').disabled?'（不可用）':''),cancel:el('progCancel').hidden?'':el('progCancel').disabled?'不可用':'可用'});
 const frozen=()=>JSON.stringify([bar(),el('progPct').textContent,el('progFill').style.width,el('progConcurrency').hidden]);
 const pausedBar=label=>{const now=bar();return now.shown&&now.text===label+'：上传已暂停'&&now.paused&&!now.indet&&now.pause==='继续上传'&&now.cancel==='可用';};
 const sendingBar=label=>{const now=bar();return now.shown&&now.text.startsWith(label+'：分片上传到控制端')&&!now.paused&&!now.indet&&now.pause==='暂停上传'&&now.cancel==='可用';};

 if(location.hash==='#layout'){
   // 390px: the label, the numbers and both buttons stay inside the bar, and the bar inside the screen.
   const report=(result,error)=>parent.postMessage({stagedUploadLayout:result,error:error||''},'*');
   try{
     assert(innerWidth===390,'layout frame is '+innerWidth+'px wide, not 390');
     const fits=state=>{
       const bar=el('prog').getBoundingClientRect();
       assert(bar.left>=-1&&bar.right<=391&&document.documentElement.scrollWidth<=391,state+': bar leaves a 390px screen: '+bar.left+'..'+bar.right);
       for(const id of ['progText','progPct','progPause','progCancel'])assert(inside(el(id),el('prog')),state+': '+id+' is outside the bar');
       assert(el('progText').getBoundingClientRect().width>=200,state+': the file name is squeezed to '+el('progText').getBoundingClientRect().width+'px');
       const pause=el('progPause').getBoundingClientRect(),cancel=el('progCancel').getBoundingClientRect();
       assert(pause.right<=cancel.left+1||pause.bottom<=cancel.top+1||cancel.bottom<=pause.top+1,state+': the two buttons overlap');
     };
     reset({hold:true});
     const narrow=stagedUploadWithProgress(target,payload(8,'jarpilot-offline-packages-2026-12-14.tar.gz').form,'上传 jarpilot-offline-packages-2026-12-14.tar.gz');
     await until(()=>stageTest.active>=2,'narrow upload did not start');
     assert(!el('progConcurrency').hidden,'concurrency hint missing');
     fits('uploading');
     el('progPause').click();
     fits('paused');
     assert(getComputedStyle(el('progFill')).backgroundColor==='rgb(245, 158, 11)'&&getComputedStyle(el('progFill')).animationName==='none','paused bar is not amber and still');
     el('progCancel').click();
     assert(await outcome(narrow,'narrow upload')==='上传已终止','narrow upload was not ended');
     progHide();
     report('PASS');
   }catch(error){report('FAIL',error.stack);}
   return;
 }

 assert(uploadWorkerLimit(100)===4&&uploadWorkerLimit(2)===2,'upload concurrency limit is not 4 or exceeds chunk count');
 assert(el('progPause').hidden&&el('progPause').getAttribute('onclick')==='togglePauseCurrentUpload()'&&el('progPause').nextElementSibling===el('progCancel'),'pause button is not hidden beside the cancel button before any upload');
 const data=new Uint8Array(60*65536+7);data.fill(65);
 const fd=new FormData();fd.append('targets','n2');fd.append('file',new File([data],'app.jar'));
 // Slow enough that slices are left when the failed one is tried again, half a
 // second later: until then only three workers are sending.
 stageTest.chunkDelay=60;
 const result=await stagedUploadWithProgress(target,fd,'部署 app');
 assert(result.results[0].ok,'final deployment response missing');
 assert(stageTest.maxActive>=4,'chunks did not use increased concurrency');
 assert(stageTest.tries[1]===2&&stageTest.chunks.length===62,'failed chunk did not retry independently');
 assert(stageTest.final['X-JarPilot-Staged-Upload']==='0123456789abcdef.jar','final request did not reference staged file');
 assert(!stageTest.cancelled,'successful upload was cancelled');
 assert(el('progPause').hidden&&!stageTest.keepalives.length,'pause button or keepalive left after an upload that was never paused');

 // Pausing in the middle: slices on their way are dropped at once, nothing
 // is sent while paused, and continuing sends exactly what is still missing.
 stagedUploadWithProgress.keepAliveInterval=100;
 reset({chunkDelay:40});
 const one=payload(40),seen=[];
 const first=stagedUploadWithProgress(target,one.form,'暂停部署',(bytes,total,paused)=>seen.push({bytes,total,paused:!!paused}));
 await until(()=>sent()>=8&&stageTest.active>=2,'upload to pause did not get going');
 assert(!el('progPause').hidden&&!el('progPause').disabled&&el('progPause').textContent==='暂停上传','pause button missing during chunk upload');
 const flying=stageTest.active,workers=el('progConcurrency').textContent,sentBefore=sent();
 el('progPause').click();
 assert(activeStagedUpload.paused&&el('progPause').textContent==='继续上传','pause did not take');
 assert(el('progText').textContent==='暂停部署：上传已暂停','paused label: '+el('progText').textContent);
 assert(el('progFill').classList.contains('paused')&&!el('progFill').classList.contains('indet'),'bar is not shown as paused');
 assert(/^\\d+% · \\d+\\.\\d \\/ \\d+\\.\\d MB$/.test(el('progPct').textContent)&&el('progConcurrency').hidden,'paused numbers: '+el('progPct').textContent);
 assert(seen.at(-1).paused,'onProgress was not told of the pause');
 await sleep(0);
 assert(stageTest.active===0&&stageTest.aborted===flying,'slices on their way were not dropped at once: '+stageTest.active+' still going, '+stageTest.aborted+' of '+flying+' dropped');
 const startsAtPause=stageTest.chunks.length,bytesAtPause=seen.at(-1).bytes,widthAtPause=el('progFill').style.width;
 await sleep(450);
 assert(stageTest.chunks.length===startsAtPause&&stageTest.pausedStarts===0&&stageTest.active===0,'slices were sent while paused');
 assert(sent()===sentBefore&&seen.at(-1).bytes===bytesAtPause&&el('progFill').style.width===widthAtPause,'progress moved while paused');
 assert(stageTest.keepalives.length>=3&&stageTest.keepalives.every(id=>id==='0123456789abcdef.jar'),'paused upload did not ask the Server to keep its slices: '+stageTest.keepalives.length);
 progHide();
 assert(el('prog').style.display==='block'&&!el('progPause').hidden&&el('progText').textContent.includes('上传已暂停'),'a paused upload was hidden, with nothing left to continue it');
 el('progPause').click();
 assert(!activeStagedUpload.paused&&el('progPause').textContent==='暂停上传'&&!el('progFill').classList.contains('paused'),'continue did not take');
 assert(el('progText').textContent.includes('分片上传到控制端')&&el('progConcurrency').textContent===workers,'pausing changed the slices sent at once: '+workers+' -> '+el('progConcurrency').textContent);
 const keptAlive=stageTest.keepalives.length;
 assert((await first).results[0].ok,'continued upload did not deploy');
 assert(stageTest.keepalives.length===keptAlive,'keepalive went on after continuing');
 assert(sentOnce(one.chunks)&&stageTest.chunks.length===one.chunks+flying,'slices lost or sent twice after a pause: '+stageTest.chunks.length+' requests, '+JSON.stringify(stageTest.delivered));
 assert(seen.every((item,i)=>item.total===one.size&&item.bytes<=one.size&&(!i||item.bytes>=seen[i-1].bytes))&&seen.at(-1).bytes===one.size,'progress went back or past the file size');
 assert(el('progPause').hidden&&stageTest.final['X-JarPilot-Staged-Upload']==='0123456789abcdef.jar','pause button left, or no deployment, after the continued upload');

 // Pausing is not a failed attempt: the same two slices, dropped six times
 // over, are still sent (a slice that fails three times ends the upload), and
 // quick clicks neither lose a slice nor leave the upload waiting.
 reset({hold:true});
 const two=payload(12);
 const second=stagedUploadWithProgress(target,two.form,'反复暂停');
 for(let round=0;round<6;round++){
   await until(()=>stageTest.active===2,'slices were not sent again after continuing, round '+round);
   el('progPause').click();await sleep(10);
   assert(stageTest.active===0&&activeStagedUpload.paused,'round '+round+' did not pause');
   el('progPause').click();
 }
 await until(()=>stageTest.active===2,'slices were not sent again after the last round');
 assert(Object.keys(stageTest.tries).length===2&&Object.values(stageTest.tries).every(times=>times===7)&&stageTest.aborted===12&&sent()===0,'the same two slices were not dropped six times and sent a seventh: '+JSON.stringify(stageTest.tries)+', '+stageTest.aborted+' dropped');
 for(let click=0;click<4;click++)el('progPause').click();
 assert(!activeStagedUpload.paused&&el('progPause').textContent==='暂停上传','four quick clicks did not end continued');
 for(let click=0;click<3;click++)el('progPause').click();
 assert(activeStagedUpload.paused&&el('progPause').textContent==='继续上传'&&el('progFill').classList.contains('paused'),'three quick clicks did not end paused');
 stageTest.hold=false;
 await sleep(0);
 const quiet=stageTest.chunks.length;
 await sleep(300);
 assert(stageTest.chunks.length===quiet&&stageTest.active===0&&stageTest.pausedStarts===0&&sent()===0,'slices were sent after quick clicks ended paused');
 el('progPause').click();
 const repeated=await outcome(second,'upload paused repeatedly');
 assert(repeated==='completed','upload failed after repeated pauses: '+repeated);
 assert(sentOnce(two.chunks),'slices lost or sent twice after repeated pauses: '+JSON.stringify(stageTest.delivered));

 // With an upload limit, slices waiting for their turn wait for the pause
 // too; a limit changed meanwhile is the one shown after continuing.
 reset({rateLimit:655360,keepaliveRate:1310720,chunkDelay:5});
 const three=payload(16);
 const third=stagedUploadWithProgress(target,three.form,'限速暂停');
 await until(()=>sent()>=3,'limited upload did not start');
 assert(el('progText').textContent.includes('限速 '+transferRateLabel(655360)),'limit missing from the label: '+el('progText').textContent);
 el('progPause').click();await sleep(0);
 const limitedStarts=stageTest.chunks.length;
 await sleep(600);
 assert(stageTest.chunks.length===limitedStarts&&stageTest.active===0,'slices waiting for the limit were sent while paused');
 el('progPause').click();
 assert(el('progText').textContent.includes('限速 '+transferRateLabel(1310720)),'changed limit not taken from the keepalive: '+el('progText').textContent);
 const limited=await outcome(third,'limited upload');
 assert(limited==='completed'&&sentOnce(three.chunks),'limited upload after a pause: '+limited+', '+JSON.stringify(stageTest.delivered));

 // A paused upload is ended without continuing it first.
 reset({chunkDelay:40});
 const fourth=stagedUploadWithProgress(target,payload(30).form,'暂停后终止');
 await until(()=>sent()>=4&&stageTest.active>=1,'upload to end did not get going');
 el('progPause').click();
 await until(parked,'workers of the paused upload did not all wait');
 assert(!el('progCancel').hidden&&!el('progCancel').disabled,'cancel button unavailable while paused');
 const startsBeforeEnd=stageTest.chunks.length;
 let ended='';fourth.then(()=>{ended='completed';},error=>{ended=error.message;});
 el('progCancel').click();
 assert(el('progPause').hidden&&el('progPause').disabled&&!el('progFill').classList.contains('paused'),'pause button left after ending a paused upload');
 // Nothing is waited for but the waiting workers: the upload has ended by the next timer.
 await sleep(0);
 assert(ended==='上传已终止','ending a paused upload did not end it at once: '+(ended||'still waiting'));
 assert(stageTest.cancelled&&!stageTest.final&&stageTest.chunks.length===startsBeforeEnd,'paused upload was not cleaned up, or sent more');
 const aliveAtEnd=stageTest.keepalives.length;
 await sleep(350);
 assert(stageTest.keepalives.length===aliveAtEnd&&!activeStagedUpload,'keepalive went on after ending');
 progHide();
 assert(el('prog').style.display==='none'&&el('progCancel').hidden&&el('progPause').hidden,'bar left after ending a paused upload');

 // A second file takes the bar while the first is paused, and hands it back.
 reset({chunkDelay:40});
 const five=payload(20);
 const fifth=stagedUploadWithProgress(target,five.form,'先传的文件');
 await until(()=>sent()>=3,'first of two uploads did not get going');
 el('progPause').click();await sleep(0);
 const waiting=activeStagedUpload,other=new FormData();other.append('file',new File([new Uint8Array(70000)],'b.jar'));
 assert((await stagedUploadWithProgress('/api/nodes/n/services/other/jar',other,'后传的文件')).results[0].ok,'second upload failed');
 assert(activeStagedUpload===waiting&&waiting.paused&&sent()<five.chunks,'the paused upload did not get the bar back');
 assert(!el('progPause').hidden&&el('progPause').textContent==='继续上传'&&!el('progCancel').hidden&&el('progText').textContent==='先传的文件：上传已暂停'&&el('progFill').classList.contains('paused'),'the paused upload is not shown again: '+el('progText').textContent);
 progHide();
 assert(el('prog').style.display==='block','the second upload hid the paused one');
 el('progPause').click();
 const resumed=await outcome(fifth,'first of two uploads');
 assert(resumed==='completed'&&sentOnce(five.chunks),'first upload behind the second: '+resumed+', '+JSON.stringify(stageTest.delivered));
 progHide();

 // An upload limit lifted while the upload is paused (the keepalive answers
 // 0): after continuing, the label names no limit and nothing holds the
 // slices back. Under the limit (128 KiB/s) 64 KiB slices start half a second
 // apart, every one of them; without it some start sooner after another.
 reset({rateLimit:131072,keepaliveRate:0});
 const lifted=payload(16),labels=[];
 const liftedUpload=stagedUploadWithProgress(target,lifted.form,'暂停时放开',()=>labels.push(el('progText').textContent));
 await until(()=>sent()>=3,'upload under a limit to lift did not start');
 const heldGaps=stageTest.starts.slice(1).map((time,i)=>time-stageTest.starts[i]);
 assert(el('progText').textContent.includes('限速 '+transferRateLabel(131072))&&heldGaps.every(gap=>gap>=450),'the limit did not hold slices back before the pause: '+el('progText').textContent+', '+heldGaps.map(Math.round));
 el('progPause').click();
 await until(()=>stageTest.keepalives.length>=1,'paused upload did not ask the Server about its slices');
 await sleep(0);
 stageTest.starts=[];labels.length=0;
 el('progPause').click();
 assert(el('progText').textContent==='暂停时放开：分片上传到控制端','lifted limit still named after continuing: '+el('progText').textContent);
 const free=await outcome(liftedUpload,'upload whose limit was lifted');
 assert(free==='completed'&&sentOnce(lifted.chunks),'upload whose limit was lifted: '+free+', '+JSON.stringify(stageTest.delivered));
 const freeGaps=stageTest.starts.slice(1).map((time,i)=>time-stageTest.starts[i]);
 assert(freeGaps.length>=10&&Math.min(...freeGaps)<400,'slices were still held back to the lifted limit: '+freeGaps.map(Math.round));
 assert(labels.length>=10&&labels.every(text=>!text.includes('限速')),'a later slice named the lifted limit again: '+labels.find(text=>text.includes('限速')));
 progHide();

 // Three uploads at once: A paused, B going on behind, C paused in front.
 // B sends its slices, is distributed and ends without touching the bar,
 // which is C's all along; when C is ended the bar goes back to A, past the
 // ended B, and A is continued from there.
 reset({});laneReset();
 const uploadA=laneUpload('a',12,'文件A');
 await until(()=>laneSent('a')>=3,'A did not get going');
 el('progPause').click();await sleep(0);
 const controlA=activeStagedUpload,aPaused=frozen();
 assert(controlA.paused&&pausedBar('文件A')&&stagedUploadStack.length===1,'A is not shown as paused: '+aPaused);
 lanes.b.hold=true;lanes.b.transferHold=true;
 const seenB=[],uploadB=laneUpload('b',6,'文件B',(bytes,total,paused)=>seenB.push({bytes,total,paused:!!paused}));
 await until(()=>lanes.b.active>=2,'B did not start');
 const controlB=activeStagedUpload;
 assert(controlB!==controlA&&sendingBar('文件B'),'B did not take the bar from the paused A: '+frozen());
 const uploadC=laneUpload('c',12,'文件C');
 await until(()=>laneSent('c')>=3,'C did not get going');
 const controlC=activeStagedUpload;
 assert(controlC!==controlB&&sendingBar('文件C'),'C did not take the bar from B: '+frozen());
 el('progPause').click();await sleep(0);
 const cPaused=frozen(),stolen=[];
 assert(controlC.paused&&pausedBar('文件C')&&stagedUploadStack.length===3&&stagedUploadStack.every((item,i)=>item===[controlA,controlB,controlC][i]),'C is not paused in front of B and A: '+cPaused);
 // Whatever changes in the bar from here on is looked at, not only how it ends up.
 const watch=new MutationObserver(()=>{if(frozen()!==cPaused)stolen.push(frozen());});
 watch.observe(el('prog'),{subtree:true,childList:true,attributes:true,characterData:true});
 lanes.b.hold=false;
 await until(()=>controlB.phase==='transfer'&&controlB.operationID==='62','B did not reach distribution behind C');
 await sleep(1500);
 assert(!stolen.length&&frozen()===cPaused&&activeStagedUpload===controlC&&controlC.paused,'B, sending and then distributing behind C, changed the bar: '+(stolen[0]||frozen()));
 assert(laneSentOnce('b',uploadB.chunks)&&seenB.length>uploadB.chunks&&seenB.at(-1).bytes===uploadB.size&&seenB.every((item,i)=>item.total===uploadB.size&&!item.paused&&(!i||item.bytes>=seenB[i-1].bytes)),'B did not report its own progress while behind C: '+JSON.stringify(seenB.at(-1)));
 lanes.b.finishFinal(reply({results:[{ok:true}]}));
 assert(await outcome(uploadB.done,'B behind C')==='completed','B behind C did not deploy');
 await sleep(0);
 watch.disconnect();
 assert(!stolen.length&&frozen()===cPaused,'B, ending behind C, changed the bar: '+(stolen[0]||frozen()));
 assert(activeStagedUpload===controlC&&stagedUploadStack.length===2&&stagedUploadStack[0]===controlA&&stagedUploadStack[1]===controlC,'B ending did not leave A and C as they were');
 el('progCancel').click();
 assert(await outcome(uploadC.done,'C')==='上传已终止'&&lanes.c.cancelled&&!lanes.c.final,'C was not ended');
 assert(activeStagedUpload===controlA&&controlA.paused&&stagedUploadStack.length===1,'the bar did not go back to A past the ended B');
 assert(pausedBar('文件A')&&frozen()===aPaused,'A is not shown again as it was paused: '+frozen()+' instead of '+aPaused);
 assert(lanes.a.keepalives>=3&&laneSent('a')<uploadA.chunks,'A, behind the others, did not stay paused and kept: '+lanes.a.keepalives+' keepalives');
 progHide();
 assert(frozen()===aPaused,'hiding the bar lost the paused A: '+frozen());
 el('progPause').click();
 assert(sendingBar('文件A'),'A did not continue: '+frozen());
 assert(await outcome(uploadA.done,'A')==='completed'&&laneSentOnce('a',uploadA.chunks)&&lanes.a.final['X-JarPilot-Staged-Upload']==='aaaaaaaaaaaaaaaa.jar','A did not finish after B and C: '+JSON.stringify(lanes.a.delivered));
 assert(!activeStagedUpload&&!stagedUploadStack.length&&el('progPause').hidden&&el('progCancel').hidden,'buttons left after the last of three uploads');
 const aliveA=lanes.a.keepalives;
 await sleep(350);
 assert(lanes.a.keepalives===aliveA,'keepalive of A went on after it finished');
 progHide();
 assert(el('prog').style.display==='none','bar left after the last of three uploads');

 // The bar comes back to an upload that is being distributed to the Agent:
 // how far it has got meanwhile, and the buttons to pause and to end it.
 laneReset();lanes.b.transferHold=true;
 const uploadD=laneUpload('b',2,'文件D');
 await until(()=>activeStagedUpload&&activeStagedUpload.phase==='transfer'&&!el('progCancel').hidden,'D did not reach distribution');
 const controlD=activeStagedUpload;
 assert(bar().text==='文件D：分发到 node-b 0%'&&bar().pause==='暂停分发'&&bar().cancel==='可用','D distribution: '+frozen());
 lanes.c.hold=true;
 const uploadE=laneUpload('c',4,'文件E');
 await until(()=>lanes.c.active>=2,'E did not start');
 assert(activeStagedUpload!==controlD&&sendingBar('文件E'),'E did not take the bar from D: '+frozen());
 const eSending=frozen();
 lanes.b.transferBytes=2500000;
 await sleep(1500);
 assert(frozen()===eSending,'D, distributing behind E, changed the bar: '+frozen());
 el('progCancel').click();
 assert(await outcome(uploadE.done,'E')==='上传已终止','E was not ended');
 const back=bar();
 assert(activeStagedUpload===controlD&&back.shown&&back.text==='文件D：分发到 node-b 50%'&&!back.paused&&!back.indet&&back.pause==='暂停分发'&&back.cancel==='可用'&&el('progPct').textContent.startsWith('50% · ')&&el('progFill').style.width==='50%','D is not shown again as distributing: '+frozen());
 el('progCancel').click();
 assert(bar().cancel==='不可用','the button to end distribution can be pressed twice');
 assert(await outcome(uploadD.done,'D')==='上传已终止'&&lanes.b.cancelRequest.operation_id==='62'&&lanes.b.cancelRequest.client_id===lanes.b.final['X-JarPilot-Client-Operation'],'ending D after it got the bar back did not name its operation');
 progHide();
 assert(el('prog').style.display==='none'&&!activeStagedUpload&&!stagedUploadStack.length,'bar left after D');

 // Distribution is paused and continued on the Server: the bar turns amber
 // and stands still, and the buttons follow what the Server says.
 const pausedTransfer=(label,node,pct)=>{const now=bar();return now.shown&&now.text===label+'：分发已暂停（'+node+' '+pct+'%）'&&now.paused&&!now.indet&&now.pause==='继续分发'&&now.cancel==='可用'&&el('progFill').style.width===pct+'%'&&el('progConcurrency').hidden;};
 const distributingBar=(label,node,pct)=>{const now=bar();return now.shown&&now.text===label+'：分发到 '+node+' '+pct+'%'&&!now.paused&&!now.indet&&now.pause==='暂停分发'&&now.cancel==='可用';};
 laneReset();lanes.a.transferHold=true;lanes.a.transferBytes=1000000;
 const cardF=[],followF=()=>{};followF.onTransfer=(bytes,total,paused,node)=>cardF.push({bytes,total,paused,node});
 const uploadF=laneUpload('a',2,'文件F',followF);
 await until(()=>distributingBar('文件F','node-a',20),'F is not shown as distributing: '+frozen());
 const controlF=activeStagedUpload;
 assert(cardF.at(-1).bytes===1000000&&cardF.at(-1).total===5000000&&!cardF.at(-1).paused&&cardF.at(-1).node==='node-a','the card was not told of the distribution: '+JSON.stringify(cardF.at(-1)));
 // One click, one request: the button waits for the Server's answer.
 lanes.a.holdPause=()=>{};
 el('progPause').click();
 assert(bar().pause==='暂停分发（不可用）','the pause button can be pressed again before the answer: '+frozen());
 el('progPause').click();togglePauseCurrentUpload();
 await until(()=>lanes.a.pauses.length===1,'pausing did not ask the Server');
 await sleep(1500);
 assert(lanes.a.pauses.length===1&&bar().pause==='暂停分发（不可用）','polling or more clicks did not wait for the answer: '+lanes.a.pauses.length+', '+frozen());
 const answerF=lanes.a.holdPause;lanes.a.holdPause=null;answerF();
 await until(()=>pausedTransfer('文件F','node-a',20),'F is not shown as paused: '+frozen());
 assert(lanes.a.pauses[0].paused===true&&lanes.a.pauses[0].operation_id==='61'&&lanes.a.pauses[0].client_id===lanes.a.final['X-JarPilot-Client-Operation'],'pause request: '+JSON.stringify(lanes.a.pauses));
 assert(getComputedStyle(el('progFill')).backgroundColor==='rgb(245, 158, 11)','paused distribution is not amber');
 const fPaused=frozen();
 await sleep(1500);
 assert(frozen()===fPaused&&cardF.at(-1).paused&&!lanes.a.keepalives,'the paused distribution did not stand still: '+frozen());
 progHide();
 assert(frozen()===fPaused,'hiding the bar lost the paused distribution: '+frozen());

 // Another upload in front: the paused distribution changes nothing on the
 // bar, and has all of it back, amber, when the other one ends.
 lanes.b.hold=true;
 const uploadG=laneUpload('b',4,'文件G');
 await until(()=>lanes.b.active>=2,'G did not start');
 const gSending=frozen();
 assert(sendingBar('文件G')&&activeStagedUpload!==controlF,'G did not take the bar from the paused distribution: '+gSending);
 await sleep(1500);
 assert(frozen()===gSending&&controlF.transferPaused,'the paused distribution changed the bar of G: '+frozen());
 el('progPause').click();
 assert(controlF.transferPaused&&activeStagedUpload.paused&&lanes.a.pauses.length===1,'pausing G acted on the distribution behind it');
 el('progCancel').click();
 assert(await outcome(uploadG.done,'G')==='上传已终止','G was not ended');
 assert(activeStagedUpload===controlF&&frozen()===fPaused,'the paused distribution did not get the bar back in full: '+frozen()+' instead of '+fPaused);

 // A refused request changes nothing but says so; then it goes on.
 lanes.a.failPause='控制端忙';
 el('progPause').click();
 await until(()=>lanes.a.pauses.length===2&&!controlF.pausing,'continuing did not ask the Server');
 await sleep(0);
 assert(frozen()===fPaused&&el('toast').textContent==='继续分发失败：控制端忙','refused continue: '+frozen());
 lanes.a.failPause='';
 el('progPause').click();
 await until(()=>distributingBar('文件F','node-a',20),'F did not continue: '+frozen());
 assert(lanes.a.pauses.length===3&&lanes.a.pauses[2].paused===false,'continue request: '+JSON.stringify(lanes.a.pauses));
 // Paused and continued from elsewhere (the task list): the bar follows.
 lanes.a.transferBytes=2500000;lanes.a.paused=true;
 await until(()=>pausedTransfer('文件F','node-a',50),'a pause from the task list is not shown: '+frozen());
 lanes.a.paused=false;
 await until(()=>distributingBar('文件F','node-a',50),'continuing from the task list is not shown: '+frozen());
 // The machine has every byte and restarts the service: nothing to hold back.
 lanes.a.transferBytes=5000000;
 await until(()=>!bar().pause&&!bar().cancel,'buttons left after the last byte: '+frozen());
 const pausesF=lanes.a.pauses.length;
 togglePauseCurrentUpload();
 await sleep(800);
 assert(lanes.a.pauses.length===pausesF&&bar().text==='文件F：分发到 node-a 100%'&&!bar().paused,'paused after the last byte: '+frozen());
 lanes.a.finishFinal(reply({results:[{ok:true}]}));
 assert(await outcome(uploadF.done,'F')==='completed','F did not complete after pausing');
 assert(el('progPause').hidden&&el('progPause').textContent==='暂停上传'&&!el('progFill').classList.contains('paused')&&!activeStagedUpload,'the pause button was not put back after F');
 progHide();
 assert(el('prog').style.display==='none','bar left after F');

 // A batch: paused while the first machine restarts, the next one waits, with
 // no file on its way. Ending it from there needs no continue first.
 laneReset();lanes.c.transferHold=true;lanes.c.transferBytes=5000000;
 lanes.c.task={total:3,current:0,cancellable:true,pausable:true};
 const uploadH=laneUpload('c',2,'文件H');
 await until(()=>bar().text==='文件H：分发到 node-c 100%'&&bar().pause==='暂停分发'&&bar().cancel==='可用','a batch between machines cannot be paused or ended: '+frozen());
 el('progPause').click();
 await until(()=>lanes.c.paused,'the batch was not paused');
 lanes.c.task={...lanes.c.task,current:1,phase:'已处理 JAR：node-c',transfer_total:0,transfer_bytes:0,transfer_node:''};
 await until(()=>bar().text==='文件H：分发已暂停','the batch waiting between machines is not shown as paused: '+frozen());
 assert(bar().paused&&!bar().indet&&bar().pause==='继续分发'&&bar().cancel==='可用'&&el('progPct').textContent==='33% · 已完成 1/3 台','paused batch: '+frozen());
 el('progCancel').click();
 assert(!bar().pause&&bar().cancel==='不可用','buttons while the paused batch is being ended: '+frozen());
 assert(await outcome(uploadH.done,'H')==='上传已终止'&&lanes.c.cancelRequest.operation_id==='63'&&lanes.c.pauses.length===1,'the paused batch was not ended at once: '+JSON.stringify(lanes.c.pauses));
 progHide();
 assert(el('prog').style.display==='none'&&el('progPause').hidden&&!stagedUploadStack.length,'bar left after H');

 // Ended while the pause is still on its way: the Server ends the distribution
 // first and then refuses the pause. Whether that answer comes before the one
 // to ending, after it, or once the upload is over, it is no failure to report.
 for(const when of ['cancelling','cancelled','finished']){
   laneReset();
   Object.assign(lanes.a,{transferHold:true,transferBytes:1000000,holdPause:()=>{},holdCancel:when==='cancelling'?()=>{}:null,holdEnd:when!=='finished'});
   const uploadI=laneUpload('a',2,'文件I');
   await until(()=>distributingBar('文件I','node-a',20),'I is not shown as distributing: '+frozen());
   const controlI=activeStagedUpload,pollI=controlI.poll;
   let pollsI=0;
   controlI.poll=()=>{pollsI++;return pollI();};
   el('toast').textContent='';
   el('progPause').click();
   await until(()=>lanes.a.pauses.length===1,'pausing I did not ask the Server');
   el('progCancel').click();
   await until(()=>lanes.a.cancelRequest&&controlI[when],'I is not '+when);
   lanes.a.failPause='已请求终止该操作';lanes.a.holdPause();
   await until(()=>!controlI.pausing,'the refused pause of I was not answered');
   await sleep(0);
   assert(el('toast').textContent==='','a pause refused because I was ended ('+when+') is shown as a failure: '+el('toast').textContent);
   assert(pollsI===(when==='cancelling'?1:0),'progress of I read '+pollsI+' times after the refused pause ('+when+')');
   if(when==='cancelling')lanes.a.holdCancel();
   if(when!=='finished'){
     await until(()=>controlI.cancelled,'I was not ended');
     assert(!bar().pause&&!bar().cancel&&bar().text==='文件I：正在终止分发…','I is not shown as being ended ('+when+'): '+frozen());
     lanes.a.finishFinal(reply({error:'transfer revoked'},502));
   }
   assert(await outcome(uploadI.done,'I')==='上传已终止'&&lanes.a.cancelled&&lanes.a.cancelRequest.operation_id==='61'&&lanes.a.pauses.length===1,'I was not ended cleanly ('+when+'): '+JSON.stringify(lanes.a.pauses));
   progHide();
   assert(el('toast').textContent===''&&el('prog').style.display==='none'&&el('progPause').hidden&&el('progCancel').hidden&&!stagedUploadStack.length,'bar or message left after I ('+when+'): '+el('toast').textContent);
 }

 // Something else takes the bar while an upload is paused (a batch restart):
 // the two buttons and the paused look go, the upload stays paused behind
 // it, and hiding the bar afterwards gives the upload all of it back.
 reset({chunkDelay:40});
 const six=payload(20),sixth=stagedUploadWithProgress(target,six.form,'让出进度条');
 await until(()=>sent()>=3,'upload to stand behind a batch did not get going');
 el('progPause').click();await sleep(0);
 const waitingBar=frozen(),waitingStarts=stageTest.chunks.length,waitingUpload=activeStagedUpload;
 assert(pausedBar('让出进度条'),'upload to stand behind a batch is not shown as paused: '+waitingBar);
 for(const [name,take] of [['progStage',()=>progStage('批量重启 web',40,'2/5 个')],['progShow',()=>progShow('打包中',10,0,0)],['progIndet',()=>progIndet('批量重启…')]]){
   progHide();
   assert(frozen()===waitingBar,'the paused upload was not shown again before '+name+': '+frozen());
   take();
   assert(el('progPause').hidden&&el('progCancel').hidden&&!el('progFill').classList.contains('paused'),name+' left the buttons or the look of the paused upload on a bar that is not its own: '+frozen());
   assert(activeStagedUpload===waitingUpload&&waitingUpload.paused,name+' continued or lost the paused upload');
 }
 assert(el('progText').textContent==='批量重启…'&&el('progFill').classList.contains('indet'),'batch not shown: '+frozen());
 await sleep(300);
 assert(stageTest.chunks.length===waitingStarts&&waitingUpload.paused&&el('progText').textContent==='批量重启…'&&el('progPause').hidden&&el('progCancel').hidden,'the paused upload moved, or took the bar back, during the batch: '+frozen());
 progHide();
 assert(frozen()===waitingBar&&pausedBar('让出进度条'),'the paused upload did not get the bar back in full: '+frozen()+' instead of '+waitingBar);
 // An upload that is going on draws itself again with its next slice, buttons and all.
 el('progPause').click();
 progIndet('批量重启…');
 assert(el('progPause').hidden&&el('progCancel').hidden,'buttons of a running upload left on a bar that is not its own');
 await until(()=>sendingBar('让出进度条'),'the running upload did not draw itself and its buttons again: '+frozen());
 const yielded=await outcome(sixth,'upload behind a batch');
 assert(yielded==='completed'&&sentOnce(six.chunks),'upload behind a batch: '+yielded+', '+JSON.stringify(stageTest.delivered));
 progHide();

 // Workers with nothing to send (two of the four here) do not sit out a
 // timer: a pause has all four waiting at once, and ending ends at once.
 reset({hold:true});
 const idle=stagedUploadWithProgress(target,payload(12).form,'闲置的并发');
 await until(()=>stageTest.active===2,'upload with idle workers did not start');
 el('progPause').click();
 await sleep(0);
 assert(parked()&&!activeStagedUpload.paceWaiters.length,'idle workers did not stop for the pause at once: '+activeStagedUpload.pauseWaiters.length+' of 4 waiting');
 el('progPause').click();
 await until(()=>stageTest.active===2,'slices were not sent again by the upload with idle workers');
 let idleEnd='';idle.then(()=>{idleEnd='completed';},error=>{idleEnd=error.message;});
 el('progCancel').click();
 await sleep(0);
 assert(idleEnd==='上传已终止','ending an upload with idle workers waited for them: '+(idleEnd||'still waiting'));
 progHide();

 reset({failOnce:true});
 const smallFd=new FormData();smallFd.append('file',new File([new Uint8Array(7)],'app.jar'));
 stageTest.hold=true;stageTest.final=null;
 const cancelled=stagedUploadWithProgress(target,smallFd,'取消部署');
 await new Promise(resolve=>setTimeout(resolve,0));
 assert(!document.getElementById('progCancel').hidden,'cancel button missing during chunk upload');
 cancelCurrentUpload();
 try { await cancelled;throw new Error('cancelled upload completed'); }
 catch(error){assert(error.message==='上传已终止','wrong cancellation result: '+error.message);}
 assert(stageTest.cancelled&&!stageTest.final,'cancel did not clean staging or still deployed');
 stageTest.hold=false;stageTest.cancelled=false;stageTest.transferHold=true;stageTest.final=null;
 const transfer=stagedUploadWithProgress(target,smallFd,'分发部署');
 for(let i=0;i<2000&&(!activeStagedUpload||activeStagedUpload.phase!=='transfer'||document.getElementById('progCancel').hidden);i++)await new Promise(resolve=>setTimeout(resolve,20));
 assert(!document.getElementById('progCancel').hidden&&activeStagedUpload.phase==='transfer','cancel button missing during Agent transfer: '+JSON.stringify({phase:activeStagedUpload&&activeStagedUpload.phase,final:!!stageTest.final,hold:stageTest.transferHold,text:document.getElementById('progText').textContent}));
 // A Server that does not say the distribution can be paused: only ended.
 assert(el('progPause').hidden&&el('progPause').disabled,'pause button shown although the Server does not offer a pause');
 togglePauseCurrentUpload();
 assert(!activeStagedUpload.paused&&el('progPause').hidden&&!el('progFill').classList.contains('paused')&&!stageTest.keepalives.length,'distribution was paused');
 await cancelCurrentUpload();
 try{await transfer;throw new Error('cancelled transfer completed');}
 catch(error){assert(error.message==='上传已终止','wrong transfer cancellation result: '+error.message);}
 assert(stageTest.transferCancelled&&stageTest.cancelRequest.operation_id==='42'&&stageTest.cancelRequest.client_id===stageTest.final['X-JarPilot-Client-Operation'],'transfer cancel did not bind current operation');
 document.documentElement.dataset.stagedUploadTest='PASS';
})().catch(e=>{document.documentElement.dataset.stagedUploadTest='FAIL';const p=document.createElement('pre');p.id='staged-upload-error';p.textContent=e.stack;document.body.appendChild(p)});</script>`;
const frame=`<!doctype html><meta charset="utf-8"><body style="margin:0"><iframe src="test.html#layout" style="width:390px;height:844px;border:0"></iframe>
<script>addEventListener('message',event=>{if(!event.data||!event.data.stagedUploadLayout)return;const p=document.createElement('pre');p.id='staged-upload-error';p.textContent=event.data.error;document.body.appendChild(p);document.documentElement.dataset.stagedUploadTest=event.data.stagedUploadLayout;});</script></body>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-staged-upload-'));
const browse=(page,profile)=>new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,profile),'--virtual-time-budget=180000','--dump-dom','file://'+page],{timeout:90000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));
const passed=(output,what)=>{if(!output.includes('data-staged-upload-test="PASS"')){const failures=[...output.matchAll(/<pre id="staged-upload-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length&&failures.at(-1)[1]?failures.at(-1)[1]:what+' did not finish')}};
(async()=>{try{
  const file=path.join(temp,'test.html'),layout=path.join(temp,'layout.html');
  fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));
  fs.writeFileSync(layout,frame);
  passed(await browse(file,'profile'),'staged upload test');
  passed(await browse(layout,'profile-layout'),'390px layout test');
  console.log('PASS: parallel chunks, retry, pause/continue from where it stopped, repeated and quick pauses, pause under a limit, limit lifted while paused, ending a paused upload, two and three uploads sharing the bar, bar handed back during distribution, distribution paused and continued on the Server (one request per click, refused, from the task list, behind another upload, between machines of a batch, ended while paused, ended while the pause is on its way, no pause after the last byte), other work taking the bar from a paused upload, idle workers woken at once, staged upload cancel, Agent transfer cancel, 390px layout')
}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
