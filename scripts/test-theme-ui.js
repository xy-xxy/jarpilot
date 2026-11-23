// node scripts/test-theme-ui.js
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');

for (const page of ['index.html', 'login.html']) {
  const html = page === 'index.html' ? require('./lib/ui-page').indexHtml() : fs.readFileSync(path.join(__dirname, '../internal/server/web', page), 'utf8');
  const scripts = [...html.matchAll(/<script>([\s\S]*?)<\/script>/g)].map(match => match[1]);
  for (const script of scripts) new vm.Script(script);
  const main = page === 'index.html' ? scripts[1].split('function toast(', 1)[0] : scripts[1].split("document.getElementById('loginForm').addEventListener", 1)[0];
  for (const initial of [null, 'light', 'dark', 'invalid']) {
    const values = new Map(initial === null ? [] : [['jp_theme', initial]]);
    const select = { value: '' }, root = { dataset: {} };
    const listeners = {};
    const media = { matches: true, addEventListener(type, callback) { listeners.media = callback; } };
    const context = {
      document: { documentElement: root, getElementById(id) { assert.strictEqual(id, 'themeSel'); return select; } },
      localStorage: { getItem(key) { return values.get(key) || null; }, setItem(key, value) { values.set(key, value); } },
      window: { matchMedia() { return media; }, addEventListener(type, callback) { listeners[type] = callback; } },
      matchMedia() { return media; },
    };
    const sandbox = vm.createContext(context);
    vm.runInContext(scripts[0], sandbox);
    assert.strictEqual(root.dataset.theme, initial === 'light' ? 'light' : 'dark', page + ' initial theme');
    vm.runInContext(main, sandbox);
    assert.strictEqual(select.value, ['light', 'dark'].includes(initial) ? initial : 'system', page + ' selected mode');
    select.value = 'light';
    vm.runInContext('themeChanged()', sandbox);
    assert.strictEqual(root.dataset.theme, 'light', page + ' light theme');
    assert.strictEqual(values.get('jp_theme'), 'light', page + ' persistence');
    media.matches = false; listeners.media();
    assert.strictEqual(root.dataset.theme, 'light', page + ' manual choice survived system change');
    select.value = 'system';
    vm.runInContext('themeChanged()', sandbox);
    media.matches = true; listeners.media();
    assert.strictEqual(root.dataset.theme, 'dark', page + ' system dark');
    media.matches = false; listeners.media();
    assert.strictEqual(root.dataset.theme, 'light', page + ' system light');
    values.set('jp_theme', 'dark'); listeners.storage({ key: 'jp_theme' });
    assert.strictEqual(root.dataset.theme, 'dark', page + ' cross-tab update');
  }
}
console.log('PASS: console and login theme choice, persistence, system changes, and cross-tab updates');
