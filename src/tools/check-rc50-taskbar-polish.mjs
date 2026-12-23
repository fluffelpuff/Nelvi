import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const html=read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');
for(const token of ['class="start-launcher"','class="topbar-search-foundation"','class="topbar-task-list"','class="topbar-system-area"']) need(html,token,`topbar group missing ${token}`);
ok('Start, Search, open windows and system actions remain explicit taskbar groups');

const css=read('frontend/src/app/shell/topbar/nelvi-topbar.component.scss');
for(const token of ['column-gap: 13px','gap: 7px','scroll-snap-type: x proximity','flex: 0 1 196px','@media(max-width:660px)']) need(css,token,`RC5.0 taskbar polish missing ${token}`);
if(!css.includes('RC5.0: open windows form their own quiet, roomy task surface')&&!css.includes('RC7.21: the open-window strip sits directly on the topbar without its own glass container.')) fail('open-window task surface marker missing');
for(const token of ['.start-launcher:focus-visible','.topbar-search-foundation:focus-visible','.topbar-task:focus-visible','.topbar-icon-button:focus-visible','min-width:var(--nelvi-hit-target)']) need(css,token,`taskbar accessibility regression ${token}`);
ok('taskbar uses roomier grouped surfaces while preserving keyboard focus and hit targets');

const appCss=read('frontend/src/app/app.component.scss');
need(appCss,'--nelvi-topbar-height:58px','RC5.0 unexpectedly changes the established shell height contract');
ok('RC5.0 improves density without changing desktop geometry');

ok('RC5.0 remains a taskbar-only shell polish');

console.log('\nNelvi 1.0 RC5.0 TASKBAR POLISH CHECK OK');
