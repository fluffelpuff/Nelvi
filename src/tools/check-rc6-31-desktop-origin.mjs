import fs from 'node:fs';

const read = p => fs.readFileSync(new URL(p, import.meta.url), 'utf8');
const need = (text, token, msg) => { if (!text.includes(token)) throw new Error(msg); };

const main=read('../desktop/electron/main.cjs');
need(main,"url.pathname.startsWith('/_nelvi/')",'desktop protocol must proxy backend-owned runtime assets');
need(main,'proxyBackendRequest','desktop protocol backend proxy missing');
need(main,'--nelvi-server-url=${serverUrl}','desktop preload must receive the built server origin');

const preload=read('../desktop/electron/preload.cjs');
need(preload,'serverUrl,','desktop bridge must expose serverUrl');

const platform=read('../frontend/src/app/core/nelvi-client-platform.service.ts');
need(platform,'serverUrl: string','desktop bridge server URL contract missing');
need(platform,'return `nelvi://app${target.pathname}${target.search}`','desktop server resources must stay on the renderer origin');

const launcher=read('../frontend/src/app/shell/launcher/nelvi-launcher.service.ts');
for(const token of ["SERVER_NAMESPACE='shell'",'this.api.setting(','this.api.updateSetting(','readLocal()','persistRemote']) need(launcher,token,`launcher cross-client sync missing ${token}`);

console.log('Nelvi RC6.31 DESKTOP ORIGIN & LAUNCHER SYNC CHECK OK');
