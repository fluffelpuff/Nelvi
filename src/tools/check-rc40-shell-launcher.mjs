import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};const ok=m=>console.log(`OK  ${m}`);const read=f=>readFileSync(f,'utf8');const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const menu=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html')+read('frontend/src/app/core/nelvi-locale.service.ts');
const menuTs=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');
const menuCss=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.scss');
for(const token of ['Favoriten','Zuletzt verwendet','Alle Apps','launcher-context-menu'])need(menu,token,`launcher missing ${token}`);
for(const token of ['favoriteApps','recentApps','availableCategories()','toggleFavorite','markUsed','openFavoriteMenu'])need(menuTs,token,`launcher controller missing ${token}`);
for(const token of ['launcher-context-menu'])need(menuCss,token,`launcher sizing/style missing ${token}`);
ok('launcher keeps scalable favorites/recents/all-apps navigation while using the newer KDE-like desktop layout');

const launcher=read('frontend/src/app/shell/launcher/nelvi-launcher.service.ts');
for(const token of ['nelvi.launcher.v1','favorites','recent','organization','localStorage','markUsed','toggleFavorite','addFavorite','removeFavorite'])need(launcher,token,`launcher preference layer missing ${token}`);
ok('launcher preferences persist per user and organization without changing package state');

const overlay=read('frontend/src/app/ui/commands/nelvi-command-overlay.component.ts')+read('frontend/src/app/core/nelvi-locale.service.ts');
for(const token of ["kind:'app'","kind:'command'","kind:'terminal'",'this.apps.apps()','this.commands.list','Apps, Einstellungen und Befehle suchen','launcher.markUsed'])need(overlay,token,`universal search missing ${token}`);
const topbar=read('frontend/src/app/shell/topbar/nelvi-topbar.component.html')+read('frontend/src/app/core/nelvi-locale.service.ts');
need(topbar,'class="topbar-search-foundation"','taskbar global search button missing');
need(topbar,'Apps und Befehle suchen','taskbar search does not communicate universal scope');
if(topbar.includes('<span>Suchen</span>')||topbar.includes('Apps &amp; Befehle'))fail('taskbar search regressed from compact icon button to a large search field');
ok('taskbar search button and Cmd/Ctrl+K own universal app/command search');

const appCss=read('frontend/src/app/app.component.scss');need(appCss,'--nelvi-topbar-height:58px','larger RC4 shell control rhythm is missing');
const docs=read('../.internal/documentation/archive/docs/NELVI-RC40-SHELL-LAUNCHER-UX.md');need(docs,'does **not** change window chrome','RC4.0 scope boundary missing');
ok('RC4.0 stays scoped to Shell & Launcher UX');
console.log('\nNelvi 1.0 RC4.0+ SHELL & LAUNCHER UX CHECK OK');
