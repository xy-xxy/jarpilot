// Run with node scripts/test-db-manager-ui.js; BROWSER_BIN may select Chrome/Chromium.
// JARPILOT_DB_UI_PREVIEW optionally exports a mock-backed visual preview HTML.
const fs = require('fs'), os = require('os'), path = require('path'), vm = require('vm');
const { spawn } = require('child_process');
const html = require('./lib/ui-page').indexHtml();
for (const [, script] of html.matchAll(/<script>([\s\S]*?)<\/script>/g)) new vm.Script(script);
const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser'].find(p => fs.existsSync(p));
if (!browser) throw new Error('Set BROWSER_BIN to a Chrome or Chromium executable');

// The same cases as TestSplitSQLStatementsPerDialect in the Agent.
const splitCases = [
  ['mysql', "SELECT 'a\\';b'; SELECT 2 # x;y", ["SELECT 'a\\';b'", 'SELECT 2 # x;y']],
  ['mysql', 'SELECT 5--1; SELECT `a;b`', ['SELECT 5--1', 'SELECT `a;b`']],
  ['postgresql', "SELECT 'C:\\'; SELECT 2", ["SELECT 'C:\\'", 'SELECT 2']],
  ['postgresql', "SELECT E'a\\';b'; SELECT 2", ["SELECT E'a\\';b'", 'SELECT 2']],
  ['postgresql', "SELECT j #> '{a;b}' FROM t; SELECT 2", ["SELECT j #> '{a;b}' FROM t", 'SELECT 2']],
  ['postgresql', 'DO $x$ a; $y$ b; $x$; SELECT $1 + 2; SELECT a$b$c', ['DO $x$ a; $y$ b; $x$', 'SELECT $1 + 2', 'SELECT a$b$c']],
  ['postgresql', 'SELECT 1 /* a /* ; */ ; */; SELECT 2--;', ['SELECT 1 /* a /* ; */ ; */', 'SELECT 2--;']],
  ['sqlserver', "SELECT [a;]]b] FROM #tmp; SELECT 'C:\\'", ['SELECT [a;]]b] FROM #tmp', "SELECT 'C:\\'"]],
  ['oracle', "SELECT 'C:\\' FROM dual; SELECT \"a;b\" FROM t", ["SELECT 'C:\\' FROM dual", 'SELECT "a;b" FROM t']],
];
const setup = String.raw`<script>
const sqlName = "main' <img src=x onerror=window.dbInjected=1>";
const sqlColumns = [
  {name:'id',data_type:'BIGINT',nullable:false,primary_key:true,generated:false,has_default:false,writable:true},
  {name:'name',data_type:'VARCHAR',nullable:false,primary_key:false,generated:false,has_default:false,writable:true},
  {name:'optional',data_type:'VARCHAR',nullable:true,primary_key:false,generated:false,has_default:true,writable:true},
  {name:'generated',data_type:'INT',nullable:false,primary_key:false,generated:true,has_default:false,writable:false},
  {name:'__proto__',data_type:'VARCHAR',nullable:true,primary_key:false,generated:false,has_default:true,writable:true},
  {name:'constructor',data_type:'VARCHAR',nullable:true,primary_key:false,generated:false,has_default:true,writable:true}
];
const conn = (name,type,revision,host='db-a') => ({name,type,revision,host,port:type==='redis'?6379:type==='oracle'?1521:type==='dm'?5236:3306,user:'user',db_name:type==='redis'?'0':'app'});
window.dbTest={calls:[],writes:[],tokens:new Map(),serial:0,prompts:[],confirm:true,failWrite:false,failConfig:false,holdWrite:false,holdQuery:false,holdPing:false,holdRows:false,holdNextRows:false,holdNextGet:false,holdList:null,pending:[],queries:[],pings:[],rows:[],gets:[],lists:[],clipboard:[],downloads:[],choices:[],
  nodes:[{id:'n1',name:'First node',online:true,os:'linux',arch:'amd64',version:'0.21.0',db_data:true,sql_batch:true,preserve_upgrade:true,services:[]},{id:'n2',name:'Second node',online:true,os:'linux',arch:'amd64',version:'0.21.0',db_data:true,sql_batch:true,preserve_upgrade:true,services:[]},{id:'old',name:'Older Agent',online:true,os:'linux',arch:'amd64',version:'0.21.0',preserve_upgrade:true,services:[]}],
  conns:{n1:[conn(sqlName,'mysql','sql-v1'),conn('oracle','oracle','oracle-v1'),conn('cache','redis','redis-v1')],n2:[conn(sqlName,'mysql','second-v1','db-b')],old:[conn('legacy','mysql','')]},
  sql:JSON.parse('{"id":"9007199254740993","name":"=2+2","optional":null,"generated":"42","__proto__":"original proto","constructor":"original constructor"}'),
  redis:new Map([['',{key_type:'string',value:'',ttl:-1}],[' spaced ',{key_type:'string',value:'original',ttl:30}],['line\r\n\u0000key',{key_type:'string',value:'a\r\nb\rc',ttl:-1}],['binary',{key_type:'string',value:'',binary:true,base64_values:['AP8='],read_only:true,warning:'二进制只读',ttl:-1}],['large',{key_type:'list',entries:[{value:'sample'}],truncated:true,read_only:true,warning:'内容已截断，只读',ttl:60}]])};
const response=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
const issue=(kind,extra)=>{const token='private-token-'+(++dbTest.serial);dbTest.tokens.set(token,{kind,...extra});return token;};
const schema=(table)=>({columns:sqlColumns,primary_key:table==='no_pk'?[]:['id'],read_only_reason:table==='no_pk'?'没有可靠主键，只读':''});
const structuredRead=(node,name,p)=>{
  const c=dbTest.conns[node].find(c=>c.name===name),expected=c.revision;
  if(p.op==='tables')return {tables:[{name:'items',type:'TABLE'},{name:'no_pk',type:'VIEW'},{name:'truncated',type:'TABLE'}],limited:true,expected};
  if(p.op==='schema')return {...schema(p.table),expected};
  if(p.op==='rows'){
    const row={values:JSON.parse(JSON.stringify(dbTest.sql)),row_token:p.table==='no_pk'||p.table==='truncated'?'':issue('sql',{node,name,table:p.table})};
    if(p.table==='truncated'){row.read_only_reason='值已截断，只读';row.truncated=true;}
    if(Number(p.offset)>0)row.values.id='9007199254740994';
    return {...schema(p.table),rows:[row],offset:Number(p.offset||0),limit:Number(p.limit||50),next_offset:Number(p.offset||0)+1,has_more:!p.filter_column&&Number(p.offset||0)===0,expected};
  }
  if(p.op==='scan')return p.cursor==='0'?{keys:[],cursor:'7',skipped_binary_or_large_keys:2,expected}:{keys:[...dbTest.redis.keys()].map(key=>({key})),cursor:'0',expected};
  if(p.op==='get'){
    const value=dbTest.redis.get(p.key);
    return value?{key:p.key,exists:true,value:'',...value,entries:(value.entries||[]).map(entry=>({field:'',...entry})),row_token:value.read_only?'':issue('redis',{node,name,key:p.key}),expected}:{key:p.key,exists:false,key_type:'none',ttl:-2,expected};
  }
  throw new Error('Unexpected read operation '+p.op);
};
const applyWrite=request=>{
  const b=request.body;
  if(b.op==='insert')return response({result:'ok',affected:1});
  if(b.op==='update'){Object.keys(b.values).forEach(key=>Object.defineProperty(dbTest.sql,key,{value:b.values[key],writable:true,configurable:true,enumerable:true}));return response({result:'ok',affected:1});}
  if(b.op==='delete'&&b.table)return response({result:'ok',affected:1});
  if(b.op==='set'){
    if(!b.row_token&&dbTest.redis.has(b.key))return response({error:'key already exists'},409);
    const prior=dbTest.redis.get(b.key);dbTest.redis.set(b.key,{key_type:b.key_type,value:b.value||'',entries:b.entries||[],ttl:b.ttl===undefined?(prior?prior.ttl:-1):b.ttl});return response({result:'ok'});
  }
  if(b.op==='delete'){dbTest.redis.delete(b.key);return response({result:'ok'});}
  if(b.op==='expire'){dbTest.redis.get(b.key).ttl=b.ttl;return response({result:'ok'});}
  throw new Error('Unexpected mutation '+b.op);
};
window.confirm=text=>{dbTest.prompts.push(text);return dbTest.confirm;};
window.fetch=async(url,options={})=>{
  const request={url,method:options.method||'GET',body:options.body?JSON.parse(options.body):undefined};dbTest.calls.push(request);
  if(url==='/api/me')return response({role:'admin',username:'admin'});
  if(url==='/api/nodes')return response(dbTest.nodes);
  if(url==='/api/node-groups')return response({groups:[]});
  if(url==='/api/server/info')return response({version:'0.21.0',sysinfo:{},upgrade:{supported:false}});
  if(url==='/api/dial')return response({endpoints:[]});
  if(url.endsWith('/nginx'))return response({configured:false});
  if(url.endsWith('/jdks'))return response({jdks:[]});
  if(url.endsWith('/sysinfo'))return response({});
  const parsed=new URL(url,'https://test.invalid'),parts=parsed.pathname.split('/'),node=decodeURIComponent(parts[3]||''),name=decodeURIComponent(parts[5]||''),action=parts[6]||'';
  if(parts[4]!=='db')throw new Error('Unexpected API '+url);
  if(parts.length===5&&request.method==='GET'){
    const snapshot=JSON.parse(JSON.stringify(dbTest.conns[node]));
    if(dbTest.holdList===node)return new Promise(resolve=>dbTest.lists.push({...request,node,snapshot,resolve}));
    return response({conns:snapshot});
  }
  if(parts.length===5&&request.method==='POST'){
    if(dbTest.failConfig)return response({error:'config disk full'},400);
    const b=request.body,at=dbTest.conns[node].findIndex(c=>c.name===b.name);
    if(at>=0)dbTest.conns[node][at]={...b,revision:'changed-'+(++dbTest.serial)};else dbTest.conns[node].push({...b,revision:'created-'+(++dbTest.serial)});
    return response({result:'ok'});
  }
  if(action==='rename'&&request.method==='POST'){
    if(dbTest.failConfig)return response({error:'config disk full'},400);
    const at=dbTest.conns[node].findIndex(c=>c.name===name);
    if(at<0||dbTest.conns[node][at].revision!==request.body.revision)return response({error:'connection revision changed'},409);
    if(dbTest.conns[node].some(c=>c.name===request.body.name))return response({error:'duplicate name'},409);
    dbTest.conns[node][at]={...request.body,revision:'renamed-'+(++dbTest.serial)};
    return response({result:'ok'});
  }
  if(request.method==='DELETE'){dbTest.conns[node]=dbTest.conns[node].filter(c=>c.name!==name);return response({result:'ok'});}
  if(action==='ping'){if(dbTest.holdPing)return new Promise(resolve=>dbTest.pings.push({...request,resolve}));return response({ok:true,latency_ms:2,version:'test'});}
  if(action==='query'){
    if(dbTest.holdQuery)return new Promise(resolve=>dbTest.queries.push({...request,resolve}));
    if(request.body.batch){
      if(/UPDATE FAIL/.test(request.body.query))return response({error:'第 2 条 SQL 失败，前 1 条已回滚: test'},502);
      const parts=dbSplitSQL(request.body.query);
      return response({results:parts.map((stmt,idx)=>idx+1<parts.length?{affected:1,text:'updated'}:{columns:['name'],rows:[['ok']]})});
    }
    return response(/^\s*UPDATE/i.test(request.body.query)?{affected:1,text:'updated'}:{columns:['=header','text'],rows:[['9007199254740993',' \t=CMD()'],['quote','line\n"quote"']],truncated:false});
  }
  if(action==='data'){
    const c=dbTest.conns[node].find(c=>c.name===name),p=request.method==='GET'?Object.fromEntries(parsed.searchParams):request.body;
    if(!c||p.expected!==c.revision)return response({error:'connection revision changed'},409);
    if(request.method==='GET'){
      const data=structuredRead(node,name,p);
      if((dbTest.holdRows||dbTest.holdNextRows)&&p.op==='rows'){dbTest.holdNextRows=false;return new Promise(resolve=>dbTest.rows.push({...request,data,resolve}));}
      if(dbTest.holdNextGet&&p.op==='get'){dbTest.holdNextGet=false;return new Promise(resolve=>dbTest.gets.push({...request,data,resolve}));}
      return response(data);
    }
    if(p.row_token){if(!dbTest.tokens.has(p.row_token))return response({error:'token expired'},409);dbTest.tokens.delete(p.row_token);}
    const write={...request,node,name};dbTest.writes.push(write);
    if(dbTest.failWrite){dbTest.failWrite=false;return response({error:'write failed; token consumed'},409);}
    if(dbTest.holdWrite)return new Promise(resolve=>dbTest.pending.push({...write,resolve}));
    return applyWrite(write);
  }
  throw new Error('Unexpected DB API '+url);
};
Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async text=>dbTest.clipboard.push(text)}});
URL.createObjectURL=blob=>{dbTest.downloads.push(blob);return 'blob:test-download';};URL.revokeObjectURL=()=>{};
document.addEventListener('click',event=>{if(event.target.closest('a[download]'))event.preventDefault();},true);
localStorage.clear();sessionStorage.clear();
</script>`;

const run = String.raw`<script>
(async()=>{
  const assert=(ok,text)=>{if(!ok)throw new Error(text);},sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms)),el=id=>document.getElementById(id);
  const waitFor=async(test,label)=>{for(let i=0;i<400;i++){if(test())return;await sleep(10);}throw new Error('Timed out: '+label);};
  const change=(id,value,event='input')=>{el(id).value=value;el(id).dispatchEvent(new Event(event,{bubbles:true}));};
  const writes=()=>dbTest.calls.filter(call=>call.method!=='GET'&&!call.url.endsWith('/ping'));
  const open=async(node,name)=>{selNode(node);await loadDBs();await sleep(0);const button=[...document.querySelectorAll('[data-db-action="open"]')].find(b=>b.dataset.dbName===name);assert(button,'connection entry missing '+name);button.click();await sleep(0);if(nodes.find(n=>n.id===node).db_data)await waitFor(()=>el('dbDataTable')||el('dbRedisKeys')&&el('dbRedisKeys').textContent.includes('扫描'),'data view');};
  const field=(name,kind)=>{const index=sqlColumns.findIndex(column=>column.name===name);return document.querySelector('#dbRowEditor [data-row-col="'+index+'"][data-row-field="'+kind+'"]');};
  const fieldValue=(name,value)=>{field(name,'value').value=value;field(name,'value').dispatchEvent(new Event('input',{bubbles:true}));};
  const editFirst=async()=>{document.querySelector('#dbDataTable button[onclick*="dbOpenRowEditor"]').click();await sleep(0);};
  const rowIdle=async()=>{await waitFor(()=>!dbContext.rowEditor||!dbContext.rowEditor.busy,'row save');await sleep(0);};
  const redisIdle=async()=>{await waitFor(()=>!dbWriteBusy.size&&dbContext.redisEditor&&!dbContext.redisEditor.busy,'Redis write');await sleep(0);};
  const clickRedisRead=async key=>{change('dbRedisLookup',key);[...el('dbDataPane').querySelectorAll('button')].find(b=>b.textContent==='查看键').click();await waitFor(()=>dbContext.redisEditor&&dbContext.redisEditor.key===key,'Redis get');await sleep(0);};
  const motion=document.createElement('style');motion.textContent='*{transition:none!important;animation:none!important}';document.head.appendChild(motion);
  const stage=name=>parent.document.documentElement.setAttribute('data-db-manager-stage',name);
  stage('connection');
  el('agentUpFile').click=()=>dbTest.choices.push('upgrade');
  await refresh();await sleep(0);selNode('n1');await loadDBs();await sleep(0);
  assert(!document.querySelector('#dbWrap img')&&!window.dbInjected,'connection name executed markup');

  // Pings and list refreshes must not replace connection-editor drafts.
  setNodeTab('database');
  [...document.querySelectorAll('[data-db-action="edit"]')].find(b=>b.dataset.dbName===sqlName).click();
  change('db_host','unsaved-host');const host=el('db_host');host.focus();host.setSelectionRange(2,6);
  dbTest.holdPing=true;const ping=pingDB(sqlName);await sleep(0);const pendingPing=dbTest.pings.shift();pendingPing.resolve(response({ok:true,version:'late ping'}));await ping;dbTest.holdPing=false;
  assert(el('db_host')===host&&host.value==='unsaved-host'&&document.activeElement===host&&host.selectionStart===2,'ping redraw erased connection editor');
  dbTest.failConfig=true;await saveDB();dbTest.failConfig=false;
  assert(el('db_host')===host&&host.value==='unsaved-host'&&el('dbConnectionMessage').textContent.includes('disk full'),'config failure lost draft');
  assert(writes().at(-1).body.revision==='sql-v1','connection edit omitted expected revision');closeDBEditor();
  el('dbAddConnectionBtn').click();change('db_name','new-connection');change('db_host','new-host');await saveDB();await sleep(0);
  assert(writes().find(call=>call.body&&call.body.name==='new-connection').body.create_only===true,'new connection may overwrite an existing name');
  editDB('new-connection');assert(!el('db_name').readOnly,'connection name cannot be edited');
  change('db_name','renamed-connection');await saveDB();await sleep(0);
  assert(dbTest.conns.n1.some(c=>c.name==='renamed-connection')&&!dbTest.conns.n1.some(c=>c.name==='new-connection'),'rename left duplicate or lost connection');
  assert(writes().some(call=>call.url.endsWith('/db/new-connection/rename')&&call.body.name==='renamed-connection'&&call.body.revision),'rename omitted original name or revision');

  stage('sql');await open('n1',sqlName);
  assert(el('dbTablesNote').textContent.includes('1000')&&el('dbDataTable').textContent.includes('9007199254740993')&&el('dbDataTable').textContent.includes('NULL'),'SQL table metadata/large integer/NULL missing');
  assert(!el('dbDataPane').textContent.includes('private-token-'),'row token leaked into page text');
  el('dbNextPage').click();await sleep(0);
  const next=dbTest.calls.filter(call=>call.method==='GET'&&call.url.includes('/data?')).at(-1);
  assert(new URL(next.url,'https://test.invalid').searchParams.get('offset')==='1','next page ignored server next_offset and skipped rows');
  el('dbPrevPage').click();await sleep(0);
  change('dbFilterColumn','name','change');change('dbFilterOp','contains','change');change('dbFilterValue','Alice');change('dbSortColumn','id','change');el('dbSortDesc').checked=true;dbSearchSQL();await sleep(0);
  const filtered=new URL(dbTest.calls.filter(call=>call.url.includes('op=rows')).at(-1).url,'https://test.invalid').searchParams;
  assert(filtered.get('filter_op')==='contains'&&filtered.get('filter_value')==='Alice'&&filtered.get('sort_desc')==='true','structured filter/sort was not sent');
  change('dbFilterColumn','','change');dbSearchSQL();await sleep(0);
  const cleared=new URL(dbTest.calls.filter(call=>call.url.includes('op=rows')).at(-1).url,'https://test.invalid').searchParams;
  assert(!cleared.has('filter_column')&&!cleared.has('filter_op')&&!cleared.has('filter_value'),'clearing filter column still sent stale filter text/operator');
  await editFirst();assert(!field('id','include')&&!field('generated','include'),'primary/generated column is editable on update');
  assert(el('dbRowEditor').getBoundingClientRect().top<innerHeight&&el('dbRowEditor').contains(document.activeElement),'opening row editor did not reveal/focus it');
  field('name','include').click();fieldValue('name','=new name');field('optional','include').click();
  assert(field('optional','null').checked,'existing NULL not represented separately');
  field('__proto__','include').click();fieldValue('__proto__','safe proto');field('constructor','include').click();fieldValue('constructor','safe constructor');
  assert(Object.getPrototypeOf(dbContext.rowEditor.fields)===null,'special column names mutate draft prototype');
  dbTest.failWrite=true;el('dbSaveRowBtn').click();await rowIdle();
  const failed=dbTest.writes.at(-1),oldToken=failed.body.row_token;
  assert(failed.body.values.optional===null&&failed.body.values.__proto__==='safe proto'&&!Object.prototype.hasOwnProperty.call(failed.body.values,'id')&&!Object.prototype.hasOwnProperty.call(failed.body.values,'generated'),'update changed PK/generated column or lost NULL/special columns');
  assert(el('dbSaveRowBtn').disabled&&field('name','value').value==='=new name'&&el('dbRowMessage').textContent.includes('重新读取'),'failed SQL write lost draft or allowed reuse of consumed token');
  el('dbReloadRowBtn').click();await rowIdle();
  assert(!el('dbSaveRowBtn').disabled&&field('name','value').value==='=new name','SQL reread discarded draft or did not restore safe save');
  stage('sql-write-read-race');dbTest.holdNextRows=true;const readBeforeWrite=dbReloadSQLRows();await sleep(0);const oldSQLRead=dbTest.rows.shift();
  dbTest.holdWrite=true;el('dbSaveRowBtn').click();await sleep(0);const held=dbTest.pending.shift(),count=dbTest.writes.length;
  el('dbSaveRowBtn').click();await dbSaveSQLRow();assert(dbTest.writes.length===count,'duplicate SQL write dispatched');
  assert(held.body.row_token!==oldToken&&held.body.expected==='sql-v1','reread did not replace token/keep connection identity');
  dbTest.holdWrite=false;held.resolve(applyWrite(held));await rowIdle();
  oldSQLRead.resolve(response(oldSQLRead.data));await readBeforeWrite;
  assert(el('dbDataTable').textContent.includes('=new name'),'late pre-write rows replaced the authoritative post-write read');
  assert(dbTest.sql.name==='=new name'&&dbTest.sql.__proto__==='safe proto','SQL draft did not persist exactly');
  el('dbInsertRowBtn').click();fieldValue('id','900719925474099312345');fieldValue('name','inserted');
  el('dbSaveRowBtn').click();await rowIdle();const inserted=dbTest.writes.at(-1).body;
  assert(inserted.op==='insert'&&inserted.values.id==='900719925474099312345'&&!Object.prototype.hasOwnProperty.call(inserted.values,'optional')&&!inserted.row_token,'insert lost large number or ignored-field/default semantics');
  dbTest.confirm=false;let before=dbTest.writes.length;document.querySelector('#dbDataTable button[onclick*="dbDeleteSQLRow"]').click();await sleep(0);assert(dbTest.writes.length===before,'cancelled delete dispatched');
  dbTest.confirm=true;document.querySelector('#dbDataTable button[onclick*="dbDeleteSQLRow"]').click();await sleep(0);
  assert(dbTest.writes.at(-1).body.op==='delete'&&dbTest.writes.at(-1).body.row_token&&dbTest.prompts.at(-1).includes('9007199254740993'),'single-row delete omitted reliable token/target');
  change('dbTableSelect','no_pk','change');await sleep(0);assert(el('dbDataTable').textContent.includes('没有可靠主键')&&!el('dbDataTable').querySelector('button')&&el('dbInsertRowBtn').disabled,'no-PK table is writable');
  change('dbTableSelect','truncated','change');await sleep(0);assert(!el('dbDataTable').querySelector('button')&&el('dbDataTable').textContent.includes('截断'),'truncated row is writable');
  await open('n1','oracle');assert(el('dbDataTable'),'Oracle metadata did not open');el('dbInsertRowBtn').click();assert(el('dbRowEditor').textContent.includes('Oracle')&&el('dbRowEditor').textContent.includes('空字符串'),'Oracle NULL behavior not explained');dbCloseRowEditor();
  dbTest.conns.n1.push(conn('dameng','dm','dm-v1'));await loadDBs();
  toggleDBAdd();change('db_type','dm','change');assert(el('db_port').value==='5236'&&el('dbConnectionForm').textContent.includes('填 Schema'),'Dameng connection form is missing its default port or schema hint');
  assert(![...el('db_type').options].some(option=>option.value==='postgresql')&&el('dbConnectionForm').textContent.includes('PostgreSQL、SQL Server 需 Agent 0.64.0'),'an old Agent offers types it cannot open');closeDBEditor();
  {const node=nodes.find(item=>item.id===selId);node.db_types=['redis','mysql','postgresql','oracle','sqlserver','dm'];toggleDBAdd();
  for(const [type,port,hint] of [['postgresql','5432','postgres'],['sqlserver','1433','默认库']]){change('db_type',type,'change');assert(el('db_port').value===port&&el('db_dbname_hint').textContent.includes(hint),type+' form defaults are wrong');}
  assert(!el('dbConnectionForm').textContent.includes('需 Agent'),'a new Agent still asks for an upgrade');closeDBEditor();delete node.db_types;}
  assert(dbIsSQL('postgresql')&&dbIsSQL('sqlserver')&&!dbIsSQL('redis')&&!dbIsSQL('toString'),'SQL types are misjudged');
  assert(dbQueryTemplates('sqlserver')[2].query.includes('TOP')&&dbQueryTemplates('postgresql')[1].query.includes('INFORMATION_SCHEMA'),'query templates use another dialect');
  assert(dbQueryNeedsConfirmation('sqlserver',"EXEC sp_help 't'")&&!dbQueryNeedsConfirmation('postgresql','SELECT 1'),'write detection differs per dialect');
  openDBConsole('dameng','dm');assert(el('dbQ')&&!el('dbDataTab')&&el('dbBody').textContent.includes('可视化表格管理暂不支持'),'Dameng should open the SQL console without a broken visual-data tab');
  assert(dbQueryTemplates('dm')[1].query.includes('USER_TABLES')&&dbQueryTemplates('dm')[2].query.includes('FETCH FIRST'),'Dameng SQL templates are not compatible');
  dbStatus[dbTarget('n1',dbList.find(item=>item.name==='dameng')).key]={ok:false,error:'DM login failed'};renderDBs();
  assert(el('dbConnectionRows').textContent.includes('DM login failed'),'database ping error was hidden behind the unreachable tag');
  myRole='developer';assert(dbCanRunConsole('dm'),'developer cannot run Dameng SQL');myRole='admin';

  // Raw console preserves compatibility, confirms writes, and exports inert CSV.
  stage('raw');
  await open('n1',sqlName);el('dbConsoleTab').click();change('dbQ','SELECT 1\nFROM dual');let prompts=dbTest.prompts.length;
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true,cancelable:true}));await sleep(0);
  assert(dbTest.prompts.length===prompts&&el('dbResult').textContent.includes('耗时'),'ordinary SELECT prompted or omitted timing');
  assert(readCommandHistory('sql',sqlHistoryScope(dbContext))[0]==='SELECT 1\nFROM dual'&&el('dbQueryHistoryList').textContent.includes('SELECT 1'),'executed SQL was not retained');
  assert(!localStorage.getItem(commandHistoryKey('sql',sqlHistoryScope(dbContext))).includes('9007199254740993'),'SQL result was saved with command history');
  change('dbQ','');restoreSQLHistory(0);assert(el('dbQ').value==='SELECT 1\nFROM dual','SQL history did not restore statement');
  assert(dbQueryNeedsConfirmation('mysql',"SELECT 1 INTO OUTFILE '/tmp/a'")&&dbQueryNeedsConfirmation('mysql','SELECT value INTO @target FROM items')&&dbQueryNeedsConfirmation('mysql','EXPLAIN ANALYZE UPDATE users SET active=1')&&!dbQueryNeedsConfirmation('mysql','SELECT 1'),'non-query SQL confirmation classification is wrong');
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body.expected==='sql-v1','raw SQL omitted connection revision');
  [...el('dbResult').querySelectorAll('button')].find(b=>b.textContent.includes('复制')).click();await sleep(0);
  assert(dbTest.clipboard.at(-1).includes("' =")||dbTest.clipboard.at(-1).includes("' \t=CMD()"),'CSV copy did not neutralize whitespace-prefixed formula');
  [...el('dbResult').querySelectorAll('button')].find(b=>b.textContent.includes('导出')).click();await sleep(0);
  const csv=await dbTest.downloads.at(-1).text();assert(csv.includes("'=header")&&csv.includes('""quote""'),'CSV export lost formula protection or CSV quoting');
  dbTest.holdNextRows=true;const readBeforeCommand=dbReloadSQLRows();await sleep(0);const oldCommandRead=dbTest.rows.shift();
  change('dbQ','UPDATE items SET name=\'updated\' WHERE id=1');prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);
  assert(dbTest.prompts.length===prompts+1&&el('dbResult').textContent.includes('影响 1 行'),'raw write lacked confirmation/affected count');
  assert(el('dbResult').querySelector('.output-copy'),'text SQL result has no copy icon');el('dbResult').querySelector('.output-copy').click();await sleep(0);
  assert(dbTest.clipboard.at(-1)===el('dbResult').querySelector('[data-copy-source]').textContent,'SQL text output copy changed content');
  assert(dbSplitSQL("UPDATE items SET name='a;b'; /* note; */ SELECT name FROM items;").length===2,'SQL splitter broke quoted or commented semicolons');
  assert(dbSplitSQL('UPDATE items SET name=1; --comment;\nSELECT name FROM items;').length===2,'SQL splitter broke line comments');
  const splits=${JSON.stringify(splitCases)};
  for(const [type,script,want] of splits)assert(JSON.stringify(dbSplitSQL(script,type))===JSON.stringify(want),type+' split '+script+' into '+JSON.stringify(dbSplitSQL(script,type)));
  for(const [type,script] of [['postgresql','SELECT $q$a'],['postgresql','/* a /* b */'],['sqlserver','SELECT [a'],['mysql',"SELECT 'a"]]){let failed=false;try{dbSplitSQL(script,type);}catch(e){failed=true;}assert(failed,type+' accepted unterminated '+script);}
  change('dbQ',"UPDATE items SET name='a;b'; SELECT name FROM items;");prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);
  assert(dbTest.prompts.length===prompts+1&&dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body.batch===true
    && el('dbResult').textContent.includes('2 条 SQL 已提交')&&el('dbResult').textContent.includes('第 2 条'),'multi-SQL transaction or per-statement result missing');
  assert(el('dbConsolePane').textContent.includes('最多 200 条'),'batch hint did not reflect 200-statement limit');
  const batch150=Array.from({length:149},(_,i)=>'UPDATE items SET name='+i).concat(['SELECT name FROM items']).join('; ');
  change('dbQ',batch150);el('dbQueryRun').click();await sleep(0);
  assert(el('dbResult').textContent.includes('150 条 SQL 已提交'),'150-statement batch was blocked or not rendered');
  const countBefore201=dbTest.calls.filter(call=>call.url.endsWith('/query')).length;
  change('dbQ',Array.from({length:201},()=>'SELECT 1').join('; '));el('dbQueryRun').click();await sleep(0);
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).length===countBefore201&&el('toast').textContent.includes('一次最多执行 200 条 SQL'),'201-statement batch was not rejected');
  change('dbQ',"SELECT '"+"a".repeat(1048576)+"'");el('dbQueryRun').click();await sleep(0);
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).length===countBefore201&&el('toast').textContent.includes('SQL 命令长度不能超过 1 MiB'),'oversized (>1 MiB) SQL was not blocked on frontend');
  const longRead="SELECT '"+"r".repeat(3200)+"' FROM dual";
  change('dbQ',longRead);el('dbQueryRun').click();await sleep(0);
  const readHeading=el('dbResult').querySelector('section strong');
  assert(readHeading&&readHeading.textContent.includes('…（共 '+longRead.length+' 字符）')&&readHeading.textContent.length<2100,'long read SQL heading was not truncated in result card');
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body.query===longRead,'long read SQL body sent to server was truncated');
  const longBatchStmt="UPDATE items SET name='"+"b".repeat(3200)+"' WHERE id=1";
  const longBatch=longBatchStmt+'; SELECT name FROM items';
  change('dbQ',longBatch);el('dbQueryRun').click();await sleep(0);
  const batchPre=el('dbResult').querySelector('section pre');
  assert(batchPre&&batchPre.textContent.includes('…（共 '+longBatchStmt.length+' 字符）')&&batchPre.textContent.length<2100,'long batch SQL statement preview was not truncated in result card');
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body.query===longBatch,'long batch SQL body sent to server was truncated');
  const longWrite="UPDATE items SET name='"+"x".repeat(3500)+"' WHERE id=1";
  change('dbQ',longWrite);prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);
  assert(dbTest.prompts.length===prompts+1&&dbTest.prompts.at(-1).includes('…（共 '+longWrite.length+' 字符）')&&dbTest.prompts.at(-1).length<2200,'long SQL confirm prompt was not safely truncated');
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body.query===longWrite,'long SQL body sent to server was truncated');
  change('dbQ','UPDATE items SET name=1; UPDATE FAIL');el('dbQueryRun').click();await sleep(0);
  assert(el('dbResult').textContent.includes('已回滚'),'failed SQL transaction did not show rollback');
  oldCommandRead.resolve(response(oldCommandRead.data));await readBeforeCommand;
  assert(!el('dbDataTable').querySelector('button')&&el('dbDataTable').textContent.includes('刷新'),'raw write allowed an earlier GET to revive old row tokens');
  dbTest.holdQuery=true;
  change('dbQ','SELECT parallel_first');el('dbQueryRun').click();await sleep(0);
  change('dbQ','SELECT parallel_second');el('dbQueryRun').click();await sleep(0);
  assert(dbTest.queries.length===2&&!el('dbQueryRun').disabled&&el('dbReadActive').textContent.includes('2/64'),'read-only SQL was serialized in the browser');
  const parallelFirst=dbTest.queries.shift(),parallelSecond=dbTest.queries.shift();
  change('dbQ','UPDATE items SET name=2');const beforeBlocked=dbTest.calls.filter(call=>call.url.endsWith('/query')).length;el('dbQueryRun').click();await sleep(0);
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).length===beforeBlocked,'write ran while parallel reads were active');
  parallelSecond.resolve(response({columns:['value'],rows:[['second']]}));parallelFirst.resolve(response({columns:['value'],rows:[['first']]}));await sleep(0);
  assert(el('dbResult').textContent.includes('first')&&el('dbResult').textContent.includes('second')&&el('dbReadActive').textContent.includes('0/64'),'parallel SQL results were lost');
  dbTest.holdQuery=false;
  dbTest.holdQuery=true;change('dbQ','SELECT delayed');el('dbQueryRun').click();await sleep(0);const query=dbTest.queries.shift();
  await open('n2',sqlName);assert(!el('dbResult').textContent.includes('delayed'),'new connection inherited old query');
  dbTest.holdQuery=false;query.resolve(response({columns:['stale'],rows:[['WRONG NODE']]}));await sleep(0);
  assert(!el('dbBody').textContent.includes('WRONG NODE')&&query.url.startsWith('/api/nodes/n1/'),'late raw query polluted another node');

  // Pending structured reads/writes and connection-list requests stay bound to their origin.
  stage('cross-node');
  await open('n1',sqlName);dbTest.holdRows=true;const loading=dbReloadSQLRows();await sleep(0);const staleRows=dbTest.rows.shift();
  await open('old','legacy');dbTest.holdRows=false;staleRows.resolve(response(staleRows.data));await loading;
  assert(el('dbQ')&&!el('dbDataTable')&&el('dbBody').textContent.includes('升级 Agent'),'late structured response replaced legacy console');
  [...el('dbBody').querySelectorAll('button')].find(b=>b.textContent==='升级 Agent').click();assert(dbTest.choices.at(-1)==='upgrade','same-version old Agent lacks upgrade entry');
  const oldQueryCount=dbTest.calls.filter(call=>call.url.endsWith('/query')).length;
  change('dbQ','UPDATE items SET name=1; SELECT name FROM items');el('dbQueryRun').click();await sleep(0);
  assert(dbTest.calls.filter(call=>call.url.endsWith('/query')).length===oldQueryCount&&el('toast').textContent.includes('升级目标 Agent'),'old Agent received unsupported batch SQL');
  change('dbQ','SELECT 1');el('dbQueryRun').click();await sleep(0);assert(!Object.prototype.hasOwnProperty.call(dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1).body,'expected'),'legacy raw API received unsupported revision');
  dbTest.holdList='n1';selNode('n1');await sleep(0);const oldLists=dbTest.lists.splice(0);await open('n2',sqlName);
  dbTest.holdList=null;oldLists.forEach(request=>request.resolve(response({conns:request.snapshot})));await sleep(0);assert(dbFor==='n2'&&dbList[0].host==='db-b','late list response replaced current connection configuration');
  await open('n1',sqlName);await editFirst();field('name','include').click();fieldValue('name','bound write');dbTest.holdWrite=true;el('dbSaveRowBtn').click();await sleep(0);const bound=dbTest.pending.shift();
  await open('n2',sqlName);const newTable=el('dbDataTable');dbTest.holdWrite=false;bound.resolve(applyWrite(bound));await sleep(0);
  assert(bound.url.startsWith('/api/nodes/n1/')&&el('dbDataTable')===newTable&&!el('dbRowEditor').textContent,'old write completion cleared/reloaded another connection');
  await open('n1',sqlName);await editFirst();field('name','include').click();fieldValue('name','preserved on revision change');
  dbTest.conns.n1.find(c=>c.name===sqlName).revision='sql-v2';await loadDBs();before=dbTest.writes.length;await dbSaveSQLRow();
  assert(dbTest.writes.length===before&&el('dbContextNotice').textContent.includes('已变化')&&field('name','value').value==='preserved on revision change','connection revision change allowed stale write or erased draft');

  // Redis SCAN may return an empty page with a nonzero cursor.
  stage('redis');
  await open('n1','cache');assert(el('dbRedisNext')&&!el('dbRedisNext').disabled&&el('dbRedisMessage').textContent.includes('跳过 2'),'empty SCAN page/cursor or skipped-key warning lost');
  el('dbRedisNext').click();await sleep(0);assert(el('dbRedisKeys').textContent.includes('空键')&&el('dbRedisKeys').querySelectorAll('[data-db-key-index]').length===5,'SCAN cursor page did not load');
  const exactKey='line\r\n\u0000key';const keyIndex=dbContext.redis.keys.findIndex(item=>item.key===exactKey);
  el('dbRedisKeys').querySelector('[data-db-key-index="'+keyIndex+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.key===exactKey&&el('dbRedisFullKey').textContent.includes('\\r\\n'),'binary-safe key identity was taken from normalized DOM');
  const original='a\r\nb\rc';assert(exactKey.charCodeAt(4)===13&&exactKey.charCodeAt(6)===0&&original.charCodeAt(1)===13&&dbContext.redisEditor.value===original,'Redis control-byte/CRLF fixture was not preserved');
  assert(el('dbRedisEditor').getBoundingClientRect().top<innerHeight&&document.activeElement===el('dbRedisEditValue'),'opening Redis editor did not reveal/focus value');
  el('dbRedisSaveBtn').click();await redisIdle();assert(dbTest.writes.at(-1).body.key===exactKey&&dbTest.writes.at(-1).body.value===original,'unchanged Redis string/key was normalized by DOM');
  change('dbRedisTTLMode','seconds','change');change('dbRedisTTLValue','45');el('dbRedisExpireBtn').click();await redisIdle();
  assert(dbTest.redis.get(exactKey).value===original&&!Object.prototype.hasOwnProperty.call(dbTest.writes.at(-1).body,'value'),'TTL-only change rewrote/normalized CRLF string data');
  dbTest.redis.set('hash-empty',{key_type:'hash',entries:[{field:'',value:''}],ttl:-1});await clickRedisRead('hash-empty');
  assert(JSON.parse(el('dbRedisEditValue').value)[0].field==='','empty hash field disappeared from JSON editor');
  el('dbRedisSaveBtn').click();await redisIdle();assert(dbTest.writes.at(-1).body.entries[0].field===''&&dbTest.writes.at(-1).body.entries[0].value==='','empty hash field/value could not round-trip');
  stage('redis-five-types');for(const type of ['string','hash','list','set','zset']){
    [...el('dbDataPane').querySelectorAll('button')].find(b=>b.textContent==='新增键').click();change('dbRedisEditKey',type==='string'?'':type+' new');change('dbRedisEditType',type,'change');
    if(type==='string'){change('dbRedisEditKey','empty value');change('dbRedisEditValue','');}
    else change('dbRedisEditValue',JSON.stringify(type==='hash'?[{field:' field ',value:''}]:type==='zset'?[{value:' member ',score:'1.5'}]:[{value:' item '}]));
    el('dbRedisSaveBtn').click();await redisIdle();const body=dbTest.writes.at(-1).body;
    assert(body.op==='set'&&body.key_type===type&&!body.row_token&&body.expected==='redis-v1','new Redis value used wrong type/token/revision');
    if(type==='string')assert(body.value==='','empty string value was rejected');else assert(body.entries[0].value.includes(type==='hash'?'':' '),'collection values were trimmed');
  }
  await clickRedisRead('list new');assert(!Object.prototype.hasOwnProperty.call(JSON.parse(el('dbRedisEditValue').value)[0],'field'),'list JSON editor leaked irrelevant wire field');
  stage('redis-read-write-race');await clickRedisRead(' spaced ');const beforeRedisEditor=dbContext.redisEditor;dbTest.holdNextGet=true;const earlierGet=dbGetRedisKey(' spaced ');await sleep(0);const oldRedisRead=dbTest.gets.shift();
  change('dbRedisEditValue','updated after old GET');dbTest.holdWrite=true;el('dbRedisSaveBtn').click();await sleep(0);const redisWrite=dbTest.pending.shift();
  oldRedisRead.resolve(response(oldRedisRead.data));await earlierGet;
  assert(dbContext.redisEditor===beforeRedisEditor&&el('dbRedisEditValue').value==='updated after old GET','old GET replaced an in-flight write editor/draft');
  dbTest.holdWrite=false;redisWrite.resolve(applyWrite(redisWrite));await redisIdle();
  assert(dbContext.redisEditor!==beforeRedisEditor&&el('dbRedisEditValue').value==='updated after old GET'&&dbContext.redisEditor.token,'write completion skipped fresh get after stale response');
  await clickRedisRead(' spaced ');change('dbRedisEditValue','failed draft');dbTest.failWrite=true;el('dbRedisSaveBtn').click();await redisIdle();
  assert(el('dbRedisSaveBtn').disabled&&el('dbRedisEditValue').value==='failed draft'&&el('dbRedisEditorMessage').textContent.includes('重新读取'),'failed Redis update lost draft or allowed token reuse');
  el('dbRedisReloadBtn').click();await sleep(0);assert(!el('dbRedisSaveBtn').disabled&&el('dbRedisEditValue').value==='failed draft','Redis reread lost draft');
  change('dbRedisTTLMode','seconds','change');change('dbRedisTTLValue','0');before=dbTest.writes.length;el('dbRedisExpireBtn').click();await sleep(0);assert(dbTest.writes.length===before,'TTL 0 was sent');
  change('dbRedisTTLValue','60');el('dbRedisExpireBtn').click();await redisIdle();assert(dbTest.writes.at(-1).body.op==='expire'&&dbTest.writes.at(-1).body.ttl===60&&dbTest.writes.at(-1).body.key===' spaced ','TTL update lost exact target');
  change('dbRedisTTLMode','persist','change');el('dbRedisExpireBtn').click();await redisIdle();assert(dbTest.writes.at(-1).body.ttl===-1,'permanent TTL not explicit');
  dbTest.confirm=false;before=dbTest.writes.length;el('dbRedisDeleteBtn').click();await sleep(0);assert(dbTest.writes.length===before,'cancelled Redis delete dispatched');dbTest.confirm=true;el('dbRedisDeleteBtn').click();await redisIdle();assert(!dbTest.redis.has(' spaced '),'single-key delete failed');
  await clickRedisRead('binary');assert(el('dbRedisEditor').textContent.includes('Base64')&&el('dbRedisEditor').textContent.includes('AP8=')&&el('dbRedisSaveBtn').disabled,'binary key not shown read-only');
  await clickRedisRead('large');assert(el('dbRedisSaveBtn').disabled&&el('dbRedisDeleteBtn').disabled&&el('dbRedisExpireBtn').disabled,'truncated Redis key is writable');
  el('dbConsoleTab').click();change('dbQ','GET example:key');prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);assert(dbTest.prompts.length===prompts,'read-only Redis GET prompted');
  change('dbQ','SET example:key value');el('dbQueryRun').click();await sleep(0);assert(dbTest.prompts.length===prompts+1,'Redis SET did not confirm');

  // Developers may create and edit connections and run SQL, but cannot delete connections or use Redis commands.
  stage('developer');
  myRole='developer';await open('n1',sqlName);
  assert(el('dbConsoleTab')&&el('dbQ'),'developer SQL controls missing');
  assert(!el('dbAddConnectionBtn').hidden,'developer add-connection button missing');
  assert(document.querySelector('[data-db-action="edit"]')&&!document.querySelector('[data-db-action="remove"]'),'developer connection actions are wrong');
  el('dbAddConnectionBtn').click();change('db_name','developer-db');change('db_type','mysql','change');change('db_host','127.0.0.1');change('db_port','3306');
  el('dbConnectionForm').querySelector('button.primary').click();await waitFor(()=>dbTest.conns.n1.some(c=>c.name==='developer-db')&&!dbEditor,'developer connection creation');await sleep(0);
  const developerCreate=dbTest.calls.filter(call=>call.method==='POST'&&call.url==='/api/nodes/n1/db').at(-1);
  assert(developerCreate.body.name==='developer-db'&&developerCreate.body.create_only===true,'developer connection creation did not use create-only mode');
  const editButton=[...document.querySelectorAll('[data-db-action="edit"]')].find(button=>button.dataset.dbName==='developer-db');
  assert(editButton,'developer edit-connection button missing');editButton.click();change('db_host','db-updated');
  el('dbConnectionForm').querySelector('button.primary').click();await waitFor(()=>dbTest.conns.n1.some(c=>c.name==='developer-db'&&c.host==='db-updated')&&!dbEditor,'developer connection edit');await sleep(0);
  const developerEdit=dbTest.calls.filter(call=>call.method==='POST'&&call.url==='/api/nodes/n1/db').at(-1);
  assert(developerEdit.body.name==='developer-db'&&developerEdit.body.revision&&developerEdit.body.create_only!==true&&developerEdit.body.password_set===false,'developer edit did not carry revision or preserve password');
  el('dbConsoleTab').click();change('dbQ','UPDATE items SET name=\'developer\' WHERE id=1');
  prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);
  assert(dbTest.prompts.length===prompts+1&&dbTest.calls.at(-1).url.endsWith('/query'),'developer SQL write not confirmed or dispatched');
  await open('n1','cache');assert(!el('dbConsoleTab')&&!el('dbQ'),'developer can use Redis command console');

  // Viewer reads only dedicated GET data and never raw query/ping/write POSTs.
  stage('viewer');
  myRole='viewer';const beforeViewer=dbTest.calls.length;await open('n1',sqlName);
  assert(el('dbConnectionRows').textContent.includes('连通')&&[...document.querySelectorAll('[data-db-action="ping"]')].length>0,'database viewer cannot query connection status');
  assert(el('dbDataTable')&&!el('dbConsoleTab')&&!el('dbQ')&&!el('dbDataTable').querySelector('button'),'viewer has raw/write controls');
  await runDBQuery();await pingDB(sqlName);await dbDeleteSQLRow(0);dbOpenRowEditor(-1);
  assert(dbTest.calls.slice(beforeViewer).every(call=>call.method==='GET'),'viewer dispatched forbidden POST');
  await open('n1','cache');await clickRedisRead('empty value');assert(!el('dbRedisSaveBtn'),'viewer Redis mutation controls visible');
  const beforeViewerWrite=dbTest.writes.length;await dbSaveRedis();assert(dbTest.writes.length===beforeViewerWrite,'viewer handler bypass wrote Redis');
  assert(!window.dbInjected&&!document.querySelector('#dbWrap img'),'database names caused HTML execution');
  parent.resizeDBFrame(390);await sleep(80);window.dispatchEvent(new Event('resize'));
  const drawer=el('dbDrawer').getBoundingClientRect();assert(innerWidth===390&&drawer.left>=-1&&drawer.right<=391&&el('dbBody').scrollWidth<=el('dbBody').clientWidth+1,'database manager overflows 390px drawer');
  applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);
  parent.document.documentElement.setAttribute('data-db-manager-test','PASS');
})().catch(error=>{parent.document.documentElement.setAttribute('data-db-manager-test','FAIL');const out=parent.document.createElement('pre');out.id='db-manager-test-error';out.textContent=error.stack;parent.document.body.appendChild(out);});
</script>`;

const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-db-manager-ui-'));
const pageHTML = inner => '<!DOCTYPE html><html><body style="margin:0"><iframe id="app" style="border:0;display:block;width:1366px;height:1000px"></iframe><script>window.resizeDBFrame=width=>document.getElementById("app").style.width=width+"px";document.getElementById("app").srcdoc=' + JSON.stringify(inner).replace(/</g, '\\u003c') + ';</script></body></html>';
(async () => {
  try {
    const page = path.join(temp, 'test.html'); fs.writeFileSync(page, pageHTML(html.replace('<script>', setup + '<script>').replace('</body>', run + '</body>')));
    if (process.env.JARPILOT_DB_UI_PREVIEW) {
      const preview = `<script>(async()=>{await refresh();await new Promise(resolve=>setTimeout(resolve,0));selNode('n1');await loadDBs();openDBConsole(sqlName,'mysql');applyPageRefresh(0);if(svTimer)clearInterval(svTimer);if(siTimer)clearInterval(siTimer);})();</script>`;
      fs.writeFileSync(process.env.JARPILOT_DB_UI_PREVIEW, pageHTML(html.replace('<script>', setup + '<script>').replace('</body>', preview + '</body>')));
      console.log('Preview: ' + process.env.JARPILOT_DB_UI_PREVIEW);
    }
    const result = await new Promise((resolve, reject) => {
      const child = spawn(browser, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--use-mock-keychain', '--password-store=basic', '--disable-dev-shm-usage', '--allow-file-access-from-files', '--window-size=1366,1000', '--user-data-dir=' + path.join(temp, 'profile'), '--dump-dom', '--virtual-time-budget=26000', 'file://' + page], { detached: process.platform !== 'win32' });
      let stdout = '', stderr = '', done = false;
      const finish = error => {
        if (done) return; done = true; clearTimeout(timer);
        const complete = () => { clearTimeout(shutdown); error ? reject(error) : resolve({ stdout, stderr }); };
        const kill = signal => { try { process.platform === 'win32' ? child.kill(signal) : process.kill(-child.pid, signal); } catch (e) {} };
        const shutdown = setTimeout(() => { kill('SIGKILL'); complete(); }, 2000);
        child.once('close', complete); kill('SIGTERM');
      };
      const timer = setTimeout(() => finish(new Error('Browser timed out: ' + stderr)), 40000);
      child.stdout.on('data', data => { stdout += data; if (stdout.includes('</html>')) finish(); });
      child.stderr.on('data', data => { stderr += data; }); child.on('error', finish);
      child.on('exit', () => { if (!done && !stdout) finish(new Error(stderr || 'Browser exited without output')); });
    });
    if (!result.stdout.includes('data-db-manager-test="PASS"')) { const failure = result.stdout.match(/<pre id="db-manager-test-error">([\s\S]*?)<\/pre>/), stage = result.stdout.match(/data-db-manager-stage="([^"]+)"/); throw new Error(failure ? failure[1] : 'Tests did not finish at ' + (stage ? stage[1] : 'startup') + '\n' + result.stderr); }
    console.log('PASS: connection draft/ping isolation and revisions; SQL metadata/pagination/filter/sort/PK CRUD/NULL/defaults/large integers/special columns; token reread and duplicate protection; raw templates/CtrlEnter/write confirmations/timing/safe CSV; Redis SCAN/empty-control-byte keys/CRLF strings/five value types/TTL/token recovery/read-only binary/truncation; stale node/config responses; legacy upgrade/raw fallback; viewer GET-only; 390px layout.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
