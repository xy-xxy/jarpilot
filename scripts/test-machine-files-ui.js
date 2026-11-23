// Run: node scripts/test-machine-files-ui.js
const fs=require('fs'),os=require('os'),path=require('path'),{execFile}=require('child_process');
const chrome=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!chrome)throw new Error('Chrome/Chromium required');
const html=require('./lib/ui-page').indexHtml();
const setup=`<script>
window.machineTest={calls:[],copied:'',uploaded:'',files:{'/tmp/demo':[ {name:'sub',is_dir:true,editable:false},{name:'file.txt',is_regular:true,editable:true,size:5,mod_time:'2026-11-15'} ],'/tmp/demo/sub':[{name:'inside.txt',is_regular:true,editable:true,size:2}]}};
const response=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async(url,opt={})=>{
 if(url==='/api/me')return response({role:'admin',role_id:'admin',username:'admin'});
 if(url==='/api/nodes')return response([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.62.9',data_dir:'/tmp/demo',machine_files:true,machine_file_advanced:true,services:[]}]);
 if(url==='/api/node-groups')return response({groups:[]});
 if(url==='/api/server/info')return response({version:'0.62.6',sysinfo:{},upgrade:{supported:false}});
 if(url==='/api/dial')return response({endpoints:[]});
 if(url.includes('/machine-files')){
   const p=JSON.parse(opt.body||'{}');machineTest.calls.push(p);
   if(p.op==='list'&&machineTest.delay)await new Promise(r=>setTimeout(r,machineTest.delay));
   if(p.op==='list'&&p.path===machineTest.fail)return response({error:'权限不足'},403);
   if(p.op==='list')return response({files:machineTest.files[p.path]||[],more:false,next_offset:(machineTest.files[p.path]||[]).length});
   if(p.op==='read')return response({content:'hello'});
   if(p.op==='write')return response({result:'ok'});
   if(p.op==='move')return response({result:'ok'});
   if(p.op==='rename-dir'){machineTest.files['/tmp/demo'].find(f=>f.name==='sub').name=p.new_name;machineTest.files['/tmp/demo/'+p.new_name]=machineTest.files['/tmp/demo/sub'];delete machineTest.files['/tmp/demo/sub'];return response({result:'ok'});}
   if(p.op==='delete-dir'){machineTest.files['/tmp/demo']=machineTest.files['/tmp/demo'].filter(f=>f.name!=='new-folder');return response({result:'ok'});}
   if(p.op==='rename'){const list=machineTest.files['/tmp/demo'];list.find(f=>f.name==='file.txt').name=p.new_name;return response({result:'ok'});}
   if(p.op==='delete'){machineTest.files['/tmp/demo']=machineTest.files['/tmp/demo'].filter(f=>f.name!=='renamed.txt');return response({result:'ok'});}
 }
 return response({});
};
window.XMLHttpRequest=class{constructor(){this.upload={};}open(method,url){this.url=url;}setRequestHeader(){}send(body){machineTest.uploaded=body.get('path');this.status=200;this.responseText='{}';this.onload();}};
window.confirm=()=>true;window.prompt=message=> message.includes('文件夹')?'new-folder':'renamed.txt';
Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async value=>{machineTest.copied=value;}}});
</script>`;
const run=`<script>(async()=>{
 const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};const el=id=>document.getElementById(id);
 await refresh();selNode('n');await openMachineFiles();
 assert(document.getElementById('machineFilesTree').textContent.includes('file.txt'),'root directory did not render');
 const body=document.querySelector('#machineFilesDrawer .d-body').getBoundingClientRect(),tree=document.getElementById('machineFilesTree').getBoundingClientRect();
 assert(tree.width>=body.width-40&&tree.bottom>=body.bottom-24,'machine file list did not fill the drawer');
 const folder=()=>document.querySelector('#machineFilesTree button.mf-name[data-machine-path="/tmp/demo/sub"]');
 assert(folder()&&folder().querySelector('.mf-caret').textContent==='▸'&&folder().getAttribute('aria-expanded')==='false','folder has no collapsed arrow left of its icon');
 assert(![...document.querySelectorAll('#machineFilesTree button')].some(b=>b.textContent==='展开'||b.textContent==='收起'),'old expand button still shown');
 assert(document.querySelector('#machineFilesTree .mf-name:not([aria-expanded]) .mf-caret'),'file rows lack the aligned arrow column');
 folder().click();await new Promise(r=>setTimeout(r,50));
 assert(document.getElementById('machineFilesTree').textContent.includes('inside.txt'),'nested folder did not expand');
 assert(el('machineFilesPath').value==='/tmp/demo/sub'&&machineFilesState.current==='/tmp/demo/sub','expanding a folder did not show it in the path box');
 const insideRow=document.querySelector('#machineFilesTree [data-machine-path="/tmp/demo/sub/inside.txt"]').closest('.mf-row');
 const r=[...insideRow.children].map(c=>c.getBoundingClientRect());
 assert(Math.max(...r.map(b=>b.top))<Math.min(...r.map(b=>b.bottom)),'nested file row wrapped onto two lines');
 const long='a-very-long-configuration-file-name-that-cannot-fit-in-the-drawer-'.repeat(4)+'.yml';
 machineTest.files['/tmp/demo/sub'].push({name:long,is_regular:true,editable:true,size:3,mod_time:'2026-11-15 10:00'});
 await machineFilesLoad('/tmp/demo/sub');
 const longName=document.querySelector('#machineFilesTree button.mf-name[data-machine-path="/tmp/demo/sub/'+long+'"]'),longRow=longName.closest('.mf-row'),label=longName.querySelector('.mf-label');
 assert(label.scrollWidth>label.clientWidth&&getComputedStyle(label).textOverflow==='ellipsis'&&label.title===long,'long name is not shortened with a full-name tooltip');
 const oneLine=row=>{const r=[...row.children].map(c=>c.getBoundingClientRect());return Math.max(...r.map(b=>b.top))<Math.min(...r.map(b=>b.bottom))};
 assert(oneLine(longRow)&&longRow.getBoundingClientRect().right<=el('machineFilesTree').getBoundingClientRect().right+1,'long name pushed buttons off the line');
 machineTest.files['/tmp/demo/sub'].pop();await machineFilesLoad('/tmp/demo/sub');
 assert(folder().querySelector('.mf-caret').textContent==='▾'&&folder().getAttribute('aria-expanded')==='true','expanded folder arrow did not turn down');
 folder().click();assert(!document.getElementById('machineFilesTree').textContent.includes('inside.txt'),'clicking the arrow again did not collapse');
 assert(el('machineFilesPath').value==='/tmp/demo','collapsing did not show the containing folder');
 await machineFilesToggle('/tmp/demo/sub');machineFilesChooseUpload();
 assert(machineFilesState.uploadTarget==='/tmp/demo/sub','toolbar upload does not target the folder in the path box');
 await machineFilesUp();assert(el('machineFilesPath').value==='/tmp/demo'&&machineFilesState.root==='/tmp/demo','上一级 did not go up from the path box folder');
 machineFilesState.uploadTarget='/tmp/demo';
 await machineFilesToggle('/tmp/demo/sub');
 const fileMore=[...document.querySelectorAll('#machineFilesTree select[data-machine-kind="file"]')].find(s=>s.dataset.machinePath==='/tmp/demo/file.txt');
 const dirMore=[...document.querySelectorAll('#machineFilesTree select[data-machine-kind="dir"]')].find(s=>s.dataset.machinePath==='/tmp/demo/sub');
 assert(fileMore&&[...fileMore.options].map(o=>o.textContent).join(',')==='更多,编辑,移动,重命名,删除','file more is not the requested dropdown');
 assert(dirMore&&[...dirMore.options].map(o=>o.textContent).join(',')==='更多,上传,下载,重命名,删除','folder more is not the requested dropdown');
 const copyFor=p=>[...document.querySelectorAll('#machineFilesTree button')].find(b=>b.dataset.machinePath===p&&b.textContent==='复制路径');
 assert(!copyFor('/tmp/demo/sub')&&copyFor('/tmp/demo/file.txt'),'copy path should be offered on files only');
 await machineFilesCopyPath('/tmp/demo/file.txt');assert(machineTest.copied==='/tmp/demo/file.txt','absolute path not copied');
 const fileName=document.querySelector('#machineFilesTree button.mf-name[data-machine-path="/tmp/demo/file.txt"]');
 assert(fileName&&getComputedStyle(fileName).cursor==='pointer','viewable file name is not a clickable link');
 fileName.click();await new Promise(r=>setTimeout(r,50));
 assert(document.getElementById('machineFilesContent')?.value==='hello'&&machineTest.calls.some(p=>p.op==='read'&&p.path==='/tmp/demo/file.txt'),'clicking the file name did not open the file');
 machineFilesCloseEditor();
 await machineFilesView('/tmp/demo/file.txt');assert(document.getElementById('machineFilesContent').value==='hello'&&document.getElementById('machineFilesContent').readOnly,'file viewer failed');
 await machineFilesEdit('/tmp/demo/file.txt');assert(!document.getElementById('machineFilesContent').readOnly,'file editor remained read-only');
 await machineFilesSave();assert(machineTest.calls.some(p=>p.op==='write'&&p.path==='/tmp/demo/file.txt'),'file edit not submitted');
 await machineFilesRename('/tmp/demo/file.txt');assert(document.getElementById('machineFilesTree').textContent.includes('renamed.txt'),'rename did not refresh tree');
 await machineFilesDelete('/tmp/demo/renamed.txt');assert(!document.getElementById('machineFilesTree').textContent.includes('renamed.txt'),'delete did not refresh tree');
 window.prompt=()=>'/tmp/demo';await machineFilesMove('/tmp/demo/sub/inside.txt');assert(machineTest.calls.some(p=>p.op==='move'&&p.destination==='/tmp/demo'),'file move was not submitted');
 window.prompt=message=>message.includes('文件夹')?'new-folder':'renamed.txt';
 const picker=document.getElementById('machineFilesUploadInput');Object.defineProperty(picker,'files',{configurable:true,value:[new File(['data'],'new.txt')]});
 await machineFilesUpload();assert(machineTest.uploaded==='/tmp/demo/new.txt','upload used wrong absolute path');
 machineFilesChooseUpload('/tmp/demo/sub');await machineFilesUpload();assert(machineTest.uploaded==='/tmp/demo/sub/new.txt','folder upload used wrong directory');
 let downloaded='';downloadTreeFile=url=>{downloaded=url};machineFilesDownloadFolder('/tmp/demo/sub');assert(downloaded.includes('/download-folder?path='),'folder download did not use zip endpoint');
 await machineFilesRenameFolder('/tmp/demo/sub');assert(document.getElementById('machineFilesTree').textContent.includes('new-folder'),'folder rename did not refresh tree: '+JSON.stringify({calls:machineTest.calls.slice(-3),toast:document.getElementById('toast').textContent,root:machineFilesState.root}));
 await machineFilesDeleteFolder('/tmp/demo/new-folder');assert(!document.getElementById('machineFilesTree').textContent.includes('new-folder'),'folder delete did not refresh tree');
 machineTest.files['/tmp/demo'].push({name:'a',is_dir:true},{name:'b',is_dir:true},{name:'bad',is_dir:true});
 machineTest.files['/tmp/demo/a']=[{name:'a.txt',is_regular:true,size:1}];machineTest.files['/tmp/demo/b']=[{name:'b.txt',is_regular:true,size:1}];
 await machineFilesRefresh();machineTest.delay=50;
 await Promise.all([machineFilesToggle('/tmp/demo/a'),machineFilesToggle('/tmp/demo/b')]);
 const both=document.getElementById('machineFilesTree').textContent;
 assert(both.includes('a.txt')&&both.includes('b.txt'),'expanding a folder while another loads was dropped: '+both);
 machineTest.fail='/tmp/demo/bad';await machineFilesToggle('/tmp/demo/bad');
 assert(document.querySelector('#machineFilesTree [data-machine-path="/tmp/demo/bad"][onclick^="machineFilesLoad"]')&&document.getElementById('machineFilesTree').textContent.includes('读取失败：权限不足'),'folder load error was not shown with a retry in the tree');
 machineTest.fail='';await machineFilesLoad('/tmp/demo/bad');
 assert(!document.getElementById('machineFilesTree').textContent.includes('读取失败'),'retry did not clear the folder error');
 document.documentElement.dataset.machineFilesTest='PASS';
})().catch(error=>{document.documentElement.dataset.machineFilesTest='FAIL';const p=document.createElement('pre');p.id='machine-files-error';p.textContent=error.stack;document.body.appendChild(p)});</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-machine-files-'));
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-machine-files-test="PASS"')){const failures=[...output.matchAll(/<pre id="machine-files-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'machine file test did not finish')}console.log('PASS: machine file tree, folder arrow expand/collapse, click file name to view, copy path on files only, path box follows expand/collapse, one-line rows with shortened names, path copy, view/edit, rename, delete, upload, concurrent expand, folder errors')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
