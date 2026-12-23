import fs from 'node:fs';

const read = file => fs.readFileSync(file, 'utf8');
const expect = (value, message) => { if (!value) throw new Error(`RC10.1 contract failed: ${message}`); };
const version = read('../VERSION').trim();

const store = read('backend/internal/store/store.go');
const iamStore = read('backend/internal/store/iam.go');
const server = read('backend/internal/server/server.go');
const iamServer = read('backend/internal/server/iam.go');
const registry = read('backend/internal/server/method_registry.go');
const identityUI = read('apps/admin-center/ui/identity.nxsh');
const storeTests = read('backend/internal/store/organization_identity_workflow_test.go');
const serverTests = read('backend/internal/server/identity_organization_workflow_test.go');
const plan = read('../.internal/documentation/archive/src/docs/NELVI-RC10-ORGANIZATION-MODEL-PLAN.md');

expect(store.includes('CreateUserInOrganization'), 'human identity creation must support an atomic target organization');
expect(store.includes('s.data.OrganizationAssignments = append') && store.includes('out.HomeOrganizationID = organizationID'), 'human identity creation must persist the home assignment in the same mutation');
expect(iamStore.includes('CreateServiceAccountInOrganization'), 'service-account creation must support an atomic target organization');
expect(server.includes('OrganizationID       string   `json:"organizationId"`') && server.includes('OrganizationRole     string   `json:"organizationRole"`'), 'users.create must accept organization target and organization role');
expect(server.includes('case "users.organization.move"'), 'explicit user organization move API must exist');
expect(registry.includes('{Name: "users.organization.move"'), 'move API must be registered for app authorization');
expect(server.includes('ORGANIZATION_REASSIGN_SOURCE_DENIED'), 'move API must reject unmanaged source branches');
expect(iamServer.includes('CreateServiceAccountInOrganization') && iamServer.includes('targetOrganizationID'), 'service-account API must create directly in the selected organization');
expect(identityUI.includes('nelvi::TryMoveUserToOrganization(MoveUserToOrganizationRequest{userId: selected'), 'Admin Center must expose the explicit move workflow');
for (const call of ['TryCreateUser(CreateUserRequest{', 'TryMoveUserToOrganization(MoveUserToOrganizationRequest{', 'TryCreateServiceAccount(CreateServiceAccountRequest{'])
  expect(new RegExp(call.replace(/[({]/g, '\\$&') + '[^}]*organizationId: orgChoice').test(identityUI), `${call} must send the chosen target organization`);
expect(identityUI.includes('wanted = assignment.organizationId'), 'Admin Center must preselect the current direct assignment');
expect(storeTests.includes('TestCreateUserInOrganizationIsAtomicAndStartsSessionsAtHome') && storeTests.includes('TestCreateServiceAccountInOrganizationStartsInSelectedHome'), 'store tests must cover atomic human and service identity placement');
expect(serverTests.includes('TestUsersCreateTargetsOrganizationWithoutRootHop') && serverTests.includes('TestOrganizationManagerCreateAndMoveStayInsideManagedSubtree'), 'server tests must cover target creation and cross-branch move denial');
expect(plan.includes('## RC10.1 – Identity Move/Create Workflows ✅'), 'RC10 plan must mark RC10.1 complete');

for (const dir of fs.readdirSync('apps')) {
  const manifestFile = `apps/${dir}/app.json`;
  if (!fs.existsSync(manifestFile)) continue;
  const manifest = JSON.parse(read(manifestFile));
  expect(manifest.version === version, `${dir} manifest version must match ${version}`);
}

console.log('RC10.1 identity create/move workflow contract OK');
