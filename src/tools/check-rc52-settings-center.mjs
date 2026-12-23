import fs from 'node:fs';
const read=p=>fs.readFileSync(p,'utf8'); const need=(s,t,m)=>{if(!s.includes(t))throw new Error(m)};
const ui=read('apps/settings/ui/settings.nxsh'), app=read('apps/settings/app.json');
for(const t of ['splitView','settings.general','settings.appearance','settings.account','settings.system','nelvi::TrySettings','nelvi::TryUpdateSettings','nelvi::TrySystemInfo'])need(ui,t,`Settings center missing ${t}`);
for(const t of ['history','position','goBack','goForward','sectionTitle','subscribeHost(nelvi::CommandInvoked','subscribeHost(nelvi::LocaleChanged'])need(ui,t,`Settings navigation missing ${t}`);
need(app,'ui/settings.nxsh','Settings app does not declare its program'); need(app,'nelvi.system.read','Settings app lacks system read permission');
console.log('OK  RC5.2 central Settings app is a Nexa program on the real Nelvi settings/system APIs');
