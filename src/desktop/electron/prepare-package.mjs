import fs from 'node:fs';
import path from 'node:path';

const serverUrl = process.env.NELVI_SERVER_URL || '';
const version = process.env.NELVI_VERSION || '';
if (!serverUrl || !version) throw new Error('NELVI_SERVER_URL and NELVI_VERSION are required');
const parsed = new URL(serverUrl);
if (!['http:', 'https:'].includes(parsed.protocol) || parsed.pathname !== '/' || parsed.search || parsed.hash || parsed.username || parsed.password) {
  throw new Error('NELVI_SERVER_URL must be a clean http(s) origin');
}
const websocket = new URL('/ws', parsed.origin);
websocket.protocol = parsed.protocol === 'https:' ? 'wss:' : 'ws:';
const rendererMode = process.env.NELVI_RENDERER_MODE;
if (!['remote', 'bundled'].includes(rendererMode)) throw new Error('Explicit renderer mode is required');
const buildConfig = { serverUrl: parsed.origin, websocketUrl: websocket.toString(), version, rendererMode };
fs.writeFileSync('build-config.json', JSON.stringify(buildConfig, null, 2) + '\n');
const pkg = JSON.parse(fs.readFileSync('package.json', 'utf8'));
// npm package versions use SemVer; Nelvi OS release IDs have four dot segments.
const components = version.split('.');
pkg.version = components.length === 4 ? `${components.slice(0, 3).join('.')}+${components[3]}` : version;
fs.writeFileSync('package.json', JSON.stringify(pkg, null, 2) + '\n');

if (rendererMode === 'bundled') {
const index = path.join('renderer', 'index.html');
let html = fs.readFileSync(index, 'utf8');
const connect = `${parsed.origin} ${websocket.origin}`;
const csp = `<meta http-equiv="Content-Security-Policy" content="default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: ${parsed.origin}; connect-src 'self' ${connect}; font-src 'self' data:; worker-src 'self' blob:; media-src 'self' data: blob: ${parsed.origin}; object-src 'none'; base-uri 'self'; frame-ancestors 'none'">`;
html = html.replace(/<head>/i, `<head>\n    <meta name="nelvi-build-version" content="${version}">\n    ${csp}`);
fs.writeFileSync(index, html);
}
