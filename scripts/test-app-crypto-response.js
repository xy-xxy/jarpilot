// node scripts/test-app-crypto-response.js
// Verify the encrypted fetch wrapper exposes the Response readers used by login.
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

const text = JSON.stringify({ role: 'admin' });
const enc = new TextEncoder();
const seal = plain => { const result = new Uint8Array(16 + plain.length); result.set(plain, 16); return result; };
seal.open = ciphertext => ciphertext.slice(16);
const frame = plain => {
  const ciphertext = seal(plain);
  const result = new Uint8Array(4 + ciphertext.length);
  new DataView(result.buffer).setUint32(0, ciphertext.length);
  result.set(ciphertext, 4);
  return result;
};
const body = new Blob([frame(enc.encode(text)), frame(new Uint8Array())]);
const mockNacl = {
  randomBytes: size => new Uint8Array(size).fill(1),
  hash: () => new Uint8Array(64),
  box: Object.assign(() => {}, { keyPair: () => ({publicKey:new Uint8Array(32),secretKey:new Uint8Array(32)}), before: () => new Uint8Array(32) }),
  secretbox: seal
};
const storage = new Map();
const window = { nacl:mockNacl };
const context = {
  window, TextEncoder, TextDecoder, Blob, FormData, Headers, Request, ReadableStream, URL, DataView, Uint8Array,
  location:{href:'http://localhost/login'},
  sessionStorage:{getItem:key => storage.get(key) || null,setItem:(key,value)=>storage.set(key,value),removeItem:key=>storage.delete(key)},
  btoa:value=>Buffer.from(value,'binary').toString('base64'),
  atob:value=>Buffer.from(value,'base64').toString('binary'),
  fetch:async url => String(url).endsWith('/api/crypto/key')
    ? new Response(JSON.stringify({public_key:Buffer.alloc(32).toString('base64url')}),{headers:{'Content-Type':'application/json'}})
    : new Response(body,{headers:{'X-JarPilot-Encrypted':'v1','X-JarPilot-Response-Nonce':Buffer.alloc(16).toString('base64url')}})
};
vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../internal/server/web/app-crypto.js'),'utf8'), context);
(async () => {
  const response = await window.JarPilotCrypto.request('POST','/api/login',{body:'{}'});
  assert.strictEqual((await response.json()).role, 'admin');
  assert.strictEqual(await response.text(), text);
  assert.strictEqual(await (await response.blob()).text(), text);
  assert.strictEqual(new TextDecoder().decode(await response.arrayBuffer()), text);
  console.log('PASS: encrypted response supports json, text, blob and arrayBuffer');
})().catch(error => { console.error(error); process.exitCode = 1; });
