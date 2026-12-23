import fs from 'node:fs';

const read = p => fs.readFileSync(p, 'utf8');
const fail = message => { throw new Error(`RC7.3 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const protocol = read('backend/internal/protocol/protocol.go');
const server = read('backend/internal/server/server.go');
const workspaceServer = read('backend/internal/server/workspace_sessions.go');
const lease = read('backend/internal/workspace/lease_manager.go');
const frontendWs = read('frontend/src/app/core/nelvi-websocket.service.ts');
const runtime = read('frontend/src/app/core/nelvi-runtime.service.ts');

expect(protocol.includes('type WorkspaceResume struct'), 'workspace resume protocol contract missing');
expect(protocol.includes('Workspace       *WorkspaceResume'), 'hello.resume does not carry workspace proof');
expect(protocol.includes('Workspace    WorkspaceContext'), 'welcome workspace context missing');
expect(server.includes('workspaceHandshakeContext'), 'handshake is not connected to workspace lease reattach');
expect(server.includes('renewClientWorkspace(c)'), 'heartbeat ACK does not drive lease renewal');
expect(workspaceServer.includes('RenewOnHeartbeat') || workspaceServer.includes('RenewIfDue'), 'existing heartbeat ACK path is not using LeaseManager lease renewal');
expect(!workspaceServer.includes('time.NewTicker'), 'workspace protocol integration must not add a ticker');
expect(lease.includes('GetSession'), 'lease attach must use metadata-only session authorization');
expect(frontendWs.includes("WORKSPACE_RESUME_KEY = 'nelvi.workspace.resume'"), 'browser reconnect proof is not persisted per client instance');
expect(frontendWs.includes('workspace: this.workspaceResumePayload()'), 'hello does not send workspace resume proof');
expect(runtime.includes("'workspace.session.create'"), 'runtime does not establish a workspace after authentication');
expect(workspaceServer.includes('APP_WORKSPACE_CONTROL_DENIED'), 'apps must not control the shell WorkspaceSession directly');

console.log('RC7.3 workspace protocol contract OK');
