import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = file => readFileSync(file,'utf8');
const ui=read('apps/settings/ui/settings.nxsh');
const controls=read('frontend/src/app/apps/nexa/nelvi-nexa-components.ts');
const service=read('frontend/src/app/core/nelvi-theme.service.ts');
const settings=read('backend/internal/server/settings.go');
const field = value => {
  const found=ui.match(new RegExp(`<field [^>]*value=\\{${value}\\} kind="color"[^>]* options="([^"]+)"`));
  assert(found,`missing ${value}`);
  const options=found[1].split('\\n');
  assert.equal(options.length,6);
  return options;
};
assert.deepEqual(field('accentColor'),['#645ec1','#267bca','#269e89','#cd813f','#c34f7e','#7d8491']);
assert.deepEqual(field('backgroundColor'),['#344b70','#26394f','#566b85','#63705e','#84667b','#93765e']);
assert(!ui.includes('changes.wallpaperAccentColor'));
assert(controls.includes('nx-color-palette')&&controls.includes('change.emit(color.value)'));
assert(service.includes('applyPersonalAccentColor')&&service.includes('const color=this.personalAccentSelected?this.accentColor():this.brandingAccentColor;'));
assert(settings.includes('validUserAccentChoice')&&settings.includes('validUserBackgroundChoice'));
const accentChoices=settings.match(/func validUserAccentChoice[\s\S]*?case ([^:]+):\s*return true/);
const backgroundChoices=settings.match(/func validUserBackgroundChoice[\s\S]*?case ([^:]+):\s*return true/);
assert(accentChoices && backgroundChoices,'server must validate both sets');
const extract = match => [...match[1].matchAll(/"(#[a-f0-9]{6})"/g)].map(m=>m[1]);
assert.deepEqual(extract(accentChoices),field('accentColor'),'server and Settings accent values must match');
assert.deepEqual(extract(backgroundChoices),field('backgroundColor'),'server and Settings background values must match');

console.log('OK Settings: 2 independent fixed six-color palettes');
