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
  ['mariadb', "SELECT 'a\\';b'; SELECT 2 # x;y", ["SELECT 'a\\';b'", 'SELECT 2 # x;y']],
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
const ALL_DB_TYPES = ['redis','mysql','mariadb','postgresql','oracle','sqlserver','dm','sqlite','mongodb','cache'];
const conn = (name,type,revision,host='db-a') => type==='sqlite'
  ? ({name,type,revision,host:'',port:0,user:'',db_name:'/opt/app/data.db'})
  : ({name,type,revision,host,port:type==='redis'?6379:type==='oracle'?1521:type==='dm'?5236:type==='mongodb'?27017:type==='cache'?1972:3306,user:'user',db_name:type==='redis'?'0':type==='cache'?'DHC-APP':'app'});
window.dbTest={calls:[],writes:[],tokens:new Map(),serial:0,prompts:[],promptInputs:[],nextPrompt:undefined,confirm:true,failWrite:false,failConfig:false,holdWrite:false,holdQuery:false,holdPing:false,holdRows:false,holdNextRows:false,holdNextGet:false,holdCount:false,holdList:null,pending:[],queries:[],pings:[],rows:[],gets:[],counts:[],lists:[],clipboard:[],downloads:[],choices:[],
  nodes:[{id:'n1',name:'First node',online:true,os:'linux',arch:'amd64',version:'0.68.2',db_types:ALL_DB_TYPES,db_data:true,db_data_v2:true,sql_batch:true,preserve_upgrade:true,services:[]},{id:'n2',name:'Second node',online:true,os:'linux',arch:'amd64',version:'0.21.0',db_data:true,sql_batch:true,preserve_upgrade:true,services:[]},{id:'old',name:'Older Agent',online:true,os:'linux',arch:'amd64',version:'0.21.0',preserve_upgrade:true,services:[]}],
  conns:{n1:[conn(sqlName,'mysql','sql-v1'),conn('mariadb-main','mariadb','maria-v1'),conn('oracle','oracle','oracle-v1'),conn('dameng','dm','dm-v1'),conn('local-sqlite','sqlite','sqlite-v1'),conn('mongo-main','mongodb','mongo-v1'),conn('his-cache','cache','cache-v1'),conn('cache','redis','redis-v1')],n2:[conn(sqlName,'mysql','second-v1','db-b'),conn('dameng-v1','dm','dm-n2-v1','db-b')],old:[conn('legacy','mysql','')]},
  sql:JSON.parse('{"id":"9007199254740993","name":"=2+2","optional":null,"generated":"42","__proto__":"original proto","constructor":"original constructor"}'),
  redis:new Map([['',{key_type:'string',value:'',ttl:-1}],[' spaced ',{key_type:'string',value:'original',ttl:30}],['line\r\n\u0000key',{key_type:'string',value:'a\r\nb\rc',ttl:-1}],['binary',{key_type:'string',value:'',binary:true,base64_values:['AP8='],read_only:true,warning:'二进制只读',ttl:-1}],['large',{key_type:'list',entries:[{value:'sample'}],truncated:true,read_only:true,warning:'内容已截断，只读',ttl:60}]])};
const response=(data,status=200)=>({ok:status<400,status,text:async()=>JSON.stringify(data)});
const issue=(kind,extra)=>{const token='private-token-'+(++dbTest.serial);dbTest.tokens.set(token,{kind,...extra});return token;};
const schema=(table)=>({columns:sqlColumns,primary_key:table==='no_pk'?[]:['id'],read_only_reason:table==='no_pk'?'没有可靠主键，只读':''});
const matchRedisGlob=(pattern,key)=>{
  if(!pattern||pattern==='*')return true;
  let re='^';
  for(let i=0;i<pattern.length;i++){
    const ch=pattern[i];
    if(ch==='\\'&&i+1<pattern.length)re+=pattern[++i].replace(/[.*+?^\x24()|[\]{}\\]/g,c=>'\\'+c);
    else if(ch==='*')re+='[\\s\\S]*';
    else if(ch==='?')re+='[\\s\\S]';
    else re+=ch.replace(/[.*+?^\x24()|[\]{}\\]/g,c=>'\\'+c);
  }
  return new RegExp(re+String.fromCharCode(36)).test(key);
};
const structuredRead=(node,name,p)=>{
  const c=dbTest.conns[node].find(c=>c.name===name),expected=c.revision;
  if(p.op==='tables')return {tables:[{name:'items',type:'TABLE'},{name:'no_pk',type:'VIEW'},{name:'truncated',type:'TABLE'}],limited:true,expected};
  if(p.op==='schema')return {...schema(p.table),expected};
  if(p.op==='count'){
    if(p.filters&&(p.filter_column||p.filter_op||p.filter_value))throw new Error('mixed filters and legacy filter_* in count');
    const parsedFilters=p.filters?JSON.parse(p.filters):null;
    return {table:p.table,total:parsedFilters?parsedFilters.length*10+7:p.filter_column?3:128,expected,elapsed_ms:2};
  }
  if(p.op==='rows'){
    if(p.filters&&(p.filter_column||p.filter_op||p.filter_value))throw new Error('mixed filters and legacy filter_* in rows');
    if(p.filters){const parsedFilters=JSON.parse(p.filters);if(!Array.isArray(parsedFilters)||!parsedFilters.length||parsedFilters.length>8)throw new Error('invalid filters payload');}
    const row={values:JSON.parse(JSON.stringify(dbTest.sql)),row_token:p.table==='no_pk'||p.table==='truncated'?'':issue('sql',{node,name,table:p.table})};
    if(p.table==='truncated'){row.read_only_reason='值已截断，只读';row.truncated=true;}
    if(Number(p.offset)>0)row.values.id='9007199254740994';
    return {...schema(p.table),rows:[row],offset:Number(p.offset||0),limit:Number(p.limit||50),next_offset:Number(p.offset||0)+1,has_more:!p.filter_column&&!p.filters&&Number(p.offset||0)===0,expected};
  }
  if(p.op==='scan'){
    if(dbTest.scanPages)return {...dbTest.scanPages[p.cursor||'0'],expected};
    if(p.pattern&&p.pattern!=='*')return {keys:[...dbTest.redis.keys()].filter(key=>matchRedisGlob(p.pattern,key)).map(key=>({key})),cursor:'0',expected};
    return p.cursor==='0'?{keys:[],cursor:'7',skipped_binary_or_large_keys:2,expected}:{keys:[...dbTest.redis.keys()].map(key=>({key})),cursor:'0',expected};
  }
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
window.prompt=(text,def='')=>{dbTest.promptInputs.push({text,def});return dbTest.nextPrompt===undefined?def:dbTest.nextPrompt;};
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
      if(dbTest.holdCount&&p.op==='count')return new Promise(resolve=>dbTest.counts.push({...request,data,resolve}));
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
  toggleDBAdd();change('db_type','dm','change');assert(el('db_port').value==='5236'&&el('dbConnectionForm').textContent.includes('填 Schema'),'Dameng connection form is missing its default port or schema hint');
  for(const [type,port,hint] of [['mariadb','3306','数据库名'],['postgresql','5432','postgres'],['sqlserver','1433','默认库'],['mongodb','27017','admin'],['cache','1972','Namespace']]){change('db_type',type,'change');assert(el('db_port').value===port&&el('db_dbname_hint').textContent.includes(hint),type+' form defaults are wrong');}
  assert(!el('dbConnectionForm').textContent.includes('需升级目标 Agent')&&!el('dbConnectionForm').textContent.includes('需 Agent'),'a 0.68.2 Agent with all 10 db_types still asks for an upgrade');
  // SQLite form hides host/port/user/pass and validates absolute file path; switching back restores defaults.
  change('db_type','sqlite','change');
  assert(el('db_host_wrap').hidden&&el('db_port_wrap').hidden&&el('db_user_wrap').hidden&&el('db_pass_wrap').hidden&&el('db_dbname_label').textContent.includes('数据库文件绝对路径'),'SQLite did not hide network/credential fields or update path label');
  change('db_name','bad-sqlite');change('db_dbname','');await saveDB();
  assert(!dbTest.conns.n1.some(c=>c.name==='bad-sqlite')&&el('dbConnectionMessage').textContent.includes('绝对路径'),'empty SQLite path was accepted');
  change('db_dbname','relative/data.db');await saveDB();
  assert(!dbTest.conns.n1.some(c=>c.name==='bad-sqlite')&&el('dbConnectionMessage').textContent.includes('绝对路径'),'relative SQLite path was accepted');
  change('db_dbname','/opt/app/data.db?mode=ro');await saveDB();
  assert(!dbTest.conns.n1.some(c=>c.name==='bad-sqlite')&&el('dbConnectionMessage').textContent.includes('? 或 #'),'SQLite path with query character was accepted');
  for(const uncPath of ['\\\\attacker\\share\\a.db','//attacker/share/a.db']){
    change('db_dbname',uncPath);await saveDB();
    assert(!dbTest.conns.n1.some(c=>c.name==='bad-sqlite')&&el('dbConnectionMessage').textContent.includes('UNC'),'SQLite UNC path was accepted: '+uncPath);
  }
  change('db_type','mysql','change');
  assert(!el('db_host_wrap').hidden&&el('db_host').value==='127.0.0.1'&&el('db_port').value==='3306'&&el('db_dbname_label').textContent==='库 / 模式','switching from SQLite back to MySQL did not restore host/port/label');
  change('db_type','sqlite','change');change('db_name','added-sqlite');change('db_dbname','/var/lib/app/orders.db');await saveDB();await sleep(0);
  const createdSQLite=writes().find(call=>call.body&&call.body.name==='added-sqlite').body;
  assert(createdSQLite.host===''&&createdSQLite.port===0&&createdSQLite.user===''&&createdSQLite.password===''&&createdSQLite.db_name==='/var/lib/app/orders.db','SQLite save payload did not blank host/port/user/password');
  // Connection list rendering for SQLite and InterSystems Caché, plus port proxy filtering.
  assert(el('dbConnectionRows').textContent.includes('/var/lib/app/orders.db')&&!el('dbConnectionRows').textContent.includes('/var/lib/app/orders.db:0'),'SQLite row did not show file path cleanly');
  assert(!document.querySelector('[data-db-action="open"][data-db-name="his-cache"]')&&el('dbConnectionRows').textContent.includes('仅探测/代理')&&document.querySelector('[data-db-action="ping"][data-db-name="his-cache"]'),'Caché row offered query button or lost ping button');
  openDBConsole('his-cache','cache');
  assert(!el('dbDataTab')&&!el('dbQ')&&el('dbBody').textContent.includes('仅支持连通探测与临时端口代理'),'direct openDBConsole on Caché failed or rendered console');
  el('dbProxyToggle').click();await sleep(0);
  const proxyOpts=[...el('dbProxyConnection').options].map(o=>o.value);
  assert(proxyOpts.includes('his-cache')&&proxyOpts.includes('mongo-main')&&!proxyOpts.includes('local-sqlite')&&!proxyOpts.includes('added-sqlite'),'port proxy dropdown did not exclude SQLite or lost Caché/MongoDB');
  {const savedList=dbList;dbList=[conn('only-sqlite','sqlite','s1')];renderDBProxyPanel();
   assert(el('dbProxyConnection').disabled&&el('dbProxyPanel').querySelector('button.primary').disabled&&el('dbProxyPanel').textContent.includes('本地文件'),'SQLite-only node did not disable port proxy start button with explanation');
   dbList=savedList;el('dbProxyToggle').click();}
  // Old V1 Agent (n2: no db_types, db_data:true, db_data_v2:false) hides missing types, degrades Dameng to SQL console, and hides V2 filter/count controls.
  selNode('n2');await loadDBs();await sleep(0);
  toggleDBAdd();
  assert(![...el('db_type').options].some(option=>option.value==='postgresql')&&![...el('db_type').options].some(option=>option.value==='mariadb')&&el('dbConnectionForm').textContent.includes('需升级目标 Agent'),'an old Agent offers types it cannot open or lacks upgrade hint');
  closeDBEditor();
  openDBConsole('dameng-v1','dm');
  assert(el('dbQ')&&!el('dbDataTab')&&el('dbBody').textContent.includes('达梦连接的可视化表格管理需升级目标 Agent'),'Dameng on V1 Agent should degrade to SQL console with upgrade notice');
  await open('n2',sqlName);
  assert([...el('dbFilterOp').options].length===4&&el('dbAddFilterBtn').hidden&&el('dbCountRowsBtn').hidden,'V1 Agent exposed DBDataV2 operators, add-filter button, or count button');
  // 0.68.2 Agent (n1: db_data_v2:true) opens visual data for MariaDB, Dameng DM8, and 64-bit SQLite, while 32-bit SQLite degrades cleanly.
  await open('n1','mariadb-main');assert(el('dbDataTable')&&el('dbConsoleTab'),'MariaDB visual data did not open');
  await open('n1','dameng');assert(el('dbDataTable')&&el('dbConsoleTab'),'Dameng DM8 visual data did not open on DBDataV2 node');
  await open('n1','local-sqlite');assert(el('dbDataTable')&&el('dbConsoleTab'),'64-bit SQLite visual data did not open');
  {const n1=nodes.find(item=>item.id==='n1');n1.arch='386';assert(!dbCanRunConsole('sqlite'),'32-bit node allowed SQLite console');openDBConsole('local-sqlite','sqlite');assert(!el('dbDataTab')&&!el('dbQ')&&el('dbBody').textContent.includes('32 位 Agent'),'32-bit SQLite fallback message missing');n1.arch='amd64';}
  // MongoDB opens command console, templates, and read-only vs write confirmation classification.
  openDBConsole('mongo-main','mongodb');
  assert(!el('dbDataTab')&&el('dbQ')&&el('dbBody').textContent.includes('MongoDB 连接使用命令控制台'),'MongoDB did not open command console with notice');
  assert(dbQueryTemplates('mongodb').some(t=>t.query==='{"ping": 1}')&&dbQueryTemplates('mongodb').some(t=>t.query==='show collections'),'MongoDB templates missing');
  change('dbQueryTemplate','1','change');assert(el('dbQ').value==='{"ping": 1}','MongoDB template did not apply');
  for(const roCmd of ['{"ping": 1}','show dbs','SHOW COLLECTIONS','db.getCollectionNames()','db.users.find({"active": true}).sort({"_id": -1}).skip(5).limit(20)','db.getCollection("a.b").findOne({})','db.users.countDocuments({})','{"find": "users", "filter": {}}','{"aggregate": "users", "pipeline": [{"$limit": 10}], "cursor": {}}']){
    assert(!dbQueryNeedsConfirmation('mongodb',roCmd),'read-only MongoDB command required confirmation: '+roCmd);
  }
  for(const rwCmd of ['db.users.insertOne({"name": "a"})','db.users.updateOne({}, {"$set": {"a": 1}})','db.users.deleteMany({})','db.users.drop()','db.users.findOneAndUpdate({}, {"$set": {"a": 1}})','{"insert": "users", "documents": [{"a": 1}]}','{"drop": "users"}','{"aggregate": "users", "pipeline": [{"$out": "copy"}], "cursor": {}}','{"aggregate": "users", "pipeline": [{"$merge": {"into": "copy"}}], "cursor": {}}']){
    assert(dbQueryNeedsConfirmation('mongodb',rwCmd),'write/admin MongoDB command skipped confirmation: '+rwCmd);
  }
  let mongoPrompts=dbTest.prompts.length;
  el('dbQueryRun').click();await sleep(0);
  const lastMongoRead=dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1);
  assert(dbTest.prompts.length===mongoPrompts&&!lastMongoRead.body.batch&&lastMongoRead.body.query==='{"ping": 1}','MongoDB read-only ping prompted or sent batch:true');
  change('dbQ','{"delete": "users", "deletes": [{"q": {}, "limit": 1}]}');el('dbQueryRun').click();await sleep(0);
  assert(dbTest.prompts.length===mongoPrompts+1,'MongoDB delete command did not prompt confirmation');

  assert(dbIsSQL('postgresql')&&dbIsSQL('sqlserver')&&dbIsSQL('mariadb')&&dbIsSQL('sqlite')&&dbIsSQL('dm')&&!dbIsSQL('redis')&&!dbIsSQL('mongodb')&&!dbIsSQL('cache')&&!dbIsSQL('toString'),'SQL types are misjudged');
  assert(dbQueryTemplates('sqlserver')[2].query.includes('TOP')&&dbQueryTemplates('postgresql')[1].query.includes('INFORMATION_SCHEMA')&&dbQueryTemplates('sqlite')[1].query.includes('sqlite_master'),'query templates use another dialect');
  assert(dbQueryNeedsConfirmation('sqlserver',"EXEC sp_help 't'")&&!dbQueryNeedsConfirmation('postgresql','SELECT 1'),'write detection differs per dialect');
  assert(dbQueryTemplates('dm')[1].query.includes('USER_TABLES')&&dbQueryTemplates('dm')[2].query.includes('FETCH FIRST'),'Dameng SQL templates are not compatible');
  dbStatus[dbTarget('n1',dbList.find(item=>item.name==='dameng')).key]={ok:false,error:'DM login failed'};renderDBs();
  assert(el('dbConnectionRows').textContent.includes('DM login failed'),'database ping error was hidden behind the unreachable tag');
  myRole='developer';assert(dbCanRunConsole('dm')&&dbCanRunConsole('mariadb')&&dbCanRunConsole('sqlite')&&!dbCanRunConsole('mongodb')&&!dbCanRunConsole('cache'),'developer console permissions are wrong across new DB types');myRole='admin';

  // Drawer enhancements: connection switcher, table filter & send-to-console, DBDataV2 multi-filters/Enter/reset/count.
  stage('v2-enhancements');
  await open('n1',sqlName);
  assert(el('dbConnSwitch')&&[...el('dbConnSwitch').options].find(o=>o.value==='his-cache')?.disabled,'#dbConnSwitch missing or did not disable Caché option');
  el('dbIdentityInfo').querySelector('[data-db-copy="connection"]').click();await sleep(0);
  assert(dbTest.clipboard.at(-1)===sqlName,'connection identity copy broken alongside #dbConnSwitch');
  change('dbConnSwitch','mongo-main','change');await waitFor(()=>dbContext.target.name==='mongo-main'&&el('dbQ'),'switch connection to MongoDB via #dbConnSwitch');
  change('dbConnSwitch','cache','change');await waitFor(()=>dbContext.target.name==='cache'&&el('dbRedisKeys'),'switch connection to Redis via #dbConnSwitch');
  change('dbConnSwitch',sqlName,'change');await waitFor(()=>dbContext.target.name===sqlName&&el('dbDataTable'),'switch connection back to MySQL via #dbConnSwitch');
  // Table filter preserves active table & draft, and Send to Console quotes identifiers per dialect.
  await editFirst();field('name','include').click();fieldValue('name','draft-across-table-filter');
  change('dbTableFilter','no_pk');
  assert([...el('dbTableSelect').options].some(o=>o.value==='no_pk')&&![...el('dbTableSelect').options].some(o=>o.value==='truncated')&&el('dbTableSelect').value==='items'&&field('name','value').value==='draft-across-table-filter','table filter lost active table or row editor draft');
  change('dbTableFilter','');dbCloseRowEditor();
  assert([...el('dbTableSelect').options].some(o=>o.value==='truncated'),'clearing table filter did not restore full table list');
  const bt=String.fromCharCode(96);
  assert(dbDefaultTableSelectSQL('mysql','a'+bt+'b')==='SELECT * FROM '+bt+'a'+bt+bt+'b'+bt+' LIMIT 50'
    && dbDefaultTableSelectSQL('mariadb','items')==='SELECT * FROM '+bt+'items'+bt+' LIMIT 50'
    && dbDefaultTableSelectSQL('postgresql','a"b')==='SELECT * FROM "a""b" LIMIT 50'
    && dbDefaultTableSelectSQL('sqlite','items')==='SELECT * FROM "items" LIMIT 50'
    && dbDefaultTableSelectSQL('dm','items')==='SELECT * FROM "items" LIMIT 50'
    && dbDefaultTableSelectSQL('sqlserver','a]b')==='SELECT TOP 50 * FROM [a]]b]'
    && dbDefaultTableSelectSQL('oracle','items')==='SELECT * FROM "items" WHERE ROWNUM <= 50','dialect identifier quoting for Send to Console is wrong');
  assert(!el('dbTableToConsoleBtn').disabled,'Send to Console button disabled despite selected table');
  el('dbTableToConsoleBtn').click();await sleep(0);
  assert(dbContext.tab==='console'&&!el('dbConsolePane').hidden&&el('dbQ').value==='SELECT * FROM '+bt+'items'+bt+' LIMIT 50','Send to Console did not switch to console with quoted query');
  el('dbDataTab').click();await sleep(0);
  // Multi-condition & range filters, nullary value disable, Enter-to-search, op=count, and Reset filters.
  assert([...el('dbFilterOp').options].length===11,'DBDataV2 node did not render all 11 filter operators');
  // Single V2 operator (starts_with) uses filters JSON, whereas single legacy operator uses filter_column/op/value.
  change('dbFilterColumn','name','change');change('dbFilterOp','starts_with','change');change('dbFilterValue','pre_');dbSearchSQL();await sleep(0);
  const singleV2Params=new URL(dbTest.calls.filter(call=>call.url.includes('op=rows')).at(-1).url,'https://test.invalid').searchParams;
  assert(singleV2Params.has('filters')&&!singleV2Params.has('filter_column')&&JSON.parse(singleV2Params.get('filters'))[0].op==='starts_with','single V2 operator did not use filters JSON');
  // Max 8 filter rows cap & remove row
  for(let i=0;i<7;i++)el('dbAddFilterBtn').click();
  assert(document.querySelectorAll('#dbFilterRows .db-filter-row').length===8&&el('dbAddFilterBtn').disabled,'filter rows did not cap at 8');
  for(let i=7;i>=2;i--)dbRemoveFilterRow(i);
  assert(document.querySelectorAll('#dbFilterRows .db-filter-row').length===2&&!el('dbAddFilterBtn').disabled,'removing filter rows did not re-enable #dbAddFilterBtn');
  dbRemoveFilterRow(1);
  change('dbFilterColumn','id','change');change('dbFilterOp','gte','change');change('dbFilterValue','100');
  el('dbAddFilterBtn').click();
  const filterRowEls=document.querySelectorAll('#dbFilterRows .db-filter-row');
  assert(filterRowEls.length===2,'clicking #dbAddFilterBtn did not add second filter row');
  const row2Col=filterRowEls[1].querySelector('[data-filter-field="column"]'),row2Op=filterRowEls[1].querySelector('[data-filter-field="op"]'),row2Val=filterRowEls[1].querySelector('[data-filter-field="value"]');
  row2Col.value='optional';row2Op.value='is_null';row2Op.dispatchEvent(new Event('change',{bubbles:true}));
  assert(row2Val.disabled,'selecting is_null did not disable filter value input');
  el('dbFilterValue').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',bubbles:true,cancelable:true}));await sleep(0);
  const v2RowsParams=new URL(dbTest.calls.filter(call=>call.url.includes('op=rows')).at(-1).url,'https://test.invalid').searchParams;
  assert(v2RowsParams.has('filters')&&!v2RowsParams.has('filter_column')&&!v2RowsParams.has('filter_op')&&!v2RowsParams.has('filter_value'),'multi-condition search did not send exclusive filters JSON');
  const sentFilters=JSON.parse(v2RowsParams.get('filters'));
  assert(sentFilters.length===2&&sentFilters[0].column==='id'&&sentFilters[0].op==='gte'&&sentFilters[0].value==='100'&&sentFilters[1].column==='optional'&&sentFilters[1].op==='is_null'&&sentFilters[1].value===undefined,'serialized filters JSON payload mismatch');
  el('dbCountRowsBtn').click();await sleep(0);
  const countParams=new URL(dbTest.calls.filter(call=>call.url.includes('op=count')).at(-1).url,'https://test.invalid').searchParams;
  assert(countParams.get('filters')===v2RowsParams.get('filters')&&el('dbTotalRows').textContent.includes('共 27 行'),'op=count did not carry active filters or render total row count');
  change('dbFilterValue','200');dbSearchSQL();await sleep(0);
  assert(el('dbTotalRows').textContent==='','changing filter search did not clear cached total row count');
  el('dbCountRowsBtn').click();await sleep(0);assert(el('dbTotalRows').textContent.includes('共 27 行'),'recounting failed');
  el('dbResetFilterBtn').click();await sleep(0);
  const afterResetParams=new URL(dbTest.calls.filter(call=>call.url.includes('op=rows')).at(-1).url,'https://test.invalid').searchParams;
  assert(document.querySelectorAll('#dbFilterRows .db-filter-row').length===1&&el('dbFilterColumn').value===''&&!afterResetParams.has('filters')&&!afterResetParams.has('filter_column')&&el('dbTotalRows').textContent==='','reset filters did not clear extra rows, query params, and cached total count');
  el('dbCountRowsBtn').click();await sleep(0);assert(el('dbTotalRows').textContent.includes('共 128 行'),'unfiltered table count failed');
  // Race regression: in-flight op=count for Filter A MUST be discarded if user searches Filter B or resets filters before count returns!
  change('dbFilterColumn','name','change');change('dbFilterOp','contains','change');change('dbFilterValue','CondA');dbSearchSQL();await sleep(0);
  dbTest.holdCount=true;el('dbCountRowsBtn').click();await sleep(0);
  assert(dbTest.counts.length===1&&el('dbCountRowsBtn').disabled&&el('dbTotalRows').textContent==='正在统计…','Filter A count did not enter busy state');
  const heldCountA=dbTest.counts.shift();
  change('dbFilterColumn','id','change');change('dbFilterOp','gte','change');change('dbFilterValue','10');
  el('dbAddFilterBtn').click();
  const raceRows=document.querySelectorAll('#dbFilterRows .db-filter-row');
  raceRows[1].querySelector('[data-filter-field="column"]').value='optional';
  raceRows[1].querySelector('[data-filter-field="op"]').value='is_null';
  dbSearchSQL();await sleep(0);
  assert(!el('dbCountRowsBtn').disabled&&el('dbTotalRows').textContent==='','searching Filter B did not immediately clear countBusy and enable recount button');
  heldCountA.resolve(response({...heldCountA.data,total:999}));await sleep(0);
  assert(el('dbTotalRows').textContent===''&&!el('dbTotalRows').textContent.includes('999')&&!el('dbTotalRows').textContent.includes('3'),'stale Filter A op=count polluted #dbTotalRows after Filter B search');
  dbTest.holdCount=false;el('dbCountRowsBtn').click();await sleep(0);
  assert(el('dbTotalRows').textContent.includes('共 27 行'),'recounting Filter B after stale Filter A count failed');
  dbTest.holdCount=true;el('dbCountRowsBtn').hidden=false;dbInvalidateSQLCount(dbContext.sql);el('dbCountRowsBtn').click();await sleep(0);
  const heldBeforeReset=dbTest.counts.shift();
  el('dbResetFilterBtn').click();await sleep(0);
  heldBeforeReset.resolve(response({...heldBeforeReset.data,total:777}));await sleep(0);
  assert(el('dbTotalRows').textContent===''&&!el('dbCountRowsBtn').disabled,'stale op=count polluted #dbTotalRows after Reset Filters');
  dbTest.holdCount=false;el('dbCountRowsBtn').click();await sleep(0);
  assert(el('dbTotalRows').textContent.includes('共 128 行'),'recounting after Reset Filters race failed');
  change('dbTableSelect','no_pk','change');await sleep(0);assert(el('dbTotalRows').textContent==='','switching table did not clear cached total row count');
  change('dbTableSelect','items','change');await sleep(0);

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
  // Execute Selection (#dbQueryRunSel & Ctrl+Enter with selection), Tab/Shift+Tab indentation, Saved Favorites (XSS safe), History delete/clear, and Result card close/clear while parallel read is running.
  change('dbQ','SELECT sel_one;\nSELECT sel_two');
  el('dbQ').focus();el('dbQ').setSelectionRange(0,0);dbSyncSelectionState();
  assert(el('dbQueryRunSel').disabled,'#dbQueryRunSel enabled without selection');
  const selTwoStart=el('dbQ').value.indexOf('SELECT sel_two');
  el('dbQ').setSelectionRange(selTwoStart,el('dbQ').value.length);dbSyncSelectionState();
  assert(!el('dbQueryRunSel').disabled,'#dbQueryRunSel remained disabled with non-empty selection');
  el('dbQueryRunSel').click();await sleep(0);
  const selBtnCall=dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1);
  assert(selBtnCall.body.query==='SELECT sel_two'&&!selBtnCall.body.batch,'#dbQueryRunSel did not execute only selected SQL');
  el('dbQ').setSelectionRange(0,'SELECT sel_one'.length);dbSyncSelectionState();
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true,cancelable:true}));await sleep(0);
  const selKeyCall=dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1);
  assert(selKeyCall.body.query==='SELECT sel_one'&&!selKeyCall.body.batch,'Ctrl+Enter with selection did not execute only selected SQL');
  el('dbQ').setSelectionRange(0,0);dbSyncSelectionState();
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,bubbles:true,cancelable:true}));await sleep(0);
  const fullKeyCall=dbTest.calls.filter(call=>call.url.endsWith('/query')).at(-1);
  assert(fullKeyCall.body.query==='SELECT sel_one;\nSELECT sel_two'&&fullKeyCall.body.batch===true,'Ctrl+Enter without selection did not execute full script');
  // Tab / Shift+Tab single-line and multi-line indentation
  change('dbQ','\tSELECT *\nFROM items');
  el('dbQ').setSelectionRange(1,1);
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',shiftKey:true,bubbles:true,cancelable:true}));
  assert(el('dbQ').value==='SELECT *\nFROM items','single-line Shift+Tab did not remove leading tab');
  el('dbQ').setSelectionRange(0,0);
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',bubbles:true,cancelable:true}));
  assert(el('dbQ').value==='  SELECT *\nFROM items'&&dbContext.query===el('dbQ').value,'single-line Tab did not insert 2 spaces');
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',shiftKey:true,bubbles:true,cancelable:true}));
  assert(el('dbQ').value==='SELECT *\nFROM items','single-line Shift+Tab did not remove 2 leading spaces');
  el('dbQ').setSelectionRange(0,el('dbQ').value.length);
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',bubbles:true,cancelable:true}));
  assert(el('dbQ').value==='  SELECT *\n  FROM items','multi-line Tab did not indent all selected lines');
  el('dbQ').dispatchEvent(new KeyboardEvent('keydown',{key:'Tab',shiftKey:true,bubbles:true,cancelable:true}));
  assert(el('dbQ').value==='SELECT *\nFROM items','multi-line Shift+Tab did not unindent all selected lines');
  // Saved favorites: create with XSS payload, verify escaped rendering, type isolation, apply, and delete
  change('dbQ','SELECT /* <img src=x onerror=window.dbInjected=1> */ 42');
  dbTest.nextPrompt='fav <img src=x onerror=window.dbInjected=1>';
  el('dbSaveFavoriteBtn').click();dbTest.nextPrompt=undefined;
  assert(el('dbSavedQueries').open&&el('dbSavedQueriesList').textContent.includes('fav <img')&&!el('dbSavedQueriesList').querySelector('img')&&!window.dbInjected,'favorite query failed to save or executed XSS');
  assert(localStorage.getItem('jarpilot_db_favorites_v1:admin')&&!localStorage.getItem('jarpilot_db_favorites_v1'),'favorite queries were not keyed by myUsername');
  myUsername='other_dev';renderDBFavorites();
  assert(el('dbSavedQueriesList').textContent.includes('暂无收藏'),'admin favorite query leaked into another username');
  myUsername='admin';renderDBFavorites();
  assert(el('dbSavedQueriesList').textContent.includes('fav <img'),'switching back to admin lost admin favorites');
  openDBConsole('mongo-main','mongodb');
  assert(el('dbSavedQueriesList').textContent.includes('暂无收藏'),'MySQL favorite leaked into MongoDB favorites list');
  openDBConsole(sqlName,'mysql');el('dbConsoleTab').click();
  change('dbQ','');el('dbSavedQueriesList').querySelector('.command-history-pick').click();
  assert(el('dbQ').value==='SELECT /* <img src=x onerror=window.dbInjected=1> */ 42','clicking favorite did not fill #dbQ');
  el('dbSavedQueriesList').querySelector('.command-history-del').click();
  assert(el('dbSavedQueriesList').textContent.includes('暂无收藏'),'deleting favorite did not remove it');
  // Result single-card close and Clear Results while a parallel read query is still running (verifying CSV copy index integrity!)
  clearDBResults();assert(!el('dbResult').children.length,'clearDBResults did not clear completed cards');
  dbTest.holdQuery=true;
  change('dbQ','SELECT done_before_clear');el('dbQueryRun').click();await sleep(0);
  const qDone=dbTest.queries.shift();qDone.resolve(response({columns:['col_done'],rows:[['VAL_DONE']]}));await sleep(0);
  change('dbQ','SELECT still_running');el('dbQueryRun').click();await sleep(0);
  const qRunning=dbTest.queries.shift();
  assert(el('dbResult').querySelectorAll('[data-db-result-card]').length===2,'expected 1 completed + 1 running card before clear');
  el('dbClearResultBtn').click();
  assert(el('dbResult').querySelectorAll('[data-db-result-card]').length===1&&el('dbResult').textContent.includes('still_running')&&!el('dbResult').textContent.includes('VAL_DONE'),'clearDBResults deleted in-flight query card or kept finished card');
  qRunning.resolve(response({columns:['col_survive'],rows:[['VAL_SURVIVE']]}));await sleep(0);
  change('dbQ','SELECT third_card');el('dbQueryRun').click();await sleep(0);
  const qThird=dbTest.queries.shift();qThird.resolve(response({columns:['col_third'],rows:[['VAL_THIRD']]}));await sleep(0);
  dbTest.holdQuery=false;
  const resultCards=[...el('dbResult').querySelectorAll('[data-db-result-card]')];
  assert(resultCards.length===2,'expected surviving card + third card');
  // Close the newer card (top) via its single-card close button, then copy CSV from the surviving card!
  resultCards[0].querySelector('[aria-label="关闭此结果"]').click();
  assert(el('dbResult').querySelectorAll('[data-db-result-card]').length===1,'single-card close button did not remove card');
  [...el('dbResult').querySelectorAll('button')].find(b=>b.textContent.includes('复制当前结果')).click();await sleep(0);
  assert(dbTest.clipboard.at(-1).includes('col_survive')&&dbTest.clipboard.at(-1).includes('VAL_SURVIVE')&&!dbTest.clipboard.at(-1).includes('VAL_DONE'),'surviving card CSV copy index was corrupted by clearDBResults/closeDBResultCard');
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
  assert(el('dbRedisKeys').textContent.includes('本次扫描没有匹配的键')&&el('dbRedisExpandAll').disabled&&el('dbRedisCollapseAll').disabled&&el('dbRedisAppend').disabled,'empty Redis tree state or toolbar disabled flags wrong');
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

  // Redis visual data renders colon-namespaced keys as a collapsible file tree by default.
  const longJwtKey='Authorization:login:last-active:eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzUxMiJ9.'+'J'.repeat(180);
  const trailingSepKey='global:rate_limit:/auth/code:192.168.58.56:';
  dbTest.redis.set('Authorization:login:token:jwt-a',{key_type:'string',value:'token-a',ttl:120});
  dbTest.redis.set(longJwtKey,{key_type:'string',value:'1700000000',ttl:300});
  dbTest.redis.set('Authorization:login',{key_type:'hash',entries:[{field:'uid',value:'1001'}],ttl:-1});
  dbTest.redis.set(trailingSepKey,{key_type:'string',value:'3',ttl:60});
  dbTest.redis.set(':leading::leaf',{key_type:'string',value:'empty-prefix',ttl:-1});
  dbTest.redis.set('__proto__:constructor:leaf',{key_type:'zset',entries:[{value:'m1',score:'2.5'}],ttl:-1});
  dbTest.redis.set('rate[1]*?\\dir:item',{key_type:'string',value:'escaped-glob',ttl:-1});
  dbTest.redis.set('rateX:item',{key_type:'string',value:'other-glob',ttl:-1});
  dbTest.redis.set(' ctrl\r\n\u0000dir :leaf',{key_type:'string',value:'binary-prefix',ttl:-1});
  dbTest.redis.set('dir\r\nsub:item',{key_type:'string',value:'crlf-item',ttl:-1});
  dbTest.redis.set('dirsub:item',{key_type:'string',value:'stripped-decoy',ttl:-1});
  dbTest.redis.set('dup:shared',{key_type:'string',value:'dup-val',ttl:-1});
  dbTest.redis.set('append:page2',{key_type:'string',value:'page2-val',ttl:90});
  const scanBtn=()=>[...el('dbDataPane').querySelectorAll('button')].find(b=>b.textContent==='搜索键');
  const folderBtn=prefix=>{const id=dbContext.redis.treeFolders.indexOf(prefix);return id>=0?el('dbRedisKeys').querySelector('.redis-tree-folder > .redis-tree-name[data-redis-folder="'+id+'"]'):null;};
  scanBtn().click();await sleep(0);el('dbRedisNext').click();await sleep(0);
  assert(el('dbRedisViewTree').getAttribute('aria-pressed')==='true'&&el('dbRedisKeys').querySelector('.redis-tree'),'Redis keys did not default to file tree view');
  assert(({}).leaf===undefined&&typeof ({}).constructor==='function','__proto__/constructor Redis segments polluted Object.prototype');
  assert(folderBtn('Authorization')&&folderBtn('Authorization').parentElement.querySelector('.redis-tree-meta').textContent==='3','Authorization folder or descendant count missing');
  assert(folderBtn('global')&&folderBtn('__proto__')&&folderBtn('')&&folderBtn('').textContent.includes('空前缀'),'top-level folders or empty-prefix folder missing');
  assert(el('dbRedisKeys').textContent.includes('空键')&&el('dbRedisKeys').textContent.includes('\\r\\n')&&el('dbRedisKeys').querySelectorAll('[data-db-key-index]').length===6,'root-level leaves missing or collapsed children leaked before expand');
  folderBtn('Authorization').click();await sleep(0);
  assert(folderBtn('Authorization').getAttribute('aria-expanded')==='true'&&folderBtn('Authorization:login'),'expanding Authorization did not reveal login subfolder');
  const coexistingLeafIdx=dbContext.redis.keys.findIndex(item=>item.key==='Authorization:login');
  const coexistingLeafBtn=el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]');
  assert(coexistingLeafBtn&&coexistingLeafBtn.querySelector('.redis-tree-label').textContent==='login','same-name leaf Authorization:login was shadowed by folder');
  folderBtn('Authorization:login').click();await sleep(0);
  assert(folderBtn('Authorization:login:token')&&folderBtn('Authorization:login:last-active')&&el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]'),'expanding login lost same-name leaf or child folders');
  el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.key==='Authorization:login'&&el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]').closest('.redis-tree-row').classList.contains('active')&&el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]').querySelector('.redis-tree-type').textContent==='hash','active highlight or cached hash type missing on tree row');
  folderBtn('Authorization:login:token').click();await sleep(0);
  const jwtIdx=dbContext.redis.keys.findIndex(item=>item.key==='Authorization:login:token:jwt-a');
  el('dbRedisKeys').querySelector('[data-db-key-index="'+jwtIdx+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.key==='Authorization:login:token:jwt-a'&&dbContext.redisEditor.value==='token-a'&&el('dbRedisKeys').querySelector('[data-db-key-index="'+jwtIdx+'"]').closest('.redis-tree-row').classList.contains('active')&&!el('dbRedisKeys').querySelector('[data-db-key-index="'+coexistingLeafIdx+'"]').closest('.redis-tree-row').classList.contains('active'),'clicking deep leaf did not load exact key or move active highlight');
  change('dbRedisEditValue','token-a-updated');el('dbRedisSaveBtn').click();await redisIdle();
  assert(folderBtn('Authorization:login:token')&&folderBtn('Authorization:login:token').getAttribute('aria-expanded')==='true','saving Redis key lost expanded tree folders');
  el('dbRedisExpandAll').click();await sleep(0);
  assert(el('dbRedisKeys').querySelectorAll('[data-db-key-index]').length===dbContext.redis.keys.length,'Expand All did not expose exactly one [data-db-key-index] per key');
  const trailingIdx=dbContext.redis.keys.findIndex(item=>item.key===trailingSepKey);
  const trailingBtn=el('dbRedisKeys').querySelector('[data-db-key-index="'+trailingIdx+'"]');
  assert(trailingBtn&&trailingBtn.textContent.includes('空末段')&&trailingBtn.getAttribute('title')===JSON.stringify(trailingSepKey),'trailing-separator key did not show 空末段 label or full JSON title');
  trailingBtn.click();await sleep(0);assert(dbContext.redisEditor.key===trailingSepKey&&dbContext.redisEditor.value==='3','trailing-separator key did not open exact key');
  const protoIdx=dbContext.redis.keys.findIndex(item=>item.key==='__proto__:constructor:leaf');
  el('dbRedisKeys').querySelector('[data-db-key-index="'+protoIdx+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.key==='__proto__:constructor:leaf'&&dbContext.redisEditor.keyType==='zset','__proto__:constructor:leaf failed to open');
  el('dbRedisCollapseAll').click();await sleep(0);
  assert(dbContext.redis.expanded.size===0&&el('dbRedisKeys').querySelectorAll('[data-db-key-index]').length===6,'Collapse All did not collapse nested folders');
  change('dbRedisSep','/','change');el('dbRedisExpandAll').click();await sleep(0);
  assert(folderBtn('global:rate_limit:')&&folderBtn('global:rate_limit:/auth'),'switching separator to / did not split path segments');
  change('dbRedisSep',':','change');folderBtn('Authorization').click();await sleep(0);
  el('dbRedisViewList').click();await sleep(0);
  assert(el('dbRedisViewList').getAttribute('aria-pressed')==='true'&&!el('dbRedisSep')&&el('dbRedisKeys').querySelector('table')&&el('dbRedisKeys').querySelectorAll('[data-db-key-index]').length===dbContext.redis.keys.length,'switching to flat list view failed');
  el('dbRedisViewTree').click();await sleep(0);
  assert(folderBtn('Authorization').getAttribute('aria-expanded')==='true','switching back to tree lost expanded folder state');
  const globFolderId=dbContext.redis.treeFolders.indexOf('rate[1]*?\\dir');
  assert(globFolderId>=0,'special glob folder missing');
  el('dbRedisKeys').querySelector('.redis-tree-add[data-redis-folder="'+globFolderId+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.isNew&&el('dbRedisEditKey').value==='rate[1]*?\\dir:'&&document.activeElement===el('dbRedisEditKey')&&el('dbRedisEditKey').selectionStart==='rate[1]*?\\dir:'.length,'folder + 新建 did not prefill prefix and focus end');
  el('dbRedisKeys').querySelector('.redis-tree-act:not(.redis-tree-add)[data-redis-folder="'+globFolderId+'"]').click();await sleep(0);
  const globScanParams=new URL(dbTest.calls.filter(call=>call.url.includes('op=scan')).at(-1).url,'https://test.invalid').searchParams;
  assert(el('dbRedisPattern').value==='rate\\[1\\]\\*\\?\\\\dir:*'&&globScanParams.get('pattern')==='rate\\[1\\]\\*\\?\\\\dir:*'&&dbContext.redis.keys.length===1&&dbContext.redis.keys[0].key==='rate[1]*?\\dir:item','folder prefix scan did not escape glob metacharacters: '+JSON.stringify([el('dbRedisPattern').value,globScanParams.get('pattern'),dbContext.redis.keys]));
  change('dbRedisPattern','*');scanBtn().click();await sleep(0);el('dbRedisNext').click();await sleep(0);
  const ctrlFolder=' ctrl\r\n\u0000dir ',ctrlFolderId=dbContext.redis.treeFolders.indexOf(ctrlFolder);
  assert(ctrlFolderId>=0&&folderBtn(ctrlFolder).textContent.includes('\\r\\n\\u0000'),'control-byte folder missing or unquoted');
  el('dbRedisKeys').querySelector('.redis-tree-add[data-redis-folder="'+ctrlFolderId+'"]').click();await sleep(0);
  assert(dbContext.redisEditor.key===ctrlFolder+':'&&dbContext.redisEditor.keyPrefix===ctrlFolder+':'&&el('dbRedisLockedPrefix'),'folder + 新建 did not lock control-byte prefix');
  el('dbRedisKeys').querySelector('.redis-tree-act:not(.redis-tree-add)[data-redis-folder="'+ctrlFolderId+'"]').click();await sleep(0);
  const ctrlScanParams=new URL(dbTest.calls.filter(call=>call.url.includes('op=scan')).at(-1).url,'https://test.invalid').searchParams;
  assert(ctrlScanParams.get('pattern')===ctrlFolder+':*'&&dbContext.redis.keys.length===1&&dbContext.redis.keys[0].key===ctrlFolder+':leaf','control-byte folder prefix scan stripped CRLF/NUL');
  change('dbRedisPattern','*');scanBtn().click();await sleep(0);el('dbRedisNext').click();await sleep(0);
  const crlfFolder='dir\r\nsub',crlfFolderId=dbContext.redis.treeFolders.indexOf(crlfFolder);
  assert(crlfFolderId>=0,'dir\\r\\nsub folder missing');
  el('dbRedisKeys').querySelector('.redis-tree-act:not(.redis-tree-add)[data-redis-folder="'+crlfFolderId+'"]').click();await sleep(0);
  const scanCountAfterPrefix=dbTest.calls.filter(call=>call.url.includes('op=scan')).length;
  scanBtn().click();await sleep(0);
  const secondCrlfScan=dbTest.calls.filter(call=>call.url.includes('op=scan'));
  assert(secondCrlfScan.length===scanCountAfterPrefix+1&&new URL(secondCrlfScan.at(-1).url,'https://test.invalid').searchParams.get('pattern')==='dir\r\nsub:*'&&dbContext.redis.keys.length===1&&dbContext.redis.keys[0].key==='dir\r\nsub:item','clicking 搜索键 after CRLF folder scan lost CRLF in pattern');
  change('dbRedisPattern','dirsub:*');scanBtn().click();await sleep(0);
  assert(dbContext.redis.keys.length===1&&dbContext.redis.keys[0].key==='dirsub:item','editing #dbRedisPattern did not clear locked rawPattern');
  change('dbRedisPattern','*');scanBtn().click();await sleep(0);el('dbRedisNext').click();await sleep(0);
  const crlfAddId=dbContext.redis.treeFolders.indexOf(crlfFolder);
  el('dbRedisKeys').querySelector('.redis-tree-add[data-redis-folder="'+crlfAddId+'"]').click();await sleep(0);
  assert(el('dbRedisLockedPrefix')&&el('dbRedisEditKey').value===''&&dbContext.redisEditor.keyPrefix==='dir\r\nsub:','CRLF folder + 新建 did not show locked prefix input');
  change('dbRedisEditKey','child');change('dbRedisEditValue','crlf-child-val');el('dbRedisSaveBtn').click();await redisIdle();
  assert(dbTest.writes.at(-1).body.key==='dir\r\nsub:child'&&dbTest.redis.get('dir\r\nsub:child').value==='crlf-child-val','saving new key under locked CRLF prefix lost exact binary key');
  el('dbRedisKeys').querySelector('.redis-tree-add[data-redis-folder="'+dbContext.redis.treeFolders.indexOf(crlfFolder)+'"]').click();await sleep(0);
  change('dbRedisEditKey','plain-key');el('dbRedisClearPrefixBtn').click();await sleep(0);
  assert(!el('dbRedisLockedPrefix')&&dbContext.redisEditor.keyPrefix===''&&dbContext.redisEditor.key==='plain-key','dbClearRedisKeyPrefix did not unlock prefix while keeping suffix');
  dbTest.scanPages={'0':{keys:[{key:'Authorization:login:token:jwt-a'},{key:'dup:shared'}],cursor:'11'},'11':{keys:[{key:'dup:shared'},{key:longJwtKey},{key:'append:page2'}],cursor:'0'}};
  change('dbRedisPattern','*');dbContext.redis.expanded.add('Authorization');scanBtn().click();await sleep(0);
  assert(!el('dbRedisAppend').disabled&&dbContext.redis.keys.length===2&&folderBtn('Authorization').parentElement.querySelector('.redis-tree-meta').textContent==='1','append scan button not enabled on non-terminal non-empty page');
  const scansBeforeDoubleAppend=dbTest.calls.filter(call=>call.url.includes('op=scan')).length;
  await Promise.all([dbAppendScanRedis(),dbAppendScanRedis()]);await sleep(0);
  assert(dbTest.calls.filter(call=>call.url.includes('op=scan')).length===scansBeforeDoubleAppend+1,'concurrent dbAppendScanRedis dispatched duplicate cursor scan');
  assert(el('dbRedisAppend').disabled&&dbContext.redis.appended&&dbContext.redis.keys.length===4&&folderBtn('Authorization').getAttribute('aria-expanded')==='true'&&folderBtn('Authorization').parentElement.querySelector('.redis-tree-meta').textContent==='2'&&folderBtn('append'),'append scan did not deduplicate/merge keys into existing expanded tree');
  folderBtn('append').click();await sleep(0);
  el('dbRedisKeys').querySelector('[data-db-key-index="'+dbContext.redis.keys.findIndex(item=>item.key==='append:page2')+'"]').click();await sleep(0);
  change('dbRedisEditValue','page2-edited');el('dbRedisSaveBtn').click();await redisIdle();
  assert(dbContext.redis.keys.length===4&&dbTest.redis.get('append:page2').value==='page2-edited'&&folderBtn('Authorization').parentElement.querySelector('.redis-tree-meta').textContent==='2','saving appended-page key wiped merged tree');
  change('dbRedisTTLMode','seconds','change');change('dbRedisTTLValue','180');el('dbRedisExpireBtn').click();await redisIdle();
  assert(dbContext.redis.keys.length===4&&dbTest.redis.get('append:page2').ttl===180,'expiring appended-page key wiped merged tree');
  el('dbRedisDeleteBtn').click();await redisIdle();
  assert(!dbTest.redis.has('append:page2')&&dbContext.redis.keys.length===3&&!folderBtn('append')&&folderBtn('Authorization').parentElement.querySelector('.redis-tree-meta').textContent==='2','deleting appended-page key did not remove node or wiped merged tree');
  dbTest.scanPages={'0':{keys:Array.from({length:4999},(_,i)=>({key:'cap:'+i})),cursor:'22'},'22':{keys:[{key:'cap:4999'},{key:'cap:5000'},{key:'cap:5001'}],cursor:'33'},'33':{keys:[],cursor:'0'}};
  scanBtn().click();await sleep(0);el('dbRedisAppend').click();await sleep(0);
  assert(dbContext.redis.keys.length===5000&&dbContext.redis.appendCapped&&el('dbRedisAppend').disabled&&dbContext.redis.next==='22'&&el('dbRedisMessage').textContent.includes('本批剩余键未并入'),'5000-key partial batch truncation lost batch cursor or failed to disable append');
  el('dbRedisNext').click();await sleep(0);
  assert(!dbContext.redis.appended&&dbContext.redis.keys.length===3&&dbContext.redis.keys[2].key==='cap:5001','continuing scan after partial cap lost unmerged keys');
  dbTest.scanPages=null;scanBtn().click();await sleep(0);el('dbRedisNext').click();await sleep(0);
  assert(dbContext.redis.keyTypes.get('Authorization:login')==='hash','cached keyType missing before external delete check');
  dbTest.redis.delete('Authorization:login');await clickRedisRead('Authorization:login');
  const missingLeafBtn=el('dbRedisKeys').querySelector('[data-db-key-index="'+dbContext.redis.keys.findIndex(item=>item.key==='Authorization:login')+'"]');
  assert(!dbContext.redis.keyTypes.has('Authorization:login')&&missingLeafBtn&&!missingLeafBtn.querySelector('.redis-tree-type'),'non-existent GET retained stale cached keyType on tree row');
  dbTest.redis.set('Authorization:login',{key_type:'hash',entries:[{field:'uid',value:'1001'}],ttl:-1});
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
  dbTest.confirm=false;before=dbTest.writes.length;el('dbRedisDeleteBtn').click();await sleep(0);assert(dbTest.writes.length===before,'cancelled Redis delete dispatched');dbTest.confirm=true;el('dbRedisDeleteBtn').click();await redisIdle();assert(!dbTest.redis.has(' spaced ')&&!dbContext.redis.keyTypes.has(' spaced '),'single-key delete failed or retained cached keyType');
  await clickRedisRead('binary');assert(el('dbRedisEditor').textContent.includes('Base64')&&el('dbRedisEditor').textContent.includes('AP8=')&&el('dbRedisSaveBtn').disabled,'binary key not shown read-only');
  await clickRedisRead('large');assert(el('dbRedisSaveBtn').disabled&&el('dbRedisDeleteBtn').disabled&&el('dbRedisExpireBtn').disabled,'truncated Redis key is writable');
  el('dbConsoleTab').click();change('dbQ','GET example:key');prompts=dbTest.prompts.length;el('dbQueryRun').click();await sleep(0);assert(dbTest.prompts.length===prompts,'read-only Redis GET prompted');
  change('dbQ','SET example:key value');el('dbQueryRun').click();await sleep(0);assert(dbTest.prompts.length===prompts+1,'Redis SET did not confirm');
  // Redis & MongoDB command history recording, single-entry removal, and clear history
  assert(el('dbQueryHistory')&&el('dbQueryHistory').querySelector('summary').textContent.includes('最近执行的命令')&&readCommandHistory('redis-cmd',sqlHistoryScope(dbContext)).length===2,'Redis command history was not recorded');
  el('dbQueryHistoryList').querySelector('.command-history-del').click();
  assert(readCommandHistory('redis-cmd',sqlHistoryScope(dbContext)).length===1,'deleting single Redis command history entry failed');
  assert(el('dbClearHistoryBtn')&&!el('dbClearHistoryBtn').hidden,'#dbClearHistoryBtn missing or hidden when history exists');
  el('dbClearHistoryBtn').click();
  assert(readCommandHistory('redis-cmd',sqlHistoryScope(dbContext)).length===0&&!el('dbClearHistoryBtn')&&el('dbQueryHistoryList').textContent.includes('暂无记录'),'clearing Redis command history failed');
  openDBConsole('mongo-main','mongodb');
  assert(readCommandHistory('mongo-cmd',sqlHistoryScope(dbContext)).length>=1&&el('dbQueryHistoryList').textContent.includes('ping'),'MongoDB command history was not retained');
  el('dbClearHistoryBtn').click();assert(readCommandHistory('mongo-cmd',sqlHistoryScope(dbContext)).length===0,'clearing MongoDB command history failed');

  // Developers may create and edit connections and run SQL, but cannot delete connections or use Redis commands.
  stage('developer');
  myRole='developer';await open('n1',sqlName);
  assert(el('dbConsoleTab')&&el('dbQ'),'developer SQL controls missing');
  assert(!el('dbAddConnectionBtn').hidden,'developer add-connection button missing');
  assert(document.querySelector('[data-db-action="edit"]')&&!document.querySelector('[data-db-action="remove"]'),'developer connection actions are wrong');
  // Developer cannot add or edit SQLite connections, but CAN query/test admin-configured SQLite connections.
  assert(document.querySelector('[data-db-action="open"][data-db-name="local-sqlite"]')&&document.querySelector('[data-db-action="ping"][data-db-name="local-sqlite"]')&&!document.querySelector('[data-db-action="edit"][data-db-name="local-sqlite"]'),'developer SQLite row should allow open/ping and hide edit');
  editDB('local-sqlite');assert(!dbEditor,'developer editDB allowed opening SQLite connection editor');
  el('dbAddConnectionBtn').click();
  assert(![...el('db_type').options].some(o=>o.value==='sqlite')&&el('dbConnectionForm').textContent.includes('SQLite 本地文件连接仅限管理员配置')&&!el('dbConnectionForm').textContent.includes('需升级目标 Agent'),'developer add-connection form offered sqlite or showed misleading upgrade hint');
  change('db_name','developer-db');change('db_type','mysql','change');change('db_host','127.0.0.1');change('db_port','3306');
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
  await open('n1','local-sqlite');assert(el('dbDataTable')&&el('dbConsoleTab')&&el('dbQ'),'developer could not browse/query admin-configured SQLite connection');
  await open('n1','cache');assert(!el('dbConsoleTab')&&!el('dbQ'),'developer can use Redis command console');

  // Viewer reads only dedicated GET data and never raw query/ping/write POSTs.
  stage('viewer');
  myRole='viewer';const beforeViewer=dbTest.calls.length;await open('n1',sqlName);
  assert(el('dbConnectionRows').textContent.includes('连通')&&[...document.querySelectorAll('[data-db-action="ping"]')].length>0,'database viewer cannot query connection status');
  assert(el('dbDataTable')&&!el('dbConsoleTab')&&!el('dbQ')&&!el('dbDataTable').querySelector('button'),'viewer has raw/write controls');
  await runDBQuery();await pingDB(sqlName);await dbDeleteSQLRow(0);dbOpenRowEditor(-1);
  assert(dbTest.calls.slice(beforeViewer).every(call=>call.method==='GET'),'viewer dispatched forbidden POST');
  await open('n1','cache');await clickRedisRead('empty value');assert(!el('dbRedisSaveBtn'),'viewer Redis mutation controls visible');
  el('dbRedisNext').click();await sleep(0);el('dbRedisExpandAll').click();await sleep(0);
  assert(!el('dbRedisKeys').querySelector('.redis-tree-add')&&!el('dbRedisKeys').textContent.includes('+ 新建'),'viewer sees folder + 新建 button');
  dbNewRedisKey('Authorization:');assert(dbTest.calls.slice(beforeViewer).every(call=>call.method==='GET')&&!dbContext.redisEditor.isNew,'viewer dbNewRedisKey bypassed read-only guard');
  const beforeViewerWrite=dbTest.writes.length;await dbSaveRedis();assert(dbTest.writes.length===beforeViewerWrite,'viewer handler bypass wrote Redis');
  assert(!window.dbInjected&&!document.querySelector('#dbWrap img'),'database names caused HTML execution');
  parent.resizeDBFrame(390);await sleep(80);window.dispatchEvent(new Event('resize'));
  const drawer=el('dbDrawer').getBoundingClientRect();assert(innerWidth===390&&drawer.left>=-1&&drawer.right<=391&&el('dbBody').scrollWidth<=el('dbBody').clientWidth+1&&el('dbRedisKeys').scrollWidth<=el('dbRedisKeys').clientWidth+1,'database manager overflows 390px drawer');
  myRole='admin';await open('n1','mariadb-main');el('dbAddFilterBtn').click();el('dbCountRowsBtn').click();await sleep(40);
  assert(el('dbBody').scrollWidth<=el('dbBody').clientWidth+1,'SQL DBDataV2 multi-filter/count view overflows 390px drawer');
  el('dbConsoleTab').click();await sleep(40);
  assert(el('dbBody').scrollWidth<=el('dbBody').clientWidth+1,'SQL console view overflows 390px drawer');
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
    console.log('PASS: 10 DB types (Redis/MySQL/MariaDB/PG/Oracle/MSSQL/DM8/SQLite/MongoDB/Caché), SQLite path validation & proxy exclusion, Caché probe-only, DBDataV2 multi-filters/count/table-filter/send-to-console, drawer conn-switcher/execute-selection/Tab-indent/favorites/all-type-history/result-close-clear, Redis tree, role boundaries, and 390px layout.');
  } finally { fs.rmSync(temp, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 }); }
})().catch(error => { console.error(error); process.exitCode = 1; });
