import fs from 'node:fs';
const read = file => fs.readFileSync(file,'utf8');
const json = file => JSON.parse(read(file));
const expect = (value,message) => { if(!value) throw new Error(`RC8.14 contract failed: ${message}`); };

const version=read('../VERSION').trim();
const apps=['addons','apps','background','files','network','organizations','performance','secrets','settings','admin-center','users'];
const minimumLiteralCoverage={addons:0,apps:0,background:0,files:0,network:0,organizations:0,performance:0,secrets:0,settings:0,'admin-center':75,users:0};
for(const app of apps){
  const manifest=json(`apps/${app}/app.json`);
  expect(manifest.version===version,`${app} manifest version must match VERSION`);
  expect(manifest.defaultLocale==='en-US',`${app} must use English as the default locale`);
  const de=json(`apps/${app}/locales/de-DE.json`);
  const en=json(`apps/${app}/locales/en-US.json`);
  expect(Boolean(de['app.name'])&&Boolean(en['app.name']),`${app} must provide localized app metadata`);
  const count=Object.keys(en).filter(key=>key.startsWith('literal:')).length;
  expect(count>=minimumLiteralCoverage[app],`${app} English bundle must broadly cover visible literals (${count})`);
}
const representative={
  addons:['add.audit','add.noNarTitle'],
  apps:['apps.hero.discover','apps.installed.title','apps.oauth.approve'],
  background:['bg.jobsTitle','bg.noJobs'],
  files:['files.empty','files.newFolder'],
  network:['network.logTitle','network.emptyTitle'],
  organizations:['org.brandingTitle','org.assignedTitle'],
  performance:['performance.measured-at','performance.no-containers'],
  secrets:['sec.storeTitle','sec.auditTitle'],
  'admin-center':['literal:Prozesse & Jobs','literal:Dienste jetzt prüfen','literal:Keine Runtime Provider verfügbar'],
  users:['usr.title','usr.orgGroupsTitle']
};
for(const [app,keys] of Object.entries(representative)){
  const en=json(`apps/${app}/locales/en-US.json`);
  for(const key of keys) expect(Boolean(en[key])&&en[key]!==key.slice(8),`${app} must translate ${key}`);
}
// Apps on Nexa translate in the program and read their texts again after a change of language.
// A text used as t["…"] that has no English entry would stay German or end the program.
for(const app of ['admin-center']){
  const program=fs.readdirSync(`apps/${app}/ui`).filter(name=>name.endsWith('.nxsh')).map(name=>read(`apps/${app}/ui/${name}`)).join('\n');
  expect(program.includes('nelvi::Translate('),`${app} must translate its texts through nelvi::Translate`);
  expect(program.includes('nelvi::LocaleChanged'),`${app} must rebuild its texts on live locale changes`);
  const en=json(`apps/${app}/locales/en-US.json`);
  for(const match of program.matchAll(/\bt\["((?:[^"\\]|\\.)*)"\]/g)){
    const text=JSON.parse(`"${match[1]}"`);
    expect(Boolean(en[text]||en[`literal:${text}`]),`${app} must translate ${text}`);
  }
}
console.log('RC8.14 managed-app i18n contract OK');
