package servicecontroller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

func (c *Client) TerminalOpen(ctx context.Context, cols, rows int) (TerminalOpen, error) {
	var response TerminalOpen
	data, _ := json.Marshal(TerminalOpen{Cols: cols, Rows: rows})
	request, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/terminals", bytes.NewReader(data))
	if err != nil {
		return response, err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	long := *c
	long.http = &http.Client{Transport: c.http.Transport, Timeout: 3 * time.Minute}
	return response, long.do(request, &response)
}
func (c *Client) TerminalWrite(ctx context.Context, id string, f TerminalFrame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/terminals/"+url.PathEscape(id)+"/write", bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	return c.do(request, nil)
}
func (c *Client) TerminalClose(ctx context.Context, id string) error {
	request, err := http.NewRequestWithContext(ctx, "DELETE", c.baseURL+"/v1/terminals/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	return c.do(request, nil)
}
func (c *Client) TerminalCleanup(ctx context.Context) error {
	request, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/terminals/cleanup", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	return c.do(request, nil)
}
func (c *Client) TerminalEvents(ctx context.Context, id string, handle func(TerminalFrame) error) error {
	request, err := http.NewRequestWithContext(ctx, "GET", c.baseURL+"/v1/terminals/"+url.PathEscape(id)+"/events", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	// Never use the ordinary 16-minute controller RPC timeout for a PTY stream.
	streamClient := &http.Client{Transport: c.http.Transport, Timeout: 0}
	response, err := streamClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		return fmt.Errorf("terminal stream HTTP %d: %s", response.StatusCode, string(body))
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<30))
	for {
		var f TerminalFrame
		if err := decoder.Decode(&f); err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return nil
			}
			return err
		}
		if f.Type == "heartbeat" {
			continue
		}
		if err := handle(f); err != nil {
			return err
		}
	}
}

var _ = time.Second
