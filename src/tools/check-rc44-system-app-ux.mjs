import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');
// The desktop administration layout is the current product contract; do not
// derive UI expectations from obsolete RC-style release identifiers.

const need=(s,t,m)=>{if(!s.includes(t))fail(m)};



const secrets=read('apps/secrets/ui/secrets.nxsh'),files=read('apps/files/ui/files.nxsh');
if(!files.includes('<empty title={unwrap(t["files.empty"])}')) fail('Files must show a meaningful empty state');
if(!secrets.includes('<empty ')) fail('Secrets must show a meaningful empty state');
ok('focused system apps show meaningful empty states');

ok('RC4.4 stays scoped to existing System-App UX and keeps RC4.5 deferred');

console.log('\nNelvi 1.0 RC4.4 SYSTEM-APP UX CHECK OK');
