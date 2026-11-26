// Generate screenshots of the current UI with fictional demo data.
// Run: node scripts/generate-system-manual-screenshots.js
const fs=require('fs'),os=require('os'),path=require('path');
const {spawnSync}=require('child_process');
const root=path.join(__dirname,'..');
const html=require('./lib/ui-page').indexHtml();
const browser=process.env.BROWSER_BIN||['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome','/usr/bin/google-chrome','/usr/bin/chromium'].find(fs.existsSync);
if(!browser)throw new Error('Chrome or Chromium required');
const output=path.join(root,'docs/images/manual');fs.mkdirSync(output,{recursive:true});
const temp=fs.mkdtempSync(path.join(os.tmpdir(),'jarpilot-manual-'));
const scenes=['home','machine','service-edit','jdk','database-proxy','roles','add-account','add-machine'];
const setup=`<style>.drawer.open{transform:none!important;transition:none!important}</style><script>
window.manual={proxies:[{id:'0123456789abcdef0123456789abcdef',node_id:'demo-node',connection:'orders-mysql',port:24783,allowed:['192.0.2.30'],idle_seconds:507,clients:1,started_at:'2026-11-09T09:00:00Z',expires_at:'2026-11-09T09:30:00Z'}]};
const answer=data=>({ok:true,status:200,text:async()=>JSON.stringify(data)});
const node={id:'demo-node',name:'demo-app-01',label:'演示应用机',ip:'192.0.2.20',group_id:'',os:'linux',arch:'amd64',version:'0.62.0',data_dir:'/opt/jarpilot/jarpilot-agent',online:true,encrypted_control:true,db_data:true,sql_batch:true,existing_services:true,managed_processes:true,preserve_upgrade:true,safe_deploy:true,file_manage:true,file_download:true,web_backups:true,web_rollback:true,backup_delete:true,backup_notes:true,nginx_dir_manage:true,nginx_file_rename:true,jdk_cert_import:true,service_console:true,crest_console:true,nacos_manage:true,system_time:true,machine_env:true,terminal_exec:true,services:[{name:'orders-api',kind:'jar',state:'running',pid:2108,mem_rss:456130560,uptime_sec:86400,restarts:0,healthy:true,jar:'/opt/apps/orders-api.jar'},{name:'report-job',kind:'jar',state:'stopped',pid:0,mem_rss:0,uptime_sec:0,restarts:0,healthy:false,jar:'/opt/apps/report-job.jar'},{name:'files-minio',kind:'minio',state:'running',pid:2110,mem_rss:268435456,uptime_sec:3600,restarts:0,healthy:true,jar:'/opt/apps/minio'}]};
const roles=[{id:'developer',name:'开发',base:'developer',menus:['dashboard','machines','monitoring','services','files','database','proxy','jdk','logs'],actions:['machine.add','service.add','service.add.nacos','service.add.cache','service.add.storage','service.add.container','service.add.tomcat','service.add.existing','service.control','service.jar','service.file','database.manage','database.query'],builtin:true},{id:'operator',name:'运维',base:'operator',menus:['dashboard','machines','monitoring','services','files','jdk','logs'],actions:['machine.add','service.add','service.add.nacos','service.add.cache','service.add.storage','service.add.container','service.add.tomcat','service.add.existing','service.control','service.jar','service.file'],builtin:true}];
window.fetch=async(url,opt={})=>{
 if(url==='/api/me')return answer({role:'admin',role_id:'admin',role_name:'超级管理员',username:'admin',all_nodes:'true',csrf:'demo'});
 if(url==='/api/nodes')return answer([node]);
 if(url==='/api/node-groups')return answer({groups:[]});
 if(url==='/api/dial')return answer({endpoints:['tls://192.0.2.20:7720'],tls_certificates:{'tls://192.0.2.20:7720':true},reboot_allowed:{}});
 if(url==='/api/server/info')return answer({version:'0.62.0',listen_addr:'0.0.0.0:7700',nodes:1,online:1,started_at:'2026-11-09 09:00:00',sysinfo:{hostname:'demo-control',os:'linux',arch:'amd64',cpu_percent:17.2,num_cpu:8,cpu_cores:[10,20,15,22,12,18,14,25],mem_total:34359738368,mem_used:12884901888,physical_disks:[{name:'sda',size:512110190592,used:179851755520}],uptime_sec:172800},upgrade:{supported:false}});
 if(url==='/api/operations')return answer({active:[],recent:[],upgrade:{state:'idle'}});
 if(url==='/api/nodes/demo-node/sysinfo')return answer({os:'linux',os_name:'Ubuntu',os_version:'22.04',os_bits:64,kernel_version:'5.15',cpu_percent:12.8,num_cpu:8,cpu_cores:[10,20,15,22,12,18,14,25],mem_total:34359738368,mem_used:12884901888,physical_disks:[{name:'sda',size:512110190592,used:179851755520},{name:'sdb',size:1000204886016,used:430570471424}],uptime_sec:172800});
 if(url==='/api/nodes/demo-node/nginx')return answer({configured:true,conf_ok:true,bin_ok:true,running:true,pid:2000,config:{type:'crest',bin:'/usr/local/bin/crest',conf_dir:'/etc/crest'},console_configured:true});
 if(url==='/api/nodes/demo-node/jdks')return answer({jdks:[{name:'jdk17',path:'/opt/jarpilot/jarpilot-agent/jdk/jdk17',has_java:true,mod_time:'2026-11-09',imported_certs:[]}]});
 if(url==='/api/nodes/demo-node/db')return answer({conns:[{name:'orders-mysql',type:'mysql',host:'127.0.0.1',port:3306,db_name:'orders',revision:'demo'},{name:'cache-redis',type:'redis',host:'127.0.0.1',port:6379,revision:'demo'}]});
 if(url.endsWith('/ping'))return answer({ok:true,latency_ms:3,version:'演示实例'});
 if(url==='/api/db-proxy')return answer({proxies:manual.proxies});
 if(url==='/api/users')return answer({users:[{username:'admin',role:'admin',all_nodes:true},{username:'dev-a',role:'developer',all_nodes:false,node_ids:['demo-node']},{username:'ops-a',role:'operator',all_nodes:true}]});
 if(url==='/api/roles')return answer({roles,menus:[{id:'dashboard',label:'控制端概览'},{id:'machines',label:'机器列表'},{id:'monitoring',label:'监控'},{id:'services',label:'受管服务'},{id:'files',label:'文件与备份'},{id:'database',label:'数据库'},{id:'proxy',label:'反向代理'},{id:'jdk',label:'JDK 管理'},{id:'logs',label:'日志'},{id:'accounts',label:'账号管理'},{id:'operations',label:'操作任务与审计'}],actions:[{id:'machine.add',label:'添加机器与拨号'},{id:'service.control',label:'启动、停止、重启服务'},{id:'service.jar',label:'更新与回滚 JAR'},{id:'database.manage',label:'管理数据库连接及数据'},{id:'database.query',label:'执行 SQL 命令'},{id:'database.proxy',label:'数据库端口代理'}]});
 if(url.endsWith('/backups'))return answer({backups:[]});
 if(url.includes('/files'))return answer({files:[]});
 return answer({});
};
try{localStorage.clear();sessionStorage.clear()}catch(_){}
</script>`;
function runner(scene){return `<script>(async()=>{try{
 await refresh();await new Promise(resolve=>setTimeout(resolve,80));
 if(['machine','service-edit','jdk','database-proxy'].includes(${JSON.stringify(scene)})){
   selNode('demo-node');await new Promise(resolve=>setTimeout(resolve,80));await pollSysInfo();await loadDBs();
 }
 if(${JSON.stringify(scene)}==='service-edit'){await openUpdate('orders-api');}
 if(${JSON.stringify(scene)}==='jdk'){await openJdk();}
 if(${JSON.stringify(scene)}==='database-proxy'){toggleDBProxyPanel();await loadDBProxies();document.getElementById('dbProxyAllowed').value='192.0.2.30';document.getElementById('dbProxyPanel').scrollIntoView({block:'center'});}
 if(${JSON.stringify(scene)}==='roles'||${JSON.stringify(scene)}==='add-account'){
   openAccountDrawer();await loadAccountUsers();
   if(${JSON.stringify(scene)}==='roles'){document.getElementById('roleAdminCard').scrollIntoView({block:'start'});}
   else openCreateAccountDialog();
 }
 if(${JSON.stringify(scene)}==='add-machine'){goHome();openAddNode();}
 applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
 document.documentElement.dataset.manualReady='yes';
 }catch(error){document.documentElement.dataset.manualError=error.message}})();</script>`}
try{for(const scene of scenes){const file=path.join(temp,scene+'.html'),target=path.join(output,scene+'.png');fs.writeFileSync(file,html.replace('<script>',setup+'<script>').replace('</body>',runner(scene)+'</body>'));const result=spawnSync(browser,['--headless=new','--disable-gpu','--no-first-run','--disable-background-networking','--disable-dev-shm-usage','--user-data-dir='+path.join(temp,'profile-'+scene),'--window-size=1440,900','--virtual-time-budget=2500','--screenshot='+target,'--dump-dom','file://'+file],{encoding:'utf8',timeout:20000,maxBuffer:20<<20});if(result.error||result.status!==0||!result.stdout.includes('data-manual-ready="yes"'))throw new Error(scene+': '+(result.stdout.match(/data-manual-error="([^"]+)/)||[])[1]+result.stderr);console.log(target)}}finally{fs.rmSync(temp,{recursive:true,force:true,maxRetries:10,retryDelay:100})}
