// node scripts/test-base-path-ui.js: verify browser API calls retain /jarpilot.
const fs = require('fs'), os = require('os'), path = require('path'), http = require('http');
const { execFile } = require('child_process');
const chrome = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!chrome) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const root = path.join(__dirname, '..');
const index = fs.readFileSync(path.join(root, 'internal/server/web/index.html'), 'utf8');
const login = fs.readFileSync(path.join(root, 'internal/server/web/login.html'), 'utf8');
const response = JSON.stringify({ role: 'admin', username: 'admin', csrf: 'test' });
const setup = `<script>
window.pathCalls=[];
window.fetch=async url=>{pathCalls.push(url);const data=url.endsWith('/api/me')?${response}:url.endsWith('/api/nodes')?[]:{groups:[],endpoints:[],version:'test',sysinfo:{},upgrade:{supported:false}};
return {ok:true,status:200,text:async()=>JSON.stringify(data)};};
window.JarPilotCrypto={request:(method,url,options)=>fetch(options.base+url)};
</script>`;
const mainPage = index.replace('<script>', setup + '<script>').replace('</body>', `<script>setTimeout(()=>{document.documentElement.dataset.basePathTest=appBasePath==='/jarpilot'&&pathCalls.includes('/jarpilot/api/me')?'PASS':'FAIL';},300)</script></body>`);
const loginPage = login.replace('<script>', `<script>window.pathCalls=[];window.fetch=async url=>{pathCalls.push(url);return {ok:false,status:400,json:async()=>({error:'test'})};};window.JarPilotCrypto={request:(method,url,options)=>fetch(options.base+url)};</script><script>`)
  .replace('</body>', `<script>document.getElementById('username').value='test';document.getElementById('password').value='test';document.getElementById('loginForm').dispatchEvent(new Event('submit',{cancelable:true}));setTimeout(()=>{document.documentElement.dataset.basePathTest=pathCalls.includes('/jarpilot/api/login')?'PASS':'FAIL';},300)</script></body>`);
const server = http.createServer((req, res) => { res.setHeader('Content-Type', 'text/html; charset=utf-8');res.end(req.url.startsWith('/jarpilot/login') ? loginPage : mainPage); });
server.listen(0, '127.0.0.1', async () => {
  try {
    const port = server.address().port;
    for (const route of ['/jarpilot/', '/jarpilot/login']) {
      const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-base-path-'));
      try {
        const stdout = await new Promise((resolve, reject) => execFile(chrome, ['--headless=new', '--disable-gpu', '--no-first-run', '--disable-background-networking', '--disable-dev-shm-usage', '--user-data-dir=' + profile, '--virtual-time-budget=1500', '--dump-dom', `http://127.0.0.1:${port}${route}`], { timeout: 25000, maxBuffer: 10 << 20 }, (error, output, stderr) => error ? reject(new Error(`${route}: ${error.message} ${stderr}`)) : resolve(output)));
        if (!stdout.includes('data-base-path-test="PASS"')) throw new Error(`${route}: ${stdout.slice(-500)}`);
      } finally { fs.rmSync(profile, {recursive:true,force:true}); }
    }
    console.log('PASS: console and login API calls use /jarpilot prefix');
  } catch (error) { console.error(error.message); process.exitCode = 1; }
  finally { server.close(); }
});
