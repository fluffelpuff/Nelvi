// Package ws is Nelvi's own RFC 6455 WebSocket server implementation.
//
// It is deliberately small: the Core speaks one text protocol (nelvi/1, JSON)
// and a few binary native protocols. Every connection is server-side only, so
// client frames must be masked and server frames are never masked.
//
// Concurrency contract:
//   - exactly one goroutine reads (ReadText/ReadBinary/ReadJSON);
//   - any number of goroutines may write; writes are serialized by Conn.mu so
//     frames never interleave on the wire;
//   - after the first failed write the connection is closed. A write that hit
//     its deadline may have put half a frame on the wire, and any later frame
//     would be read by the peer as garbage. Closing makes the reader return and
//     lets the client reconnect and resume instead.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const magicGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// maxMessageSize bounds a reassembled client message on non-native routes.
const maxMessageSize = 2 << 20

// defaultReadTimeout is the idle limit between two client frames when the
// owner did not call SetReadTimeout. The Workspace client answers every
// server heartbeat, so a healthy connection never stays silent this long.
const defaultReadTimeout = 75 * time.Second

var ErrClosed = errors.New("websocket closed")

// OriginPolicy decides which browser origins may open a connection. Without
// an explicit allowlist entry only the same host over http(s) is accepted.
type OriginPolicy struct {
	AllowedOrigins     []string
	AllowMissingOrigin bool
}

type Conn struct {
	conn                  net.Conn
	reader                *bufio.Reader
	writer                *bufio.Writer
	mu                    sync.Mutex
	closed                bool
	readLimit, writeLimit int
	nativeProtocol        string
	// readTimeout is read and written only by the single reader goroutine
	// (see SetReadTimeout), so it needs no lock.
	readTimeout time.Duration
}

// SetReadTimeout sets how long the connection may stay silent before the
// next read fails. It must be called from the reading goroutine; it applies
// from the next frame on. Zero restores the default.
func (c *Conn) SetReadTimeout(timeout time.Duration) { c.readTimeout = timeout }

// Upgrade accepts a nelvi/1 text connection. On error nothing was written
// to the client yet, so the caller still answers with a normal HTTP error.
func Upgrade(w http.ResponseWriter, r *http.Request, policy OriginPolicy) (*Conn, error) {
	return upgrade(w, r, policy, false, "")
}

// UpgradeBinary accepts a binary stream connection and answers the optional
// "binary" subprotocol when the client offers it.
func UpgradeBinary(w http.ResponseWriter, r *http.Request, policy OriginPolicy) (*Conn, error) {
	return upgrade(w, r, policy, true, "")
}

// UpgradeNative is restricted to already admitted native NGS/NMS routes.
// The route, not a browser header, selects immutable protocol and bounds.
func UpgradeNative(w http.ResponseWriter, r *http.Request, policy OriginPolicy, protocol string) (*Conn, error) {
	if protocol != "nelvi-ngs-v1" && protocol != "nelvi-nms-v1" {
		return nil, fmt.Errorf("invalid native protocol")
	}
	return upgrade(w, r, policy, false, protocol)
}

func upgrade(w http.ResponseWriter, r *http.Request, policy OriginPolicy, binaryProtocol bool, nativeProtocol string) (*Conn, error) {
	if !strings.EqualFold(r.Method, http.MethodGet) {
		return nil, fmt.Errorf("websocket requires GET")
	}
	if !headerContains(r.Header, "Connection", "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, fmt.Errorf("not a websocket upgrade")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, fmt.Errorf("unsupported websocket version")
	}
	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, fmt.Errorf("missing Sec-WebSocket-Key")
	}
	if nativeProtocol != "" {
		values := r.Header.Values("Sec-WebSocket-Protocol")
		if len(values) != 1 || strings.TrimSpace(values[0]) != nativeProtocol {
			return nil, fmt.Errorf("native subprotocol rejected")
		}
	}
	if !originAllowed(r, policy) {
		return nil, fmt.Errorf("origin rejected")
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return nil, fmt.Errorf("http server does not support hijacking")
	}
	netConn, rw, err := hijacker.Hijack()
	if err != nil {
		return nil, err
	}

	h := sha1.New()
	_, _ = h.Write([]byte(key + magicGUID))
	accept := base64.StdEncoding.EncodeToString(h.Sum(nil))
	protocol := ""
	if nativeProtocol != "" {
		protocol = "Sec-WebSocket-Protocol: " + nativeProtocol + "\r\n"
	}
	if binaryProtocol && headerContains(r.Header, "Sec-WebSocket-Protocol", "binary") {
		protocol = "Sec-WebSocket-Protocol: binary\r\n"
	}
	_, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n%s\r\n", accept, protocol)
	if err == nil {
		err = rw.Flush()
	}
	if err != nil {
		_ = netConn.Close()
		return nil, err
	}

	c := &Conn{conn: netConn, reader: rw.Reader, writer: rw.Writer, nativeProtocol: nativeProtocol}
	switch nativeProtocol {
	case "nelvi-ngs-v1":
		c.readLimit, c.writeLimit = 65536, 33554464
	case "nelvi-nms-v1":
		c.readLimit, c.writeLimit = 8224, 8224
	}
	return c, nil
}

func (c *Conn) ReadJSON(v any) error {
	data, err := c.ReadText()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (c *Conn) WriteJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.WriteText(data)
}

func (c *Conn) ReadText() ([]byte, error) { return c.readMessage(0x1) }

func (c *Conn) ReadBinary() ([]byte, error) { return c.readMessage(0x2) }

func (c *Conn) maxRead() int {
	if c.readLimit > 0 {
		return c.readLimit
	}
	return maxMessageSize
}
func (c *Conn) maxWrite() int {
	if c.writeLimit > 0 {
		return c.writeLimit
	}
	return maxMessageSize
}

// readMessage returns the next complete data message of the expected type.
// Control frames between fragments are answered here: ping gets a pong,
// close is echoed and ends the connection. The size limit applies to the
// whole reassembled message, not only to single frames.
func (c *Conn) readMessage(expected byte) ([]byte, error) {
	if c.nativeProtocol != "" && expected != 2 {
		return nil, fmt.Errorf("native binary messages required")
	}
	var message []byte
	started := false
	for {
		opcode, fin, payload, err := c.readFrame(c.maxRead() - len(message))
		if err != nil {
			return nil, err
		}
		switch opcode {
		case 0x8:
			_ = c.writeFrame(0x8, payload)
			_ = c.Close()
			return nil, ErrClosed
		case 0x9:
			if err := c.writeFrame(0xA, payload); err != nil {
				return nil, err
			}
			continue
		case 0xA:
			continue
		case 0x1, 0x2:
			if opcode != expected {
				return nil, fmt.Errorf("unexpected websocket message type")
			}
			if started {
				return nil, fmt.Errorf("unexpected text frame")
			}
			started = true
			message = append(message, payload...)
		case 0x0:
			if !started {
				return nil, fmt.Errorf("unexpected continuation frame")
			}
			message = append(message, payload...)
		default:
			return nil, fmt.Errorf("unsupported websocket opcode %d", opcode)
		}
		if len(message) > c.maxRead() {
			return nil, fmt.Errorf("websocket message too large")
		}
		if started && fin {
			return message, nil
		}
	}
}

func (c *Conn) WriteBinary(payload []byte) error {
	if len(payload) > c.maxWrite() {
		return fmt.Errorf("websocket message too large")
	}
	return c.writeFrame(0x2, payload)
}

func (c *Conn) WriteText(payload []byte) error {
	if c.nativeProtocol != "" {
		return fmt.Errorf("native binary messages required")
	}
	return c.writeFrame(0x1, payload)
}
func (c *Conn) Ping(payload []byte) error { return c.writeFrame(0x9, payload) }

// CloseWith sends a close frame with code and reason (cut to 120 bytes, the
// control frame limit is 125) and closes the socket without waiting for the
// peer's answer.
func (c *Conn) CloseWith(code uint16, reason string) error {
	payload := make([]byte, 2)
	binary.BigEndian.PutUint16(payload, code)
	if len(reason) > 120 {
		reason = reason[:120]
	}
	payload = append(payload, []byte(reason)...)
	_ = c.writeFrame(0x8, payload)
	return c.Close()
}

// Close closes the socket. It is safe to call more than once and from any
// goroutine; a blocked reader returns with an error.
func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *Conn) closeLocked() error {
	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

// readFrame reads and unmasks one frame. remaining is the number of bytes
// the current message may still grow by; larger data frames are rejected
// before their payload is allocated.
func (c *Conn) readFrame(remaining int) (opcode byte, fin bool, payload []byte, err error) {
	timeout := c.readTimeout
	if timeout <= 0 {
		timeout = defaultReadTimeout
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(timeout))
	first, err := c.reader.ReadByte()
	if err != nil {
		return 0, false, nil, err
	}
	second, err := c.reader.ReadByte()
	if err != nil {
		return 0, false, nil, err
	}
	if first&0x70 != 0 {
		return 0, false, nil, fmt.Errorf("unsupported websocket reserved bits")
	}
	fin = first&0x80 != 0
	opcode = first & 0x0F
	masked := second&0x80 != 0
	if !masked {
		return 0, false, nil, fmt.Errorf("client frames must be masked")
	}
	length := uint64(second & 0x7F)
	marker := length
	if length == 126 {
		var n uint16
		if err := binary.Read(c.reader, binary.BigEndian, &n); err != nil {
			return 0, false, nil, err
		}
		length = uint64(n)
	} else if length == 127 {
		if err := binary.Read(c.reader, binary.BigEndian, &length); err != nil {
			return 0, false, nil, err
		}
	}
	if (marker == 126 && length < 126) || (marker == 127 && length <= 65535) {
		return 0, false, nil, fmt.Errorf("noncanonical websocket length")
	}
	if opcode&8 != 0 {
		if !fin || length > 125 {
			return 0, false, nil, fmt.Errorf("invalid websocket control frame")
		}
	} else if remaining < 0 || length > uint64(remaining) {
		return 0, false, nil, fmt.Errorf("frame too large")
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.reader, mask[:]); err != nil {
		return 0, false, nil, err
	}
	payload = make([]byte, int(length))
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return 0, false, nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return opcode, fin, payload, nil
}

// writeFrame writes one unfragmented frame under the write lock. Any error
// closes the connection, see the package comment.
func (c *Conn) writeFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if err := c.writeFrameLocked(opcode, payload); err != nil {
		_ = c.closeLocked()
		return err
	}
	return nil
}

func (c *Conn) writeFrameLocked(opcode byte, payload []byte) error {
	timeout := 10 * time.Second
	if c.nativeProtocol != "" {
		timeout = 5 * time.Second
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(timeout))
	if err := c.writer.WriteByte(0x80 | (opcode & 0x0F)); err != nil {
		return err
	}
	length := len(payload)
	switch {
	case length < 126:
		if err := c.writer.WriteByte(byte(length)); err != nil {
			return err
		}
	case length <= 65535:
		if err := c.writer.WriteByte(126); err != nil {
			return err
		}
		if err := binary.Write(c.writer, binary.BigEndian, uint16(length)); err != nil {
			return err
		}
	default:
		if err := c.writer.WriteByte(127); err != nil {
			return err
		}
		if err := binary.Write(c.writer, binary.BigEndian, uint64(length)); err != nil {
			return err
		}
	}
	if _, err := c.writer.Write(payload); err != nil {
		return err
	}
	return c.writer.Flush()
}

func headerContains(header http.Header, name, value string) bool {
	for _, item := range header.Values(name) {
		for _, part := range strings.Split(item, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return true
			}
		}
	}
	return false
}

// originAllowed is the cross-site WebSocket hijacking guard: browsers send
// cookies with every WebSocket handshake, so the Origin header decides
// whether a page may use the visitor's Nelvi session.
func originAllowed(r *http.Request, policy OriginPolicy) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return policy.AllowMissingOrigin
	}

	// Desktop webviews may use custom schemes (for example tauri://) or,
	// depending on the host, an opaque/file origin. Those are accepted only
	// through an exact administrator-provided allowlist entry. No wildcard
	// matching is performed here.
	normalized := strings.TrimSuffix(strings.ToLower(origin), "/")
	for _, allowed := range policy.AllowedOrigins {
		if normalized == strings.TrimSuffix(strings.ToLower(strings.TrimSpace(allowed)), "/") {
			return true
		}
	}

	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host) && (strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https"))
}
