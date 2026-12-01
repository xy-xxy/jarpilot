// node scripts/test-forwarder-upload-ui.js
// Uploads through a port forwarder: a chunk the forwarder refuses as too large
// is not retried; when the forwarder stops waiting for the final reply, the
// page follows the operation until the Server is done instead of failing at
// once; the Server's own errors are reported as before.
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
window.fwd={chunks:0,cancelled:0,polls:0,activeFor:0,client:'',pollFails:false};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
  if(url.includes('/api/operations/mine')){
    fwd.polls++;
    if(fwd.pollFails)return reply({error:'offline'},500);
    return reply({active:fwd.activeFor-- > 0?[{id:'7',client_id:fwd.client,phase:'分发到 node-a'}]:[]});
  }
  if(url.includes('upload_stage=init'))return reply({upload_id:'0123456789abcdef.bin',chunk_size:524288,chunks:Math.ceil(JSON.parse(opt.body).size/524288)},201);
  if(url.includes('upload_stage=cancel')){fwd.cancelled++;return reply({cancelled:true});}
  return reply({});
};
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)};
  waitOwnOperation.interval=5;
  const proxyError=(status)=>{const e=new Error('forwarder '+status);e.status=status;e.fromProxy=true;return e;};
  const original=stagedUploadRequest;
  let mode='';
  stagedUploadRequest=async(url,body,headers={},signal)=>{
    if(url.includes('upload_stage=chunk')){fwd.chunks++;if(mode==='413')throw proxyError(413);return {index:Number(headers['X-JarPilot-Chunk-Index'])};}
    if(headers['X-JarPilot-Staged-Upload']){
      fwd.client=headers['X-JarPilot-Client-Operation'];
      if(mode==='504')throw proxyError(504);
      if(mode==='server'){const e=new Error('目标机器磁盘已满');e.status=500;throw e;}
      return {result:'ok'};
    }
    return original(url,body,headers,signal);
  };
  const form=size=>{const fd=new FormData();fd.append('path','/opt/a.bin');fd.append('file',new File([new Uint8Array(size)],'a.bin'));return fd;};
  const upload=async size=>{try{return await stagedUploadWithProgress('/api/nodes/n/machine-files/upload',form(size),'上传 a.bin');}catch(error){return error;}};

  // The Server's chunk size is taken as given.
  let result=await upload(3*524288+5);
  assert(result.result==='ok'&&fwd.chunks===4,'512 KiB chunks not used: '+fwd.chunks);

  // A chunk refused by the forwarder (413) stops the upload without retries.
  mode='413';fwd.chunks=0;fwd.cancelled=0;
  result=await upload(524288);
  assert(result instanceof Error&&result.message==='forwarder 413'&&fwd.chunks===1&&fwd.cancelled===1,'413 retried or staging kept: '+fwd.chunks+'/'+fwd.cancelled);

  // The forwarder stops waiting for the final reply: follow the operation.
  mode='504';fwd.polls=0;fwd.cancelled=0;fwd.activeFor=4;
  result=await upload(1000);
  assert(result instanceof Error&&/HTTP 504/.test(result.message)&&/在控制端已经结束.*确认结果后再决定是否重新上传/.test(result.message)&&/proxy_read_timeout/.test(result.message),'gateway timeout message: '+result.message);
  assert(fwd.activeFor<0&&fwd.polls>=7,'did not wait for the operation to end: polls '+fwd.polls);
  assert(fwd.cancelled===0,'staged upload cancelled after the Server took it');

  // If the Server cannot be asked, the page says the outcome is unknown.
  fwd.pollFails=true;
  assert(await waitOwnOperation('x')===false,'repeated read failures reported as done');
  fwd.pollFails=false;

  // The Server's own error on the final request is reported at once.
  mode='server';fwd.polls=0;
  result=await upload(1000);
  assert(result instanceof Error&&result.message==='目标机器磁盘已满','server error replaced: '+result.message);
  document.documentElement.dataset.forwarderUploadTest='PASS';
})().catch(error=>{document.documentElement.dataset.forwarderUploadTest='FAIL';const p=document.createElement('pre');p.id='forwarder-upload-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-forwarder-upload-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=10000', '--dump-dom', 'file://' + page], { timeout: 30000, maxBuffer: 12 << 20 }, (error, stdout, stderr) => {
  try {
    if (error || !stdout.includes('data-forwarder-upload-test="PASS"')) throw Error((stdout.match(/<pre id="forwarder-upload-error">([\s\S]*?)<\/pre>/) || [])[1] || error?.message || stderr || 'forwarder upload test did not finish');
    console.log('PASS: uploads through a forwarder: 512 KiB chunks, no retry on 413, the operation followed after a gateway timeout, Server errors unchanged');
  } catch (failure) { console.error(failure.message); process.exitCode = 1; }
  finally { fs.rmSync(dir, { recursive: true, force: true }); }
});
