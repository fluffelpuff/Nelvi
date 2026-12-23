**English** · [Deutsch](native-lab.de.md) · [简体中文](native-lab.zh-CN.md)

# Native Runtime Lab (DEV only)

Use a disposable registered development instance. The Lab is isolated from
production data and uses the existing DinD Runtime and its canonical manager.
From the unpacked source root (Go and Docker on the host):

```bash
bash host/tools/native-lab.sh INSTANCE rebuild
bash host/tools/native-lab.sh INSTANCE start firefox
bash host/tools/native-lab.sh INSTANCE ui
```

Open the printed private loopback URL to automatically reconnect an existing
ready session. First start installs Firefox if no install receipt exists or the current graphical font dependencies are missing.
After a manager-only rebuild, start reuses the previous immutable APK revision
if the manager verifies it; no repeated package installation or engine-test
prerequisite. Explicit `install firefox` is still available for fresh package
installation when the installed root no longer meets the current requirements.
Do not reset or discard profiles to fix an application start.

Use `logs` for failures, `stop firefox` to terminate an owned session, and
`status` for runtime state. Explicit diagnostics remain available as `test
engine`, `test apk-resolve`, `test graphics`, `test limits`, `test recovery`
and `test all`; they are not prerequisites for normal launch.

Native App Containers have no CPU or RAM limits. The Native Lab does not
impose task or I/O quotas either. The Lab uses the existing Native Gateway with its own isolated DEV control
volume when the registered DinD Egress guard is ready. The root-only Lab peer
holds the existing renewable Gateway lease for the exact Firefox session.
No production Gateway authority is shared; no direct network interface is
added to Native App Containers. If the guard or attachment is unavailable,
Firefox stays offline and the terminal reports NATIVE_LAB_EGRESS_OFFLINE.
NATIVE_LAB_EGRESS_ATTACHED confirms a manager attachment, not a successful
webpage load. The existing product Egress policy is unchanged.
Packages are selected and verified by the production manager against signed
Alpine indexes. The first RFB frame requires a compositor window; input,
Internet and Workspace integration need actual target-host verification.
The local capability URL and RFB stream must not be shared. No VNC port is
published. `reset` is explicit and destructive only for the verified Lab.

Firefox's own title-bar controls are delegated to Sway using its standard
Linux policy in the private session overlay. The published package root and
persistent profile are not edited. WayVNC sends the cursor shape separately
instead of baking a second pointer into the framebuffer. Lab UI builds its
local CLI once; resize is coalesced, confirmed by Sway and observed on the
already attached RFB client. Startup still requires the actual first frame.
A resize failure now reports a bounded manager stage code instead of an
unqualified 503. Real window controls, cursor shape, resize and public web
access must be verified on the target Docker host.

The Native Lab independently builds its Egress agent from the current source
on `rebuild`. The separate agent runs in the existing verified DinD guard
network namespace and uses a Lab-only private socket and read-only Gateway
mount. The production guard continues to own the firewall and route policy.
Its original live generation is pinned; loss or replacement closes Lab
transport and the supervisor reconnects to a verified new generation.
No regular Nelvi update, production agent replacement or new firewall is
required. An existing healthy managed DinD guard is still necessary for
online use; missing guard infrastructure fails closed to offline mode.
`reset` also stops the Lab-only agent. The historical `budgetRejected`
evidence field remains readable but is zero for newly created scopes.

## Native Graphics R3 fixture test (beside VNC)

In the existing local Lab UI, use **NGS / GPU testen** and select Auto,
WebGPU, WebGL2 or Canvas 2D. The first run builds Go protocol vectors and
compiles the existing shared NGW TypeScript sources using the existing
TypeScript compiler (`src/node_modules/.bin/tsc` or `tsc` on PATH).
On Linux it also runs the existing NWC Unix socket regressions. The fixture
checks actual browser render targets for full and damage frames, both NGS ACKs,
and cross-language NGS, RTC fragment and PCM protocol vectors. Explicit
backend unavailability or incorrect pixels are reported as failure.
Readback uses Canvas 2D getImageData, WebGL2 readPixels with row order
normalization, or WebGPU copyTextureToBuffer in the rendering submission
with row padding and channel order normalization. No comparison tolerance or
decoded-image substitution is allowed; this is not a screen-compositor capture.
The Lab prints its version and rejects a different source or compiled NGW module
version. Open the fresh local URL printed at startup, not a prior Lab tab.
Generated files are private temporary build products, not release inputs.
This is not a live NGS connection to a Native App Container or a Firefox/NWC
cutover, nor proof of a physical GPU. The VNC session remains unchanged.

## NGW live transport (local Pion RTC workstand)

Start Firefox with `start firefox-ngs` and open `ui`. The existing local
Lab UI build now resolves its pinned Pion WebRTC/ICE Go modules automatically
with normal Go module checksum verification. The local capability-protected
NGS attachment attempts data-only RTC when NGW offers it. It creates the three
fixed negotiated DataChannels, keeps control and metadata on WebSocket, and
never forwards SDP or candidate data to the manager. The private NGS hop stays
ordered. Core forwards actual manager fence and control results, and retains
metadata and initial frame ACK gates. On explicit RTC failure NGW creates one
fresh WS-only attachment; Lab admission allows one bounded waiter while the old
subprocess is reaped, never two active controlling streams.

The Lab peer is IPv4-loopback only (ICE-lite, no external STUN/TURN, no LAN or
container candidates, no new Docker port). Browsers which cannot establish
local ICE fall back to WebSocket. The displayed transport reports the actual
confirmed mode. The tagged integration test uses two real Pion peers; it is
not evidence of Firefox or browser interop until executed. Remote managed RTC
ingress, relay, NMS RTP/Opus/microphone and full acceptance remain open.
The existing VNC path and NGW fixture retain their original contracts.

### Native image build failures

On failure the canonical image builder prints a specific bounded diagnostic
and the path to its private build log. The file is created automatically in
the existing Native Lab cache directory with mode 0600. It contains up to
32 MiB of build output plus the last 64 KiB if clipped. Successful builds
remove their temporary logs. Inspect the file before sharing because Docker
output may contain private information. The ordinary deployment build uses
the same diagnostic mechanism under the existing management logs directory.
