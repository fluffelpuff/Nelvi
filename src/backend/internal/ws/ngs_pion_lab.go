//go:build nelvi_native_lab

package ws

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

// Local Lab is capability protected, strict Host/Origin and loopback-only.
// This entry point must not be used by remote Core routes. No external ICE
// servers, relay, LAN or service/container candidates are admitted.
func BridgeNativeLabNGS(ctx context.Context, c *Conn, private net.Conn) error {
	if ctx == nil || c == nil || private == nil || c.nativeProtocol != "nelvi-ngs-v1" {
		return errNativeEnvelope
	}
	remote, ok := c.conn.RemoteAddr().(*net.TCPAddr)
	local, lok := c.conn.LocalAddr().(*net.TCPAddr)
	if !ok || !lok || !labRTCIP(remote.IP) || !labRTCIP(local.IP) {
		return errNativeEnvelope
	}
	peer, e := newLabPionPeer()
	if e != nil {
		return bridgeNGSAttachment(ctx, c, private)
	}
	defer peer.Close()
	return bridgeNGSWithPeer(ctx, c, private, peer)
}

type labPionPeer struct {
	pc       *webrtc.PeerConnection
	channels [3]*webrtc.DataChannel
	input    chan []byte
	failed   chan struct{}
	once     sync.Once
	closed   atomic.Bool
	active   atomic.Bool
}

func newLabPionPeer() (*labPionPeer, error) {
	var settings webrtc.SettingEngine
	settings.SetIncludeLoopbackCandidate(true)
	// ICE-lite answers authenticated inbound checks; no proactive probes of browser-chosen local ports.
	settings.SetLite(true)
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetIPFilter(labRTCIP)
	settings.SetRemoteIPFilter(labRTCIP)
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	settings.SetSCTPMaxReceiveBufferSize(1 << 20)
	settings.SetSCTPMaxMessageSize(16384)
	pc, e := webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{BundlePolicy: webrtc.BundlePolicyMaxBundle})
	if e != nil {
		return nil, e
	}
	p := &labPionPeer{pc: pc, input: make(chan []byte, 32), failed: make(chan struct{})}
	pc.OnDataChannel(func(c *webrtc.DataChannel) { _ = c.Close(); p.fail() })
	pc.OnTrack(func(*webrtc.TrackRemote, *webrtc.RTPReceiver) { p.fail() })
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateClosed:
			p.fail()
		}
	})
	for i, label := range []string{"nelvi.full", "nelvi.damage", "nelvi.input"} {
		id, negotiated, ordered, protocol := uint16(i*2), true, i != 1, "nelvi-ngs-v1"
		init := webrtc.DataChannelInit{ID: &id, Negotiated: &negotiated, Ordered: &ordered, Protocol: &protocol}
		if i == 1 {
			n := uint16(0)
			init.MaxRetransmits = &n
		}
		ch, e := pc.CreateDataChannel(label, &init)
		if e != nil {
			p.Close()
			return nil, e
		}
		p.channels[i] = ch
		ch.OnClose(p.fail)
		ch.OnError(func(error) { p.fail() })
		ch.OnMessage(func(m webrtc.DataChannelMessage) {
			if p.closed.Load() {
				return
			}
			if i != 2 || m.IsString || len(m.Data) > 93 || len(m.Data) < 64 || !p.active.Load() {
				p.fail()
				return
			}
			b := append([]byte(nil), m.Data...)
			select {
			case p.input <- b:
			default:
				p.fail()
			}
		})
	}
	return p, nil
}
func (p *labPionPeer) fail() {
	if !p.closed.Load() {
		p.once.Do(func() { close(p.failed) })
	}
}
func (p *labPionPeer) Failed() <-chan struct{} { return p.failed }
func (p *labPionPeer) Input() <-chan []byte    { return p.input }
func (p *labPionPeer) Close() {
	if p.closed.CompareAndSwap(false, true) {
		p.active.Store(false)
		_ = p.pc.Close()
	}
}
func (p *labPionPeer) Ready() bool {
	if p.closed.Load() || p.pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		return false
	}
	for _, c := range p.channels {
		if c.ReadyState() != webrtc.DataChannelStateOpen {
			return false
		}
	}
	p.active.Store(true)
	return true
}
func (p *labPionPeer) Answer(ctx context.Context, s string) (string, error) {
	s, e := labRTCOffer(s)
	if e != nil {
		return "", e
	}
	if e = p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: s}); e != nil {
		return "", errNGSRTC
	}
	answer, e := p.pc.CreateAnswer(nil)
	if e != nil {
		return "", errNGSRTC
	}
	gather := webrtc.GatheringCompletePromise(p.pc)
	if e = p.pc.SetLocalDescription(answer); e != nil {
		return "", errNGSRTC
	}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-p.failed:
		return "", errNGSRTC
	case <-timer.C:
		return "", errNGSRTC
	case <-gather:
	}
	d := p.pc.LocalDescription()
	if d == nil || len(d.SDP) == 0 || len(d.SDP) > 49152 {
		return "", errNGSRTC
	}
	return d.SDP, nil
}
func (p *labPionPeer) Send(ctx context.Context, t uint16, b []byte) error {
	i := 0
	if t == 21 {
		i = 1
	} else if t != 20 {
		return errNativeEnvelope
	}
	ch := p.channels[i]
	return ngsFragments(ctx, b, func(ctx context.Context, chunk []byte) error {
		for {
			if p.closed.Load() || ch.ReadyState() != webrtc.DataChannelStateOpen {
				return errNGSRTC
			}
			var buffered uint64
			for _, c := range p.channels {
				buffered += c.BufferedAmount()
			}
			if buffered+uint64(len(chunk)) <= 1<<20 {
				break
			}
			select {
			case <-ctx.Done():
				return errNGSRTC
			case <-p.failed:
				return errNGSRTC
			case <-time.After(5 * time.Millisecond):
			}
		}
		if e := ch.Send(chunk); e != nil {
			return errNGSRTC
		}
		return nil
	})
}
