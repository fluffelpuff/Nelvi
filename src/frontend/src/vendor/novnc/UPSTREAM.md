# noVNC development dependency

Pinned noVNC 1.5.0 browser library sources from the locally available upstream checkout, commit `7fcf9dcfe0cc5b14e3841a4429dc091a6ffca861` (https://github.com/novnc/noVNC). Only `core`, bundled `vendor`, AUTHORS and license notices are included. The upstream VNC UI, websockify, tools and server are not included. MPL-2.0 and bundled third-party licenses apply; see LICENSE.txt, docs and vendor/pako/LICENSE. The adjacent TypeScript declaration is a Nelvi adapter, not upstream source. This pinned lab dependency has not been approved for production or assessed for current security updates.

Nelvi local patch: `nelviLossless` selects only CopyRect, ZRLE, Hextile, RRE
and Raw framebuffer encodings (no JPEG quality request or Tight/JPEG), and
rejects unsolicited potentially lossy rectangles. `nelvi-display.js` and
its declaration are shared Nelvi adapters, not upstream files.
