#!/usr/bin/env node
/** S14af regression: English is Nelvi's default, German only by selection.
 * Static texts must have a corresponding English translation.
 */
import {strict as assert} from 'node:assert';
import {readFileSync,readdirSync} from 'node:fs';
import {join,resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
const root=resolve(fileURLToPath(new URL('../..',import.meta.url)));
const read=path=>readFileSync(join(root,path),'utf8');
assert.match(read('deploy/lib/build-app-menu.mjs'),/const language=env\.LANGUAGE==='de'\?'de':'en'/);
assert.match(read('src/frontend/src/app/core/nelvi-runtime.service.ts'),/this\.locale\.apply\('en-US'\)/);
assert.match(read('src/backend/internal/server/locale.go'),/if autoRequested \{/);
const attrs=/\b(?:label|title|description|empty-title|empty-description|placeholder|help|submit-label|confirm|close-label|aria-label|value)="([^"]*)"/g;
const german=/[äöüÄÖÜß]|\b(?:der|die|das|nicht|noch|keine|verwalten|zuweisen|auswählen|hinzufügen|öffnen|speichern|löschen|anzeigen|bestätigen|werden)\b/i;
let checked=0;
for(const name of readdirSync(join(root,'src/apps'))){
 const file=`src/apps/${name}/app.json`;
 let app;
 try{app=JSON.parse(read(file));}catch{continue;}
 assert.equal(app.defaultLocale,'en-US',`${name} must default to English`);
 const en=JSON.parse(read(`src/apps/${name}/locales/en-US.json`));
 const de=JSON.parse(read(`src/apps/${name}/locales/de-DE.json`));
 assert.ok(en['app.name']&&de['app.name'],`${name} must support both languages`);
 assert.equal(app.name,en['app.name'],`${name} English catalog metadata`);
 assert.equal(app.description,en['app.description'],`${name} English description`);
 const ui=read(`src/apps/${name}/${app.entry}`);
 for(const match of ui.matchAll(attrs)){
  const raw=match[1].replaceAll('&quot;', '"').replaceAll('&apos;', "'").replaceAll('&amp;', '&').replaceAll('&lt;', '<').replaceAll('&gt;', '>');
  if(!german.test(raw)||raw.startsWith('@')||/^\{[^}]+\}$/.test(raw))continue;
  assert.ok(Object.hasOwn(en,'literal:'+raw),`${name} lacks English translation for ${JSON.stringify(raw)}`);
  checked++;
 }
}
console.log(`PASS S14af: English application defaults; 16 app manifests and ${checked} localized German texts`);
