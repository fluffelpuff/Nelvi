**English** · [Deutsch](ORGANIZATIONS.de.md) · [简体中文](ORGANIZATIONS.zh-CN.md)

# Nelvi 1.0.0 – Organization and tenant model

## Direct assignment

Every human or technical identity has **exactly one direct organization assignment** (home organization). It can work in its own active organization and – with a valid release – in **subordinate** organizations. Parent, sibling and unrelated branches are not reachable automatically.

The system root has the identifier `org-default`. A system administrator whose direct assignment is there can in principle reach the subordinate organizations. The administrator status of a user with a different home organization does **not** extend that user's tenant boundary upwards.

## Active organization

The current organization is kept in the session context. The data areas of files, secrets, entities, jobs and notifications are bound to the active tenant. Access to data of another permitted subordinate organization therefore requires an explicit context switch – mere visibility in the organization tree is no global data access.

## Organization change and moving users

The direct assignment is replaced when a user is moved; there is no regular parallel multiple assignment. The move logic protects special cases of organization administrators and aligns active sessions with the new permission scope. Historical workspace sessions from previously reachable tenants are not silently carried over into another tenant.

Organization-based app visibility also depends on app installation, activation, organization assignments, audiences and launch permissions.

Source reference (internal monorepo): `src/backend/internal/store/organizations.go`, `src/backend/internal/server/organizations.go`, `src/backend/internal/server/organization_app_audience_test.go`.
