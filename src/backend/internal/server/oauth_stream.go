package server

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"nelvi/internal/protocol"
)

// prepareOAuthEventStream sends provider SSE events through the existing Nelvi
// WS stream protocol. The OAuth request was already authorized and prepared by
// oauthConnectionRequest; this helper never sees or returns OAuth tokens.
func (s *Server) prepareOAuthEventStream(c *client, request *http.Request, providerClient *http.Client, verify func(context.Context) bool) (protocol.StreamDescriptor, func()) {
	streamID := randomID("stream", 12)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	c.streamsMu.Lock()
	c.streams[streamID] = cancel
	c.streamsMu.Unlock()
	descriptor := protocol.StreamDescriptor{StreamID: streamID, Direction: "server-to-client", ContentType: "text/event-stream", Metadata: map[string]any{"source": "oauth2", "format": "sse"}}
	start := func() {
		go func() {
			defer s.guardGoroutine("ws.stream.oauth", c)
			defer cancel()
			defer func() {
				c.streamsMu.Lock()
				delete(c.streams, streamID)
				c.streamsMu.Unlock()
			}()
			var seq uint64
			send := func(data map[string]any) bool {
				if ctx.Err() != nil {
					return false
				}
				seq++
				return c.conn.WriteJSON(protocol.StreamChunk{Protocol: protocol.Name, Type: "stream.chunk", StreamID: streamID, Sequence: seq, Data: data, Time: time.Now().UTC()}) == nil
			}
			fail := func(code, message string) {
				_ = c.conn.WriteJSON(protocol.StreamError{Protocol: protocol.Name, Type: "stream.error", StreamID: streamID, Error: protocol.Error{Code: code, Message: message, Category: "application"}, Time: time.Now().UTC()})
			}
			// A stream outlives the initiating RPC. Check the original workspace
			// before starting and cancel the upstream when its authority changes.
			check := func() bool {
				checkCtx, stop := context.WithTimeout(ctx, 2*time.Second)
				defer stop()
				return verify(checkCtx)
			}
			if !check() {
				fail("OAUTH_STREAM_DENIED", "OAuth stream authorization is no longer valid")
				return
			}
			go func() {
				tick := time.NewTicker(2 * time.Second)
				defer tick.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-tick.C:
						if !check() {
							cancel()
							return
						}
					}
				}
			}()
			upstream := request.Clone(ctx)
			// The normal OAuth client's 10s timeout cannot govern streaming;
			// retain its transport and redirect policy but use the stream context.
			hc := *providerClient
			hc.Timeout = 0
			resp, err := hc.Do(upstream)
			if err != nil {
				if ctx.Err() != nil {
					fail("OAUTH_STREAM_CANCELLED", "OAuth stream cancelled or timed out")
				} else {
					fail("OAUTH_STREAM_FAILED", "OAuth stream unavailable")
				}
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				fail("OAUTH_STREAM_HTTP_ERROR", "OAuth provider stream returned HTTP "+http.StatusText(resp.StatusCode))
				return
			}
			if ct := strings.ToLower(resp.Header.Get("Content-Type")); !strings.HasPrefix(ct, "text/event-stream") {
				fail("OAUTH_STREAM_CONTENT_TYPE", "OAuth provider did not return an SSE stream")
				return
			}
			if !send(map[string]any{"type": "open", "status": resp.StatusCode}) {
				if ctx.Err() != nil {
					fail("OAUTH_STREAM_CANCELLED", "OAuth stream cancelled or timed out")
				}
				return
			}
			if err := forwardOAuthSSE(resp, send); err != nil {
				if ctx.Err() != nil {
					fail("OAUTH_STREAM_CANCELLED", "OAuth stream cancelled or timed out")
				} else {
					fail("OAUTH_STREAM_FAILED", "OAuth stream failed or exceeded its limits")
				}
				return
			}
			if ctx.Err() != nil {
				fail("OAUTH_STREAM_CANCELLED", "OAuth stream cancelled or timed out")
				return
			}
			_ = c.conn.WriteJSON(protocol.StreamEnd{Protocol: protocol.Name, Type: "stream.end", StreamID: streamID, Sequence: seq, Summary: map[string]any{"reason": "completed", "events": seq - 1}, Time: time.Now().UTC()})
		}()
	}
	return descriptor, start
}

// SSE parser follows the event/data/id framing; it never buffers the entire
// upstream response. Limits prevent one app from exhausting Core memory.
func forwardOAuthSSE(resp *http.Response, send func(map[string]any) bool) error {
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 16*1024), 256*1024)
	var name, id string
	var data []string
	var consumed int64
	emit := func() error {
		if len(data) > 0 {
			if !send(map[string]any{"type": "event", "event": name, "id": id, "data": strings.Join(data, "\n")}) {
				return errors.New("stream send failed")
			}
		}
		name, id, data = "", "", nil
		return nil
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		consumed += int64(len(line) + 1)
		if consumed > 16<<20 {
			return errors.New("stream exceeded 16 MiB")
		}
		if line == "" {
			if err := emit(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, hasColon := strings.Cut(line, ":")
		if hasColon {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "event":
			name = value
		case "id":
			if !strings.ContainsRune(value, 0) {
				id = value
			}
		case "data":
			data = append(data, value)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return emit()
}
