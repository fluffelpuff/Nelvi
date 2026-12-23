import assert from 'node:assert/strict';
import {readFileSync, writeFileSync, mkdtempSync, mkdirSync, chmodSync, readdirSync, rmSync, cpSync, existsSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';
import {spawnSync} from 'node:child_process';
const root=resolve(import.meta.dirname,'../..');
const read=p=>readFileSync(join(root,p),'utf8');
const script=read('build-app.sh');
const builder=read('docker/desktop/build-targets.sh');
const packager=read('docker/desktop/package-targets.cjs');
const menu=read('deploy/lib/build-app-menu.mjs');
assert.match(script,/--platform mac\|windows\|linux\|freebsd/);
assert.match(script,/NELVI_BUILD_MENU_OUT/);
assert.match(menu,/createTuiSession\(/);
assert.match(menu,/const screens=\['mode','url','platform','arch'\]/);
assert.match(menu,/selected=2/,'summary must default to cancel');
assert.match(script,/--engine=command/,'reuse the existing Docker progress presenter');
assert.match(builder,/node tools\/build-workspace\.mjs desktop/);
assert.match(builder,/node tools\/nelvi-secure-critical-css\.mjs dist/);
assert.match(builder,/NELVI_RENDERER_MODE=bundled/);
assert.match(builder,/NELVI_RENDERER_MODE=remote/);
assert.match(packager,/electronVersion:'44\.5\.0'/);
assert.match(packager,/electron44/);
assert.match(packager,/FreeBSD.*system|system.*Electron/);
assert.match(read('src/desktop/electron/main.cjs'),/if \(remoteWorkspace\) return proxyLiveRendererRequest/);
assert.match(read('src/desktop/electron/main.cjs'),/\['linux','freebsd'\]\.includes\(process\.platform\)/,'Linux/FreeBSD window icon required');
assert.match(read('docker/desktop/Dockerfile.targets'),/node:24-bookworm-slim/);
assert.match(read('docker/desktop/Dockerfile.windows-targets'),/wine wine64/,'Windows icon/metadata cross-packaging needs Wine');
for(const icon of ['nelvi.ico','nelvi.png'])assert.ok(readFileSync(join(root,'src/desktop/electron',icon)).length>1000);
const temp=mkdtempSync(join(tmpdir(),'nelvi-build-targets-test-'));
try {
  const bin=join(temp,'bin');mkdirSync(bin);
  const log=join(temp,'docker.log');
  const mock=join(bin,'docker');
  writeFileSync(mock,`#!/bin/sh
printf '%s\\n' "$*" >> "$NELVI_TEST_DOCKER_LOG"
[ "$1" = run ] || exit 0
shift
out='';target=mac;arch=both;mode=serverside
while [ "$#" -gt 0 ]; do
  case "$1" in
    -v) case "$2" in *:/out) out=\${2%:/out};; esac; shift 2;;
    -e) case "$2" in
      NELVI_NATIVE_TARGET=*) target=\${2#*=};;
      NELVI_NATIVE_ARCH=*|NELVI_MAC_ARCH=*) arch=\${2#*=};;
      NELVI_NATIVE_MODE=*|NELVI_MAC_MODE=*) mode=\${2#*=};;
    esac; shift 2;;
    *) shift;;
  esac
done
version=$(cat '${root}/VERSION')
if [ "$arch" = both ]; then arches='arm64 x64'; else arches=$arch; fi
case "$target" in mac) label=macOS;suffix=app.zip;; windows) label=Windows;suffix=zip;; linux) label=Linux;suffix=tar.gz;; freebsd) label=FreeBSD;suffix=tar.gz;; esac
for a in $arches; do printf 'mock archive\\n' > "$out/Nelvi-Workspace-$version-$mode-$label-$a.$suffix"; done
`,{mode:0o755});chmodSync(mock,0o755);
  const env={...process.env,PATH:`${bin}:${process.env.PATH}`,NELVI_TEST_DOCKER_LOG:log};
  const run=(...args)=>spawnSync('sh',[join(root,'build-app.sh'),...args],{cwd:root,env,encoding:'utf8'});
  const checks=[
    ['windows','clientside','x64','Windows','zip'],
    ['linux','serverside','arm64','Linux','tar.gz'],
    ['freebsd','clientside','x64','FreeBSD','tar.gz'],
    ['mac','serverside','x64','macOS','app.zip'],
    ['windows','serverside','both','Windows','zip']
  ];
  for(let i=0;i<checks.length;i++) {
    const [target,mode,arch,label,suffix]=checks[i];
    const out=join(temp,`target-${i}`);
    const result=run('--url','http://localhost:8080','--mode',mode,'--platform',target,'--arch',arch,'--out',out,'--plain');
    assert.equal(result.status,0,`${target}: ${result.stderr}\n${result.stdout}`);
    const archives=readdirSync(out).sort();
    const expectedArches=arch==='both'?['arm64','x64']:[arch];
    assert.deepEqual(archives,expectedArches.map(a=>`Nelvi-Workspace-${read('VERSION').trim()}-${mode}-${label}-${a}.${suffix}`).sort());
    const duplicate=run('--url','http://localhost:8080','--mode',mode,'--platform',target,'--arch',arch,'--out',out,'--plain');
    assert.equal(duplicate.status,2,'Never overwrite a previously produced archive');
  }
  const logText=readFileSync(log,'utf8');
  for(const fragment of ['NELVI_NATIVE_TARGET=windows','NELVI_NATIVE_TARGET=freebsd','NELVI_NATIVE_TARGET=linux','NELVI_MAC_MODE=serverside','NELVI_NATIVE_MODE=clientside'])
    assert.ok(logText.includes(fragment),`Docker environment missing ${fragment}`);
  for(const args of [
    ['--url','http://localhost:8080','--platform','freebsd','--arch','arm64','--plain'],
    ['--url','http://localhost:8080','--platform','other','--plain'],
    ['--url','https://example.org/path','--platform','linux','--plain'],
    ['--url','https://user:password@example.org','--platform','windows','--plain'],
    ['--url','http://localhost:8080','--mode','custom','--plain'],
    ['--plain']
  ])assert.equal(run(...args).status,2,`Invalid build input was accepted: ${args.join(' ')}`);
  // Exercise the packaging entrypoint without downloading Electron. The stub
  // simulates only @electron/packager, while the real zip/tar paths are executed.
  const app=join(temp,'mock-app'),work=join(temp,'mock-work'),packOut=join(temp,'mock-packages');
  mkdirSync(app);mkdirSync(work);mkdirSync(packOut);
  for(const name of ['main.cjs','preload.cjs','backend-proxy.cjs','package.json','nelvi.png','nelvi.ico'])
    cpSync(join(root,'src/desktop/electron',name),join(app,name));
  writeFileSync(join(app,'build-config.json'),JSON.stringify({rendererMode:'bundled',serverUrl:'https://nelvi.example.org',version:read('VERSION').trim()}));
  mkdirSync(join(app,'renderer'));
  writeFileSync(join(app,'renderer/index.html'),'<html>Nelvi</html>');
  const mockModule=join(temp,'modules/@electron/packager');mkdirSync(mockModule,{recursive:true});
  writeFileSync(join(mockModule,'index.js'),`exports.packager=async options=>{const fs=require('node:fs');const path=require('node:path');
    if(options.electronVersion!=='44.5.0'||options.asar!==true||!['win32','linux'].includes(options.platform))throw Error('Bad Electron settings');
    const result=path.join(options.out,'Nelvi Workspace-'+options.platform+'-'+options.arch);
    fs.mkdirSync(result,{recursive:true});
    fs.writeFileSync(path.join(result,options.platform==='win32'?'nelvi-workspace.exe':'nelvi-workspace'),'fake Electron executable');
    return [result]};
`);
  for(const [target,architecture,extension,relative] of [
    ['windows','x64','zip','nelvi-workspace.exe'],
    ['linux','arm64','tar.gz','nelvi-workspace'],
    ['freebsd','x64','tar.gz','nelvi-workspace']
  ]) {
    const packageEnv={...env,NELVI_PACKAGE_APP_DIR:app,NELVI_PACKAGE_WORK_ROOT:work,
      NELVI_PACKAGE_OUT:packOut,NELVI_NATIVE_TARGET:target,NELVI_NATIVE_ARCH:architecture,
      NELVI_PACK_ARCH:architecture,NELVI_VERSION:read('VERSION').trim(),NODE_PATH:join(temp,'modules')};
    const packaged=spawnSync('node',[join(root,'docker/desktop/package-targets.cjs')],{cwd:root,env:packageEnv,encoding:'utf8'});
    assert.equal(packaged.status,0,`${target} packager: ${packaged.stderr}`);
    const basename=`Nelvi-Workspace-${read('VERSION').trim()}-clientside-${{windows:'Windows',linux:'Linux',freebsd:'FreeBSD'}[target]}-${architecture}`;
    const archive=join(packOut,`${basename}.${extension}`);
    assert.ok(existsSync(archive),`Missing ${target} package`);
    const contents=spawnSync(target==='windows'?'unzip':'tar',target==='windows'?['-Z','-1',archive]:['-tzf',archive],{encoding:'utf8'});
    assert.equal(contents.status,0,`Invalid ${target} archive`);
    assert.ok(contents.stdout.includes(relative),`${target} archive missing launcher/executable`);
  }
} finally {rmSync(temp,{recursive:true,force:true});}
console.log('OK centered menu wiring, four platform build routes, pinned mode, target/arch selection, safe URL, cache and overwrite contracts (Docker mocked)');
