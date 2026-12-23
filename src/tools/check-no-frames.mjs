/**
 * SYSTEM-WIDE NO-FRAME ARCHITECTURE CONTRACT.
 * Applies to Workspace, Compose, apps, public pages, and distribution runtime.
 * Production source scanner: Docker frontend scope is independent from backend.
 * DO NOT disable to restore the removed embedded-frame architecture.
 */
import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';

export const prohibited = [
  { name: 'embedded frame markup', pattern: /<\s*\/?\s*(?:iframe|frame|frameset|webview|embed|object)\b(?=\s|>|\/)/i },
  { name: 'dynamic frame creation', pattern: /(?:createElement|createElementNS)\s*\([\s\S]{0,180}?['"`]\s*(?:iframe|frame|frameset|webview)\s*['"`]/i },
  { name: 'DOM frame access', pattern: /\b(?:HTMLIFrameElement|HTMLFrameElement|HTMLFrameSetElement|srcdoc)\b/i },
  { name: 'frame origin permission', pattern: /\b(?:frame-ancestors|frame-src)\s+(?!'none'(?:[\s;"']|$))[^;"\n]+/i },
  { name: 'legacy runner runtime', pattern: /(?:compose-embed-origin-config|compose-embed-csp|NELVI_COMPOSE_TRUSTED_ORIGINS|NELVI_COMPOSE_APP_ORIGIN|nelvi-compose-embedded-app)/i },
];
// This is the ONLY potentially frame-bearing HTML file in the trusted Workspace
// shell. No file in apps/, Compose or desktop can be exempted.
const systemHostTemplate = 'frontend/src/app/shell/system-surface/nelvi-system-surface-host.component.html';
export function checkSource(source, filename) {
  const violations=[];
  const trustedTemplate = filename.replaceAll('\\','/') === systemHostTemplate;
  const workspaceHeaders = ['../docker/frontend/security-headers.conf','../docker/frontend/nexa-location.conf'].includes(filename.replaceAll('\\','/'));
  // The only policy exception is the exact Nginx variable bound to the
  // operator-configured Surface hostname. Replace just that one directive
  // before applying ALL normal prohibitions (no broad file-level bypass).
  let checked = workspaceHeaders ? source.replace('frame-src $nelvi_system_ui_frame_source', "frame-src 'none'") : source;
  // A TypeScript type argument such as Set<object> is not markup. A real
  // <object> element is still caught through its closing tag or attributes.
  if (filename.endsWith('.ts')) checked = checked.replace(/(?<=[\w$])<object>/g, '');
  for (const rule of prohibited) {
    if (trustedTemplate && rule.name === 'embedded frame markup') continue;
    if (rule.pattern.test(checked)) violations.push(`${filename}: ${rule.name}`);
  }
  if (workspaceHeaders && (!source.includes('frame-src $nelvi_system_ui_frame_source') || !source.includes("form-action $nelvi_system_ui_form_sources"))) violations.push('Workspace Surface CSP binding missing');
  if (trustedTemplate) {
    const frames=[...source.matchAll(/<\s*iframe\b[^>]*>/gi)];
    if (frames.length>1 || frames.some(([tag]) => !/\[src\]\s*=\s*"trustedSurfaceUrl"/.test(tag) || !/\bsandbox(?:\s*=|\s|>)/i.test(tag) || /\s(?:src|srcdoc)\s*=|\[srcdoc\]/i.test(tag))) {
      violations.push(`${filename}: system host permits only one Core-authorized iframe [src] binding`);
    }
    if (/<\s*\/\s*(?:frame|frameset|webview|object|embed)\b/i.test(source) || /<\s*(?:frame|frameset|webview|object|embed)\b/i.test(source)) {
      violations.push(`${filename}: only iframe is permitted in trusted host`);
    }
  }
  return violations;
}
function filesUnder(dir,extensions) {
  if(!existsSync(dir))return [];
  const results=[];
  for(const entry of readdirSync(dir,{withFileTypes:true})){
    const name=join(dir,entry.name);
    if(entry.isDirectory()) results.push(...filesUnder(name,extensions));
    else if(entry.isFile() && extensions.some(ext=>entry.name.endsWith(ext)) && !/(?:_test\.go|\.spec\.ts)$/.test(entry.name)) results.push(name);
  }
  return results;
}
function checkGate(frontendOnly) {
  // Full checks use the cwd=src, never assume backend in the frontend Docker stage.
  const codeExt=['.ts','.tsx','.js','.mjs','.html','.nxsh','.go','.css','.scss'];
  const codePaths=[...filesUnder('frontend/src',codeExt), ...filesUnder('apps',codeExt)];
  if(!frontendOnly){
    codePaths.push(...filesUnder('compose/src',codeExt), ...filesUnder('backend',codeExt));
    codePaths.push(...filesUnder('../docker',['Dockerfile','.conf','.yml','.yaml','.sh']));
    codePaths.push(...filesUnder('desktop',['.ts','.js','.mjs','.html']));
    codePaths.push(...filesUnder('../ndk',['.nxsh','.js','.html','.go']).filter(name=>!name.replaceAll('\\','/').startsWith('../ndk/internal/preview/web/')));
    for(const config of ['../compose.yml','../.env.example']) if(existsSync(config))codePaths.push(config);
  } else {
    if(!existsSync('tools/frontend.Dockerfile'))throw Error('frontend Dockerfile contract missing from isolated COPY scope');
    codePaths.push('tools/frontend.Dockerfile');
  }
  for(const core of ['frontend/src/main.ts','frontend/src/app/app.config.ts'])if(!existsSync(core))throw Error(`mandatory no-frame source missing: ${core}`);
  if(!frontendOnly)for(const core of ['compose/src/app/compose-app-mount.component.ts','backend/internal/compose/host_routing.go','../docker/frontend/nginx.conf'])if(!existsSync(core))throw Error(`mandatory no-frame source missing: ${core}`);
  const violations=codePaths.flatMap(name=>checkSource(readFileSync(name,'utf8'),name));
  const main=readFileSync('frontend/src/main.ts','utf8');
  if(!main.includes('bootstrapApplication(AppComponent, appConfig)'))violations.push('frontend/src/main.ts: expected only Workspace bootstrap');
  if(!frontendOnly){
    const nginx=readFileSync('../docker/frontend/nginx.conf','utf8');
    if(!/location\s*=\s*\/_nelvi\/compose\/embed\s*\{\s*return 404;\s*\}/.test(nginx))violations.push('nginx: removed runner URL must return 404');
    const publicCsp=readFileSync('backend/internal/compose/public_server.go','utf8');
    if(!publicCsp.includes("frame-src 'none'")||!publicCsp.includes("frame-ancestors 'none'"))violations.push('compose public CSP must deny all frames');
  }
  if(violations.length)throw Error('NEVER USE IFRAMES IN NELVI:\n'+violations.join('\n'));
  console.log(`PASS no-frame architectural gate (${frontendOnly?'Docker frontend sources':'all production sources'}, ${codePaths.length} files)`);
}
const asScript = process.argv[1] && process.argv[1].replaceAll('\\','/').endsWith('check-no-frames.mjs');
if(asScript){
  if(process.argv.includes('--self-test')){
    for(const injected of [
      '<iframe src="/">', '<FRAMESET>', '<webview src="x">', '<object data="x">',
      "document.createElement('iframe')", 'document.createElement( "frame" )',
      'const f: HTMLIFrameElement = x', 'srcdoc="some html"',
      'frame-src https://example.org', "frame-ancestors 'self'", 'NELVI_COMPOSE_TRUSTED_ORIGINS=x',
      'nelvi-compose-embedded-app'
    ]) assert.ok(checkSource(injected,'mutant').length,`gate missed: ${injected}`);
    for(const safe of ["frame-src 'none'; frame-ancestors 'none'", 'native component'])assert.equal(checkSource(safe,'safe').length,0);
    assert.equal(checkSource('<iframe [src]="trustedSurfaceUrl" sandbox="allow-scripts"></iframe>',systemHostTemplate).length,0);
    for(const unsafe of ['<iframe src="https://evil.example"></iframe>', '<iframe srcdoc="x"></iframe>', '<iframe [src]="trustedSurfaceUrl"></iframe>', '<iframe [src]="trustedSurfaceUrl" sandbox="allow-scripts"></iframe><iframe [src]="trustedSurfaceUrl" sandbox="allow-scripts"></iframe>']) assert.ok(checkSource(unsafe,systemHostTemplate).length);
    assert.ok(checkSource('<iframe [src]="trustedSurfaceUrl"></iframe>','apps/evil/evil.html').length);
    const workspacePolicy = "frame-ancestors 'none'; form-action $nelvi_system_ui_form_sources; frame-src $nelvi_system_ui_frame_source";
    assert.equal(checkSource(workspacePolicy,'../docker/frontend/security-headers.conf').length,0);
    assert.ok(checkSource(workspacePolicy+"; frame-src https://evil.test",'../docker/frontend/security-headers.conf').length);
    assert.equal(checkSource('new Set<object>();','safe.ts').length,0);
    for(const injected of ['const t = "a<object></object>"', 'const t = "<object data=x>"']) assert.ok(checkSource(injected,'mutant.ts').length,`gate missed: ${injected}`);
    console.log('PASS no-frame gate mutation/self-tests');
  }
  checkGate(process.argv.includes('--frontend-only'));
}
