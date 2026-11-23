// Run: node scripts/test-page-find-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.fetch=async url=>({ok:true,status:200,text:async()=>JSON.stringify(url==='/api/me'?{role:'admin',username:'admin'}:url==='/api/nodes'?[]:url==='/api/node-groups'?{groups:[]}:url==='/api/dial'?{endpoints:[]}:{sysinfo:{},upgrade:{supported:false}})});
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,message)=>{if(!ok)throw Error(message)};
 await refresh();applyPageRefresh(0);
 openDrawer('updDrawer');document.getElementById('updBody').innerHTML='<div id="findEditor"></div>';
 initCodeEditor('findEditor','alpha\\nbeta alpha','yaml');
 const editor=document.getElementById('findEditor_t');editor.focus();
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'f',ctrlKey:true,bubbles:true,cancelable:true}));
 assert(!document.getElementById('pageFind').hidden&&document.getElementById('pageFindScope').value==='current','Ctrl+F did not target current editor');
 const input=document.getElementById('pageFindInput');input.value='alpha';input.dispatchEvent(new Event('input'));
 assert(editor.selectionStart===0&&editor.selectionEnd===5&&document.getElementById('pageFindStatus').textContent==='1/2','editor search missed first match');
 pageFindNext(1);assert(editor.selectionStart===11&&document.getElementById('pageFindStatus').textContent==='2/2','editor next did not select second match');
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true}));
 assert(document.getElementById('pageFind').hidden&&document.getElementById('updDrawer').classList.contains('open'),'Escape closed editor instead of find bar');
 openDrawer('terminalDrawer');document.getElementById('terminalOutput').textContent='first target, second target';
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'f',ctrlKey:true,bubbles:true,cancelable:true}));
 assert(document.getElementById('pageFindScope').value==='current','output search did not choose current content');
 input.value='target';input.dispatchEvent(new Event('input'));
 assert(window.getSelection().toString()==='target'&&document.getElementById('pageFindStatus').textContent==='1/2','output content was not selected');
 closePageFind();closeDrawers();document.getElementById('main').innerHTML='<p>unique-page-search-token</p>';
 document.dispatchEvent(new KeyboardEvent('keydown',{key:'f',ctrlKey:true,bubbles:true,cancelable:true}));
 assert(document.getElementById('pageFindScope').value==='page','global search did not choose whole page');
 input.value='unique-page-search-token';input.dispatchEvent(new Event('input'));
 assert(document.getElementById('pageFindStatus').textContent==='已定位','global search did not find visible page content');
 document.documentElement.dataset.pageFindTest='PASS';
})().catch(error=>{document.documentElement.dataset.pageFindTest='FAIL';const out=document.createElement('pre');out.id='page-find-error';out.textContent=error.stack;document.body.appendChild(out)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-page-find-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(error,stdout,stderr)=>error?reject(Error(error.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-page-find-test="PASS"')){const failures=[...output.matchAll(/<pre id="page-find-error">([\s\S]*?)<\/pre>/g)];throw Error(failures.length?failures.at(-1)[1]:'Ctrl+F test did not finish')}console.log('PASS: Ctrl+F searches editor, output and whole page')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(error=>{console.error(error);process.exitCode=1});
