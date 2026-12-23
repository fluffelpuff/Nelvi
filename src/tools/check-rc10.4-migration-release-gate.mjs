import fs from 'node:fs';
import path from 'node:path';

const read = file => fs.readFileSync(file, 'utf8');
const expect = (value, message) => { if (!value) throw new Error(`RC10.4 contract failed: ${message}`); };
const version = read('../VERSION').trim();

const store = read('backend/internal/store/store.go');
const organizations = read('backend/internal/store/organizations.go');
const persistence = read('backend/internal/persistence/contracts.go');
const postgres = read('backend/internal/postgresstate/backend.go');
const registry = read('backend/internal/server/method_registry.go');
const orgServer = read('backend/internal/server/organizations.go');
const userServer = read('backend/internal/server/server.go');
const usersUI = read('apps/users/ui/users.nxsh');
const adminUI = fs.readdirSync('apps/admin-center/ui').filter(name => name.endsWith('.nxsh')).map(name => read(`apps/admin-center/ui/${name}`)).join('\n');
const organizationsUI = read('apps/organizations/ui/organizations.nxsh');
const migrationTests = read('backend/internal/store/organization_migration_test.go');
const matrixTests = read('backend/internal/server/organization_authorization_matrix_test.go');
const model = read('../.internal/documentation/archive/docs/NELVI-ORGANIZATION-MODEL.md');
const plan = read('../.internal/documentation/archive/src/docs/NELVI-RC10-ORGANIZATION-MODEL-PLAN.md');

expect(/OrganizationAssignments\s+\[\]OrganizationAssignment\s+`json:"organizationAssignments,omitempty"`/.test(store), 'canonical state must persist organizationAssignments');
expect(store.includes('OrganizationMemberships []OrganizationAssignment `json:"organizationMemberships"`'), 'legacy state field must remain load-only compatible');
expect(store.includes('legacyOrganizationAssignmentRecords'), 'legacy import count must be tracked');
expect(organizations.includes('type OrganizationMigrationReport struct') && organizations.includes('OrganizationMigrationReport(ctx context.Context) (OrganizationMigrationReport, error)'), 'migration diagnostics must be exposed by the store');
for (const token of ['DuplicateAssignmentsCollapsed','InvalidAssignmentsRemoved','MissingAssignmentsCreated','DisabledAssignmentsReactivated','SessionsRehomed','assignmentMigrationBetter']) {
  expect(organizations.includes(token), `migration diagnostic/determinism missing ${token}`);
}
expect(persistence.includes('OrganizationMigrationReport(ctx context.Context) (store.OrganizationMigrationReport, error)'), 'persistence contract must expose migration diagnostics');

expect(Number(/\bSchemaVersion\s*=\s*(\d+)/.exec(postgres)?.[1]) >= 4, 'PostgreSQL schema must include the assignment projection migration');
expect(postgres.includes('nelvi_organization_assignments') && postgres.includes('user_id text PRIMARY KEY'), 'PostgreSQL assignment projection must enforce one row per identity');
expect(postgres.includes('DROP TABLE IF EXISTS nelvi_organization_memberships'), 'legacy membership projection must be retired');
expect(postgres.includes('doc["organizationAssignments"]'), 'PostgreSQL projection must consume canonical assignment state');

for (const oldMethod of ['organizations.members.list','organizations.members.add','organizations.members.update','organizations.members.remove']) {
  expect(!registry.includes(`Name: "${oldMethod}"`), `legacy registry method remains: ${oldMethod}`);
  expect(!orgServer.includes(`case "${oldMethod}"`), `legacy organization handler remains: ${oldMethod}`);
  expect(!usersUI.includes(oldMethod) && !organizationsUI.includes(oldMethod), `managed app still calls ${oldMethod}`);
}
expect(registry.includes('{Name: "organizations.assignments.list"') && orgServer.includes('case "organizations.assignments.list"'), 'canonical assignment list API missing');
expect(registry.includes('{Name: "organizations.migration.report"') && orgServer.includes('case "organizations.migration.report"'), 'migration report API missing');
expect(orgServer.includes('strings.TrimSpace(user.HomeOrganizationID) != store.DefaultOrganizationID'), 'migration report must be root-home restricted');
expect(userServer.includes('case "users.organization.move"') && userServer.includes('GroupIDsText') && userServer.includes('SetOrganizationAssignment'), 'canonical reassignment API must support role/group updates');
expect(adminUI.includes('nelvi::TryMoveUserToOrganization') && organizationsUI.includes('nelvi::TryMoveUserToOrganization'), 'organization UIs must use the canonical move/assignment API');
expect(adminUI.includes('nelvi::TryListOrganizationAssignments'), 'Admin Center must load canonical organization assignments');

for (const name of ['TestRC104LegacyOrganizationAssignmentFieldMigratesAndReports','TestRC104LegacyDuplicateCollapseIsDeterministic']) {
  expect(migrationTests.includes(name), `migration test missing ${name}`);
}
for (const name of ['TestRC104OrganizationAuthorizationMatrix','TestRC104MigrationReportIsRootTechnicalOnly']) {
  expect(matrixTests.includes(name), `authorization/release test missing ${name}`);
}
for (const role of ['root-admin','branch-manager','branch-member','branch-technical']) {
  expect(matrixTests.includes(role), `authorization matrix missing ${role}`);
}
expect(model.includes('Migration diagnostics and compatibility boundary') && model.includes('organizations.assignments.list'), 'organization model must document RC10.4 migration/compatibility boundary');
expect(plan.includes('## RC10.4 – Migration & Release Gate ✅'), 'RC10 plan must mark RC10.4 complete');

// The final organization model intentionally has no obsolete generation suffix in product/source naming.
const scanRoots = ['../docs/entrypoints/README.md','../docs/entrypoints/RELEASE.md','../docs','docs','backend','frontend','apps','tools'];
const legacyGenerationSuffix = `v${2}`;
const offenderPattern = new RegExp(`(organization|organisation)[^\\n]{0,80}\\b${legacyGenerationSuffix}\\b|\\b${legacyGenerationSuffix}\\b[^\\n]{0,80}(organization|organisation)`, 'i');
const offenders = [];
const scan = target => {
  const stat = fs.statSync(target);
  if (stat.isDirectory()) {
    for (const name of fs.readdirSync(target)) scan(path.join(target,name));
    return;
  }
  if (/\.(?:png|jpg|jpeg|webp|ico|napp|zip|gz|woff2?)$/i.test(target)) return;
  const normalized = target.replaceAll('\\','/');
  if (offenderPattern.test(normalized)) offenders.push(`${normalized} (filename)`);
  let content;
  try { content = read(target); } catch { return; }
  if (offenderPattern.test(content)) offenders.push(normalized);
};
for (const root of scanRoots) if (fs.existsSync(root)) scan(root);
expect(offenders.length === 0, `obsolete organization generation suffix remains: ${offenders.join(', ')}`);

const distribution = JSON.parse(read('distributions/nelvi/distribution.json'));
const assembled = JSON.parse(read('dist-distribution/image/distribution.json'));
expect(distribution.version === version && assembled.version === version, 'source/assembled full distribution must match current VERSION');
for (const dir of fs.readdirSync('apps')) {
  const file = `apps/${dir}/app.json`;
  if (!fs.existsSync(file)) continue;
  expect(JSON.parse(read(file)).version === version, `${dir} manifest version must match ${version}`);
}

console.log('RC10.4 migration/release gate OK');
