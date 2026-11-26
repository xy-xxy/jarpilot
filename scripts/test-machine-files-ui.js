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
 if(url==='/api/nodes')return response([{id:'n',name:'Agent',online:true,os:'linux',arch:'amd64',version:'0.62.9',data_dir:'/tmp/demo',machine_files:true,machine_file_advanced:true,machine_file_mkdir:true,services:[]}]);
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
   if(p.op==='mkdir'){(machineTest.files[p.path]=machineTest.files[p.path]||[]).push({name:p.new_name,is_dir:true});return response({result:'ok',path:p.path+'/'+p.new_name});}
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
 assert(oneLine(longRow)&&longRow.getBoundingClientRect().right<=el('machineFilesTree').getBoundingClientRect().right+1,'long name pushed the details off the line');
 machineTest.files['/tmp/demo/sub'].pop();await machineFilesLoad('/tmp/demo/sub');
 assert(folder().querySelector('.mf-caret').textContent==='▾'&&folder().getAttribute('aria-expanded')==='true','expanded folder arrow did not turn down');
 folder().click();assert(!document.getElementById('machineFilesTree').textContent.includes('inside.txt'),'clicking the arrow again did not collapse');
 assert(el('machineFilesPath').value==='/tmp/demo','collapsing did not show the containing folder');
 await machineFilesToggle('/tmp/demo/sub');machineFilesChooseUpload();
 assert(machineFilesState.uploadTarget==='/tmp/demo/sub','toolbar upload does not target the folder in the path box');
 await machineFilesUp();assert(el('machineFilesPath').value==='/tmp/demo'&&machineFilesState.root==='/tmp/demo','上一级 did not go up from the path box folder');
 machineFilesState.uploadTarget='/tmp/demo';
 await machineFilesToggle('/tmp/demo/sub');
 // Rows carry only the name and details; every action is in the right-click menu.
 assert(!document.querySelector('#machineFilesTree select, #machineFilesTree .mf-actions')&&[...document.querySelectorAll('#machineFilesTree .mf-row')].every(row=>row.querySelectorAll('button').length<=1),'rows still carry action buttons');
 await machineFilesCopyPath('/tmp/demo/file.txt');assert(machineTest.copied==='/tmp/demo/file.txt','absolute path not copied');
 // The right-click menu replaces the browser's and lists the row's actions plus creating a folder.
 const rowOf=p=>document.querySelector('#machineFilesTree .mf-row[data-mf-path="'+p+'"]'),menu=()=>el('machineFilesMenu');
 const rightClick=(target,x=60,y=80)=>!target.dispatchEvent(new MouseEvent('contextmenu',{bubbles:true,cancelable:true,clientX:x,clientY:y}));
 const items=()=>[...menu().querySelectorAll('button')].map(b=>b.textContent+(b.disabled?'(off)':'')).join(',');
 const pick=text=>[...menu().querySelectorAll('button')].find(b=>b.textContent===text).click();
 const key=k=>document.activeElement.dispatchEvent(new KeyboardEvent('keydown',{key:k,bubbles:true,cancelable:true}));
 assert(rightClick(rowOf('/tmp/demo/file.txt').querySelector('.mf-name')),'browser menu not replaced on a file');
 assert(!menu().hidden&&items()==='查看,编辑,下载,复制路径,移动,重命名,删除,在所在文件夹新建文件夹','file menu: '+items());
 assert(document.activeElement===menu().querySelector('button')&&menu().querySelector('.mf-menu-title').textContent==='file.txt','menu did not take focus or name the file');
 key('ArrowDown');assert(document.activeElement.textContent==='编辑','arrow keys do not move through the menu');
 key('ArrowUp');key('ArrowUp');assert(document.activeElement.textContent==='在所在文件夹新建文件夹','arrow keys do not wrap');
 key('Escape');assert(menu().hidden&&el('machineFilesDrawer').classList.contains('open'),'Escape did not close only the menu');
 machineTest.copied='';rightClick(rowOf('/tmp/demo/file.txt'));pick('复制路径');await new Promise(r=>setTimeout(r,0));
 assert(machineTest.copied==='/tmp/demo/file.txt'&&menu().hidden,'menu action did not run or menu stayed open');
 rightClick(rowOf('/tmp/demo/sub'));
 assert(items()===(machineFilesState.expanded.has('/tmp/demo/sub')?'进入,收起':'进入,展开')+',新建文件夹,上传到此文件夹,下载（zip）,复制路径,重命名,删除','folder menu: '+items());
 document.body.dispatchEvent(new MouseEvent('mousedown',{bubbles:true}));assert(menu().hidden,'clicking elsewhere did not close the menu');
 window.prompt=()=>'logs';rightClick(rowOf('/tmp/demo/sub'));pick('新建文件夹');await new Promise(r=>setTimeout(r,50));
 assert(machineTest.calls.some(p=>p.op==='mkdir'&&p.path==='/tmp/demo/sub'&&p.new_name==='logs')&&rowOf('/tmp/demo/sub/logs'),'new folder not created inside the folder');
 const current=machineFilesState.current;window.prompt=()=>'made-here';
 const blank=document.createElement('div');blank.style.height='40px';el('machineFilesTree').appendChild(blank);
 assert(rightClick(blank),'browser menu not replaced on empty space');
 assert(items()==='新建文件夹,上传文件,刷新'&&menu().querySelector('.mf-menu-title').textContent===current,'empty-space menu: '+items());
 pick('新建文件夹');await new Promise(r=>setTimeout(r,50));
 assert(machineTest.calls.some(p=>p.op==='mkdir'&&p.path===current&&p.new_name==='made-here'),'empty-space folder not created in the current folder');
 // A name that opens nothing still takes focus, so Shift+F10 reaches its menu.
 machineTest.files['/tmp/demo'].push({name:'blob.bin',is_regular:true,editable:false,size:9,mod_time:'2026-11-15 10:00'});await machineFilesRefresh();
 const blob=rowOf('/tmp/demo/blob.bin').querySelector('.mf-name');blob.focus();
 assert(document.activeElement===blob&&rightClick(blob,0,0)&&items()==='查看(off),编辑(off),下载,复制路径,移动,重命名,删除,在所在文件夹新建文件夹','keyboard menu on a plain file: '+items());
 closeMachineFilesMenu();
 // A long press opens the menu on touch screens, and lifting the finger does not also click the row.
 const treeBox=el('machineFilesTree'),fileName2=rowOf('/tmp/demo/file.txt').querySelector('.mf-name');
 machineFilesTouch({touches:[{clientX:50,clientY:60}],target:fileName2,currentTarget:treeBox});await new Promise(r=>setTimeout(r,650));
 let lifted=false;machineFilesTouchEnd({cancelable:true,preventDefault(){lifted=true}});
 assert(!menu().hidden&&menu().querySelector('.mf-menu-title').textContent==='file.txt'&&lifted,'long press did not open the menu');
 closeMachineFilesMenu();
 machineFilesTouch({touches:[{clientX:50,clientY:60}],target:fileName2,currentTarget:treeBox});machineFilesTouchMove({touches:[{clientX:50,clientY:120}]});await new Promise(r=>setTimeout(r,650));
 assert(menu().hidden,'scrolling the tree opened the menu');
 machineTest.files['/tmp/demo']=machineTest.files['/tmp/demo'].filter(f=>f.name!=='blob.bin');await machineFilesRefresh();
 nodes.find(n=>n.id==='n').machine_file_mkdir=false;machineFilesState.advanced=false;
 rightClick(rowOf('/tmp/demo/sub'));const off=[...menu().querySelectorAll('button')].find(b=>b.textContent==='新建文件夹');
 assert(off.disabled&&off.title.includes('升级')&&items().includes('重命名(off)')&&items().includes('进入')&&!items().includes('进入(off)'),'old Agent menu: '+items());
 closeMachineFilesMenu();nodes.find(n=>n.id==='n').machine_file_mkdir=true;machineFilesState.advanced=true;
 window.prompt=message=>message.includes('文件夹')?'new-folder':'renamed.txt';
 machineTest.files['/tmp/demo/sub']=machineTest.files['/tmp/demo/sub'].filter(f=>!f.is_dir);
 machineTest.files[current]=(machineTest.files[current]||[]).filter(f=>f.name!=='made-here');
 await machineFilesRefresh();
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
(async()=>{try{const file=path.join(temp,'test.html');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));const output=await new Promise((resolve,reject)=>execFile(chrome,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--virtual-time-budget=10000','--dump-dom','file://'+file],{timeout:25000,maxBuffer:10<<20},(err,stdout,stderr)=>err?reject(new Error(err.message+' '+stderr)):resolve(stdout)));if(!output.includes('data-machine-files-test="PASS"')){const failures=[...output.matchAll(/<pre id="machine-files-error">([\s\S]*?)<\/pre>/g)];throw new Error(failures.length?failures.at(-1)[1]:'machine file test did not finish')}console.log('PASS: machine file tree, folder arrow expand/collapse, click file name to view, copy path on files only, path box follows expand/collapse, one-line rows with shortened names, path copy, view/edit, rename, delete, upload, concurrent expand, folder errors, right-click menu (row actions, new folder, keyboard, old Agent)')}finally{fs.rmSync(temp,{recursive:true,force:true})}})().catch(e=>{console.error(e);process.exitCode=1});
