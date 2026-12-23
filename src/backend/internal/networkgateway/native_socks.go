package networkgateway

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

// NativeEgressLease is an ephemeral authorized transport lifetime owned by the caller's
// existing authorized runtime session. It is not a session registry. The
// caller must cancel the parent on revocation and supply a verified policy.
// A private, already identity-bound stream is required; never expose this
// unauthenticated SOCKS protocol on a controller network listener.
type NativeEgressLease struct {
	ctx     context.Context
	cancel  context.CancelFunc
	dial    func(context.Context, string) (net.Conn, error)
	resolve func(context.Context, string) (netip.Addr, error)
}

func NewNativeEgressLease(ctx context.Context, policy *NativePublicEgress) (*NativeEgressLease, error) {
	if ctx == nil || ctx.Err() != nil || policy == nil || policy.resolver == nil || len(policy.denied) == 0 {
		return nil, errors.New("native egress lease unavailable")
	}
	return newNativeEgressLease(ctx, policy.DialTCP), nil
}
func newNativeEgressLease(ctx context.Context, dial func(context.Context, string) (net.Conn, error)) *NativeEgressLease {
	ctx, cancel := context.WithCancel(ctx)
	return &NativeEgressLease{ctx: ctx, cancel: cancel, dial: dial}
}
func (l *NativeEgressLease) Close() { l.cancel() }

// ServeSOCKS handles one RFC 1928 CONNECT stream. Only IPv4 and DNS names
// are accepted; no BIND, UDP, IPv6 or alternate authentication negotiation.
// Both directions are closed on revocation or disconnect. A stream
// implementation must permit concurrent Close and unblock pending I/O.
func (l *NativeEgressLease) ServeSOCKS(stream io.ReadWriteCloser) error {
	if stream == nil {
		return errors.New("native egress stream missing")
	}
	var closeOnce sync.Once
	closeStream := func() { closeOnce.Do(func() { _ = stream.Close() }) }
	defer closeStream()
	ctx := l.ctx
	if err := ctx.Err(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, closeStream)
	defer stop()
	handshake, doneHandshake := context.WithTimeout(ctx, 10*time.Second)
	stopHandshake := context.AfterFunc(handshake, closeStream)
	defer doneHandshake()
	defer stopHandshake()
	authority, resolve, err := nativeSOCKSRequest(stream, l.resolve != nil)
	if err != nil {
		return err
	}
	if handshake.Err() != nil {
		return handshake.Err()
	}
	if resolve {
		addr, e := l.resolve(handshake, authority)
		if e != nil || !addr.Is4() || handshake.Err() != nil {
			_ = nativeSOCKSReply(stream, 2)
			return errors.New("native egress DNS unavailable")
		}
		if !stopHandshake() || handshake.Err() != nil || ctx.Err() != nil {
			return errors.New("native egress handshake expired")
		}
		doneHandshake()
		a := addr.As4()
		return nativeWrite(stream, []byte{5, 0, 0, 1, a[0], a[1], a[2], a[3], 0, 0})
	}
	upstream, err := l.dial(handshake, authority)
	if err != nil {
		_ = nativeSOCKSReply(stream, 2)
		return errors.New("native egress destination unavailable")
	}
	defer upstream.Close()
	stopUpstream := context.AfterFunc(ctx, func() { _ = upstream.Close() })
	defer stopUpstream()
	if !stopHandshake() || handshake.Err() != nil || ctx.Err() != nil {
		return errors.New("native egress handshake expired")
	}
	doneHandshake()
	if err = nativeSOCKSReply(stream, 0); err != nil {
		return err
	}
	var workers sync.WaitGroup
	workers.Add(2)
	done := make(chan error, 2)
	go func() { defer workers.Done(); _, err := io.Copy(upstream, stream); done <- err }()
	go func() { defer workers.Done(); _, err := io.Copy(stream, upstream); done <- err }()
	var streamErr error
	select {
	case <-ctx.Done():
	case streamErr = <-done:
	}
	closeStream()
	_ = upstream.Close()
	workers.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return streamErr
}

func nativeSOCKSReply(w io.Writer, code byte) error {
	return nativeWrite(w, []byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
}
func nativeWrite(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
func nativeSOCKSTarget(rw io.ReadWriter) (string, error) {
	authority, _, err := nativeSOCKSRequest(rw, false)
	return authority, err
}

// The private 0xf0 resolver command is confined to an authorized session socket.
func nativeSOCKSRequest(rw io.ReadWriter, allowResolve bool) (string, bool, error) {
	var h [4]byte
	if _, err := io.ReadFull(rw, h[:2]); err != nil {
		return "", false, err
	}
	if h[0] != 5 || h[1] == 0 {
		return "", false, errors.New("invalid native SOCKS greeting")
	}
	methods := make([]byte, int(h[1]))
	if _, err := io.ReadFull(rw, methods); err != nil {
		return "", false, err
	}
	supported := false
	for _, m := range methods {
		if m == 0 {
			supported = true
		}
	}
	if !supported {
		_ = nativeWrite(rw, []byte{5, 255})
		return "", false, errors.New("native SOCKS method unsupported")
	}
	if err := nativeWrite(rw, []byte{5, 0}); err != nil {
		return "", false, err
	}
	if _, err := io.ReadFull(rw, h[:]); err != nil {
		return "", false, err
	}
	if h[0] != 5 || h[2] != 0 {
		return "", false, errors.New("invalid native SOCKS request")
	}
	resolve := h[1] == 0xf0 && allowResolve
	if h[1] != 1 && !resolve {
		_ = nativeSOCKSReply(rw, 7)
		return "", false, errors.New("native SOCKS command unsupported")
	}
	if resolve && h[3] != 3 {
		return "", false, errors.New("native DNS hostname required")
	}
	var host string
	switch h[3] {
	case 1:
		var addr [4]byte
		if _, err := io.ReadFull(rw, addr[:]); err != nil {
			return "", false, err
		}
		host = net.IP(addr[:]).String()
	case 3:
		var size [1]byte
		if _, err := io.ReadFull(rw, size[:]); err != nil {
			return "", false, err
		}
		if size[0] == 0 {
			return "", false, errors.New("empty native SOCKS hostname")
		}
		name := make([]byte, int(size[0]))
		if _, err := io.ReadFull(rw, name); err != nil {
			return "", false, err
		}
		host = string(name)
	default:
		_ = nativeSOCKSReply(rw, 8)
		return "", false, errors.New("native SOCKS address unsupported")
	}
	var port [2]byte
	if _, err := io.ReadFull(rw, port[:]); err != nil {
		return "", false, err
	}
	if resolve {
		if binary.BigEndian.Uint16(port[:]) != 0 || !nativeDNSName(normalizeHost(host)) {
			return "", false, errors.New("native DNS request invalid")
		}
		return normalizeHost(host), true, nil
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), false, nil
}
