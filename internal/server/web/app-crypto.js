// JarPilot application-body encryption for the browser UI. This protects
// against passive observation on plain HTTP; it cannot authenticate code
// delivered over plain HTTP against an active intermediary.
(function (global) {
  'use strict';
  const encoder = new TextEncoder(), decoder = new TextDecoder();
  const sessionKey = 'jp_secure_session';
  const keyRequests = new Map();
  const chunkSize = 256 * 1024;
  const random = size => global.nacl.randomBytes(size);
  const concatenate = (a, b) => { const out = new Uint8Array(a.length + b.length); out.set(a); out.set(b, a.length); return out; };
  const b64url = data => btoa(String.fromCharCode(...data)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const unb64url = value => Uint8Array.from(atob(value.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - value.length % 4) % 4)), ch => ch.charCodeAt(0));
  const nonceFor = (prefix, sequence) => {
    const nonce = new Uint8Array(24);
    nonce.set(prefix);
    const view = new DataView(nonce.buffer);
    view.setUint32(16, sequence >>> 0, true);
    view.setUint32(20, Math.floor(sequence / 4294967296), true);
    return nonce;
  };
  const frame = (plain, prefix, sequence, key) => {
    const ciphertext = global.nacl.secretbox(plain, nonceFor(prefix, sequence), key);
    const result = new Uint8Array(4 + ciphertext.length);
    new DataView(result.buffer).setUint32(0, ciphertext.length);
    result.set(ciphertext, 4);
    return result;
  };
  async function encryptedBlob(source, prefix, key, onProgress) {
    const reader = source.getReader();
    let sequence = 0, uploaded = 0;
    const frames = [];
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      const data = value instanceof Uint8Array ? value : new Uint8Array(value);
      for (let offset = 0; offset < data.length; offset += chunkSize) frames.push(frame(data.subarray(offset, offset + chunkSize), prefix, sequence++, key));
      uploaded += data.length;
      if (onProgress) onProgress(uploaded);
    }
    frames.push(frame(new Uint8Array(0), prefix, sequence, key));
    return new Blob(frames);
  }
  async function decryptedParts(stream, prefix, key, onProgress) {
    if (!stream) throw new Error('服务器未返回加密数据');
    const reader = stream.getReader();
    let pending = new Uint8Array(0), sequence = 0, finished = false;
    const parts = [];
    let downloaded = 0;
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      pending = concatenate(pending, value);
      while (pending.length >= 4) {
        const size = new DataView(pending.buffer, pending.byteOffset).getUint32(0);
        if (size < 16 || size > chunkSize + 16) throw new Error('加密响应分块长度无效');
        if (pending.length < 4 + size) break;
        const plain = global.nacl.secretbox.open(pending.subarray(4, 4 + size), nonceFor(prefix, sequence++, key), key);
        if (!plain) throw new Error('加密响应认证失败');
        pending = pending.slice(4 + size);
        if (!plain.length) { finished = true; if (pending.length) throw new Error('加密响应含多余数据'); break; }
        parts.push(plain);
        downloaded += plain.length;
        if (onProgress) onProgress(downloaded);
      }
      if (finished) break;
    }
    if (!finished) throw new Error('加密响应提前结束');
    return parts;
  }
  async function serverKey(base) {
    if (!keyRequests.has(base)) keyRequests.set(base, fetch(base + '/api/crypto/key', { credentials:'omit', cache:'no-store' }).then(async response => {
      if (!response.ok) throw new Error('读取控制端加密公钥失败');
      const result = await response.json();
      const publicKey = unb64url(result.public_key);
      if (publicKey.length !== 32) throw new Error('控制端加密公钥无效');
      return publicKey;
    }).catch(error => { keyRequests.delete(base); throw error; }));
    return keyRequests.get(base);
  }
  // A reply without the encryption header either is one of the Server's plain
  // JSON errors, or came from a port forwarder or proxy in between that
  // answered by itself (an HTML page). The second names the cause and the fix.
  async function plainReplyError(response) {
    const status = response.status;
    let message = '';
    try { const data = JSON.parse(await response.text()); if (data && typeof data.error === 'string') message = data.error; } catch (_) {}
    const fromProxy = !message && (status < 200 || status >= 300);
    if (!message) message = !fromProxy ? '控制端未返回加密响应，请检查控制端版本或加密配置'
      : status === 413 ? '请求被转发工具或代理拒绝：单个请求太大（HTTP 413）。请调大它允许的请求大小（如 nginx 的 client_max_body_size 4m）'
      : status === 504 ? '转发工具或代理等待控制端响应超时（HTTP 504）。请调大它等待响应的时间（如 nginx 的 proxy_read_timeout 600s）'
      : status === 502 || status === 503 ? `转发工具或代理连不上控制端（HTTP ${status}）。请检查控制端是否在运行、转发的目标地址和端口是否正确`
      : `请求没有到达控制端：转发工具或代理返回 HTTP ${status}`;
    const error = new Error(message);
    error.status = status;
    error.fromProxy = fromProxy;
    return error;
  }
  function getSession() { try { return sessionStorage.getItem(sessionKey) || ''; } catch (_) { return ''; } }
  function setSession(value) { try { if (value) sessionStorage.setItem(sessionKey, value); else sessionStorage.removeItem(sessionKey); } catch (_) {} }
  async function request(method, path, options = {}) {
    if (!global.nacl) throw new Error('页面加密模块未加载，请刷新页面');
    const base = options.base || '';
    const url = new URL(base + path, location.href);
    const requestURI = url.pathname.slice(base.length) + url.search;
    const pair = global.nacl.box.keyPair();
    const shared = global.nacl.box.before(await serverKey(base), pair.secretKey);
    const key = global.nacl.hash(concatenate(shared, encoder.encode('jarpilot-api-body-v1\0' + method + '\0' + requestURI))).slice(0, 32);
    const prefix = random(16);
    const headers = new Headers(options.headers || {});
    headers.set('X-JarPilot-Encrypted', 'v1');
    headers.set('X-JarPilot-Client-Key', b64url(pair.publicKey));
    headers.set('X-JarPilot-Request-Nonce', b64url(prefix));
    const session = getSession();
    if (session) {
      const nonce = random(24);
      headers.set('X-JarPilot-Session', b64url(concatenate(nonce, global.nacl.secretbox(encoder.encode(session), nonce, key))));
    }
    let source;
    const multipart = options.body instanceof FormData;
    if (options.body instanceof FormData) {
      const form = new Request('http://jarpilot.invalid/upload', { method:'POST', body:options.body });
      headers.set('Content-Type', form.headers.get('Content-Type'));
      source = form.body;
    } else if (options.body !== undefined) {
      const bytes = typeof options.body === 'string' ? encoder.encode(options.body) : options.body;
      source = new ReadableStream({start(controller) { controller.enqueue(bytes); controller.close(); }});
    } else source = new ReadableStream({start(controller) { controller.close(); }});
    const fetchOptions = {method, headers, credentials:'omit', cache:'no-store', signal:options.signal};
    if (method !== 'GET' && method !== 'HEAD') {
      if (multipart) fetchOptions.body = await encryptedBlob(source, prefix, key, options.onUploadProgress);
      else {
        const bytes = options.body === undefined ? new Uint8Array(0) : typeof options.body === 'string' ? encoder.encode(options.body) : options.body;
        const frames = [];
        let sequence = 0;
        for (let offset = 0; offset < bytes.length; offset += chunkSize) frames.push(frame(bytes.subarray(offset, offset + chunkSize), prefix, sequence++, key));
        frames.push(frame(new Uint8Array(0), prefix, sequence, key));
        fetchOptions.body = new Blob(frames);
      }
    }
    const response = await fetch(url, fetchOptions);
    if (response.headers.get('X-JarPilot-Encrypted') !== 'v1') throw await plainReplyError(response);
    const responseNonce = unb64url(response.headers.get('X-JarPilot-Response-Nonce') || '');
    if (responseNonce.length !== 16) throw new Error('加密响应缺少随机数');
    const plainLength = Number(response.headers.get('X-JarPilot-Download-Length')) || 0;
    const parts = await decryptedParts(response.body, responseNonce, key,
      options.onDownloadProgress ? bytes => options.onDownloadProgress(bytes, plainLength) : null);
    if (plainLength > 0 && parts.reduce((sum, part) => sum + part.length, 0) !== plainLength) throw new Error('下载内容不完整，请重试');
    const sessionUpdate = response.headers.get('X-JarPilot-Session-Update');
    if (sessionUpdate) {
      const data = unb64url(sessionUpdate), nonce = data.slice(0, 24);
      const plain = global.nacl.secretbox.open(data.slice(24), nonce, key);
      if (!plain) throw new Error('会话更新认证失败');
      const update = JSON.parse(decoder.decode(plain));
      setSession(update.clear ? '' : update.value);
    }
    const blob = new Blob(parts);
    return {ok:response.ok,status:response.status,headers:response.headers,text:async()=>await blob.text(),json:async()=>JSON.parse(await blob.text()),blob:async()=>blob,arrayBuffer:async()=>await blob.arrayBuffer()};
  }
  global.JarPilotCrypto = { request, clearSession:() => setSession('') };
})(window);
