**English** · [Deutsch](INSTALLATION.de.md) · [简体中文](INSTALLATION.zh-CN.md)

# Nelvi 1.0.0 – Installation

This development state is not yet approved for production use. Requirements: Docker with Compose v2, enough storage and free local ports.

## Installation

```sh
./nelvi.sh install
```

After the language selection, the system configuration shows all installation parameters in one shared menu. Edition, build mode, instance name, organization, workspace address, available host ports, Compose and administrator creation can be edited independently and changed again before the start. The host manager manages the runtime and generates the required credentials. The option for public Compose publishing remains a product function.

For an explicitly confirmed non-interactive setup:

```sh
./nelvi.sh install --instance demo --organization Demo --origin http://localhost:8080 --confirm --plain
```

### Basic in the local network

A Basic installation needs no registered or verified workspace domain. For direct HTTP access over the LAN, give the local IPv4 address or the host name with an explicit port, for example:

```sh
./nelvi.sh install --instance demo --organization Demo --edition basic --origin http://192.168.1.20:8080 --confirm --plain
```

Adjust the address to your own host. For a non-loopback HTTP address, the host manager publishes the workspace port on all IPv4 interfaces. `http://localhost:8080`, by contrast, limits publication to loopback. HTTPS access still uses the existing TLS reverse proxy path. Basic performs no automatic domain registration. An additionally verified workspace domain keeps its access policy; Compose domains are not used as workspace access points.

HTTP transfers credentials and content without TLS. Use HTTP only in a trusted network and restrict the port accordingly. External identity providers, PWA service workers outside a secure context and isolated HTTPS system surfaces are not available with unencrypted LAN HTTP. Direct IPv6 publishing is not yet implemented in this DEV state.

### Enterprise: Admin Workspace and Consumer Workspace

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin http://localhost:8080 --confirm --plain
```

For new Enterprise instances, `--origin` is the address of the Admin Workspace. Consumer publication automatically uses a separate free host port from 8081 upwards, only on `127.0.0.1`. If needed, this port can be set explicitly with `--consumer-port PORT`. The installer prints the actual consumer HTTPS upstream; it is also stored as `consumerHostPort` in the instance configuration. Both ports lead to the same Core, but through different listeners. A domain is not required for the first setup.

For public consumer access, a workspace domain must be verified and assigned in the Admin Center. The existing external HTTPS reverse proxy (see `deploy/workspace-tls.nginx.example.conf`) must use the **consumer upstream** for this domain, not the admin port. The proxy must terminate TLS, keep the host of the verified domain and forward WebSocket upgrades. DNS, valid certificates and the external proxy are prerequisites for public HTTPS operation; in this state Nelvi issues no certificates. Without these prerequisites, the consumer port remains a local upstream, not a public HTTP offering.

Existing Enterprise DEV instances are not migrated to the new workspace architecture. New installations use the separate access points directly. Regular updates and later edition changes remain part of the shared host contract; the complete reconfiguration is still pending.

### Host ports

The TUI offers the port configuration directly in the system overview. For HTTP, the workspace/admin port equals the port of the workspace address. A change in the TUI updates this address. For HTTPS, the local upstream can be chosen independently of the external HTTPS port. Consumer, Compose and HTTPS upstream ports that are not set are assigned automatically. The selected port numbers must not overlap.

```sh
./nelvi.sh install --instance enterprise --organization Demo --edition enterprise --origin https://admin.example.com --workspace-port 9080 --consumer-port 9081 --compose --compose-port 9300 --confirm --plain
```

In this example all three local upstreams stay on loopback. The consumer port is allowed only for Enterprise, the Compose port only with Compose enabled. Explicit CLI ports accept 1–65535; for automatic selection, leave out the parameter. For HTTP, `--workspace-port` (if given) must match the port in `--origin`. Port assignments are stored in the existing instance configuration and checked against the actual Docker bindings before activation.

## Update and diagnostics

```sh
./nelvi.sh update
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance demo --json
```

### Changing the edition and consumer port

The shared update path also accepts a change of the edition or of the Enterprise consumer port when the release version and build mode stay the same:

```sh
./nelvi.sh update --plain --instances demo --edition enterprise --confirm
./nelvi.sh update --plain --instances demo --consumer-port 9081 --confirm
./nelvi.sh update --plain --instances demo --edition basic --confirm
```

A change to Basic is allowed only with exactly one root organization. With an unchanged Enterprise edition, the consumer port is kept unless it is changed explicitly. For an actual change, the existing maintenance and recovery journal is used; unchanged configurations trigger no new maintenance run. The last successful, actually different release artifact state stays protected as the previous release. The external HTTPS forwarding must match the actually published consumer port. The other network settings can also be changed in the shared update menu.

### Enabling or disabling Compose publishing

For a single selected instance of the complete Nelvi distribution, Compose publishing can be enabled and disabled in the update menu or through the CLI, even without a version change:

```sh
./nelvi.sh update --plain --instances demo --compose-mode on --compose-port 9300 --confirm
./nelvi.sh update --plain --instances demo --compose-mode off --confirm
```

Without an explicit mode, the previous setting is kept. When enabling without a port, a free port is chosen automatically. When disabling, the associated system containers and port releases are removed, but not persistent data. The Compose app is then again subject to the optional distribution rule. External proxy settings are not changed. Selecting the other optional runtime components is not yet fully implemented.

Existing instances must be managed through the host manager. Old direct Docker development installations are not migrated or deleted automatically. Verified release artifacts and the protection of persistent data remain binding. Back up the data before changes. A complete practical acceptance on Linux and Docker Desktop is still pending.

## Desktop app

The separate desktop build stays unchanged. See the [development documentation](DEVELOPMENT.md).
