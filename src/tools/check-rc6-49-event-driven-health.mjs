import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m||`forbidden ${t}`)};


const health=read('backend/internal/server/service_health.go');
const manager=read('backend/internal/server/health_manager.go');
const server=read('backend/internal/server/server.go');
const files=read('backend/internal/server/files.go');
const workers=read('backend/internal/server/workers.go');
const runtime=read('backend/internal/server/runtime_provider_http.go');
const cfg=read('backend/internal/config/config.go');
const main=read('backend/cmd/nelvi/main.go');
const compose=read('../compose.yml');
const production=read('../docker/compose.production.yml');
const tests=read('backend/internal/server/service_health_test.go')+read('backend/internal/server/health_manager_test.go');

for(const token of ['healthSuspect','healthUnavailable','healthRecovering','func (m *healthManager) observeFailure','func (m *healthManager) run','func (m *healthManager) nextDeadline','func (m *healthManager) backoff'])
  need(manager,token,`event-driven health manager missing ${token}`);
need(manager,'time.NewTimer','recovery loop must sleep on the next retry deadline');
forbid(manager,'time.NewTicker','health recovery must not poll on a permanent ticker');

need(health,'readiness is a pure in-memory snapshot','readiness must be a cached snapshot');
need(health,'m.probeAll(context.Background())','startup establishes health exactly once');
need(health,'handleInternalHealthProbe','explicit authenticated deep probe missing');
need(server,'/_nelvi/internal/health/probe','server route for explicit health probe missing');
need(server,'s.health.run(stop)','health recovery manager must run with maintenance lifecycle');

for(const token of ['HealthRecoveryMinInterval','HealthRecoveryMaxInterval']) need(cfg,token,`config missing ${token}`);
for(const token of ['observeDependency("cluster"','observeDependency("eventBus"']) need(server,token,`server failure observation missing ${token}`);
for(const token of ['observeDependency("fileTransfers"','observeDependency("blobStore"']) need(files,token,`file data-plane health observation missing ${token}`);
need(workers,'observeDependency("jobQueue"','job queue health observation missing');
need(runtime,'observeDependency("runtimeRegistry"','runtime registry health observation missing');

need(main,'http.NewRequest(http.MethodHead, url, nil)','CLI healthcheck must use HEAD');
for(const source of [compose,production]){
  need(source,'NELVI_HEALTH_RECOVERY_MIN_INTERVAL','compose must expose recovery minimum backoff');
  need(source,'NELVI_HEALTH_RECOVERY_MAX_INTERVAL','compose must expose recovery maximum backoff');
  need(source,'test: ["CMD", "/app/nelvi", "healthcheck"]','compose must retain readiness-aware container health');
}

for(const token of ['TestRC649ReadyUsesCachedHealthWithoutDependencyProbe','TestRC649ExplicitHealthProbeIsActiveAndAuthenticated','TestRC649HealthManagerOnlyRecoversAfterFailureSignal'])
  need(tests,token,`RC6.49 regression test missing ${token}`);
console.log('Nelvi RC6.49 EVENT-DRIVEN HEALTH CHECK OK');
