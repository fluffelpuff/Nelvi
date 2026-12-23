import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const yaml = readFileSync('../docker/compose.production.yml', 'utf8');
const nginx = readFileSync('../docker/frontend/nginx.conf', 'utf8');
const scripts = JSON.parse(readFileSync('package.json', 'utf8')).scripts;

function verifySecurity(config, proxy) {
  for (const name of ['NELVI_POSTGRES_PASSWORD', 'NELVI_S3_ACCESS_KEY',
    'NELVI_S3_SECRET_KEY', 'NELVI_SERVICE_TOKEN', 'NELVI_SERVICE_CONTROLLER_TOKEN', 'NELVI_SECRETS_MASTER_KEY',
    'NELVI_METRICS_TOKEN', 'NELVI_PUBLIC_ORIGIN', 'NELVI_INGRESS_PROXY_SECRET']) {
    assert.ok(config.includes('${' + name + ':?'), `${name} must be required in production`);
    assert.ok(!config.includes('${' + name + ':-'), `${name} must not have a fallback production secret`);
  }
  assert.match(config, /NELVI_WS_ALLOW_MISSING_ORIGIN:\s*"false"/, 'browser origin enforcement must remain on');
  assert.match(config, /read_only:\s*true/, 'production containers should have read-only root filesystems where supported');
  assert.match(config, /no-new-privileges:true/, 'production containers must not gain privileges');
  const section = name => config.split(new RegExp(`^  ${name}:\\s*$`, 'm'))[1]?.split(/^  [a-z][a-z0-9-]*:\s*$/m)[0];
  for (const service of ['nelvi-core', 'nelvi-file-service', 'postgres', 'redis', 'object-store']) {
    const body = section(service);
    assert.ok(body, `production service missing: ${service}`);
    assert.doesNotMatch(body, /^    ports:/m, `${service} must not expose direct host ports`);
  }
  assert.match(section('nelvi-frontend') || '', /^    ports:/m, 'frontend is the only public ingress');
  assert.match(section('nelvi-frontend') || '', /NELVI_FRONTEND_BIND:-127\.0\.0\.1/, 'frontend must bind loopback by default');
  assert.match(proxy, /proxy_set_header X-Nelvi-Client-IP \$remote_addr;/, 'gateway must overwrite client IP');
  assert.match(proxy, /proxy_set_header X-Nelvi-Proxy-Key/, 'gateway must authenticate itself to Core');
  assert.match(proxy, /set_real_ip_from \$\{NELVI_TLS_PROXY_CIDR\};/, 'outer TLS proxy trust must be explicit');
  assert.match(proxy, /location \^~ \/_nelvi\/internal\/\s*\{\s*return 404;/,
    'public gateway must not expose internal service APIs');
  assert.match(proxy, /server_name \$\{NELVI_SYSTEM_UI_HOST\};/, 'surface vhost must use the configured hostname');
  assert.match(proxy, /location \^~ \/_nelvi\/system-ui\/\s*\{\s*return 404;/, 'workspace host must deny surface gateway');
  assert.match(proxy, /location \/ \{ return 404; \}/, 'surface host must deny workspace assets');
  assert.match(config, /NELVI_SYSTEM_UI_HOST/, 'production must propagate system UI hostname');
}
verifySecurity(yaml, nginx);
assert.throws(() => verifySecurity(yaml.replace('${NELVI_SERVICE_TOKEN:?set NELVI_SERVICE_TOKEN}',
  '${NELVI_SERVICE_TOKEN:-development-default}'), nginx), /fallback production secret/);
assert.throws(() => verifySecurity(yaml.replace('${NELVI_SERVICE_CONTROLLER_TOKEN:?set NELVI_SERVICE_CONTROLLER_TOKEN}',
  '${NELVI_SERVICE_CONTROLLER_TOKEN:-development-default}'), nginx), /fallback production secret/);
assert.throws(() => verifySecurity(yaml, nginx.replace('location ^~ /_nelvi/internal/ { return 404; }', 'location ^~ /_nelvi/internal/ { return 200; }')), /internal service APIs/);
assert.throws(() => verifySecurity(yaml, nginx.replace('location ^~ /_nelvi/system-ui/ { return 404; }', 'location ^~ /_nelvi/system-ui/ { return 200; }')), /workspace host must deny surface gateway/);
assert.ok(scripts['check:contracts'].includes('check-production-compose-security.mjs'),
  'production security boundaries must remain in the monorepo contract');
console.log('OK Nelvi 1.0.0 production security: mandatory secrets, internal network boundaries, no fallback secrets and negative checks');
