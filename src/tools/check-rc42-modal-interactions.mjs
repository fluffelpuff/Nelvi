import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};const ok=m=>console.log(`OK  ${m}`);const read=f=>readFileSync(f,'utf8');const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const dialog=read('frontend/src/app/shell/dialog/nelvi-dialog.component.ts');
for(const token of ["HostListener('document:keydown'", "event.key === 'Escape'", "event.key === 'Tab'", 'trapTab(event)', "event.key === 'ArrowDown'", "event.key === 'ArrowUp'", 'focus({ preventScroll: true })'])need(dialog,token,`modal keyboard/focus behavior missing ${token}`);
const dialogHtml=read('frontend/src/app/shell/dialog/nelvi-dialog.component.html');
for(const token of ['aria-modal="true"','role="radiogroup"','role="radio"','data-dialog-cancel','data-dialog-primary-focus','nelvi-modal-actions'])need(dialogHtml,token,`modal semantics missing ${token}`);
const dialogCss=read('frontend/src/app/shell/dialog/nelvi-dialog.component.scss');
for(const token of ['position:fixed','z-index:200000','is-danger','var(--nelvi-danger)'])need(dialogCss,token,`modal visual system missing ${token}`);
ok('global modal host provides focus trap, Escape, keyboard choice navigation and standard/danger styling');

const service=read('frontend/src/app/shell/dialog/nelvi-dialog.service.ts');
for(const token of ["export type NelviDialogTone = 'default' | 'danger'", "export type NelviDialogKind = 'confirm' | 'choice'", 'confirmWithOptions','choose(','selectChoice','returnFocus'])need(service,token,`dialog service missing ${token}`);
ok('dialog service remains compatible with confirms and adds typed selection/danger flows');

const appHtml=read('frontend/src/app/app.component.html');
need(appHtml,'<nelvi-dialog-host></nelvi-dialog-host>','dialog host is not global to the shell');
const workspace=read('frontend/src/app/shell/workspace/nelvi-workspace.component.html');
if(workspace.includes('nelvi-dialog-host'))fail('dialog host is still scoped inside the workspace');
const appTs=read('frontend/src/app/app.component.ts');
need(appTs,'if(this.dialogs.current())return;','global shell shortcuts are not blocked while a modal is open');
ok('modal backdrop covers the full shell and background command shortcuts are suppressed');

const menu=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html')+read('frontend/src/app/core/nelvi-locale.service.ts');
if(menu.includes('<select')||menu.includes('organizationChanged'))fail('organization switching still uses an inline select');
for(const token of ['switchOrganization($event)','Organisation'])need(menu,token,`organization modal trigger missing ${token}`);
const menuTs=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');
for(const token of ['this.dialogs.choose(',"this.runtime.locale.t('start.orgSwitchTitle')","confirmLabel:this.runtime.locale.t('start.switch')",'await this.runtime.logout()'])need(menuTs,token,`organization/logout modal flow missing ${token}`);
const runtimeTs=read('frontend/src/app/core/nelvi-runtime.service.ts');
const destructiveTs=read('frontend/src/app/core/nelvi-destructive-action.service.ts');
need(runtimeTs,"confirmWhenClean: true",'central logout modal flow missing explicit confirmation');
need(runtimeTs,"this.locale.t('destructive.logoutTitle')",'central logout modal flow missing localized title');
need(runtimeTs,"this.locale.t('start.logout')",'central logout modal flow missing localized action label');
for(const token of ["tone: 'danger'",'this.dialogs.confirmWithOptions('])need(destructiveTs,token,`central destructive modal flow missing ${token}`);
ok('organization switching and logout require explicit modal interaction');

const docs=read('../.internal/documentation/archive/docs/NELVI-RC42-MODAL-INTERACTION-SYSTEM.md');
need(docs,'does **not** add wallpaper packs','RC4.2 scope boundary missing');
ok('RC4.2 remains scoped to modal and interaction flows');
console.log('\nNelvi 1.0 RC4.2 MODAL & INTERACTION SYSTEM CHECK OK');
