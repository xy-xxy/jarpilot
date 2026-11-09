// Run: node scripts/test-system-time-format.js
const fs = require('fs');
const path = require('path');
const vm = require('vm');
const assert = require('assert');
const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const source = html.match(/function formatSystemLocalTime\([\s\S]*?\n}\n/);
assert(source, 'machine-time formatter missing');
const context = {};
vm.createContext(context);
vm.runInContext(source[0], context);
assert.strictEqual(context.formatSystemLocalTime('2026-11-07T10:02:08+08:00'), '2026/11/7 10:02:08');
assert.strictEqual(context.formatSystemLocalTime('2026-01-09T01:02:03.123Z'), '2026/1/9 01:02:03');
assert.strictEqual(context.formatSystemLocalTime('unavailable'), 'unavailable');
console.log('PASS: Agent local time matches console format without browser timezone conversion');
