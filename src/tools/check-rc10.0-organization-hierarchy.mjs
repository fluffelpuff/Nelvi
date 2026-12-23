import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const expect = (value, message) => { if (!value) throw new Error(`RC10.0 contract failed: ${message}`); };
const version = read('../VERSION').trim();

const orgStore = read('backend/internal/store/organizations.go');
const store = read('backend/internal/store/store.go');
const iam = read('backend/internal/store/iam.go');
const server = read('backend/internal/server/organizations.go');
const identityServer = read('backend/internal/server/server.go');
const authz = read('backend/internal/authz/authz.go');
const models = read('frontend/src/app/core/nelvi.models.ts');
const usersUI = read('apps/users/ui/users.nxsh');
const orgUI = read('apps/organizations/ui/organizations.nxsh');
const plan = read('../.internal/documentation/archive/src/docs/NELVI-RC10-ORGANIZATION-MODEL-PLAN.md');
const architecture = read('../.internal/documentation/archive/docs/NELVI-ORGANIZATION-MODEL.md');

expect(orgStore.includes('ParentOrganizationID string `json:"parentOrganizationId,omitempty"`'), 'organization domain must persist parentOrganizationId');
expect(/HomeOrganizationID\s+string\s+`json:"homeOrganizationId,omitempty"`/.test(store), 'public user must expose homeOrganizationId separately from active organizationId');
expect(orgStore.includes('ensureSingleOrganizationAssignmentsLocked'), 'store open must normalize legacy multi-membership state');
expect(orgStore.includes('organizationInSubtreeLocked'), 'organization access must be resolved through ancestry');
expect(orgStore.includes('SetOrganizationAssignment'), 'single direct assignment operation must exist');
expect(!orgStore.includes('RemoveOrganizationMember') && !server.includes('organizations.members.remove'), 'direct assignment removal compatibility API must be absent');
expect(iam.includes('organizationAssignmentLocked(userID)'), 'auth sessions must start in the direct/home organization');
expect(orgStore.includes('liegt außerhalb des dem Benutzer zugeordneten Organisationsbaums'), 'session organization switching must reject parent/sibling branches');
expect(authz.includes('user.HomeOrganizationID'), 'organization-group authorization must inherit from the home organization');
expect(identityServer.includes('ORGANIZATION_REASSIGN_SOURCE_DENIED'), 'cross-branch reassignment must be denied for delegated organization admins');
expect(server.includes('CreateOrganizationUnder'), 'organization create API must support hierarchical creation');
expect(models.includes('parentOrganizationId?:string') && models.includes('homeOrganizationId?: string'), 'frontend contracts must expose hierarchy/home organization');
expect(!usersUI.includes('method="organizations.members.remove"') && !orgUI.includes('method="organizations.members.remove"'), 'managed UIs must no longer offer invalid unassignment actions');
expect(plan.includes('RC10.4 – Migration & Release Gate'), 'RC10 series must remain split into incremental versions');
expect(architecture.includes('exactly one **direct organization assignment**'), 'Organization Model architecture document must define the single-assignment invariant');

for (const dir of fs.readdirSync('apps')) {
  const manifestFile = `apps/${dir}/app.json`;
  if (!fs.existsSync(manifestFile)) continue;
  const manifest = JSON.parse(read(manifestFile));
  expect(manifest.version === version, `${dir} manifest version must match ${version}`);
}

console.log('RC10.0 organization hierarchy/single-assignment contract OK');
