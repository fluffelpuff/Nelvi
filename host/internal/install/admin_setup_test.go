package install

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

// Exercise the actual Core hello / setup.status / setup.complete protocol
// transport, including the masking required of a WebSocket client.
func TestInitialAdminUsesCoreSetupProtocol(t *testing.T) {
	finished := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, ok := w.(http.Hijacker)
		if !ok {
			finished <- fmt.Errorf("no hijacker")
			return
		}
		conn, rw, err := h.Hijack()
		if err != nil {
			finished <- err
			return
		}
		defer conn.Close()
		accept := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + wsGUID))
		_, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(accept[:]))
		if err == nil {
			err = rw.Flush()
		}
		if err != nil {
			finished <- err
			return
		}
		for step, expected := range []string{"hello", "system.setup.status", "system.setup.complete"} {
			payload, e := readMaskedSetupTestFrame(rw.Reader)
			if e != nil {
				finished <- e
				return
			}
			var msg struct {
				Type   string            `json:"type"`
				Method string            `json:"method"`
				Params map[string]string `json:"params"`
			}
			if e = json.Unmarshal(payload, &msg); e != nil {
				finished <- e
				return
			}
			if (step == 0 && msg.Type != expected) || (step != 0 && msg.Method != expected) {
				finished <- fmt.Errorf("step %d received %s/%s", step, msg.Type, msg.Method)
				return
			}
			if step == 2 && (msg.Params["username"] != "admin" || msg.Params["displayName"] != "Owner" || msg.Params["password"] != "ExamplePassword1234!" || msg.Params["setupToken"] != "some-token" || msg.Params["organizationName"] != "Example Org") {
				finished <- fmt.Errorf("initial setup payload differs")
				return
			}
			answer := `{ "protocol": "nelvi/1", "type":"response", "id":"setup-complete", "ok":true, "result":{} }`
			if step == 0 {
				answer = `{ "protocol":"nelvi/1", "type":"welcome", "id":"setup-hello" }`
			} else if step == 1 {
				answer = `{ "protocol":"nelvi/1", "type":"response", "id":"setup-status", "ok":true, "result": {"required":true} }`
			}
			if e = writeSetupTestFrame(rw.Writer, []byte(answer)); e != nil {
				finished <- e
				return
			}
		}
		finished <- nil
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	err = completeInitialAdmin(context.Background(), port, "http://localhost:"+u.Port(), "Example Org", "some-token", InitialAdmin{Username: "admin", DisplayName: "Owner", Password: "ExamplePassword1234!"})
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func readMaskedSetupTestFrame(r *bufio.Reader) ([]byte, error) {
	if _, err := r.ReadByte(); err != nil {
		return nil, err
	}
	b, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	if b&0x80 == 0 {
		return nil, fmt.Errorf("unmasked client frame")
	}
	length := uint64(b & 0x7f)
	if length == 126 {
		var n uint16
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return nil, err
		}
		length = uint64(n)
	}
	if length > 16384 {
		return nil, fmt.Errorf("invalid frame size")
	}
	mask := make([]byte, 4)
	if _, err := io.ReadFull(r, mask); err != nil {
		return nil, err
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return payload, nil
}

func writeSetupTestFrame(w *bufio.Writer, data []byte) error {
	w.WriteByte(0x81)
	if len(data) < 126 {
		w.WriteByte(byte(len(data)))
	} else {
		w.WriteByte(126)
		_ = binary.Write(w, binary.BigEndian, uint16(len(data)))
	}
	if _, err := w.Write(data); err != nil {
		return err
	}
	return w.Flush()
}
