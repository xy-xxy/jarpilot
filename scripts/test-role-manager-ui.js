// Run: node scripts/test-role-manager-ui.js
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const {spawn} = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const setup = `<script>
window.roleTest={roles:[
  {id:'admin',name:'超级管理员',base:'admin',builtin:true,menus:['dashboard','machines','services','accounts'],actions:['accounts.manage','service.add']},
  {id:'manager',name:'管理员',base:'manager',builtin:true,menus:['dashboard','machines','services','accounts'],actions:['accounts.manage','service.add']},
  {id:'operator',name:'运维',base:'operator',builtin:true,menus:['machines','services'],actions:['service.add']},
  {id:'developer',name:'开发',base:'developer',builtin:true,menus:['machines','services'],actions:['service.add']},
  {id:'viewer',name:'只读',base:'viewer',builtin:true,menus:['machines','services'],actions:[]}
],users:[{username:'admin',role:'admin',all_nodes:true}],calls:[]};
window.confirm=()=>true;
const response=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
window.fetch=async (url,opt={})=>{
  const method=opt.method||'GET', body=opt.body&&typeof opt.body==='string'?JSON.parse(opt.body):{};
  roleTest.calls.push({url,method,body});
  if(url==='/api/me')return response({role:'admin',role_id:'admin',role_name:'超级管理员',menus:'dashboard,machines,services,accounts',actions:'accounts.manage,service.add',username:'admin'});
  if(url==='/api/nodes')return response([]);
  if(url==='/api/server/info')return response({version:'0.60.2',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return response({endpoints:[]});
  if(url==='/api/node-groups')return response({groups:[]});
  if(url==='/api/users'&&method==='GET')return response({users:roleTest.users});
  if(url==='/api/roles'&&method==='GET')return response({roles:roleTest.roles,menus:[{id:'machines',label:'机器列表'},{id:'monitoring',label:'监控'},{id:'services',label:'受管服务'}],actions:[{id:'service.add',label:'添加服务',group:'添加服务'},{id:'service.control',label:'启停服务',group:'服务运维'},{id:'machine.terminal',label:'执行终端命令',group:'机器'},{id:'release.rollback',label:'整批回退发布',group:'发布与告警'}]});
  if(url==='/api/roles'&&method==='POST'){roleTest.roles.push({...body,builtin:false});return response({result:'saved'});}
  if(url==='/api/roles/developer'&&method==='PUT'){const index=roleTest.roles.findIndex(role=>role.id==='developer');roleTest.roles[index]={...body,builtin:true};return response({result:'saved'});}
  if(url==='/api/users'&&method==='POST'){roleTest.users.push({username:body.username,role:body.role,all_nodes:false});return response({result:'created'},201);}
  if(url==='/api/operations')return response({active:[],recent:[],upgrade:{state:'idle'}});
  throw new Error('unexpected API '+method+' '+url);
};
</script>`;
const run = `<script>
(async()=>{
  const assert=(ok,msg)=>{if(!ok)throw new Error(msg)};
  const tick=()=>new Promise(resolve=>setTimeout(resolve,0));
  await refresh(); await tick(); openAccountDrawer(); await tick();
  assert(!document.getElementById('roleAdminCard').hidden,'role editor absent for super administrator');
  const select=document.getElementById('roleEditorSelect'); select.value='__new__'; renderRoleEditor();
  document.getElementById('roleEditorID').value='release_ops';
  document.getElementById('roleEditorName').value='发布运维';
  assert(!document.getElementById('roleEditorBase'),'permission template is still visible');
  assert(document.querySelector('#roleMenuChoices input[value="machines"]')&&document.querySelector('#roleMenuChoices input[value="monitoring"]'),'machine list and monitoring are not separate menu choices');
  const groups=[...document.querySelectorAll('#roleActionChoices .role-action-group')].map(group=>[group.querySelector('.role-group-title').textContent,[...group.querySelectorAll('input')].map(input=>input.value).join()]);
  assert(JSON.stringify(groups)===JSON.stringify([['添加服务','service.add'],['服务运维','service.control'],['机器','machine.terminal'],['发布与告警','release.rollback']]),'operations not grouped: '+JSON.stringify(groups));
  document.querySelector('#roleMenuChoices input[value="services"]').checked=true;
  document.querySelector('#roleActionChoices input[value="service.add"]').checked=true;
  await saveRoleEditor();
  assert(roleTest.roles.some(role=>role.id==='release_ops'),'new role was not saved');
  assert([...document.querySelectorAll('#newAccountRole option')].some(option=>option.value==='release_ops'),'new role not available for account');
  document.getElementById('openCreateAccountBtn').click();
  assert(document.getElementById('createAccountDialog').open,'create account modal did not open');
  document.getElementById('newAccountName').value='worker';
  document.getElementById('newAccountRole').value='release_ops';
  document.getElementById('newAccountPassword').value='password-123';
  await createAccount();
  assert(!document.getElementById('createAccountDialog').open,'create account modal remained open after success');
  assert(roleTest.users.some(user=>user.username==='worker'&&user.role==='release_ops'),'account did not bind custom role');
  select.value='developer'; renderRoleEditor();
  const terminal=document.querySelector('#roleActionChoices input[value="machine.terminal"]');
  assert(terminal&&!terminal.disabled,'developer role cannot select terminal button');
  terminal.checked=true; await saveRoleEditor();
  assert(roleTest.roles.find(role=>role.id==='developer').actions.includes('machine.terminal'),'newly granted button was not saved');
  select.value='__new__'; renderRoleEditor(); setAccountTab('roles');
  const roleCount=roleTest.roles.length;
  await saveRoleEditor();
  assert(roleTest.roles.length===roleCount&&document.activeElement===document.getElementById('roleEditorName'),'empty role name was not focused');
  document.getElementById('roleEditorName').value='值班角色';
  await saveRoleEditor();
  assert(roleTest.roles.some(role=>role.name==='值班角色'&&/^role_[a-z0-9_]+$/.test(role.id)),'blank role ID was not generated');
  const monitorBox=document.createElement('div'); monitorBox.className='sibar'; monitorBox.innerHTML='<span id="siData" data-role-menu="monitoring">metrics</span>'; document.body.appendChild(monitorBox);
  myRoleMenus=new Set(['machines','services']); myRoleActions=new Set(['service.control']); applyRoleControlVisibility();
  assert(monitorBox.querySelector('#siData').dataset.roleHidden==='1'&&getComputedStyle(monitorBox.querySelector('#siData')).display==='none','monitoring remained visible under machine-list-only role');
  myRoleMenus=new Set(['monitoring']); applyRoleControlVisibility();
  assert(!monitorBox.querySelector('#siData').dataset.roleHidden&&!document.getElementById('nodeSidebar').dataset.roleHidden,'monitoring-only role cannot reach machine monitoring');
  myRoleMenus=new Set(['machines','services']); applyRoleControlVisibility();
  assert(document.getElementById('serviceTabAdd').dataset.roleHidden==='1','ungranted Add Service button remained visible');
  assert(document.getElementById('dbDrawer').dataset.roleHidden==='1','ungranted database menu remained visible');
  applyPageRefresh(0); if(svTimer)clearInterval(svTimer);
  document.documentElement.dataset.roleManagerTest='PASS';
})().catch(error=>{document.documentElement.dataset.roleManagerTest='FAIL';const pre=document.createElement('pre');pre.id='role-manager-error';pre.textContent=error.stack;document.body.appendChild(pre)});
</script>`;
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-role-manager-'));
(async()=>{
  try{
    const page=path.join(temp,'test.html');fs.writeFileSync(page,html.replace('<script>',setup+'<script>').replace('</body>',run+'</body>'));
    const result=await new Promise((resolve,reject)=>{
      const child=spawn(browser,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile'),'--dump-dom','--virtual-time-budget=5000','file://'+page]);
      let stdout='',stderr='';const timer=setTimeout(()=>child.kill(),15000);
      child.stdout.on('data',data=>stdout+=data);child.stderr.on('data',data=>stderr+=data);
      child.on('error',reject);child.on('close',()=>{clearTimeout(timer);resolve({stdout,stderr})});
    });
    if(!result.stdout.includes('data-role-manager-test="PASS"')){
      const failures=[...result.stdout.matchAll(/<pre id="role-manager-error">([\s\S]*?)<\/pre>/g)];
      throw new Error(failures.length?failures[failures.length-1][1]:result.stderr||'role UI test did not finish');
    }
    console.log('PASS: role editor with grouped operations, custom role binding, menu and button visibility');
  }finally{fs.rmSync(temp,{recursive:true,force:true,maxRetries:10,retryDelay:100})}
})().catch(error=>{console.error(error);process.exitCode=1});
