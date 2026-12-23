import { readFileSync } from 'node:fs';
const fail = message => { throw new Error(`RC8.1 contract failed: ${message}`); };
const need = (source, token, message) => { if (!source.includes(token)) fail(message); };
const version = readFileSync(new URL('../../VERSION', import.meta.url), 'utf8').trim();
if (!/^\d{2}\.\d{2}\.\d+\.\d{6}[1-9]\d*$/.test(version)) fail('invalid Nelvi build version');

const collector = readFileSync(new URL('../backend/internal/systemmetrics/docker.go', import.meta.url), 'utf8');
// On-demand snapshots remain available, but the active Performance view must
// consume persistent Docker stats streams instead of reopening tiny windows.
need(collector, 'url.Values{"stream": {"false"}}', 'on-demand Docker snapshot path is missing');
need(collector, 'url.Values{"stream": {"true"}}', 'active metrics must use continuous Docker stats streams');
need(collector, 'func (c *DockerCollector) Stream(', 'continuous Docker collector lifecycle is missing');
need(collector, 'func (c *DockerCollector) apiVersion(', 'Docker API negotiation is missing');
need(collector, 'getJSONUnversioned(ctx, "/version"', 'Docker API version must be negotiated through /version');
if (collector.includes('version = "v1.41"')) fail('collector still silently pins Docker API v1.41');
if (collector.includes('"one-shot"')) fail('Docker stats must not use one-shot; it removes the previous CPU measurement window');
for (const token of ['CPUCoresPercent', 'CPUCurrent', 'CPUAverage2s', 'CPUPeak2s', 'SampleAgeMs', 'CPUCapacityPercent', 'MemoryLimitBytes', 'MemoryLimitPercent']) need(collector, token, `collector missing ${token}`);
for (const token of ['stats.PreCPUStats.CPUUsage.TotalUsage', 'stats.CPUStats.CPUUsage.TotalUsage', 'stats.PreCPUStats.SystemCPUUsage', 'stats.CPUStats.SystemCPUUsage', 'stats.CPUStats.OnlineCPUs', '(cpuDelta/systemDelta)*float64(online)*100.0']) need(collector, token, `collector must mirror Docker CLI paired-sample CPU calculation: ${token}`);
for (const token of ['dockerCPUFromAdjacentSamples(prev, current, s.info)', 'len(s.cpuHistory[item.ID]) == 0', 'current.Read.Sub(previous.Read).Nanoseconds()']) need(collector, token, `live collector must calculate CPU from adjacent stream samples: ${token}`);
for (const bad of ['usedLocalWindow', 'elapsed.Nanoseconds()', 'previousCPU map[string]dockerCPUSample']) if (collector.includes(bad)) fail(`custom cross-refresh CPU averaging remains: ${bad}`);

const agent = readFileSync(new URL('../backend/cmd/nelvi-metrics-agent/main.go', import.meta.url), 'utf8');
need(agent, 'var transport http.RoundTripper', 'metrics agent must use a genuinely nil transport for the Docker TCP proxy');
if (agent.includes('var transport *http.Transport')) fail('typed-nil Docker HTTP transport can crash the metrics agent');
for (const token of ['/v1/live/start', '/v1/live/stop', 'collector.Stream(ctx', '20*time.Second']) need(agent, token, `metrics-agent live lifecycle missing ${token}`);
const provider = readFileSync(new URL('../backend/internal/systemmetrics/agent_provider.go', import.meta.url), 'utf8');
for (const token of ['StartLive', 'StopLive', 'subscriptionId', 'newAgentLeaseID', 'query.Set("stop", "1")', 'normalizeAgentSnapshot(&out', 'item.CPUCurrent == 0 && item.CPUCoresPercent != 0']) need(provider, token, `core-to-agent live lifecycle/compatibility missing ${token}`);
for (const bad of ['base+"/v1/live/start"', 'base+"/v1/live/stop"']) if (provider.includes(bad)) fail(`Core still depends on a new live-control route: ${bad}`);
const hub = readFileSync(new URL('../backend/internal/server/system_performance.go', import.meta.url), 'utf8');
for (const token of ['systemmetrics.LiveProvider', 'live.StartLive(startCtx)', 'stopLiveProvider', 'interval = time.Second']) need(hub, token, `performance hub live-provider lifecycle missing ${token}`);

const config = readFileSync(new URL('../backend/internal/config/config.go', import.meta.url), 'utf8');
need(config, 'NELVI_SYSTEM_METRICS_INTERVAL", time.Second', 'default performance delivery cadence must be one second');
const model = readFileSync(new URL('../backend/internal/systemmetrics/model.go', import.meta.url), 'utf8');
for (const token of ['json:"cpuCurrent"', 'json:"cpuAverage2s"', 'json:"cpuPeak2s"', 'json:"sampleAgeMs"']) need(model, token, `metrics model missing ${token}`);
const metricsDockerfile = readFileSync(new URL('../../docker/metrics-agent/Dockerfile', import.meta.url), 'utf8');
if (metricsDockerfile.includes('NELVI_DOCKER_API_VERSION=v1.41')) fail('metrics-agent image still pins Docker API v1.41');

const program = readFileSync(new URL('../apps/performance/ui/performance.nxsh', import.meta.url), 'utf8');
for (const token of ['fn currentCpu(', 'current == 0.0 && legacy != 0.0', 'age(item.sampleAgeMs)', 'age(data.sampleAgeMs)', 'item.memoryLimitPercent', 'detail={cpuSummary}', 'detail={memorySummary}', 'value={containerSummary}', 't["performance.col.memory-percent"]']) need(program, token, `performance program missing ${token}`);
console.log('RC8.1 metrics accuracy + live streaming contract OK');
