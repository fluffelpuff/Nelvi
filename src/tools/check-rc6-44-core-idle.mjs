import { readFileSync, readdirSync } from 'node:fs';

const read = p => readFileSync(p, 'utf8');
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s, t, m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };
const forbid = (s, t, m) => { if (s.includes(t)) fail(m || `forbidden ${t}`); };


const scheduler = read('backend/internal/server/nar_scheduler.go');
for (const token of [
  'func (s *Server) loadNARScheduleDefinitions()',
  'func (s *Server) refreshNARScheduleIndex()',
  'narScheduleReady',
  'narEventWorkers',
  'narScheduleWake',
  'func (s *Server) narEventWorkerDefinitions()',
  'func nextNARScheduleDeadline(',
  'nar.NextCronMatch(',
  'timer = time.NewTimer(delay)',
  'case <-s.narScheduleWake:'
]) need(scheduler + read('backend/internal/server/server.go'), token, `NAR idle scheduler contract missing ${token}`);
forbid(scheduler, 'time.NewTicker(time.Second)', 'NAR scheduler returned to one-second full scans');

const tickStart = scheduler.indexOf('func (s *Server) tickNARScheduler(');
const runStart = scheduler.indexOf('func (s *Server) runNARScheduler(', tickStart);
if (tickStart < 0 || runStart < 0) fail('cannot isolate NAR scheduler tick body');
forbid(scheduler.slice(tickStart, runStart), 'loadNARScheduleDefinitions(', 'scheduler tick bypasses the cached schedule index');

const services = read('backend/internal/serviceruntime/manager.go');
for (const token of [
  'func (m *Manager) nextDeadline()',
  'deadlineWake chan struct{}',
  'timer = time.NewTimer(delay)',
  'case <-m.deadlineWake:',
  'case <-m.wake:'
]) need(services, token, `service deadline scheduler contract missing ${token}`);
const runServicesStart = services.indexOf('func (m *Manager) Run(');
const statusStart = services.indexOf('func (m *Manager) Status(', runServicesStart);
if (runServicesStart < 0 || statusStart < 0) fail('cannot isolate service runtime Run body');
const runServices = services.slice(runServicesStart, statusStart);
forbid(runServices, 'time.NewTicker(', 'service runtime Run still uses permanent polling tickers');

const server = read('backend/internal/server/server.go');
forbid(server, 'broadcast("runtime.status"', 'global periodic runtime.status broadcast is still present');
need(server, 'case "system.activity.snapshot":', 'system activity snapshot endpoint missing');

const systemUI = readdirSync('apps/admin-center/ui').filter(name => name.endsWith('.nxsh')).map(name => read(`apps/admin-center/ui/${name}`)).join('\n');
forbid(systemUI, 'runtime.status', 'System app still depends on global runtime.status replacement events');
need(systemUI, 'nelvi::TrySystemActivity()', 'System app lost its snapshot source');

const narServer = read('backend/internal/server/nar.go');
for (const token of ['func (s *Server) wakeRuntimeScopes()', 's.services.Wake()', 's.signalNARScheduler()', 's.refreshNARScheduleIndex()']) {
  need(narServer, token, `runtime wake contract missing ${token}`);
}

const organizations = read('backend/internal/server/organizations.go');
need(organizations, 's.wakeRuntimeScopes()', 'organization mutations do not wake scoped runtimes');

const smoke = read('tools/check-websocket-smoke.mjs');
forbid(smoke, "message.topic === 'runtime.status'", 'WebSocket smoke still waits for periodic runtime.status');

console.log('Nelvi RC6.44 CORE IDLE CHECK OK');
