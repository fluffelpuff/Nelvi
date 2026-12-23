import fs from 'node:fs';
const read = file => fs.readFileSync(file,'utf8');
const expect = (value,message)=>{if(!value)throw new Error(`RC10.3 contract failed: ${message}`);};
const version=read('../VERSION').trim();

const organizations=read('backend/internal/server/organizations.go');
const server=read('backend/internal/server/server.go');
const iam=read('backend/internal/server/iam.go');
const settings=read('backend/internal/server/settings.go');
const runtime=read('backend/internal/server/runtime_provider.go');
const services=read('backend/internal/server/services.go');
const activity=read('backend/internal/server/system_activity.go');
const hostOrganizations=read('backend/internal/server/workspace_domains.go');
const files=read('backend/internal/server/files.go');
const entities=read('backend/internal/server/core_model.go');
const secrets=read('backend/internal/server/secrets.go');
const workers=read('backend/internal/server/workers.go');
const notifications=read('backend/internal/server/notifications.go');
const workspaceSessions=read('backend/internal/server/workspace_sessions.go');
const workspaceLease=read('backend/internal/workspace/lease_manager.go');
const tests=read('backend/internal/server/scope_hardening_test.go')+read('backend/internal/server/workspace_sessions_test.go');
const plan=read('../.internal/documentation/archive/src/docs/NELVI-RC10-ORGANIZATION-MODEL-PLAN.md');
const model=read('../.internal/documentation/archive/docs/NELVI-ORGANIZATION-MODEL.md');

expect(organizations.includes('func (s *Server) organizationScopeAllowed') && organizations.includes('func (s *Server) principalScopeAllowed'),'central organization/principal scope helpers missing');
expect(organizations.includes('s.workspaceHostOrganizations(rc.Context, rc.client.workspaceHost, user.ID)') && hostOrganizations.includes('s.store.ListUserOrganizations(ctx, userID)'),'organization list must derive from the caller home subtree');
expect(!organizations.includes('if technicalAdmin(user) {\n\t\t\titems = s.store.ListOrganizations()'),'technical admin must not restore global organization listing');
expect(server.includes('s.principalScopeAllowed(rc.Context, user, item.ID)'),'user listing must be subtree filtered');
for(const token of ['sessions.list','service-accounts.list','tokens.list','s.principalScopeAllowed(rc.Context, user']) expect(iam.includes(token),`IAM scope hardening missing ${token}`);
expect(settings.includes('s.organizationScopeAllowed(context.Background(), user, ownerID)'),'organization settings target must respect tree scope');
expect(runtime.includes('runtimeSessionsInScope') && runtime.includes('s.organizationScopeAllowed(ctx, user, session.OrganizationID)'),'runtime sessions must be subtree filtered');
expect(services.includes('serviceStatusForUser') && services.includes('serviceInstanceForUser'),'NAR service instances must be scope filtered');
expect(activity.includes('sessions, err = s.runtimeSessionsInScope(ctx, user, sessions)'),'system activity must not leak foreign runtime sessions');

// Data-plane resources deliberately remain exact-active-tenant rather than
// becoming descendant-wide scans merely because the caller is privileged.
expect(files.includes('item.OrganizationID != "" && item.OrganizationID != user.OrganizationID'),'files must remain exact active-organization resources');
expect(entities.includes('ListEntitiesForOrganization(ctx, user.OrganizationID'),'entities must query the active organization only');
expect(secrets.includes('ListForOrganization(rc.Context, user.OrganizationID)'),'secrets must query the active organization only');
expect(workers.includes('ListForOrganization(rc, user.OrganizationID') && workers.includes('GetForOrganization(rc, user.OrganizationID'),'jobs must remain exact active-organization resources');
expect(notifications.includes('ListNotificationPage(rc, user.ID, user.OrganizationID') && notifications.includes('MarkAllNotificationsRead(rc.Context, user.ID, user.OrganizationID'),'notifications must remain exact user + active-organization resources');

// Historical workspace recovery is quarantine, never cross-tenant rehoming.
expect(workspaceSessions.includes('ListRecoverable(rc.Context, user.ID, user.OrganizationID)'),'workspace restore options must be current-tenant only');
expect(workspaceLease.includes('current.UserID != strings.TrimSpace(claim.UserID) || current.OrganizationID != strings.TrimSpace(claim.OrganizationID)'),'workspace lease claim must enforce user + organization boundary');
expect(tests.includes('TestWorkspaceAttachEnforcesOrganizationBoundary') && tests.includes('TestWorkspaceRestoreOptionsSeparateLockedAndRecoverableSessions'),'workspace quarantine boundary tests missing');

for(const name of ['TestPlatformAdminRoleDoesNotBypassOrganizationTree','TestScopeHelpersRejectSiblingRuntimeAndSettingsTargets','TestRuntimeStatusForScopedPlatformAdminUsesActiveOrganization']) expect(tests.includes(name),`scope test missing ${name}`);
expect(plan.includes('## RC10.3 – Scope Hardening ✅'),'RC10 plan must mark RC10.3 complete');
expect(model.includes('Privilege does not widen tenant scope') && model.includes('quarantined in their original tenant'),'organization model must document scope and workspace quarantine policy');
for(const dir of fs.readdirSync('apps')){const file=`apps/${dir}/app.json`;if(!fs.existsSync(file))continue;expect(JSON.parse(read(file)).version===version,`${dir} manifest version must match ${version}`);}
console.log('RC10.3 scope hardening contract OK');
