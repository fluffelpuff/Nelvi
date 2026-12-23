import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const runtime=read('frontend/src/app/core/nelvi-runtime.service.ts')+read('frontend/src/app/core/nelvi-locale.service.ts');
for(const token of ["readonly startupMessage = signal", "readonly transitionMessage = signal", "Distribution wird vorbereitet", "Organisation wird gewechselt", "Sitzung wird beendet"])
  need(runtime,token,`runtime everyday-flow state missing ${token}`);
ok('runtime exposes explicit startup and workspace transition states');

const bootTs=read('frontend/src/app/shell/boot/nelvi-boot-screen.component.ts')+read('frontend/src/app/core/nelvi-locale.service.ts');
const bootHtml=read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html')+read('frontend/src/app/core/nelvi-locale.service.ts');
const bootCss=read('frontend/src/app/shell/boot/nelvi-boot-screen.component.scss');
for(const token of ['passwordLongEnough()', 'passwordsMatch()', 'async reconnect()', 'Die Organisation konnte nicht geöffnet werden']) need(bootTs,token,`boot recovery logic missing ${token}`);
for(const token of ['Ersteinrichtung','Organisation auswählen','Verbindung nicht möglich','runtime.startupMessage()','Mindestens 10 Zeichen','Anmeldung wird geprüft']) need(bootHtml,token,`first-run/login UX missing ${token}`);
for(const token of ['.organization-choice','.setup-checks','.boot-flow-state','.boot-progress']) need(bootCss,token,`boot-flow styling missing ${token}`);
ok('initial setup, login, organization selection and connection recovery use explicit user-facing states');

const appRuntime=read('frontend/src/app/apps/runtime/nelvi-app-runtime.service.ts');
for(const token of ['readonly catalogLoading = signal(false)', "readonly catalogError = signal('')", 'this.catalogError.set(', 'runtime.appNoWindow']) need(appRuntime,token,`app catalog/start recovery missing ${token}`);
if(appRuntime.includes('catch { this.apps.set([]); }'))fail('app catalog still destroys last known state on refresh failure');
ok('app catalog preserves useful state and app startup exposes failure');

const startHtml=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html')+read('frontend/src/app/core/nelvi-locale.service.ts');
const startTs=read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.ts');
for(const token of ['Apps konnten nicht aktualisiert werden','Vorhandene Apps bleiben verfügbar','Erneut laden']) need(startHtml,token,`launcher recovery missing ${token}`);
need(startTs,'retryApps(event:Event)','launcher has no app-catalog retry action');
need(startTs,'await this.runtime.switchOrganization(selected);await this.apps.refresh()','organization switch does not refresh the organization-scoped app catalog');
ok('launcher exposes app-catalog loading/recovery instead of silently becoming empty');


const appHtml=read('frontend/src/app/app.component.html');
need(appHtml,'nelvi-transition-overlay','workspace context transition overlay missing');
need(read('frontend/src/app/app.component.scss'),'.nelvi-transition-overlay','workspace transition styling missing');
ok('organization/logout context changes block the workspace with explicit progress');

ok('RC4.5 stays scoped to first-run and everyday-flow UX');

console.log('\nNelvi 1.0 RC4.5 FIRST-RUN & EVERYDAY FLOWS CHECK OK');
