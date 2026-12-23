//go:build nelvi_native_lab

package ws

import (
	"context"
	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"strings"
	"testing"
	"time"
)

func TestLabPionRealPeer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	server, e := newLabPionPeer()
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	var settings webrtc.SettingEngine
	settings.SetIncludeLoopbackCandidate(true)
	settings.SetIPFilter(labRTCIP)
	settings.SetRemoteIPFilter(labRTCIP)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	client, e := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{BundlePolicy: webrtc.BundlePolicyMaxBundle})
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	var channels [3]*webrtc.DataChannel
	full := make(chan []byte, 1)
	for i, label := range []string{"nelvi.full", "nelvi.damage", "nelvi.input"} {
		id, negotiated, ordered, protocol := uint16(i*2), true, i != 1, "nelvi-ngs-v1"
		init := webrtc.DataChannelInit{ID: &id, Negotiated: &negotiated, Ordered: &ordered, Protocol: &protocol}
		if i == 1 {
			n := uint16(0)
			init.MaxRetransmits = &n
		}
		ch, e := client.CreateDataChannel(label, &init)
		if e != nil {
			t.Fatal(e)
		}
		channels[i] = ch
		if i == 0 {
			ch.OnMessage(func(m webrtc.DataChannelMessage) {
				select {
				case full <- append([]byte(nil), m.Data...):
				default:
				}
			})
		}
	}
	offer, e := client.CreateOffer(nil)
	if e != nil {
		t.Fatal(e)
	}
	gather := webrtc.GatheringCompletePromise(client)
	if e = client.SetLocalDescription(offer); e != nil {
		t.Fatal(e)
	}
	select {
	case <-gather:
	case <-ctx.Done():
		t.Fatal("ICE gather timeout")
	}
	if client.LocalDescription() == nil {
		t.Fatal("no offer")
	}
	answer, e := server.Answer(ctx, client.LocalDescription().SDP)
	if e != nil {
		t.Fatal(e)
	}
	if e = client.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); e != nil {
		t.Fatal(e)
	}
	for !server.Ready() || channels[2].ReadyState() != webrtc.DataChannelStateOpen {
		select {
		case <-ctx.Done():
			t.Fatal("RTC readiness timeout")
		case <-server.Failed():
			t.Fatal("peer failed")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if e = server.Send(ctx, 20, nativeMessage(20, 7, 1, make([]byte, 41))); e != nil {
		t.Fatal(e)
	}
	select {
	case b := <-full:
		if string(b[:4]) != "NGC1" || ngsLE.Uint64(b[4:]) != 7 {
			t.Fatal("wrong lane")
		}
	case <-ctx.Done():
		t.Fatal("no RTC full frame")
	}
	input := nativeMessage(35, 7, 1, ngsLE.AppendUint64(nil, 1))
	if e = ngsFragments(ctx, input, func(_ context.Context, b []byte) error { return channels[2].Send(b) }); e != nil {
		t.Fatal(e)
	}
	select {
	case b := <-server.Input():
		if _, e := ngsRTCInput(b, 7, 1); e != nil {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal("no RTC input")
	}
	// Ensure an arbitrary media section cannot reach Pion's remote SDP parser.
	if _, e = labRTCOffer(client.LocalDescription().SDP + "m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n"); e == nil {
		t.Fatal("unexpected audio admission")
	}
	// A candidate directed at an internal or private service is removed.
	offerSDP := client.LocalDescription().SDP + "a=candidate:99 1 UDP 1 10.1.2.3 50000 typ host\r\n"
	filtered, e := labRTCOffer(offerSDP)
	if e != nil || strings.Contains(filtered, "10.1.2.3") {
		t.Fatal("candidate filtering", e)
	}
}
