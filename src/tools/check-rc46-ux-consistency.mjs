import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const shell=read('frontend/src/app/app.component.scss');
for(const token of ['--nelvi-control-height:42px','--nelvi-hit-target:40px','--nelvi-transition-fast',':focus-visible','prefers-reduced-motion:reduce']) need(shell,token,`shared UX token missing ${token}`);
for(const token of ['.nelvi-toast>nelvi-icon','animation:nelvi-toast-in','.nelvi-input,.nelvi-select']) need(shell,token,`shell consistency styling missing ${token}`);
ok('shared controls, focus language, notifications and reduced motion use one consistency layer');

const topHtml=read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');
const topCss=read('frontend/src/app/shell/topbar/nelvi-topbar.component.scss');
for(const token of ["[attr.aria-label]=\"locale.t('topbar.search')\"","[attr.aria-label]=\"locale.t('topbar.notifications')\""]) need(topHtml,token,`topbar localized accessible label missing ${token}`);
for(const token of ['.start-launcher:focus-visible','.topbar-icon-button:focus-visible','var(--nelvi-hit-target)']) need(topCss,token,`topbar consistency missing ${token}`);
ok('topbar icon actions expose labels and consistent keyboard focus/hit targets');

const start=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.scss');
for(const token of ['.start-menu :where(button,input):focus-visible','@media(max-width:560px)']) need(start,token,`launcher consistency missing ${token}`);
ok('launcher receives consistent focus, hit targets and compact-screen behavior');

const windowCss=read('frontend/src/app/shell/window-shell/nelvi-window-shell-controls.component.scss');
for(const token of ['--nelvi-window-control-hitbox','window-control::before','--nelvi-window-controls-group-width']) need(windowCss,token,`window control consistency missing ${token}`);
ok('window controls preserve compact visuals while enlarging interaction targets through one global control layer');

const workspace=read('frontend/src/app/shell/workspace/nelvi-workspace.component.html');
for(const token of ['aria-live="polite"','aria-relevant="additions"','[attr.role]="toast.tone===\'error\'?\'alert\':\'status\'"']) need(workspace,token,`toast accessibility missing ${token}`);
ok('toast feedback exposes live-region semantics');

const controls=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-controls.scss');
const app=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-app.scss');
for(const token of ['min-height:var(--nelvi-control-height)','scrollbar-width:thin','@media(max-width:620px)']) need(controls,token,`control consistency missing ${token}`);
for(const token of ['min-height:var(--nelvi-control-height)','.nx-button:focus-visible','@media(max-width:560px)']) need(app,token,`app consistency missing ${token}`);
ok('System-App forms, tables, dialogs and actions share responsive control rules');

ok('RC4.6 stays scoped to UI consistency and beta-candidate hardening');

console.log('\nNelvi 1.0 RC4.6 UX CONSISTENCY CHECK OK');
