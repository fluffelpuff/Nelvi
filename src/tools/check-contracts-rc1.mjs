import { existsSync, readFileSync } from 'node:fs';
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const ok = m => console.log(`OK  ${m}`);
const read = f => readFileSync(f, 'utf8');
const need = (file, tokens) => {
  if (!existsSync(file)) fail(`missing ${file}`);
  const text = read(file);
  for (const token of tokens) if (!text.includes(token)) fail(`${file} missing contract token: ${token}`);
};

need('backend/internal/protocol/protocol.go', ['nelvi/1']);
need('backend/internal/persistence/contracts.go', ['type OrganizationStore interface', 'type FileMetadataStore interface', 'type TransactionManager interface']);
need('backend/internal/filestore/blob.go', ['type BlobStore interface']);
need('backend/internal/eventbus/eventbus.go', ['type Bus interface']);
need('backend/internal/jobqueue/jobqueue.go', ['type Queue interface']);
need('backend/internal/lockservice/lockservice.go', ['type Service interface']);
need('backend/internal/cluster/registry.go', ['type Registry interface', 'type Node struct']);
need('backend/internal/backup/backup.go', ['func Verify(', 'func (m *Manager) Restore(']);
need('backend/internal/observability/metrics.go', ['type Registry struct']);
need('backend/internal/ratelimit/limiter.go', ['type Limiter struct']);
need('backend/internal/server/method_registry.go', ['system.api.describe', 'system.cluster', 'organizations.select']);
need('frontend/src/app/core/nelvi-runtime.service.ts', ['organizations.select', 'organizationSelectionRequired']);
need('../docker/legacy/compose.production.monolith.yml', ['postgres:', 'redis:', 'minio:', 'nelvi-a:', 'nelvi-b:']);
need('../.internal/documentation/archive/docs/NELVI-BASELINE-1.0.md', ['first supported', 'State baseline', 'PostgreSQL schema baseline']);
need('../.internal/documentation/archive/docs/CONFIGURATION-1.0.md', ['NELVI_PERSISTENCE_BACKEND', 'NELVI_BLOB_BACKEND', 'NELVI_EVENT_BUS_BACKEND']);

ok('current 1.0 platform contracts are present without pre-RC compatibility branches');
console.log('\nNELVI 1.0 RC1 CONTRACT CHECK OK');
