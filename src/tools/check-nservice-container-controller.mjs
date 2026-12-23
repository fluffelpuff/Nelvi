#!/usr/bin/env node
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
const read = path => readFileSync(new URL(path, import.meta.url), 'utf8');
const docker = read('../backend/internal/servicecontroller/docker.go');
const api = read('../backend/internal/servicecontroller/http.go');
const main = read('../backend/cmd/nelvi-service-controller/main.go');
const nar = read('../backend/internal/nar/model.go');
const hostBridge = read('../backend/internal/server/services.go');
const serviceFiles = read('../backend/internal/server/service_files.go');
const fileOperations = read('../backend/internal/server/file_operations.go');
const coreFiles = read('../backend/internal/server/files.go');
const server = read('../backend/internal/server/server.go');
const serviceConfig = read('../backend/internal/server/service_configuration.go');
const settings = read('../backend/internal/server/settings.go');
const methods = read('../backend/internal/server/method_registry.go');
const publicNar = read('../../docs/public/NAR.md');
const image = read('../../docker/service-controller/Dockerfile');
const dev = read('../../compose.yml');
const prod = read('../../docker/compose.production.yml');
const fail = message => { throw new Error(`nservice controller contract: ${message}`); };
function verifyRuntimeIsolation(source, label) {
  for (const token of ['"--network", networkName', '"--read-only"', '"--cap-drop", "ALL"', 'no-new-privileges:true', '"--pids-limit", strconv.FormatUint(pidsLimit, 10)', '"--cpus", cpuLimitString(cpuMillis)', '"--log-driver", "local"', '"--user", "65532:65532"']) {
    if (!source.includes(token)) fail(`${label}: missing container isolation option ${token}`);
  }
  for (const token of ['pidsLimit = 64', 'cpuMillis = 1000', 'func cpuLimitString(', 'func (c *DockerController) removeImageIfUnused(', 'image", "rm"']) {
    if (!source.includes(token)) fail(`${label}: missing bounded resource or safe image lifecycle behavior ${token}`);
  }
  for (const token of ['"network", "create", "--driver", "bridge", "--internal"', '"network", "connect", "--alias", "nelvi-core", networkName, coreID']) {
    if (!source.includes(token)) fail(`${label}: missing per-service Core-only network behavior ${token}`);
  }
  for (const token of ['"--network", "host"', '"--privileged"', '"--publish"', '"/var/run/docker.sock"']) {
    if (source.includes(token)) fail(`${label}: unsafe service-container option ${token}`);
  }
  if (source.includes('"network", "connect", networkName, controllerID')) fail(`${label}: controller must not join service networks`);
}
verifyRuntimeIsolation(docker, 'runtime');
for (const token of ['"--pull=false"', '"--network=none"', '"image", "inspect"', 'service instance id does not match the declared service scope', 'GOPROXY=off GOSUMDB=off', 'case "go"', 'case "node"', 'case "python"', 'case "php"', 'case "binary"', 'RuntimeReadiness', 'dockerEngineAtLeast', 'dockerCLIArgs']) {
  if (!docker.includes(token)) fail(`missing offline/container contract ${token}`);
}
for (const token of ['subtle.ConstantTimeCompare', 'WWW-Authenticate', 'X-Nelvi-Service-Instance-ID', 'http.MaxBytesReader', '15*time.Minute', 'GET /readyz', 'DOCKER_RUNTIME_NOT_READY']) {
  if (!api.includes(token)) fail(`missing protected controller API behavior ${token}`);
}
if (!main.includes('len(token) < 32')) fail('controller must reject short API tokens');
if (!main.includes('NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID') || !main.includes('NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID') || !main.includes('ValidateDockerHost')) fail('controller must configure and pin its dedicated Docker runtime');
if (!nar.includes('serviceContainerPathPattern') || !nar.includes('must be a safe relative path under /app')) fail('NAR service paths must reject traversal and Dockerfile metacharacters');
for (const token of ['type ServiceConfigField struct', 'type ServiceSecret struct', 'ValidateServiceConfiguration', 'service configuration key', 'service.secrets instead']) {
  if (!nar.includes(token)) fail(`missing declarative service configuration/secret contract ${token}`);
}
for (const token of ['case \"config.get\"', 'case \"secrets.resolve\"', 'SecretByIDForOrganization', 'secretservice.ResolveContext', 'base64.StdEncoding', 'utf8.Valid']) {
  if (!hostBridge.includes(token)) fail(`missing scoped service host-call capability ${token}`);
}
for (const token of ['serviceFileHostCall(ctx, instance, method, params)', 'nelvi.files.use']) {
  if (!hostBridge.includes(token)) fail(`missing declared File Service capability gate ${token}`);
}
for (const token of ['store.FileScopeBundle', 'files.upload.create', 'files.download.create', 'files.versions.restore', 'serviceFileBelongsTo', 'cleanRelativeFilePath', 'createFileFolder', 'createFileUploadTicket', 'createFileDownloadTicket', 'deleteFileRecord', 'moveFileRecord', 'fileVersionList', 'restoreFileVersion']) {
  if (!serviceFiles.includes(token)) fail(`NService file adapter is missing the existing File Service contract or shared operation ${token}`);
}
for (const token of ['store.CreateFolder', 'store.ReserveFileUpload', 'filetransfer.Ticket', 'store.FileVersions', 'store.RestoreFileVersion', 'store.DeleteFileTree', 'store.MoveFileTree', 's.flushOutbox()']) {
  if (!fileOperations.includes(token)) fail(`shared File Service operations are missing ${token}`);
}
// Deleted files leave unreferenced blobs behind; the server's periodic GC removes them.
if (!server.includes('s.cleanupOrphanBlobs()')) fail('server maintenance does not collect unreferenced file blobs');
for (const token of ['createFileFolder', 'createFileUploadTicket', 'createFileDownloadTicket', 'deleteFileRecord', 'moveFileRecord', 'fileVersionList', 'restoreFileVersion']) {
  if (!coreFiles.includes(token)) fail(`regular File Service RPCs do not use the shared operation ${token}`);
}
for (const token of ['s.store.CreateFolder(', 's.store.ReserveFileUpload(', 's.store.FileVersions(', 's.store.RestoreFileVersion(', 's.store.DeleteFileTree(', 's.store.MoveFileTree(']) {
  if (serviceFiles.includes(token)) fail(`NService adapter duplicates File Service business logic: ${token}`);
}
for (const token of ['findFileServiceContainer', 'NELVI_FILE_SERVICE_URL=http://nelvi-file-service:8081', 'fileServiceAccessLabel', 'nelvi-file-service:', 'serviceDeclaresPermission(doc, "nelvi.files.use")']) {
  if (!docker.includes(token)) fail(`missing capability-scoped File Service network binding ${token}`);
}
const fileRolePosition = server.indexOf('if isFileServiceRole(s.cfg)');
const hostCallRoutePosition = server.indexOf('mux.HandleFunc("/_nelvi/internal/services/host-call", s.handleServiceHostCall)');
if (fileRolePosition < 0 || hostCallRoutePosition < fileRolePosition) fail('File Service role must not expose Core NService host-call route');
for (const token of ['maxServiceConfigBytes', 'serviceMissingRequiredSecrets', 'nar.ValidateServiceConfiguration', 'serviceSecretNamespacePrefix']) {
  if (!serviceConfig.includes(token)) fail(`missing bounded service config/secret binding contract ${token}`);
}
for (const token of ['nar.services.config.get', 'nar.services.config.set', 'nar.services.secrets.bindings', 'nar.services.secrets.bind']) {
  if (!methods.includes(token) || !serviceConfig.includes('serviceConfigNamespacePrefix') || !settings.includes('RESERVED_SETTING')) fail(`missing service configuration administration contract ${token}`);
}
for (const token of ['configuration', 'secrets.resolve', 'nar.services.secrets.bind', 'Fedora und LXC sind keine Voraussetzung', 'nelvi.files.use', 'files.upload.create']) {
  if (!publicNar.includes(token)) fail(`public NAR documentation missing service capability contract ${token}`);
}
if (!nar.includes('nelvi.files.use is only supported by container services')) fail('File Service permission must not be accepted by legacy callback services');
for (const token of ['service cpuMillis must be between 100 and 8000', 'service pidsLimit must be between 16 and 4096']) {
  if (!nar.includes(token)) fail(`NAR resource limit validation missing: ${token}`);
}
if (!image.includes('cmd/nelvi-service-controller') || !image.includes('FROM docker:28-cli')) fail('controller image must contain the Go controller and Docker 28 CLI');
function verifyCompose(label, compose) {
  const start = compose.indexOf('  nelvi-service-controller:');
  const rest = start < 0 ? '' : compose.slice(start);
  const next = rest.slice(1).search(/\n  [a-z0-9-]+:\n/);
  const service = start < 0 ? '' : (next < 0 ? rest : rest.slice(0, next + 1));
  if (!service.includes('${NELVI_SERVICE_DOCKER_SOCKET:-/run/docker.sock}:/var/run/docker.sock')) fail(`${label}: controller must receive the selected runtime socket, not a hard-coded host socket`);
  if (!service.includes('NELVI_SERVICE_CONTROLLER_DOCKER_HOST') || !service.includes('NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID') || !service.includes('NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID')) fail(`${label}: explicit Docker endpoint and daemon identity pinning missing`);
  if (!service.includes('networks: [nelvi-service-control]') || service.includes('\n    ports:')) fail(`${label}: controller must remain private and unpublished`);
  if (!service.includes('NELVI_SERVICE_CONTROLLER_TOKEN') || !service.includes('read_only: true') || !service.includes('no-new-privileges:true')) fail(`${label}: controller token and container hardening missing`);
  if (!service.includes('/readyz')) fail(`${label}: controller readiness healthcheck missing`);
  if (label === 'production' && (!service.includes('NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID: \"true\"') || !service.includes('NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID:?set'))) fail('production must require and pin the selected Docker daemon ID');
  if (!compose.includes('nelvi-service-control:\n    internal: true')) fail(`${label}: service control network must be internal`);
  if (!compose.includes('networks: [default, nelvi-service-control]')) fail(`${label}: Core must be the only other service-control peer`);
  if (!compose.includes('nelvi-file-service:\n        condition: service_healthy')) fail(`${label}: Core must wait for the existing File Service before starting organization services`);
  if (!compose.includes('test: ["CMD", "/app/nelvi", "healthcheck"]')) fail(`${label}: existing File Service must publish readiness using Nelvi's built-in healthcheck command`);
  const fileStart = compose.indexOf('  nelvi-file-service:');
  const fileRest = fileStart < 0 ? '' : compose.slice(fileStart);
  const fileNext = fileRest.slice(1).search(/\n  [a-z0-9-]+:\n/);
  const fileService = fileStart < 0 ? '' : (fileNext < 0 ? fileRest : fileRest.slice(0, fileNext + 1));
  if (!fileService.includes('net.ipv4.ip_forward: "0"') || !fileService.includes('net.ipv6.conf.all.forwarding: "0"')) fail(`${label}: File Service must not route traffic between its default and per-service data-plane networks`);
  verifyRuntimeIsolation(docker, label);
}
verifyCompose('development', dev);
verifyCompose('production', prod);
assert.throws(() => verifyRuntimeIsolation(docker.replace('"--network", networkName', '"--network", "bridge"'), 'mutated'), /missing container isolation option/);
assert.throws(() => verifyCompose('mutated', prod.replace('networks: [nelvi-service-control]', 'networks: [default]')), /controller must remain private/);
console.log('OK NService: offline container runtime, deployment-neutral Docker Engine selection, scoped instances, Engine 28 readiness, bounded resources, typed config, organization-bound secrets, reserved settings namespaces and capability-scoped existing File Service integration');
