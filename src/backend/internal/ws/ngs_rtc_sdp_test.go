package ws

import (
	"strings"
	"testing"
)

func TestLabRTCSDPAdmission(t *testing.T) {
	s := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 10.1.2.3\r\na=mid:0\r\na=setup:actpass\r\na=ice-ufrag:abcd\r\na=ice-pwd:abcdefghijklmnopqrstuv\r\na=fingerprint:sha-256 " + strings.Repeat("AB:", 31) + "AB\r\na=sctp-port:5000\r\na=max-message-size:65536\r\na=candidate:1 1 UDP 1 127.0.0.1 50000 typ host\r\na=candidate:2 1 UDP 1 10.1.2.3 50000 typ host\r\na=candidate:3 1 UDP 1 example.local 50000 typ host\r\n"
	filtered, e := labRTCOffer(s)
	if e != nil || strings.Contains(filtered, "10.1.2.3") || strings.Contains(filtered, "example.local") || !strings.Contains(filtered, "127.0.0.1") {
		t.Fatal("wrong admission", e)
	}
	for _, bad := range []string{strings.Replace(s, "a=group:BUNDLE 0", "a=group:BUNDLE 1", 1), strings.Replace(s, "a=max-message-size:65536", "a=max-message-size:1024", 1), strings.Replace(s, "a=setup:actpass", "a=setup:active", 1), strings.Replace(s, "127.0.0.1 50000", "127.0.0.1 53", 1), s + "m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n", s + "a=remote-candidates:1 10.1.2.3 12345\r\n", s + strings.Repeat("a=candidate:1 1 UDP 1 127.0.0.1 50000 typ host\r\n", 33)} {
		if _, e := labRTCOffer(bad); e == nil {
			t.Fatal("invalid offer admitted")
		}
	}
}
