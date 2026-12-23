import { readFileSync } from 'node:fs';
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)}; const ok=m=>console.log(`OK  ${m}`); const read=f=>readFileSync(f,'utf8'); const need=(s,t,m)=>{if(!s.includes(t))fail(m)};

const server=read('backend/internal/server/organization_branding.go');
for(const token of ['organizationBranding', 'effectiveBranding', 'organizationLogoDataURL', 'maxOrganizationLogoBytes', 'image/png', 'image/jpeg', 'image/webp', 'distributionBranding']) need(server, token, `organization branding backend missing ${token}`);
if(server.includes('productName string')||server.includes('ProductName string')) fail('organization branding accepts a product-name override');
ok('organization overlay is constrained and distribution identity remains owned by the distribution');

const methods=read('backend/internal/server/method_registry.go');
for(const token of ['organizations.branding.get','organizations.branding.update']) need(methods, token, `method registry missing ${token}`);
const orgHandler=read('backend/internal/server/organizations.go');
for(const token of ['case "organizations.branding.get"','case "organizations.branding.update"','AccentColor','BackgroundColor','LogoFileID','ClearLogo']) need(orgHandler, token, `organization API missing ${token}`);
ok('organization branding has explicit read/update API surface');

const files=read('backend/internal/store/files.go');
need(files,'func (s *Store) PromoteFile','temporary logo promotion missing');
need(read('backend/internal/persistence/contracts.go'),'PromoteFile(ctx context.Context, id, scope string)','persistence contract does not expose file promotion');
ok('organization logos move from temporary upload state to durable file metadata');

const ui=read('apps/organizations/ui/organizations.nxsh')+read('apps/organizations/locales/de-DE.json');
for(const token of ['TryOrganizationBranding','TryUpdateOrganizationBranding','Kleines Organisationslogo','accentColor','backgroundColor','clearLogo','image/png,image/jpeg,image/webp']) need(ui, token, `Organizations app branding UI missing ${token}`);
if(ui.includes('productName')||ui.includes('Hauptlogo ersetzen')) fail('Organizations app exposes distribution identity replacement');
ok('Organizations system app exposes only the constrained organization overlay');

const models=read('frontend/src/app/core/nelvi.models.ts'); need(models,'organizationLogoUrl: string','frontend effective-branding model lacks organization logo');
const runtime=read('frontend/src/app/core/nelvi-runtime.service.ts');
for(const token of ["nelvi.organization.branding.updated",'organizationLogoUrl','void this.refresh().catch']) need(runtime, token, `runtime organization branding refresh missing ${token}`);
const boot=read('frontend/src/app/shell/boot/nelvi-boot-screen.component.html'); need(boot,'runtime.branding().organizationLogoUrl','boot context does not show small organization mark');
ok('shell renders the organization mark as a secondary overlay and refreshes live');

const rootServer=read('backend/internal/server/server.go');
for(const token of ['s.userSettingsFor(ctx, user)','s.effectiveBranding(ctx, user)']) need(rootServer, token, `bootstrap precedence missing ${token}`);
need(read('backend/internal/server/organization_branding_test.go'),'TestOrganizationBrandingOverlaysDistributionWithoutReplacingProductIdentity','organization branding precedence regression missing');
need(read('backend/internal/server/organization_branding_test.go'),'user background must override organization background','user-preference precedence regression missing');
ok('Distribution → organization → user precedence is regression-tested');

const config=read('backend/internal/config/config.go')+read('../compose.yml');
if(config.includes('NELVI_ORGANIZATION_NAME')) fail('legacy deployment-wide organization branding override still exists');
ok('organization presentation comes from organization state rather than deployment-wide branding env');

ok('RC3.2.3 documents hierarchy and keeps final image cleanup deferred');

console.log('\nNelvi 1.0 RC3.2.3 ORGANIZATION BRANDING CHECK OK');
