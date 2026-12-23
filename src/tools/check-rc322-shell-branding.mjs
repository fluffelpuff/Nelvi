import { readFileSync } from 'node:fs';

const fail = message => { console.error(`ERROR  ${message}`); process.exit(1); };
const ok = message => console.log(`OK  ${message}`);
const read = file => readFileSync(file, 'utf8');
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };

const models = read('frontend/src/app/core/nelvi.models.ts');
for (const token of ['logoUrl: string', 'iconUrl: string', 'defaultTheme: NelviTheme', 'defaultBackgroundColor: string', 'NelviDistributionBrandingPayload']) need(models, token, `frontend branding model missing ${token}`);
ok('frontend branding model carries distribution logo/icon/defaults');

const platform = read('frontend/src/app/core/nelvi-client-platform.service.ts');
need(platform, 'serverHttpUrl(path: string)', 'desktop/web server HTTP URL derivation missing');
need(platform, "url.protocol === 'wss:' ? 'https:' : 'http:'", 'server HTTP URL does not follow websocket security');
const api = read('frontend/src/app/core/nelvi-core-api.service.ts');
if (api.includes('distributionBranding()')) fail('distribution branding still loaded over HTTP');
const compiled = read('frontend/src/app/nelvi-distribution-config.ts');
need(compiled,'NELVI_COMPILED_DISTRIBUTION','missing build-time distribution identity');
ok('distribution branding is embedded at build time without Core HTTP');

const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');
for (const token of ['this.loadDistributionBranding()', 'this.theme.apply(branding.defaultTheme, branding.defaultBackgroundColor', 'applyProductIdentity(branding)', "link[data-nelvi-distribution-icon]", "meta[name=theme-color]"]) need(runtime, token, `runtime branding application missing ${token}`);
if (runtime.includes("productName: 'Nelvi'")) fail('runtime still hard-codes the official product name as its branding fallback');
ok('runtime applies distribution identity before authentication and keeps the Core distribution-neutral');

const boot = read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html');
for (const token of ['runtime.branding().logoUrl', "runtime.locale.t('boot.preparing',{product:runtime.branding().productName})", "runtime.locale.t('boot.setupTitle',{product:runtime.branding().productName})"]) need(boot, token, `boot/login shell branding missing ${token}`);
const topbar = read('frontend/src/app/shell/topbar/nelvi-topbar.component.html');
need(topbar, 'runtime.branding().iconUrl', 'topbar does not consume distribution icon');
const menu = read('frontend/src/app/shell/start-menu/nelvi-start-menu.component.html');
need(menu, '{{runtime.branding().productName}}', 'start menu version does not use distribution product name');
need(menu, '{{versionLabel()}}', 'start menu does not render the runtime-aware version label');
if (menu.includes('runtime.branding().logoUrl')) fail('start menu duplicates the distribution logo instead of letting the taskbar start button own product identity');
const index = read('frontend/src/index.html');
if (/<title>\s*Nelvi\s*<\/title>/i.test(index) || /content:\s*["']Nelvi["']/.test(index)) fail('index.html still flashes the official product identity before distribution branding loads');
ok('boot, topbar, start menu and favicon consume distribution branding');

const server = read('backend/internal/server/server.go') + read('backend/internal/server/organization_branding.go');
for (const token of ['"logoUrl":', '"iconUrl":', '"defaultTheme":', '"defaultBackgroundColor":', 's.userSettingsFor(ctx, user)']) need(server, token, `bootstrap branding/default integration missing ${token}`);
const settings = read('backend/internal/store/store.go');
for (const token of ['SettingsWithDefaults', 'UpdateSettingsWithDefaults']) need(settings, token, `distribution-aware user settings missing ${token}`);
need(read('backend/internal/server/distribution_settings_test.go'), 'TestDistributionPresentationDefaultsYieldToUserPreferences', 'distribution defaults/user override regression missing');
ok('distribution defaults are used only until explicit user preferences exist');

const visibleFrontend = [
  'frontend/src/app/shell/boot/nelvi-boot-screen.component.html',
  'frontend/src/app/shell/start-menu/nelvi-start-menu.component.html',
  'frontend/src/app/core/nelvi-runtime.service.ts',
  'frontend/src/app/core/nelvi-websocket.service.ts',
  'frontend/src/main.ts'
].map(read).join('\n');
if (/['"`]([^'"`]*\bNELVI\b[^'"`]*)['"`]/.test(visibleFrontend)) fail('human-facing frontend strings still use NELVI instead of Nelvi');
ok('human-facing frontend naming uses Nelvi; technical NELVI_* identifiers remain untouched');

ok('organization branding and final image cleanup remain deferred');

console.log('\nNelvi 1.0 RC3.2.2 SHELL DISTRIBUTION BRANDING CHECK OK');
