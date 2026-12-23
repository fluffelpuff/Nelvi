import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m||`forbidden ${t}`)};


for(const name of ['files','settings']){
  const source=read(`apps/${name}/ui/${name}.nxsh`);
  need(source,'SetChrome("seamless"',`${name} must opt into seamless chrome`);
  need(source,'<page layout="desktop" chrome="seamless"',`${name} must keep the shared desktop layout`);
  need(source,'<pane role="sidebar"',`${name} must keep the integrated sidebar`);
  need(source,'<pane role="content" variant="desktop"',`${name} must keep the explicit content pane`);
}

const model=read('frontend/src/app/ui/ribbon/nelvi-ribbon.models.ts');
need(model,"'unified'|'seamless'",'Window UI model must expose seamless chrome');

need(read('frontend/src/app/apps/nexa/nelvi-nexa-components.ts'),'is-seamless-chrome','page tag must expose the seamless page class');
const shellTs=read('frontend/src/app/shell/window-shell/nelvi-window-shell.component.ts');
need(shellTs,'seamlessChrome(): boolean','Window Shell seamless runtime missing');
need(shellTs,"mode === 'frame' || mode === 'unified' || mode === 'seamless'",'Seamless chrome must retain frame geometry');
const shellHtml=read('frontend/src/app/shell/window-shell/nelvi-window-shell.component.html');
need(shellHtml,'[class.is-seamless-window]="seamlessChrome()"','Window Shell seamless class missing');

const seamless=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-seamless.scss');
for(const token of [
  '.nx-page.is-window-frame.is-seamless-chrome',
  '.nx-toolbar.variant-desktop',
  '.nx-section.variant-statusbar',
  'background:var(--nelvi-window-frame-current,var(--nelvi-window-frame))',
  '.nx-page.is-desktop.is-seamless-chrome .nx-table-wrap.variant-file',
  '.nx-page.is-desktop.is-seamless-chrome .nx-tile-grid.variant-file',
  '.nx-page.is-desktop.is-seamless-chrome .nx-search-field'
]) need(seamless,token,`seamless surface contract missing ${token}`);

console.log('Nelvi RC6.46 UNIFIED FINDER SURFACE CHECK OK');
