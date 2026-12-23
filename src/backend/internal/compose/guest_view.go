package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"nelvi/internal/nar"
)

// GuestViewResolver calls the Core over the internal service network, not
// through a browser, and never forwards user credentials or app IDs.
type GuestViewResolver interface {
	ResolveGuestView(ctx context.Context, host, page, slot string) (json.RawMessage, error)
}

// maxAppViewBytes fits the largest Nexa program of an app in Base64.
const maxAppViewBytes = nar.MaxNexaProgramBytes/3*4 + 64*1024

type CoreGuestViewClient struct {
	Endpoint     string
	ServiceToken string
	HTTP         *http.Client
}

func (c CoreGuestViewClient) ResolveGuestView(ctx context.Context, host, page, slot string) (json.RawMessage, error) {
	endpoint, err := url.Parse(c.Endpoint)
	if err != nil || endpoint.Scheme != "http" && endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "" {
		return nil, errors.New("invalid internal Core endpoint")
	}
	if len(c.ServiceToken) < 32 {
		return nil, errors.New("service token not configured")
	}
	body, _ := json.Marshal(map[string]string{"host": host, "path": page, "slot": slot})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Endpoint, "/")+"/_nelvi/internal/compose/guest-view", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "NelviService "+c.ServiceToken)
	request.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := safeClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("not eligible")
	}
	if response.ContentLength > maxAppViewBytes {
		return nil, errors.New("response too large")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxAppViewBytes+1))
	if err != nil || len(raw) > maxAppViewBytes || !json.Valid(raw) {
		return nil, errors.New("invalid guest view")
	}
	return json.RawMessage(raw), nil
}

// Keep public service reads rate-limited even when no user is logged in.
type guestViewLimiter struct {
	limit   int
	mu      sync.Mutex
	clients map[string]guestWindow
}
type guestWindow struct {
	from  time.Time
	count int
}

func (l *guestViewLimiter) allow(remote string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.clients == nil {
		l.clients = make(map[string]guestWindow)
	}
	if len(l.clients) > 2048 {
		for k, v := range l.clients {
			if now.Sub(v.from) >= time.Minute {
				delete(l.clients, k)
			}
		}
	}
	if len(l.clients) > 4096 {
		return false
	}
	v := l.clients[remote]
	if now.Sub(v.from) >= time.Minute {
		v = guestWindow{from: now}
	}
	v.count++
	l.clients[remote] = v
	limit := l.limit
	if limit <= 0 {
		limit = 40
	}
	return v.count <= limit
}
