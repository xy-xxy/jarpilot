// node scripts/test-forwarder-reply.js
// A reply without the encryption header is told apart: the Server's own plain
// JSON error keeps its message; a port forwarder's or proxy's page names the
// HTTP status, the cause and the setting to change.
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

const mockNacl = {
  randomBytes: size => new Uint8Array(size).fill(1),
  hash: () => new Uint8Array(64),
  box: Object.assign(() => {}, { keyPair: () => ({ publicKey: new Uint8Array(32), secretKey: new Uint8Array(32) }), before: () => new Uint8Array(32) }),
  secretbox: Object.assign(plain => { const out = new Uint8Array(16 + plain.length); out.set(plain, 16); return out; }, { open: c => c.slice(16) }),
};
let reply;
const window = { nacl: mockNacl };
const context = {
  window, TextEncoder, TextDecoder, Blob, FormData, Headers, Request, ReadableStream, URL, DataView, Uint8Array,
  location: { href: 'http://203.0.113.7:9040/' },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  btoa: value => Buffer.from(value, 'binary').toString('base64'),
  atob: value => Buffer.from(value, 'base64').toString('binary'),
  fetch: async url => String(url).endsWith('/api/crypto/key')
    ? new Response(JSON.stringify({ public_key: Buffer.alloc(32).toString('base64url') }), { headers: { 'Content-Type': 'application/json' } })
    : reply(),
};
vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../internal/server/web/app-crypto.js'), 'utf8'), context);
const page = (status, title) => () => new Response(`<html><head><title>${title}</title></head><body><center><h1>${title}</h1></center><hr><center>nginx</center></body></html>`, { status, headers: { 'Content-Type': 'text/html' } });
const failure = async () => {
  try { await window.JarPilotCrypto.request('POST', '/api/nodes/n/machine-files/upload?upload_stage=chunk', { body: new Uint8Array(8) }); }
  catch (error) { return error; }
  throw new Error('request did not fail');
};

(async () => {
  reply = page(413, '413 Request Entity Too Large');
  let error = await failure();
  assert.strictEqual(error.status, 413);
  assert.strictEqual(error.fromProxy, true);
  assert.match(error.message, /转发工具或代理.*HTTP 413.*client_max_body_size/);

  reply = page(504, '504 Gateway Time-out');
  error = await failure();
  assert.strictEqual(error.status, 504);
  assert.strictEqual(error.fromProxy, true);
  assert.match(error.message, /HTTP 504.*proxy_read_timeout/);

  reply = page(502, '502 Bad Gateway');
  error = await failure();
  assert.strictEqual(error.fromProxy, true);
  assert.match(error.message, /连不上控制端（HTTP 502）/);

  reply = page(403, '403 Forbidden');
  error = await failure();
  assert.strictEqual(error.fromProxy, true);
  assert.match(error.message, /没有到达控制端.*HTTP 403/);

  // The Server's errors written before decryption are plain JSON.
  reply = () => new Response(JSON.stringify({ error: '重复的加密请求已拒绝' }), { status: 409, headers: { 'Content-Type': 'application/json' } });
  error = await failure();
  assert.strictEqual(error.message, '重复的加密请求已拒绝');
  assert.strictEqual(error.status, 409);
  assert.strictEqual(error.fromProxy, false);

  reply = () => new Response('{}', { status: 200 });
  error = await failure();
  assert.match(error.message, /控制端未返回加密响应/);
  assert.strictEqual(error.fromProxy, false);
  console.log('PASS: forwarder and proxy replies name the HTTP status and the setting to change; Server plain errors keep their message');
})().catch(error => { console.error(error); process.exitCode = 1; });
