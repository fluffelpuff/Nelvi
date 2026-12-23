import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{throw new Error(m)};
const read=p=>readFileSync(p,'utf8');
const must=(v,m)=>{if(!v)fail(m); console.log('OK ',m)};
const cfg=read('backend/internal/config/config.go');
for(const token of ['ServiceToken','ServiceTokenFile','HealthDependencyTimeout','ShutdownGracePeriod']) must(cfg.includes(token),`config exposes ${token}`);
for(const token of ['HealthRecoveryMinInterval','HealthRecoveryMaxInterval']) must(cfg.includes(token),`config exposes ${token}`);

const health=read('backend/internal/server/service_health.go');
for(const token of ['func (s *Server) BeginShutdown()','func (s *Server) handleLive','func (s *Server) handleReady','func (s *Server) handleInternalStatus','NelviService ','"degraded"','"not_ready"']) must(health.includes(token),`service health contract contains ${token}`);
must(health.includes('m.register("blobStore", false') && health.includes('m.register("eventBus", false'),'core feature dependencies can degrade without removing control-plane readiness');
must(health.includes('m.register("blobStore", true') && health.includes('m.register("fileTransfers", true'),'file-service data-plane dependencies remain hard readiness requirements');
must(health.includes('readiness is a pure in-memory snapshot'),'readiness does not actively probe dependencies');
must(health.includes('handleInternalHealthProbe'),'explicit authenticated deep-probe endpoint exists');

const server=read('backend/internal/server/server.go');
for(const route of ['/health/live','/health/ready','/_nelvi/internal/status']) must(server.includes(route),`server exposes ${route}`);
must(server.includes('/_nelvi/internal/health/probe'),'server exposes explicit deep health probe');
must(server.includes('event.consumer_interrupted') && server.includes('retry < 10*time.Second'),'event consumer retries after transient backend outages');
must(server.includes('node.Metadata = s.nodeHeartbeatMetadata()') && server.includes('func (s *Server) nodeHeartbeatMetadata()'),'cluster heartbeat metadata is role-aware');
must(server.includes('metadata["dataPlane"] = "files"') && server.includes('if s.jobs != nil') && server.includes('if s.locks != nil'),'file-service heartbeat never dereferences control-plane-only jobs/locks');

const main=read('backend/cmd/nelvi/main.go');
must(main.includes('app.BeginShutdown()') && main.includes('maintenanceDone'),'shutdown flips readiness and waits for maintenance');
must(main.includes('ShutdownGracePeriod'),'shutdown uses configured grace period');
must(main.includes('health/ready'),'CLI healthcheck targets readiness endpoint');
must(main.includes('http.MethodHead'),'CLI healthcheck reads readiness without response payload');

for(const file of ['backend/cmd/nelvi/eventbus.go','backend/cmd/nelvi/jobqueue.go']) {
  const source=read(file);
  must(source.includes('falling back'),`${file} defines Redis degradation fallback`);
}

// A distributed lock must never silently degrade: mutual exclusion would be lost.
must(read('backend/cmd/nelvi/locks.go').includes('redis lock service unavailable'),'a configured Redis lock service fails closed');

const compose=read('../compose.yml');
const production=read('../docker/compose.production.yml');
const envExample=read('../.env.example');
for(const variable of ['NELVI_POSTGRES_PASSWORD','NELVI_S3_ACCESS_KEY','NELVI_S3_SECRET_KEY','NELVI_SERVICE_TOKEN']) {
  must(compose.includes(`\${${variable}:?set `),`local compose requires ${variable}`);
  must(envExample.includes(`${variable}=`),`.env.example documents ${variable}`);
}
for(const variable of ['NELVI_POSTGRES_PASSWORD','NELVI_S3_ACCESS_KEY','NELVI_S3_SECRET_KEY','NELVI_SERVICE_TOKEN'])
  must(production.includes(`\${${variable}:?set `),`production compose requires ${variable}`);
for(const source of [compose,production]) {
  must(!source.includes('aistor') && !source.includes('minio/mc:') && !source.includes('minio/minio:'),'active compose does not depend on license-gated AIStor or withdrawn MinIO Docker Hub images');
  must(source.includes('rustfs/rustfs:1.0.0-rc.6') && source.includes('rustfs/rc:v0.1.36'),'active compose pins the bundled S3-compatible server/client images');
  must(source.includes('object-store:') && source.includes('object-store-init:'),'active compose uses provider-neutral object-store service names');
  must(source.includes('NELVI_SERVICE_TOKEN'),'compose passes separate service credential');
  must(source.includes('condition: service_healthy'),'compose uses readiness-aware startup conditions');
  must(source.includes('NELVI_LOCK_BACKEND: postgres'),'Redis is not the critical distributed lock dependency');
}
const coreBlock=production.slice(production.indexOf('  nelvi-core:'), production.indexOf('  nelvi-file-service:'));
must(compose.includes('NELVI_SECRETS_MASTER_KEY: "${NELVI_SECRETS_MASTER_KEY:?set '),'local compose requires the secrets master key');
must(compose.includes('condition: service_completed_successfully'),'file service waits for successful bucket initialization');
must(!coreBlock.includes('object-store-init:'),'core startup is not gated by object storage');
const frontendBlock=production.slice(production.indexOf('  nelvi-frontend:'));
must(frontendBlock.includes('nelvi-core:') && !frontendBlock.includes('nelvi-file-service:'),'frontend waits for core but not optional file data plane');

const nginx=read('../docker/frontend/nginx.conf');
must(nginx.includes('location ^~ /_nelvi/internal/') && nginx.includes('return 404'),'public gateway blocks internal service API');
must(nginx.includes('FILE_SERVICE_UNAVAILABLE') && nginx.includes('return 503'),'file-service proxy has a defined degraded response');
must(nginx.includes('resolver 127.0.0.11') && nginx.includes('$nelvi_file_service') && nginx.includes('$nelvi_core'),'gateway resolves Docker service endpoints at request time');
must(!nginx.includes('proxy_pass http://nelvi-file-service:8081;') && !nginx.includes('proxy_pass http://nelvi-core:8080;'),'gateway does not hard-resolve service endpoints during nginx startup');
for(const file of ['../docker/core/Dockerfile','../docker/file-service/Dockerfile']) must(read(file).includes('/health/ready'),`${file} healthcheck uses readiness`);
must(existsSync('backend/internal/server/service_health_test.go'),'service-contract health/auth regression tests exist');
console.log('\nNelvi RC6.2 SERVICE CONTRACTS CHECK OK');
