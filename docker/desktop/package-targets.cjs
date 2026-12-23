// The official Electron CDN contains Windows/Linux binaries, not FreeBSD ones.
const fs = require('node:fs');
const path = require('node:path');
const cp = require('node:child_process');
const appDir=process.env.NELVI_PACKAGE_APP_DIR || '/tmp/nelvi-native-build/app';
const root=process.env.NELVI_PACKAGE_WORK_ROOT || '/tmp/nelvi-native-build';
const target=process.env.NELVI_NATIVE_TARGET;
const arch=process.env.NELVI_PACK_ARCH || process.env.NELVI_NATIVE_ARCH;
const version=process.env.NELVI_VERSION;
if (!/^\d+\.\d+\.\d+\.\d+$/.test(version||'') ||
    !['windows','linux','freebsd'].includes(target) ||
    (target==='freebsd' ? arch!=='x64' : !['arm64','x64'].includes(arch))) {
  throw new Error('Invalid version, platform, or architecture');
}
const buildConfig=JSON.parse(fs.readFileSync(path.join(appDir,'build-config.json'),'utf8'));
if (!['remote','bundled'].includes(buildConfig.rendererMode)) throw new Error('Missing pinned renderer mode');
if (buildConfig.rendererMode==='bundled' && !fs.existsSync(path.join(appDir,'renderer/index.html'))) {
  throw new Error('Clientside Workspace is missing its local renderer');
}
const mode=buildConfig.rendererMode==='remote'?'serverside':'clientside';
const label={windows:'Windows',linux:'Linux',freebsd:'FreeBSD'}[target];
const basename=`Nelvi-Workspace-${version}-${mode}-${label}-${arch}`;
const output=path.join(process.env.NELVI_PACKAGE_OUT || '/out',`${basename}.${target==='windows'?'zip':'tar.gz'}`);
if (fs.existsSync(output)) throw new Error(`Refusing to overwrite existing package: ${output}`);
function writeReadme(dir,content) {fs.writeFileSync(path.join(dir,'README.txt'),content+'\n');}
function freebsd(){
  const dir=path.join(root,basename);
  const app=path.join(dir,'app');
  fs.mkdirSync(app,{recursive:true});
  for(const item of ['main.cjs','preload.cjs','backend-proxy.cjs','build-config.json','package.json']) {
    fs.copyFileSync(path.join(appDir,item),path.join(app,item));
  }
  if(mode==='clientside') fs.cpSync(path.join(appDir,'renderer'),path.join(app,'renderer'),{recursive:true});
  fs.copyFileSync(path.join(appDir,'nelvi.png'),path.join(app,'nelvi.png'));
  fs.copyFileSync(path.join(appDir,'nelvi.png'),path.join(dir,'nelvi.png'));
  const launcher=`#!/bin/sh\nset -eu\n# FreeBSD uses native Electron 44 from the FreeBSD ports tree, not a Linux binary.\n[ "$(uname -s)" = FreeBSD ] || { echo 'This bundle requires FreeBSD.' >&2; exit 1; }\nif command -v electron44 >/dev/null 2>&1; then runtime=electron44;\nelif command -v electron >/dev/null 2>&1; then runtime=electron;\nelse echo 'Install the native FreeBSD electron44 port or package first.' >&2; exit 127; fi\nversion=$($runtime --version 2>/dev/null || :)\ncase "$version" in v44.*|44.*) ;; *) echo "Unsupported Electron runtime: $version (expected 44.x)" >&2; exit 1;; esac\ncd "$(dirname "$0")"\nexec "$runtime" "$(pwd)/app" "$@"\n`;
  fs.writeFileSync(path.join(dir,'nelvi-workspace'),launcher,{mode:0o755});
  writeReadme(dir,`Nelvi Workspace ${version} (${mode}, FreeBSD amd64)\n\nEXPERIMENTAL: Requires FreeBSD amd64 and system Electron 44 from devel/electron44.\nThis archive does not contain a FreeBSD Electron executable.\nInstall electron44 via pkg if available, otherwise via the FreeBSD ports tree.\nRun: ./nelvi-workspace\nOrigin and mode are locked in the distributed app config; no settings switch.\nNot a signed installer or a proven FreeBSD runtime release.`);
  cp.execFileSync('tar',['-czf',output,'-C',root,basename],{stdio:'inherit'});
}
async function official(){
  const {packager}=require('@electron/packager');
  if(typeof packager!=='function')throw new Error('@electron/packager named export missing');
  const platform=target==='windows'?'win32':'linux';
  const paths=await packager({
    dir:appDir,
    out:path.join(root,'bundles'),
    name:'Nelvi Workspace',
    executableName:'nelvi-workspace',
    platform,arch,
    electronVersion:'44.5.0',
    appVersion:version.split('.').slice(0,3).join('.'),
    download:{cacheRoot:'/cache/electron'},
    icon:target==='windows'?path.join(appDir,'nelvi.ico'):undefined,
    asar:true,prune:true,overwrite:true,
    ignore:mode==='remote' ? [/^\/prepare-package\.mjs$/, /^\/renderer\//] : [/^\/prepare-package\.mjs$/]
  });
  const folder=paths[0];
  const binary=path.join(folder,target==='windows'?'nelvi-workspace.exe':'nelvi-workspace');
  if(!fs.existsSync(binary))throw new Error('Electron executable was not packaged');
  if(target==='linux') {
    fs.copyFileSync(path.join(appDir,'nelvi.png'),path.join(folder,'nelvi.png'));
    writeReadme(folder,`Nelvi Workspace ${version} (${mode}, Linux ${arch})\nRun: ./nelvi-workspace\nUnsigned developer archive. System libraries required by Electron must be present.`);
  } else {
    writeReadme(folder,`Nelvi Workspace ${version} (${mode}, Windows ${arch})\nRun: nelvi-workspace.exe\nUnsigned portable developer archive, not an installer.`);
  }
  // Give archive contents a stable root directory and preserve Linux permissions.
  const staging=path.join(root,basename);
  fs.renameSync(folder,staging);
  if(target==='windows')cp.execFileSync('zip',['-qry',output,basename],{cwd:root,stdio:'inherit'});
  else cp.execFileSync('tar',['-czf',output,'-C',root,basename],{stdio:'inherit'});
}
(target==='freebsd'?Promise.resolve().then(freebsd):official())
  .then(()=>console.log(`Native ${target} package created: ${output}`))
  .catch(err=>{console.error(err);process.exitCode=1});
