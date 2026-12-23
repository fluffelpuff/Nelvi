import { readFileSync } from 'node:fs';

const read = p => readFileSync(p, 'utf8');
const fail = m => { console.error(`ERROR  ${m}`); process.exit(1); };
const need = (s, t, m) => { if (!s.includes(t)) fail(m || `missing ${t}`); };
const forbid = (s, t, m) => { if (s.includes(t)) fail(m || `forbidden ${t}`); };


const eventbus = read('backend/internal/eventbus/redis.go');
for (const token of [
  'claimInterval := redisAutoClaimInterval(b.claimIdle)',
  'nextClaimAt := time.Time{}',
  'if nextClaimAt.IsZero() || !now.Before(nextClaimAt)',
  'block := redisConsumerBlock(opts.PollInterval)',
  '"BLOCK", strconv.FormatInt(block.Milliseconds(), 10)',
  'if requested < 2*time.Second',
  'if requested > 4*time.Second',
  'if claimIdle > 30*time.Second'
]) need(eventbus, token, `Redis EventBus idle contract missing ${token}`);

const queue = read('backend/internal/jobqueue/redis.go');
for (const token of [
  'redisJobReadBlock         = time.Second',
  'redisJobPromotionInterval = time.Second',
  'redisJobRecoveryInterval  = 30 * time.Second',
  'redisJobResyncInterval    = 30 * time.Second',
  'maintenanceMu sync.Mutex',
  'messages, err := q.runMaintenance(ctx, now, 1)',
  'messages, err = q.readMessages(ctx, 1)',
  'func (q *RedisQueue) runMaintenance',
  'func (q *RedisQueue) autoClaimMessages',
  'func (q *RedisQueue) readMessages',
  '"BLOCK", strconv.FormatInt(redisJobReadBlock.Milliseconds(), 10)'
]) need(queue, token, `Redis JobQueue idle contract missing ${token}`);
forbid(queue, 'func (q *RedisQueue) claimMessages', 'legacy hot-path claimMessages loop returned');

const claimStart = queue.indexOf('func (q *RedisQueue) Claim(');
const maintenanceStart = queue.indexOf('func (q *RedisQueue) runMaintenance', claimStart);
if (claimStart < 0 || maintenanceStart < 0) fail('cannot isolate RedisQueue Claim body');
const claimBody = queue.slice(claimStart, maintenanceStart);
for (const token of ['q.promoteDue(', 'q.resync(', 'q.autoClaimMessages(']) {
  forbid(claimBody, token, `RedisQueue Claim hot path still performs maintenance directly: ${token}`);
}

const worker = read('backend/internal/worker/engine.go');
for (const token of [
  'recoveryMu   sync.Mutex',
  'nextRecovery time.Time',
  'e.recoverExpiredIfDue(ctx, now)',
  'func (e *Engine) recoveryInterval()',
  'if interval < 5*time.Second',
  'if interval > 30*time.Second'
]) need(worker, token, `Worker lease recovery cadence missing ${token}`);
forbid(worker, '_, _ = e.queue.RecoverExpired(time.Now().UTC())', 'worker loop must not recover expired leases on every iteration');

const server = read('backend/internal/server/server.go');
need(server, 'nelvi_events_published_by_topic_total', 'per-topic event publish metric missing');
need(server, '"topic": eventMetricTopic(topic)', 'event publish metric does not expose bounded topic label');
need(server, 'if len(runes) > 96', 'event metric topic label is not bounded');

console.log('Nelvi RC6.43 REDIS IDLE CHECK OK');
