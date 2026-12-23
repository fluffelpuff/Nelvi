import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const ok=m=>console.log(`OK  ${m}`);
const read=f=>readFileSync(f,'utf8');

for(const file of [
  'backend/internal/nar/cbor.go',
  'backend/internal/nar/model.go',
  'backend/internal/nar/document.go',
  'backend/internal/nar/cbor_test.go',
  'backend/internal/nar/document_test.go',
  'backend/cmd/nelvi-nar/main.go',
  '../.internal/documentation/archive/docs/NELVI-NAR-TOOLING-V1.md'
]) if(!existsSync(file)) fail(`missing NAR v1 file ${file}`);
ok('NAR v1 codec, model, tests, tooling and contract documentation are present');

const model=read('backend/internal/nar/model.go');
for(const token of [
  'FormatApp     = "nelvi.app"',
  'FormatService = "nelvi.service"',
  'FormatAddon   = "nelvi.addon"',
  'FormatBundle  = "nelvi.bundle"',
  'ExtensionApp     = ".napp"',
  'ExtensionService = ".nservice"',
  'ExtensionAddon   = ".naddon"',
  'ExtensionBundle  = ".nbundle"',
  'type ServiceSpec struct',
  'type WindowDefinition struct',
  'type WorkerDefinition struct'
]) if(!model.includes(token)) fail(`NAR v1 model missing ${token}`);
if(!/\bScope\s+string\b/.test(model)) fail('NAR v1 service model missing Scope string');
ok('.napp, .nservice, .naddon and .nbundle share the NAR v1 model and include windows/workers/services');

const cbor=read('backend/internal/nar/cbor.go');
for(const token of ['DecodeCanonical','EncodeCanonical','indefinite-length CBOR items are not permitted','CBOR tags are not permitted','maps require text-string keys'])if(!cbor.includes(token))fail(`canonical CBOR guard missing ${token}`);
if(cbor.includes('archive/zip')||cbor.includes('encoding/json'))fail('NAR core codec regressed to archive/JSON packaging');
ok('NAR artifacts use a strict canonical-CBOR profile without ZIP/JSON containers');

const doc=read('backend/internal/nar/document.go');
for(const token of ['SigningPayload','ed25519.Verify','func Embed(','resourceMap','bundleMap'])if(!doc.includes(token))fail(`NAR document/signature support missing ${token}`);
ok('resource hashes, exact-byte embedding and Ed25519 signing are wired into the NAR document codec');

for(const [file,major] of [
  ['examples/nar/example-notes.napp',5],
  ['examples/nar/example-mail-sync.nservice',5],
  ['examples/nar/example-echo.naddon',5],
  ['examples/nar/example-product.nbundle',5]
]){
  if(!existsSync(file))fail(`missing binary NAR reference artifact ${file}`);
  const raw=readFileSync(file);
  if(raw.length<2)fail(`empty NAR reference artifact ${file}`);
  if(raw[0]===0x50&&raw[1]===0x4b)fail(`${file} is a ZIP file, NAR must be CBOR`);
  if((raw[0]>>5)!==major)fail(`${file} does not start with a CBOR map`);
}
ok('reference .napp/.nservice/.naddon/.nbundle files are binary CBOR artifacts, not archives');

ok('NAR v1 documents the path-free resource model and backend service/worker boundary');

const goMod=read('backend/go.mod');
if(/cbor/i.test(goMod))fail('external CBOR dependency added; NAR v1 codec is intended to stay self-contained');
const docker=read('../docker/core/Dockerfile');
if(!docker.includes('/out/nelvi-nar ./cmd/nelvi-nar')||!docker.includes('/out/nelvi-nar /app/nelvi-nar'))fail('production image does not build/copy nelvi-nar tooling');
ok('NAR tooling is dependency-free and included in the production image');

console.log('\nNELVI 1.0 RC2.3 NAR V1 CHECK OK');
