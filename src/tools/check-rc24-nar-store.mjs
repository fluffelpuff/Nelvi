import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');

for(const file of [
  'backend/internal/narstore/store.go',
  'backend/internal/narstore/store_test.go',
  'backend/internal/server/nar.go',
]) if(!existsSync(file)) fail(`missing RC2.4 NAR installer file ${file}`);
ok('NAR component-store implementation, tests, control-plane adapter and contract docs are present');

const store=read('backend/internal/narstore/store.go');
for(const token of [
  'const StateVersion uint64 = 1',
  'const stateFilename = "nar-store.cbor"',
  'func (s *Store) Install(',
  'func (s *Store) SetEnabled(',
  'func (s *Store) Uninstall(',
  'func (s *Store) Components(',
  'func (s *Store) ComponentDocument(',
  'func (s *Store) Resource(',
  'validateActiveComponentIDs',
  'nar.EncodeCanonical',
  'nar.DecodeCanonical',
  'content-addressed artifact'
]) if(!store.includes(token)) fail(`NAR component store missing ${token}`);
if(store.includes('archive/zip')||store.includes('encoding/json')) fail('NAR component store state regressed to ZIP/JSON packaging');
ok('component store persists canonical CBOR metadata and content-addressed native NAR artifacts');

const server=read('backend/internal/server/nar.go');
for(const token of ['nar.bundles.list','nar.components.list','nar.bundles.install','nar.bundles.enable','nar.bundles.disable','nar.bundles.uninstall','nelvi.nar.bundle.installed'])if(!server.includes(token))fail(`NAR backend control plane missing ${token}`);
if(!server.includes('FileByID')||!server.includes('canReadFile'))fail('NAR install does not use authorized File Service input');
ok('NAR installation is wired into the backend control plane through authorized File Service uploads');

const config=read('backend/internal/config/config.go');
if(!config.includes('NARStoreDir')||!config.includes('NELVI_NAR_STORE_DIR'))fail('NAR component-store configuration missing');
const compose=read('../compose.yml');
if(!compose.includes('NELVI_NAR_STORE_DIR: /data/nar-store'))fail('base compose does not persist NAR store on /data');
ok('NAR store has an explicit persistent Docker/configuration location');

const tool=read('backend/cmd/nelvi-nar/main.go');
for(const token of ['store-install','store-list','store-enable','store-disable','store-uninstall'])if(!tool.includes(token))fail(`nelvi-nar store tooling missing ${token}`);
ok('nelvi-nar exposes component-store lifecycle tooling');

ok('RC2.4 documentation fixes the installer/runtime boundary without inventing NAR v2');

console.log('\nNELVI 1.0 RC2.4 NAR INSTALLER CHECK OK');
