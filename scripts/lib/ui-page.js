// Console page for browser tests: index.html with its application scripts
// inlined in order. Each file stays a separate classic <script>, matching how
// the browser loads them from /assets/app/.
const fs = require('fs');
const path = require('path');

const web = path.join(__dirname, '../../internal/server/web');

function indexHtml() {
  const html = fs.readFileSync(path.join(web, 'index.html'), 'utf8');
  return html.replace(/<script src="assets\/app\/([a-z][a-z-]*\.js)"><\/script>/g,
    (_, name) => '<script>\n' + fs.readFileSync(path.join(web, 'app', name), 'utf8') + '</script>');
}

module.exports = { indexHtml };
