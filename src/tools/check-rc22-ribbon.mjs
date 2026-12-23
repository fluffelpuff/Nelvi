import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');

for(const file of ['frontend/src/app/ui/ribbon/nelvi-ribbon.component.ts','frontend/src/app/ui/ribbon/nelvi-ribbon.component.html','frontend/src/app/ui/ribbon/nelvi-ribbon.component.scss','frontend/src/app/ui/ribbon/nelvi-ribbon.models.ts'])if(!existsSync(file))fail(`missing Ribbon file ${file}`);
const component=read('frontend/src/app/ui/ribbon/nelvi-ribbon.component.ts');
const template=read('frontend/src/app/ui/ribbon/nelvi-ribbon.component.html');
const styles=read('frontend/src/app/ui/ribbon/nelvi-ribbon.component.scss');
const models=read('frontend/src/app/ui/ribbon/nelvi-ribbon.models.ts');
const commands=read('frontend/src/app/ui/commands/nelvi-command.service.ts');

for(const token of ["NelviRibbonMode='compact'|'standard'|'tabbed'",'contextual?:boolean','priority:number'])if(!models.includes(token))fail(`Ribbon model missing ${token}`);
ok('Compact, standard, tabbed and contextual Ribbon models are present');

for(const token of ["command.kind==='dropdown'","command.kind==='split'","command.kind==='select'","command.kind==='toggle'",'aria-pressed','nelvi-ribbon-select'])if(!template.includes(token))fail(`Ribbon control rendering missing ${token}`);
ok('Action, toggle, dropdown, split and select controls render inside Ribbon groups');

for(const token of ['ResizeObserver','getBoundingClientRect().width','collapseOrder','group.priority','overflowGroupIds'])if(!component.includes(token))fail(`measured responsive collapse missing ${token}`);
if(component.includes('visibleCount(')||component.includes('w>=1040')||component.includes('w>=820'))fail('fixed breakpoint group-count collapse regressed into Ribbon');
ok('Ribbon collapse is width-measured and priority-driven instead of fixed group counts');

for(const token of ["@HostListener('document:pointerdown'","@HostListener('document:keydown'","event.key==='Escape'",'tabKeydown(','ArrowRight','ArrowLeft'])if(!component.includes(token))fail(`Ribbon interaction hardening missing ${token}`);
for(const token of ['role="tablist"','role="tab"','aria-haspopup="menu"','aria-expanded'])if(!template.includes(token))fail(`Ribbon accessibility contract missing ${token}`);
ok('Ribbon menus, tabs, Escape/outside-click and keyboard navigation are guarded');


if(!commands.includes('private readonly busy=new Set<string>()')||!commands.includes('this.busy.add(key)')||!commands.includes('this.busy.delete(key)'))fail('Command execution does not expose managed busy state');
ok('Ribbon commands receive managed busy state during async execution');

const appWindow=read('frontend/src/app/apps/runtime/nelvi-app-window.component.ts');
const shell=read('frontend/src/app/shell/window-shell/nelvi-window-shell.component.scss');
if(!(appWindow.includes('min-width:0')||appWindow.includes('min-width:280px'))||!appWindow.includes("[minWidth]=\"descriptor.window.minWidth||280\""))fail('App windows no longer honor declared minimum sizing or responsive host layout');
if(!shell.includes('@container (max-width: 360px)'))fail('Window chrome lacks compact small-window handling');
if(!styles.includes('@media(max-width:420px)'))fail('Ribbon overflow lacks narrow-window menu handling');
ok('Small app windows and narrow Ribbon overflow are explicitly handled');

const pkg=JSON.parse(read('package.json'));
if(pkg.dependencies?.['quickjs-emscripten-core']||existsSync('frontend/src/app/ui/search'))fail('a second script runtime or search leaked into the Ribbon');
ok('RC2.2 Ribbon regression surface remains intact while NAR is added separately');

console.log('\nNELVI 1.0 RC2.2 RIBBON CHECK OK');
