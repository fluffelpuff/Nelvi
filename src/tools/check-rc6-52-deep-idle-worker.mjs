import { readFileSync } from 'node:fs';
const read=p=>readFileSync(p,'utf8');
const fail=m=>{console.error(`ERROR  ${m}`);process.exit(1)};
const need=(s,t,m)=>{if(!s.includes(t))fail(m||`missing ${t}`)};
const forbid=(s,t,m)=>{if(s.includes(t))fail(m||`forbidden ${t}`)};

const engine=read('backend/internal/worker/engine.go');
for(const token of [
  'func (e *Engine) dispatch(',
  'func (e *Engine) workerSlot(',
  'jobs := make(chan store.WorkerJob)',
  'slots := make(chan struct{}, e.cfg.Concurrency)',
  'go func() {',
  'e.dispatch(ctx, jobs, slots)',
  'e.workerSlot(ctx, jobs, slots)',
  'e.queue.(interface{ ClaimBlocks() bool })'
]) need(engine,token,`worker dispatcher contract missing ${token}`);
forbid(engine,'func (e *Engine) loop(ctx context.Context)','legacy per-worker polling loop must be removed');
forbid(engine,'ticker := time.NewTicker(e.cfg.PollInterval)','worker execution slots must not own poll tickers');

const redis=read('backend/internal/jobqueue/redis.go');
need(redis,'func (q *RedisQueue) ClaimBlocks() bool', 'Redis queue must advertise blocking claim semantics');
need(redis,'XREADGROUP', 'Redis queue must retain blocking stream consumption');

const tests=read('backend/internal/worker/engine_test.go');
need(tests,'TestEngineUsesSingleDispatcherWithConcurrentExecutionSlots','single-dispatcher regression test missing');
need(tests,'expected exactly one concurrent queue claimant','claim concurrency assertion missing');
console.log('Nelvi RC6.52 DEEP IDLE WORKER CHECK OK');
