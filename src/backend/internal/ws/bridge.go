package ws

import (
	"context"
	"io"
	"time"
)

// BridgeBinary is the bounded RFB byte-stream transport shared by the Native
// provider and the explicitly local developer lab. Admission, identity and
// lifetime ownership remain with the caller; this is only a byte bridge.
func BridgeBinary(ctx context.Context, conn *Conn, input io.WriteCloser, output io.Reader) string {
	done := make(chan string, 2)
	go func() {
		reason := "websocket-input-closed"
		defer func() { done <- reason }()
		for {
			data, err := conn.ReadBinary()
			if err != nil {
				return
			}
			if len(data) > 64<<10 {
				reason = "websocket-input-limit"
				return
			}
			if _, err = input.Write(data); err != nil {
				reason = "bridge-input-closed"
				return
			}
		}
	}()
	go func() {
		reason := "bridge-output-closed"
		defer func() { done <- reason }()
		buf := make([]byte, 32<<10)
		for {
			n, err := output.Read(buf)
			if n > 0 && conn.WriteBinary(buf[:n]) != nil {
				reason = "websocket-output-closed"
				return
			}
			if err != nil {
				return
			}
		}
	}()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "stream-context-ended"
		case reason := <-done:
			return reason
		case <-tick.C:
			if conn.Ping(nil) != nil {
				return "websocket-ping-failed"
			}
		}
	}
}
