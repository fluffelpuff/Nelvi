import {readFileSync,writeFileSync} from 'node:fs';
import {readReleaseContract} from './release-contract.mjs';
import {assertBuildSelection} from './release-selection.mjs';
const contract=readReleaseContract(new URL('../release-contract.json',import.meta.url));
const buildMode=process.env.NELVI_BUILD_MODE ?? 'MAIN';
assertBuildSelection(contract.releaseType,buildMode);
if(process.env.NELVI_IMPLEMENTATION && process.env.NELVI_IMPLEMENTATION!==contract.implementation) throw Error('Workspace implementation assertion mismatch');
const declaredProfile=readFileSync(new URL(`../frontend/src/app/release-implementation-${contract.implementation}.ts`,import.meta.url),'utf8');
if (!declaredProfile.includes(`NELVI_IMPLEMENTATION = '${contract.implementation}'`)) throw Error('compiled Workspace implementation identity mismatch');
const descriptor=new URL('../frontend/public/nelvi-frontend-version.json',import.meta.url);
writeFileSync(descriptor,JSON.stringify({...contract,buildMode},null,2)+'\n');
writeFileSync(new URL('../frontend/src/app/nelvi-release-build.ts',import.meta.url),
  `// Generated from the canonical release contract at build time.\nexport const NELVI_BUILD_MODE = ${JSON.stringify(buildMode)};\n`);
writeFileSync(new URL('../frontend/src/app/workspace-release-tools.ts',import.meta.url),
  buildMode==='DEV' ? "// Generated from the canonical release contract at build time.\nexport { NelviDeveloperConsoleComponent as workspaceReleaseTool } from './shell/developer/nelvi-developer-console.component';\n" : "// Generated from the canonical release contract at build time.\nimport type { Type } from '@angular/core';\nexport const workspaceReleaseTool: Type<unknown> | null = null;\n");
writeFileSync(new URL('../frontend/src/app/core/workspace-diagnostics.ts',import.meta.url),
  `// Generated from the canonical release contract at build time.\nexport * from './workspace-diagnostics-${buildMode==='DEV'?'dev':'main'}';\n`);
// Ensure the generated Angular version and release type refer to the same source.
const compiled=readFileSync(new URL('../frontend/src/app/nelvi-version.ts',import.meta.url),'utf8');
if (!compiled.includes(`NELVI_UI_VERSION = '${contract.version}'`) || !compiled.includes(`NELVI_RELEASE_TYPE = ${JSON.stringify(contract.releaseType)}`))
  throw Error('frontend release contract mismatch; run canonical version sync');
