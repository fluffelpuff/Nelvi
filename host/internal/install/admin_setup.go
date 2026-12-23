package install

// The initial administrator is created using the Core's existing, one-time
// system.setup.complete protocol method. The installer connects only over the
// explicitly published loopback port; no credentials enter docker arguments,
// process environments, configuration files or progress messages.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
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
	"strconv"
	"strings"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

func completeInitialAdmin(ctx context.Context, port int, origin, organization, setupToken string, admin InitialAdmin) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || port < 1 || port > 65535 {
		return errors.New("ADMIN_SETUP_INVALID_TARGET")
	}
	conn, err := (&net.Dialer{Timeout: 7 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return errors.New("ADMIN_SETUP_CONNECTION_FAILED")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(45 * time.Second))
	keyRaw := make([]byte, 16)
	if _, err = rand.Read(keyRaw); err != nil {
		return errors.New("ADMIN_SETUP_RANDOM_FAILED")
	}
	key := base64.StdEncoding.EncodeToString(keyRaw)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+"/ws", nil)
	if err != nil {
		return errors.New("ADMIN_SETUP_REQUEST_FAILED")
	}
	req.Host = u.Host
	req.Header.Set("Origin", strings.TrimRight(origin, "/"))
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if err = req.Write(conn); err != nil {
		return errors.New("ADMIN_SETUP_HANDSHAKE_FAILED")
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, req)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		return errors.New("ADMIN_SETUP_HANDSHAKE_REJECTED")
	}
	expected := sha1.Sum([]byte(key + wsGUID))
	if response.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(expected[:]) {
		return errors.New("ADMIN_SETUP_HANDSHAKE_INVALID")
	}
	client := &bootstrapWS{conn: conn, reader: reader}
	if err := client.send(map[string]any{
		"protocol": "nelvi/1", "type": "hello", "id": "setup-hello", "supported": []string{"nelvi/1"},
		"client": map[string]string{"name": "Nelvi Host Installer", "version": "1.0.0", "kind": "web", "platform": "host"},
	}); err != nil {
		return errors.New("ADMIN_SETUP_HELLO_FAILED")
	}
	var hello struct {
		Protocol string `json:"protocol"`
		Type     string `json:"type"`
		ID       string `json:"id"`
	}
	if err := client.receive(&hello); err != nil || hello.Type != "welcome" || hello.ID != "setup-hello" || hello.Protocol != "nelvi/1" {
		return errors.New("ADMIN_SETUP_WELCOME_FAILED")
	}
	var status struct {
		Required bool `json:"required"`
	}
	if err := client.rpc("setup-status", "system.setup.status", map[string]string{}, &status); err != nil {
		return err
	}
	if !status.Required {
		return errors.New("ADMIN_SETUP_ALREADY_COMPLETE")
	}
	return client.rpc("setup-complete", "system.setup.complete", map[string]string{
		"username": admin.Username, "displayName": admin.DisplayName, "password": admin.Password,
		"organizationName": organization, "setupToken": setupToken,
	}, nil)
}

type bootstrapWS struct {
	conn   net.Conn
	reader *bufio.Reader
}

func (w *bootstrapWS) send(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return w.frame(1, data)
}

// A WebSocket client MUST mask outgoing frames, including control frames.
func (w *bootstrapWS) frame(opcode byte, payload []byte) error {
	if len(payload) > 1<<20 {
		return errors.New("ADMIN_SETUP_MESSAGE_TOO_LARGE")
	}
	var out bytes.Buffer
	out.WriteByte(0x80 | opcode)
	switch {
	case len(payload) < 126:
		out.WriteByte(0x80 | byte(len(payload)))
	case len(payload) <= 65535:
		out.WriteByte(0x80 | 126)
		_ = binary.Write(&out, binary.BigEndian, uint16(len(payload)))
	default:
		out.WriteByte(0x80 | 127)
		_ = binary.Write(&out, binary.BigEndian, uint64(len(payload)))
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	out.Write(mask[:])
	for i, v := range payload {
		out.WriteByte(v ^ mask[i%4])
	}
	_, err := w.conn.Write(out.Bytes())
	return err
}

func (w *bootstrapWS) receive(dst any) error {
	message := make([]byte, 0, 4096)
	for {
		a, err := w.reader.ReadByte()
		if err != nil {
			return err
		}
		b, err := w.reader.ReadByte()
		if err != nil {
			return err
		}
		if b&0x80 != 0 { // Server frames must never be masked.
			return errors.New("ADMIN_SETUP_INVALID_WS_FRAME")
		}
		length := uint64(b & 0x7f)
		if length == 126 {
			var n uint16
			if err := binary.Read(w.reader, binary.BigEndian, &n); err != nil {
				return err
			}
			length = uint64(n)
		} else if length == 127 {
			if err := binary.Read(w.reader, binary.BigEndian, &length); err != nil {
				return err
			}
		}
		if length > 1<<20 || uint64(len(message))+length > 1<<20 {
			return errors.New("ADMIN_SETUP_RESPONSE_TOO_LARGE")
		}
		chunk := make([]byte, int(length))
		if _, err := io.ReadFull(w.reader, chunk); err != nil {
			return err
		}
		switch a & 0x0f {
		case 8:
			return errors.New("ADMIN_SETUP_CONNECTION_CLOSED")
		case 9:
			if err := w.frame(10, chunk); err != nil {
				return err
			}
			continue
		case 10:
			continue
		case 1:
			message = message[:0]
		case 0:
			if len(message) == 0 {
				return errors.New("ADMIN_SETUP_INVALID_FRAGMENT")
			}
		default:
			return errors.New("ADMIN_SETUP_UNEXPECTED_WS_FRAME")
		}
		message = append(message, chunk...)
		if a&0x80 != 0 {
			return json.Unmarshal(message, dst)
		}
	}
}

func (w *bootstrapWS) rpc(id, method string, params any, dst any) error {
	if err := w.send(map[string]any{"protocol": "nelvi/1", "type": "request", "id": id, "method": method, "params": params}); err != nil {
		return errors.New("ADMIN_SETUP_REQUEST_SEND_FAILED")
	}
	for i := 0; i < 60; i++ {
		var resp struct {
			Type   string          `json:"type"`
			ID     string          `json:"id"`
			OK     bool            `json:"ok"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := w.receive(&resp); err != nil {
			return errors.New("ADMIN_SETUP_RESPONSE_FAILED")
		}
		if resp.Type == "response" && resp.ID == id {
			if !resp.OK {
				if resp.Error != nil && resp.Error.Code != "" {
					return fmt.Errorf("ADMIN_SETUP_%s", resp.Error.Code)
				}
				return errors.New("ADMIN_SETUP_REJECTED")
			}
			if dst == nil {
				return nil
			}
			if err := json.Unmarshal(resp.Result, dst); err != nil {
				return errors.New("ADMIN_SETUP_INVALID_RESPONSE")
			}
			return nil
		}
	}
	return errors.New("ADMIN_SETUP_RESPONSE_MISSING")
}
