// node scripts/test-console-bridge-browser.js
// A real Chromium navigation checks the CSP boundary between JarPilot and its console port.
const assert = require('assert');
const fs = require('fs');
const http = require('http');
const os = require('os');
const path = require('path');
const { spawn } = require('child_process');

const browser = process.env.BROWSER_BIN || ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/usr/bin/google-chrome', '/usr/bin/chromium'].find(fs.existsSync);
if (!browser) throw new Error('Set BROWSER_BIN to Chrome or Chromium');
const ticket = 'browser-test-ticket';
const seen = [];
let finish;
const completed = new Promise(resolve => { finish = resolve; });
const portal = http.createServer((request, response) => {
  seen.push([request.method, request.url, !!request.headers.cookie]);
  if (request.url === '/_jarpilot/console-login' && request.method === 'GET') {
    response.writeHead(200, {'Content-Type':'text/html', 'Content-Security-Policy':"default-src 'none'; script-src 'unsafe-inline'; form-action 'self'"});
    response.end('<form method="post" action="/_jarpilot/console-login"><input type="hidden" name="ticket"></form><script>const t=location.hash.slice(1);history.replaceState(null,"",location.pathname);document.forms[0].elements.ticket.value=t;document.forms[0].submit()</script>');
  } else if (request.url === '/_jarpilot/console-login' && request.method === 'POST') {
    let body = '';
    request.on('data', chunk => { body += chunk; });
    request.on('end', () => {
      assert.strictEqual(new URLSearchParams(body).get('ticket'), ticket);
      response.writeHead(303, {'Location':'/done','Set-Cookie':'jarpilot_console_test=ok; Path=/; HttpOnly; SameSite=Lax'});
      response.end();
    });
  } else if (request.url === '/done') {
    response.end('done');
    finish();
  } else { response.writeHead(404); response.end(); }
});
const app = http.createServer((_request, response) => {
  response.writeHead(200, {'Content-Type':'text/html', 'Content-Security-Policy':"default-src 'self'; script-src 'unsafe-inline'; form-action 'self'"});
  response.end(`<button id="open">Open</button><script>document.getElementById('open').onclick=async()=>{
    const opened=window.open('about:blank','_blank');
    await new Promise(resolve=>setTimeout(resolve,50));
    opened.opener=null;
    opened.location.replace('http://127.0.0.1:${portal.address().port}/_jarpilot/console-login#${ticket}');
  };document.getElementById('open').click()</script>`);
});

(async () => {
  await new Promise(resolve => portal.listen(0, '127.0.0.1', resolve));
  await new Promise(resolve => app.listen(0, '127.0.0.1', resolve));
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'jarpilot-console-bridge-'));
  const child = spawn(browser, ['--headless=new','--disable-gpu','--disable-popup-blocking','--no-first-run','--disable-background-networking','--user-data-dir='+temp,'http://127.0.0.1:'+app.address().port+'/'], {stdio:'ignore',detached:process.platform !== 'win32'});
  try {
    await Promise.race([completed, new Promise((_, reject) => setTimeout(() => reject(new Error('console bridge did not complete: '+JSON.stringify(seen))), 10000))]);
    assert(seen.some(([method, url]) => method === 'GET' && url === '/_jarpilot/console-login'));
    assert(seen.some(([method, url]) => method === 'POST' && url === '/_jarpilot/console-login'));
    assert(seen.some(([method, url, cookie]) => method === 'GET' && url === '/done' && cookie));
    console.log('PASS: console bridge navigates across ports under form-action self CSP');
  } finally {
    await new Promise(resolve => {
      if (child.exitCode !== null) { resolve(); return; }
      const timer = setTimeout(resolve, 2000);
      child.once('close', () => { clearTimeout(timer); resolve(); });
      try { process.platform === 'win32' ? child.kill() : process.kill(-child.pid, 'SIGTERM'); } catch (_) { clearTimeout(timer); resolve(); }
    });
    app.close(); portal.close(); fs.rmSync(temp, {recursive:true,force:true,maxRetries:50,retryDelay:100});
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
