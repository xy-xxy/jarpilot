// Run: node scripts/test-staged-upload-ui.js
// Reading file slices (Blob.arrayBuffer) is real I/O that headless Chrome's
// virtual time does not wait for: it may skip ahead meanwhile. The budget and
// the wait for the transfer phase are generous so such skips cannot use them up;
// each wait ends as soon as its condition holds.
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.stageTest={active:0,maxActive:0,chunks:[],tries:{},final:null,cancelled:false,hold:false,transferHold:false,transferCancelled:false,finishFinal:null};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 if(url==='/api/operations/mine/cancel'){
   stageTest.transferCancelled=true;stageTest.cancelRequest=JSON.parse(opt.body);
   setTimeout(()=>stageTest.finishFinal(reply({error:'transfer revoked'},502)),0);
   return reply({message:'cancel requested'},202);
 }
 if(url.includes('/api/operations/mine'))return reply({active:stageTest.transferHold&&stageTest.final?[{id:'42',client_id:stageTest.final['X-JarPilot-Client-Operation'],cancellable:true,transfer_total:5000000,transfer_bytes:7,transfer_node:'node-a'}]:[]});
 if(url.includes('upload_stage=init'))return reply({upload_id:'0123456789abcdef.jar',chunk_size:65536,chunks:Math.ceil(JSON.parse(opt.body).size/65536)},201);
 if(url.includes('upload_stage=chunk')){
   const index=Number(opt.headers['X-JarPilot-Chunk-Index']);stageTest.chunks.push(index);stageTest.tries[index]=(stageTest.tries[index]||0)+1;
   stageTest.active++;stageTest.maxActive=Math.max(stageTest.maxActive,stageTest.active);
   try {
     if(stageTest.hold)await new Promise((resolve,reject)=>opt.signal.aborted?reject(new Error('aborted')):opt.signal.addEventListener('abort',()=>reject(new Error('aborted')),{once:true}));
     else await new Promise(resolve=>setTimeout(resolve,20));
   } finally { stageTest.active--; }
   if(index===1&&stageTest.tries[index]===1)return reply({error:'temporary network failure'},503);
   return reply({index});
 }
 if(url.includes('upload_stage=cancel')){stageTest.cancelled=true;return reply({cancelled:true});}
 if(url.startsWith('/api/nodes/n/services/app/jar')){stageTest.final=opt.headers;return stageTest.transferHold?new Promise(resolve=>stageTest.finishFinal=resolve):reply({results:[{ok:true}]});}
 return reply({});
};
</script>`;
const run=`<script>(async()=>{
 const assert=(condition,message)=>{if(!condition)throw new Error(message)};
 assert(uploadWorkerLimit(100)===4&&uploadWorkerLimit(2)===2,'upload concurrency limit is not 4 or exceeds chunk count');
 const data=new Uint8Array(60*65536+7);data.fill(65);
 const fd=new FormData();fd.append('targets','n2');fd.append('file',new File([data],'app.jar'));
 const result=await stagedUploadWithProgress('/api/nodes/n/services/app/jar?restart=1',fd,'部署 app');
 assert(result.results[0].ok,'final deployment response missing');
 assert(stageTest.maxActive>=4,'chunks did not use increased concurrency');
 assert(stageTest.tries[1]===2&&stageTest.chunks.length===62,'failed chunk did not retry independently');
 assert(stageTest.final['X-JarPilot-Staged-Upload']==='0123456789abcdef.jar','final request did not reference staged file');
 assert(!stageTest.cancelled,'successful upload was cancelled');
 const smallFd=new FormData();smallFd.append('file',new File([new Uint8Array(7)],'app.jar'));
 stageTest.hold=true;stageTest.final=null;
 const cancelled=stagedUploadWithProgress('/api/nodes/n/services/app/jar?restart=1',smallFd,'取消部署');
 await new Promise(resolve=>setTimeout(resolve,0));
 assert(!document.getElementById('progCancel').hidden,'cancel button missing during chunk upload');
 cancelCurrentUpload();
 try { await cancelled;throw new Error('cancelled upload completed'); }
 catch(error){assert(error.message==='上传已终止','wrong cancellation result: '+error.message);}
 assert(stageTest.cancelled&&!stageTest.final,'cancel did not clean staging or still deployed');
 stageTest.hold=false;stageTest.cancelled=false;stageTest.transferHold=true;stageTest.final=null;
 const transfer=stagedUploadWithProgress('/api/nodes/n/services/app/jar?restart=1',smallFd,'分发部署');
 for(let i=0;i<2000&&(!activeStagedUpload||activeStagedUpload.phase!=='transfer'||document.getElementById('progCancel').hidden);i++)await new Promise(resolve=>setTimeout(resolve,20));
 assert(!document.getElementById('progCancel').hidden&&activeStagedUpload.phase==='transfer','cancel button missing during Agent transfer: '+JSON.stringify({phase:activeStagedUpload&&activeStagedUpload.phase,final:!!stageTest.final,hold:stageTest.transferHold,text:document.getElementById('progText').textContent}));
 await cancelCurrentUpload();
 try{await transfer;throw new Error('cancelled transfer completed');}
 catch(error){assert(error.message==='上传已终止','wrong transfer cancellation result: '+error.message);}
 assert(stageTest.transferCancelled&&stageTest.cancelRequest.operation_id==='42'&&stageTest.cancelRequest.client_id===stageTest.final['X-JarPilot-Client-Operation'],'transfer cancel did not bind current operation');
 document.documentElement.dataset.stagedUploadTest='PASS';
})().catch(e=>{document.documentElement.dataset.stagedUploadTest='FAIL';const p=document.createElement('pre');p.id='staged-upload-error';p.textContent=e.stack;document.body.appendChild(p)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-staged-upload-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=180000','--dump-dom','file://'+file],{timeout:90000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-staged-upload-test="PASS"')){const failures=[...output.matchAll(/<pre id="staged-upload-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'staged upload test did not finish')}console.log('PASS: parallel chunks, retry, staged upload cancel, Agent transfer cancel')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
