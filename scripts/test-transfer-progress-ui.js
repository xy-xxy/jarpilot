// node scripts/test-transfer-progress-ui.js: browser shows server-to-Agent bytes.
const fs = require('fs'), os = require('os'), path = require('path'), http = require('http');
const { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const setup = `<script>
window.progressTest={requests:[],xhr:null};
window.fetch=async url=>{
  progressTest.requests.push(url);
  const data=url==='/api/me'?{role:'developer',username:'dev',csrf:'test'}:
    url.startsWith('/api/operations/mine?')?{active:[{client_id:progressTest.xhr.headers['X-JarPilot-Client-Operation'],phase:'正在分发到 node-a',transfer_node:'node-a',transfer_bytes:50,transfer_total:100,current:0,total:2}]}:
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
  const label=document.getElementById('progText').textContent,pct=document.getElementById('progPct').textContent;
  if(!label.includes('node-a 50%')||!pct.includes('25%')||!progressTest.requests.some(url=>url.startsWith('/api/operations/mine?client_id=')))throw new Error('target byte progress missing: '+label+' / '+pct);
  progStage('部署 Nacos nacos-main：正在分发到目标机器 node-a 50%',42,'1/1 台 · 155.5 MB / 211.6 MB');
  const width=document.getElementById('prog').getBoundingClientRect().width;
  if(width<=440||width>innerWidth-23)throw new Error('progress panel did not adapt to content and viewport: '+width);
  progressTest.xhr.respond();await pending;
  document.documentElement.dataset.transferProgressTest='PASS';
})().catch(error=>{document.documentElement.dataset.transferProgressTest='FAIL';document.body.insertAdjacentHTML('beforeend','<pre id="transfer-progress-error">'+error.message+'</pre>')});</script>`;
const page = html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>');
const server = http.createServer((req,res)=>{res.setHeader('Content-Type','text/html; charset=utf-8');res.end(page)});
server.listen(0,'127.0.0.1',async()=>{
  const profile=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-transfer-progress-'));
  try {
    const url='http://127.0.0.1:'+server.address().port+'/';
    const stdout=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+profile,'--virtual-time-budget=6000','--dump-dom',url],{timeout:25000,maxBuffer:10<<20},(error,output,stderr)=>error?reject(new Error(error.message+' '+stderr)):resolve(output)));
    if(!stdout.includes('data-transfer-progress-test="PASS"'))throw new Error((stdout.match(/<pre id="transfer-progress-error">([^<]+)/)||[])[1]||'progress test did not finish');
    console.log('PASS: distribution progress shows current target and overall percentage');
  } catch(error){console.error(error.message);process.exitCode=1;}
  finally{server.close();fs.rmSync(profile,{recursive:true,force:true})}
});
