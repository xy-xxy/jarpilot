// Run: node scripts/test-jdk-existing-ui.js
const fs=require('fs'),http=require('http'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.jdkTest={list:[],calls:[],certInit:null,certChunks:[],certFinal:null};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 const method=opt.method||'GET',body=typeof opt.body==='string'&&opt.body?JSON.parse(opt.body):null;
 jdkTest.calls.push({url,method,body});
 if(url==='/api/me')return reply({role:'admin',role_id:'admin',username:'admin',csrf:'csrf-jdk-test'});
 if(url==='/api/nodes')return reply([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.68.1',jdk_register:true,jdk_cert_import:true,services:[]}]);
 if(url==='/api/node-groups')return reply({groups:[]});
 if(url==='/api/server/info')return reply({version:'0.68.1',sysinfo:{},upgrade:{supported:false}});
 if(url==='/api/dial')return reply({endpoints:[]});
 if(url.startsWith('/api/operations/mine'))return reply({active:[]});
 if(url==='/api/nodes/n/jdks'&&method==='GET')return reply({jdks:jdkTest.list});
 if(url==='/api/nodes/n/jdks/register'&&method==='POST'){jdkTest.list.push({name:body.name,path:body.path,external:true,has_java:true,mod_time:'2026-11-16',imported_certs:[]});return reply({result:'ok'});}
 if(url==='/api/nodes/n/jdks/bisheng25/certs?upload_stage=init'&&method==='POST'){jdkTest.certInit=body;return reply({upload_id:'0123456789abcdef.bin',chunk_size:524288,chunks:Math.ceil(body.size/524288)},201);}
 if(url==='/api/nodes/n/jdks/bisheng25/certs?upload_stage=chunk'&&method==='POST'){const raw=opt.body;const size=raw?(raw.size||raw.byteLength||raw.length||0):0;jdkTest.certChunks.push({headers:opt.headers,size});return reply({index:Number(opt.headers['X-JarPilot-Chunk-Index']),sha256:'deadbeef'});}
 if(url==='/api/nodes/n/jdks/bisheng25/certs'&&method==='POST'){jdkTest.certFinal=opt.headers;if(jdkTest.list[0])jdkTest.list[0].imported_certs=[{alias:jdkTest.certInit.fields.alias,subject:'CN=deepseek.com',issuer:'CN=Test CA',not_before:'2026-01-01',not_after:'2027-01-01',sha256:'AA:BB',imported_at:'2026-12-05'}];return reply({result:'ok',backup:'/opt/bisheng-jdk-25/lib/security/cacerts.bak'});}
 if(url.endsWith('/registration')&&method==='DELETE'){jdkTest.list=[];return reply({result:'ok'});}
 return reply({});
};
window.JarPilotCrypto={request:(method,url,opt={})=>fetch((opt.base||'')+url,{...opt,method})};
window.confirm=()=>true;
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};
 assert(location.protocol==='http:','expected http: protocol so uploadWithProgress uses stagedUploadWithProgress');
 await refresh();selNode('n');openJdk();await loadJdks(true);
 assert(document.getElementById('jdkExistingPath'),'existing JDK registration input missing');
 document.getElementById('jdkExistingName').value='bisheng25';document.getElementById('jdkExistingPath').value='/opt/bisheng-jdk-25';
 await registerExistingJdk();
 assert(document.getElementById('jdkBody').textContent.includes('机器已有 · 仅登记'),'external JDK source not shown');
 assert(jdkSelectHtml('test_java').includes('/opt/bisheng-jdk-25'),'registered JDK unavailable to service form');

 chooseJdkCert('bisheng25');
 assert(document.getElementById('jdkCertSection')&&document.getElementById('jdkCertSection').open,'JDK cert section did not open');
 document.getElementById('jdkCertAlias').value='deepseek-ca';
 document.getElementById('jdkCertPassword').value='custom-store-pass';
 const dt=new DataTransfer();
 dt.items.add(new File([new Uint8Array(1300).fill(67)],'deepseek.crt',{type:'application/x-x509-ca-cert'}));
 document.getElementById('jdkCertCRT').files=dt.files;
 jdkCertFileChanged();
 assert(document.getElementById('jdkCertFileName').textContent.includes('deepseek.crt'),'CRT filename preview not updated');
 await uploadJdkCert();
 assert(jdkTest.certInit&&jdkTest.certInit.size===1300&&jdkTest.certInit.filename==='deepseek.crt'&&jdkTest.certInit.fields.alias==='deepseek-ca'&&jdkTest.certInit.fields.store_password==='custom-store-pass','cert staged init payload mismatch: '+JSON.stringify(jdkTest.certInit));
 assert(jdkTest.certChunks.length===1&&jdkTest.certChunks[0].headers['X-JarPilot-Upload-ID']==='0123456789abcdef.bin'&&jdkTest.certChunks[0].headers['X-JarPilot-Chunk-Index']==='0'&&jdkTest.certChunks[0].size===1300,'cert staged chunk mismatch: '+JSON.stringify(jdkTest.certChunks));
 assert(jdkTest.certFinal&&jdkTest.certFinal['X-JarPilot-Staged-Upload']==='0123456789abcdef.bin','cert final staged commit missing header: '+JSON.stringify(jdkTest.certFinal));
 assert(document.getElementById('jdkCertPassword').value==='','cert password input was not cleared after upload');
 await loadJdks(true);
 assert(document.getElementById('jdkBody').textContent.includes('deepseek-ca'),'imported cert not rendered after reload');

 assert(document.getElementById('jdkBody').querySelector('button[onclick*="unregisterJdk"]'),'external JDK lacked safe unregister action');
 await unregisterJdk('bisheng25');assert(!jdkTest.list.length,'external JDK registration not removed');
 document.documentElement.dataset.jdkExistingTest='PASS';
})().catch(e=>{document.documentElement.dataset.jdkExistingTest='FAIL';const p=document.createElement('pre');p.id='jdk-existing-error';p.textContent=e.stack;document.body.appendChild(p)});</script>`;
const page=html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>');
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-jdk-existing-'));
const server=http.createServer((req,res)=>{
 if(req.url.startsWith('/assets/')){res.setHeader('Content-Type','application/javascript; charset=utf-8');res.end('');return;}
 res.setHeader('Content-Type','text/html; charset=utf-8');res.end(page);
});
server.listen(0,'127.0.0.1',async()=>{
 try{
  const port=server.address().port;
  const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=60000','--dump-dom',`http://127.0.0.1:${port}/`],{timeout:35000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));
  if(!output.includes('data-jdk-existing-test="PASS"')){const failures=[...output.matchAll(/<pre id="jdk-existing-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'JDK UI test did not finish')}
  console.log('PASS: register existing JDK, staged CRT upload over http:, display source/certs, select in service, unregister');
 }catch(e){console.error(e);process.exitCode=1;}
 finally{server.close();fs.rmSync(temp,{recursive:true,force:true});}
});
