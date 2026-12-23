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
	"time"
)

type SubmissionClient interface {
	SubmitComposeForm(context.Context, string, string, string, map[string]string) error
}

func (c CoreGuestViewClient) SubmitComposeForm(ctx context.Context, host, path, slot string, values map[string]string) error {
	endpoint, e := url.Parse(c.Endpoint)
	if e != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" || endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || len(c.ServiceToken) < 32 {
		return errors.New("Core unavailable")
	}
	body, _ := json.Marshal(map[string]any{"host": host, "path": path, "slot": slot, "values": values})
	req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+"/_nelvi/internal/compose/submission", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "NelviService "+c.ServiceToken)
	req.Header.Set("Content-Type", "application/json")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	safe := *client
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := safe.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 256))
	if resp.StatusCode != http.StatusCreated {
		return errors.New("submission denied")
	}
	return nil
}
