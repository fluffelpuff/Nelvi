**English** · [Deutsch](SECURITY-NOTES.de.md) · [简体中文](SECURITY-NOTES.zh-CN.md)

# NService security hardening — Build 26.11.0.20261101003

Docker Engine **28+** is required. The controller selects its daemon through an explicit local Unix socket and verifies the configured daemon ID when strict pinning is enabled. The controller creates a separate Docker
`--internal` bridge for each service instance with gateway mode `isolated`.
This removes the host bridge gateway address; a normal `--internal` bridge
alone does not prevent access to host services.

Only the service container and Core may be connected to its bridge.
The controller verifies real Docker network options and participants, ensures
that the service has no additional networks, and checks the Core IP before
reporting readiness. The service has a fixed `/etc/hosts` entry for Core;
external DNS resolution is unavailable. Docker images are built with
`--network=none --pull=false`, from preloaded base images only.

The controller refuses or quarantines failed isolation checks. Service API
requests still require instance tokens. `network.request` remains disabled
for service processes and workers. Service containers have no Docker socket,
no privileged capabilities, no host mounts, and no published ports.

When Core receives a different bridge IP after restart, the controller rejects
old deployments and the organizational reconciler must redeploy safely.

## Operator acceptance (real Docker required)

Test on Docker Engine 28+:

1. Inspect a service network: `Internal=true`, `Driver=bridge`,
   `com.docker.network.bridge.gateway_mode_ipv4=isolated`, `EnableIPv6=false`.
2. Inspect network peers: exactly the intended Core and service.
3. Inspect service attachments: exactly one network and no ports published.
4. Verify an authenticated Core host-call succeeds.
5. Test outgoing public IPv4/IPv6 and DNS requests, host-gateway access,
   cross-service access and access to another organization's service: all denied.
6. Force an extra network attachment or add a third peer: the controller must
   quarantine the service and Core must reject app requests.
7. Restart Core and confirm an IP change triggers safe redeployment.

This build has not been live-tested with Docker in the authoring environment.
The security boundary assumes the selected Docker daemon and its host administrators are trusted; Docker socket/root control lies outside the service sandbox. The production Compose file requires an expected daemon ID and the controller fails readiness if another daemon is selected. The complete Compose project must run on that same Engine so Core and service containers share the intended runtime. How the Engine is provisioned is deployment-specific; a VM or LXC is one possible isolation option, not a Nelvi requirement. The daemon-ID check does not replace live host, kernel, firewall or network-isolation tests. Automatic multi-host scheduling is not covered by this build.

## Build 26.11.0.20261101001 – ownership migration

Newly deployed service containers, images and service networks carry
`org.nelvi.instance`. The controller lists only the selected instance;
unlabeled old service containers are intentionally not adopted or deleted.
Before upgrading an existing runtime, manually identify and stop retired
NService containers with no instance label. Do not bulk-delete containers
from other Nelvi installations. Restarting services have their restart policy
set to `no` before stop; this behavior still requires live Docker-28+ testing.

Build 26.11.0.20261101002 adds explicit Docker socket selection, Docker Engine 28+ readiness and daemon-ID pinning. The selected Engine must host the complete Nelvi Compose project. Runtime provisioning remains an operator/deployment concern and is not tied to a specific distribution or virtualization technology.

## Build 26.11.0.20261101003 – lifecycle and resource controls

The service runtime now exposes bounded exponential restart backoff, the next
retry timestamp, consecutive failures, automatic restart count, last failure
time and last observed health-check time. Healthy readiness resets the retry
sequence. Explicitly paused services and `restart=never` do not schedule Core
retries. This is an in-memory retry schedule: durable desired state/stop
records and a hard retry-attempt budget are still open work.

Container service manifests may declare `cpuMillis` (100–8000) and
`pidsLimit` (16–4096). Defaults are one CPU and 64 PIDs; the existing memory
limit remains capped at 4096 MiB and defaults to 128 MiB. These limits are
passed directly to Docker when creating the container.

Before an update removes the previous deployment, the candidate must pass a
post-start health and network-isolation inventory check. Failed candidate
images and replaced images are removed best-effort using non-forced `image rm`;
Docker retains any image still referenced by another container. Disk quotas,
parallel per-service deployment locks, an administrator rollback workflow and
real Docker Engine acceptance remains open. If an operator chooses an LXC deployment, its host/kernel/network boundary must additionally be validated for that environment.
