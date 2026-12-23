import assert from 'node:assert/strict';
import test from 'node:test';
import vm from 'node:vm';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { createHash, webcrypto } from 'node:crypto';
const require = createRequire(import.meta.url);
const ts = require('typescript');
const source = readFileSync(new URL('../frontend/src/app/core/nelvi-app-resource-manager.service.ts',import.meta.url),'utf8');
const transpiled = ts.transpileModule(source,{compilerOptions:{
  target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.CommonJS,
  experimentalDecorators:true,emitDecoratorMetadata:false
}}).outputText;
const module={exports:{}};
vm.runInNewContext(transpiled,{
  module,exports:module.exports,require:(name)=>{
    if(name==='@angular/core')return {Injectable:()=>target=>target,effect:()=>undefined};
    if(name==='@noble/hashes/sha256')return require(name);
    throw new Error('Unexpected dependency in resource manager: '+name);
  }, crypto:webcrypto, TextEncoder, atob, console, Map, Set, Object, Array, JSON
},{timeout:5000,filename:'nelvi-app-resource-manager.js'});
const ResourceManager=module.exports.NelviAppResourceManagerService;
const VERSION='26.11.0.2611174';
const hash=text=>createHash('sha256').update(text).digest('hex');
test('native cache denies logged-out reads and writes before any resource path access',()=>{
  const electron=readFileSync(new URL('../desktop/electron/main.cjs',import.meta.url),'utf8');
  assert.match(electron,/function readAppResourceCache\(key\) \{[\s\S]*?!readSession\(\)/);
  assert.match(electron,/function writeAppResourceCache\(key, value\) \{[\s\S]*?!readSession\(\)/);
  assert.match(electron,/function clearAppResourceCache\(\)/);
  assert.match(electron,/writeSession\(''\);\s*clearAppResourceCache\(\);/);
});
