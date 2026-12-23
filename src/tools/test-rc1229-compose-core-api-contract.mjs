import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';

// FULL repository check only. src/backend is not copied into the frontend Docker stage.
const read=path=>readFileSync(path,'utf8');
const registry=read('backend/internal/server/method_registry.go');
const dispatcher=read('backend/internal/server/compose_sites.go');
const api=read('frontend/src/app/apps/nexa/nelvi-nexa-api.generated.ts');
const handled=new Set([...dispatcher.matchAll(/^\s*case ("compose\..*"):/gm)].flatMap(m=>m[1].split(', ').map(name=>JSON.parse(name))));
const rows=new Map([...registry.matchAll(/^.*Name: "(compose\.[a-z.-]+)".*$/gm)].map(m=>[m[1],m[0]]));
const callable=[...rows].filter(([,row])=>row.includes('AppCallable: true')).map(([name])=>name);
assert.ok(handled.size>30,'The Compose dispatcher was not recognized.');
assert.deepEqual(callable.sort(),[...handled].sort(),'All Compose Core dispatch methods must be registered for applications.');
const used=[...api.matchAll(/method: '(compose\.[a-z.-]+)'/g)].map(m=>m[1]);
assert.ok(used.length>30,'The Nexa functions for Compose were not recognized.');
for(const method of used) assert.ok(callable.includes(method),`A Nexa function uses an unregistered Core method: ${method}`);
for(const op of ['list','bind','remove']){
 const method=`compose.domains.${op}`,row=rows.get(method);
 assert.ok(row?.includes('nelvi.organizations.manage'),`${method} must require organization management`);
 assert.equal(row.includes('ReadOnly: true'),op==='list',`Incorrect readOnly for ${method}`);
}
console.log(`OK Compose: ${handled.size} Core methods registered for applications, ${new Set(used).size} used by Nexa functions`);
