// node scripts/test-existing-jar-defaults.js
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const html = fs.readFileSync(path.join(__dirname, '../internal/server/web/index.html'), 'utf8');
const source = html.match(/function existingJarDefaults\([\s\S]*?\n}\n(?=\nasync function inspectExistingService)/);
if (!source) throw new Error('existingJarDefaults was not found');
const context = vm.createContext({});
vm.runInContext(source[0], context);
const defaults = (jar, os, pid = 42) => JSON.parse(JSON.stringify(vm.runInContext(`existingJarDefaults(${JSON.stringify(jar)}, {os:${JSON.stringify(os)}}, ${pid})`, context)));

assert.deepStrictEqual(defaults('/opt/apps/order-api.jar', 'linux'), { name: 'order-api', workdir: '/opt/apps' });
assert.deepStrictEqual(defaults('/apps/existing service.JAR', 'linux'), { name: 'existing-service', workdir: '/apps' });
assert.deepStrictEqual(defaults('/only.jar', 'linux'), { name: 'only', workdir: '/' });
assert.deepStrictEqual(defaults('D:\\Project\\sso\\yx-sso.jar', 'windows'), { name: 'yx-sso', workdir: 'D:\\Project\\sso' });
assert.deepStrictEqual(defaults('C:\\app.jar', 'windows'), { name: 'app', workdir: 'C:\\' });
assert.deepStrictEqual(defaults('\\\\server\\share\\app.jar', 'windows'), { name: 'app', workdir: '\\\\server\\share' });
assert.deepStrictEqual(defaults('/apps/服务.jar', 'linux'), { name: 'java-42', workdir: '/apps' });
console.log('PASS: JAR-derived service names and directories on Linux and Windows');
