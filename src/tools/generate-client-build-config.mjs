import fs from 'node:fs';
import path from 'node:path';

const args = process.argv.slice(2);
const readArg = (name) => {
  const index = args.indexOf(name);
  if (index >= 0) return args[index + 1] || '';
  const prefix = `${name}=`;
  const item = args.find(value => value.startsWith(prefix));
  return item ? item.slice(prefix.length) : '';
};

const raw = readArg('--server-url') || process.env.NELVI_SERVER_URL || '';
const brandingOnly = args.includes('--branding-only');
if (!brandingOnly && !raw.trim()) throw new Error('NELVI server URL is required. Pass --server-url https://nelvi.example.com');

if (!brandingOnly) {
let parsed;
try { parsed = new URL(raw.trim()); }
catch { throw new Error(`invalid Nelvi server URL: ${raw}`); }
if (!['http:', 'https:'].includes(parsed.protocol)) throw new Error('Nelvi server URL must use http:// or https://');
if (parsed.username || parsed.password) throw new Error('Nelvi server URL must not contain credentials');
if (parsed.search || parsed.hash) throw new Error('Nelvi server URL must not contain query parameters or fragments');
if (parsed.pathname && parsed.pathname !== '/') throw new Error('Nelvi server URL must be an origin without a path');
parsed.pathname = '/';
parsed.search = '';
parsed.hash = '';
const serverUrl = parsed.origin;
const websocket = new URL('/ws', serverUrl);
websocket.protocol = parsed.protocol === 'https:' ? 'wss:' : 'ws:';
const websocketUrl = websocket.toString();

const tsFile = path.resolve('frontend/src/app/nelvi-build-config.ts');
fs.writeFileSync(tsFile, `/** Generated build configuration. Do not edit. */\nexport const NELVI_BUILD_SERVER_URL = ${JSON.stringify(serverUrl)};\n`);

const jsonOutput = readArg('--json-output');
if (jsonOutput) {
  const target = path.resolve(jsonOutput);
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.writeFileSync(target, JSON.stringify({ serverUrl, websocketUrl }, null, 2) + '\n');
}
console.log(`Nelvi client build target: ${serverUrl}`);

} // end server URL generation
// Build one immutable identity from the same distribution source used by Core.
// Keep organization-specific branding dynamic after authentication.
const distribution = readArg('--distribution') || process.env.NELVI_DISTRIBUTION || 'nelvi';
if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(distribution)) throw new Error('Invalid distribution id');
const manifestPath = path.resolve('distributions', distribution, 'distribution.json');
const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
if (!manifest.branding || !manifest.defaults || !['system','light','dark'].includes(manifest.defaults.theme)) throw new Error('Invalid distribution branding/defaults');
const imageUri = relative => {
  if (!/^branding\/[A-Za-z0-9._/-]+\.png$/.test(relative) || relative.includes('..')) throw new Error('Invalid distribution asset');
  const file = path.resolve('distributions', distribution, relative);
  const bytes = fs.readFileSync(file);
  if (!bytes.subarray(0,8).equals(Buffer.from([137,80,78,71,13,10,26,10]))) throw new Error('Distribution asset must be PNG');
  if (bytes.length > 256*1024) throw new Error('Embedded distribution asset exceeds 256 KiB');
  return { uri: 'data:image/png;base64,'+bytes.toString('base64'), bytes };
};
const logo = imageUri(manifest.branding.logo), icon = imageUri(manifest.branding.icon);
const compiled = {
  id: manifest.id, version: manifest.version,
  productName: manifest.branding.productName,
  accentColor: manifest.branding.accentColor,
  logoUrl: logo.uri, iconUrl: icon.uri,
  defaultTheme: manifest.defaults.theme,
  defaultBackgroundColor: manifest.defaults.backgroundColor,
  defaultWallpaperId: manifest.defaults.wallpaper || 'silk',
  minimumLoadingMs: manifest.defaults.minimumLoadingMs ?? 1500
};
fs.writeFileSync(path.resolve('frontend/src/app/nelvi-distribution-config.ts'),
 `/** Generated from src/distributions/${distribution}/distribution.json. */\nexport const NELVI_COMPILED_DISTRIBUTION = ${JSON.stringify(compiled, null, 2)} as const;\n`);
fs.writeFileSync(path.resolve('frontend/public/distribution-icon.png'), icon.bytes);
const pwaPath = path.resolve('frontend/public/manifest.webmanifest');
const pwa = JSON.parse(fs.readFileSync(pwaPath, 'utf8'));
pwa.name = manifest.branding.productName;
pwa.short_name = manifest.branding.productName.slice(0, 24);
pwa.description = manifest.name || manifest.branding.productName;
pwa.theme_color = manifest.branding.accentColor;
pwa.background_color = manifest.defaults.backgroundColor;
const iconSize = `${icon.bytes.readUInt32BE(16)}x${icon.bytes.readUInt32BE(20)}`;
pwa.icons = [
  {src:'/distribution-icon.png',sizes:iconSize,type:'image/png',purpose:'any'},
  // Keep the existing install-size assets until a distribution provides
  // explicit high-resolution PWA artwork. The compiled shell icon is always selected.
  {src:'/icons/nelvi-192.png',sizes:'192x192',type:'image/png',purpose:'any maskable'},
  {src:'/icons/nelvi-512.png',sizes:'512x512',type:'image/png',purpose:'any maskable'}
];
fs.writeFileSync(pwaPath,JSON.stringify(pwa,null,2)+'\n');
const indexPath = path.resolve('frontend/src/index.html');
let index = fs.readFileSync(indexPath, 'utf8');
index = index.replace(/<title>[^<]*<\/title>/, `<title>${manifest.branding.productName.replace(/[&<>"']/g,'')}</title>`)
 .replace(/(<meta name="theme-color" content=")[^"]+/, `$1${manifest.branding.accentColor}`)
 .replace(/<link rel="icon"[^>]*>/, '<link rel="icon" type="image/png" href="/distribution-icon.png">');
fs.writeFileSync(indexPath,index);
console.log(`Nelvi frontend distribution '${manifest.id}' compiled into app identity`);
