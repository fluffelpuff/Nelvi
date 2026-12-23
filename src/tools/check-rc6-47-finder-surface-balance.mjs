import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m||`forbidden ${t}`)};


const seamless=read('frontend/src/app/apps/nexa/styles/nelvi-nexa-seamless.scss');
need(seamless,'.nx-page.is-window-frame.is-seamless-chrome > .nx-split-view > .nx-pane.role-content','Seamless chrome must still own the explicit right-side pane');
need(seamless,'background:var(--nelvi-window-frame-current,var(--nelvi-window-frame))','Right side must unify with the window surface in RC6.47');
need(seamless,'.nx-page.is-desktop.is-seamless-chrome .nx-table-wrap.variant-file,','Files surface override missing');
need(seamless,'.nx-page.is-desktop.is-seamless-chrome .nx-tile-grid.variant-file{background:transparent}','File canvas must not repaint a nested panel');
forbid(seamless,'::before{content:none}','RC6.47 must restore sidebar glass by not suppressing the sidebar underlay');

console.log('Nelvi RC6.47 FINDER SURFACE BALANCE CHECK OK');
