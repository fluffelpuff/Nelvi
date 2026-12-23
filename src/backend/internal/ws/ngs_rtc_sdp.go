package ws

import (
	"net"
	"strconv"
	"strings"
	"unicode/utf8"
)

func labRTCIP(ip net.IP) bool { return ip.Equal(net.IPv4(127, 0, 0, 1)) }

// Validate the single data-only m-line and strip non-admitted browser host
// candidates before Pion sees SDP. The remote IP filter also fences peer-
// reflexive candidates. Do not resolve mDNS or browser-supplied hostnames.
func labRTCOffer(s string) (string, error) {
	if len(s) == 0 || len(s) > 49152 || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return "", errNGSRTC
	}
	var out []string
	var mid, bundle string
	media, candidates, sctp, setup, maxSize := 0, 0, 0, 0, 0
	fingerprint, ufrag, pwd := 0, 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		if len(line) > 2048 || strings.ContainsAny(line, "\r\x00") {
			return "", errNGSRTC
		}
		switch {
		case strings.HasPrefix(line, "m="):
			media++
			f := strings.Fields(line[2:])
			if media != 1 || len(f) != 4 || f[0] != "application" || f[2] != "UDP/DTLS/SCTP" || f[3] != "webrtc-datachannel" {
				return "", errNGSRTC
			}
			port, e := strconv.ParseUint(f[1], 10, 16)
			if e != nil || port == 0 {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=group:"):
			f := strings.Fields(line)
			if bundle != "" || len(f) != 2 || f[0] != "a=group:BUNDLE" {
				return "", errNGSRTC
			}
			bundle = f[1]
		case strings.HasPrefix(line, "a=mid:"):
			if media != 1 || mid != "" {
				return "", errNGSRTC
			}
			mid = strings.TrimPrefix(line, "a=mid:")
		case strings.HasPrefix(line, "a=sctp-port:"):
			sctp++
			if media != 1 || line != "a=sctp-port:5000" {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=max-message-size:"):
			maxSize++
			if maxSize != 1 {
				return "", errNGSRTC
			}
			n, e := strconv.ParseUint(strings.TrimPrefix(line, "a=max-message-size:"), 10, 64)
			if e != nil || (n != 0 && n < 16384) {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=setup:"):
			setup++
			if setup != 1 || line != "a=setup:actpass" {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=fingerprint:"):
			fingerprint++
			f := strings.Fields(line)
			if len(f) != 2 || f[0] != "a=fingerprint:sha-256" || len(f[1]) != 95 {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=ice-ufrag:"):
			ufrag++
			n := len(strings.TrimPrefix(line, "a=ice-ufrag:"))
			if n < 4 || n > 256 {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=ice-pwd:"):
			pwd++
			n := len(strings.TrimPrefix(line, "a=ice-pwd:"))
			if n < 22 || n > 256 {
				return "", errNGSRTC
			}
		case strings.HasPrefix(line, "a=candidate:"):
			candidates++
			f := strings.Fields(strings.TrimPrefix(line, "a=candidate:"))
			if media != 1 || candidates > 32 || len(f) < 8 || len(f)%2 != 0 || f[1] != "1" || f[6] != "typ" {
				return "", errNGSRTC
			}
			if _, e := strconv.ParseUint(f[3], 10, 32); e != nil {
				return "", errNGSRTC
			}
			port, e := strconv.ParseUint(f[5], 10, 16)
			if e != nil || port == 0 {
				return "", errNGSRTC
			}
			if !strings.EqualFold(f[2], "udp") || f[7] != "host" || !labRTCIP(net.ParseIP(f[4])) {
				continue
			}
			if port < 32768 {
				return "", errNGSRTC
			}
			// Reconstruct rather than forwarding arbitrary related addresses/extensions.
			line = "a=candidate:" + strings.Join(f[:8], " ")
		case strings.HasPrefix(line, "a=remote-candidates:"), strings.HasPrefix(line, "a=ice-lite"), strings.HasPrefix(line, "a=simulcast"), strings.HasPrefix(line, "a=rid:"), strings.HasPrefix(line, "a=msid:"), strings.HasPrefix(line, "a=ssrc:"), strings.HasPrefix(line, "a=rtpmap:"), strings.HasPrefix(line, "a=dcmap:"):
			return "", errNGSRTC
		case strings.HasPrefix(line, "c="):
			// The c= default destination is not an ICE candidate. Never forward a
			// browser-supplied address or hostname to the peer implementation.
			line = "c=IN IP4 0.0.0.0"
		}
		out = append(out, line)
	}
	if media != 1 || mid == "" || bundle != mid || sctp != 1 || setup != 1 || fingerprint != 1 || ufrag != 1 || pwd != 1 {
		return "", errNGSRTC
	}
	return strings.Join(out, "\r\n") + "\r\n", nil
}
