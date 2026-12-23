import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const source=readFileSync('frontend/src/app/core/nelvi-locale.service.ts','utf8');
const de=source.split('const DE: Dictionary = {')[1]?.split('const EN: Dictionary = {')[0];
const en=source.split('const EN: Dictionary = {')[1];
assert.ok(de && en, 'Two language dictionaries are required');
const keys=['appLauncher','searchApps','searchResults','searchResultsHint','searchEmpty',
  'categories','category.system','category.productivity','category.media','category.development','category.other'];
for(const key of keys){
  const token=`'start.${key}'`;
  for(const [language,dictionary] of [['de-DE',de],['en-US',en]]){
    assert.equal(dictionary.split(token).length-1,1,`${token} must occur exactly once in ${language}`);
  }
}
assert.ok(de.includes("'start.appLauncher':'Anwendungsstarter'"), 'German translations must be retained');
assert.ok(en.includes("'start.appLauncher':'Application launcher'"), 'English translations must be in the EN dictionary');
console.log('OK Kickoff 11 start-menu translations unique and in the correct language');
