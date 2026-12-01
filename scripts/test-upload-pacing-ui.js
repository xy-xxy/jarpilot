// node scripts/test-upload-pacing-ui.js
// Uploading over a link the file fills, the page's own requests still get
// through: the upload sends few slices at once when slices queue, and more
// when they come back quickly, at most four (a browser opens six connections
// to one address).
const fs = require('fs'), os = require('os'), path = require('path');
const { execFile } = require('child_process');
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const html = require('./lib/ui-page').indexHtml();
const setup = `<script>
// One link: slices go over it one after another (txMs each) and take rttMs
// more to answer; a page request waits for what is queued before it.
window.pace={txMs:300,rttMs:20,linkFree:0,active:0,maxActive:0,pageWaits:[],inFlight:[]};
const reply=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
  if(url.includes('/api/operations/mine'))return reply({active:[]});
  if(url.includes('upload_stage=init'))return reply({upload_id:'0123456789abcdef.bin',chunk_size:65536,chunks:Math.ceil(JSON.parse(opt.body).size/65536)},201);
  if(url.includes('upload_stage=chunk')){
    pace.active++;pace.maxActive=Math.max(pace.maxActive,pace.active);
    const now=performance.now(),start=Math.max(now,pace.linkFree);pace.linkFree=start+pace.txMs;
    await new Promise(resolve=>setTimeout(resolve,pace.linkFree-now+pace.rttMs));
    pace.active--;return reply({});
  }
  if(url.includes('/machine-files/upload'))return reply({result:'ok'});
  return reply({});
};
</script>`;
const run = `<script>(async()=>{
  const assert=(value,message)=>{if(!value)throw Error(message)};
  const upload=chunks=>{const fd=new FormData();fd.append('path','/opt/a.bin');fd.append('file',new File([new Uint8Array(chunks*65536)],'a.bin'));return stagedUploadWithProgress('/api/nodes/n/machine-files/upload',fd,'上传');};
  const sample=()=>{const timer=setInterval(()=>{pace.pageWaits.push(Math.max(0,pace.linkFree-performance.now()));pace.inFlight.push(pace.active);},250);return ()=>clearInterval(timer);};

  // A slow link (300 ms a slice): one or two at once on average (it probes
  // one more now and then, and backs off when that one queues), so a page
  // request waits about one slice on average.
  let stop=sample();await upload(40);stop();
  const average=list=>list.reduce((a,b)=>a+b,0)/list.length,mean=average(pace.pageWaits),inFlight=average(pace.inFlight);
  assert(inFlight<=2.5&&mean<=pace.txMs+120,'slow link: '+inFlight.toFixed(1)+' slices at once on average ('+pace.maxActive+' at most), page requests waited '+Math.round(mean)+' ms on average');

  // A quick link far away (5 ms a slice, 150 ms round trip): up to four.
  Object.assign(pace,{txMs:5,rttMs:150,linkFree:0,maxActive:0,pageWaits:[],inFlight:[]});
  await upload(40);
  assert(pace.maxActive===4,'long quick link used '+pace.maxActive+' slices at once');
  progHide();
  document.documentElement.dataset.uploadPacingTest='PASS';
})().catch(error=>{document.documentElement.dataset.uploadPacingTest='FAIL';const p=document.createElement('pre');p.id='upload-pacing-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-upload-pacing-ui-'));
const page = path.join(dir, 'test.html');
fs.writeFileSync(page, html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>'));
execFile(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--user-data-dir=' + path.join(dir, 'profile'), '--virtual-time-budget=120000', '--dump-dom', 'file://' + page], { timeout: 60000, maxBuffer: 12 << 20 }, (error, stdout, stderr) => {
  try {
    if (error || !stdout.includes('data-upload-pacing-test="PASS"')) throw Error((stdout.match(/<pre id="upload-pacing-error">([\s\S]*?)<\/pre>/) || [])[1] || error?.message || stderr || 'upload pacing test did not finish');
    console.log('PASS: uploads keep few slices in flight on a full link and up to four on a quick one');
  } catch (failure) { console.error(failure.message); process.exitCode = 1; }
  finally { fs.rmSync(dir, { recursive: true, force: true }); }
});
