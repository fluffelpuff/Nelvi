package servicecontroller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const terminalTestToken = "token-for-terminal-controller-test-0123456789"
const terminalTestID = "0123456789abcdef0123456789abcdef"

type terminalHTTPTestController struct {
	Controller              // Existing NService methods are irrelevant to this terminal-only contract.
	opened, closed, cleaned int
	writes                  []TerminalFrame
	events                  chan TerminalFrame
}

func (c *terminalHTTPTestController) TerminalOpen(_ context.Context, cols, rows int) (TerminalOpen, error) {
	c.opened++
	return TerminalOpen{ID: terminalTestID, Cols: cols, Rows: rows}, nil
}
func (c *terminalHTTPTestController) TerminalWrite(_ context.Context, _ string, f TerminalFrame) error {
	c.writes = append(c.writes, f)
	return nil
}
func (c *terminalHTTPTestController) TerminalEvents(_ context.Context, _ string) (<-chan TerminalFrame, error) {
	return c.events, nil
}
func (c *terminalHTTPTestController) TerminalClose(_ context.Context, _ string) error {
	c.closed++
	return nil
}
func (c *terminalHTTPTestController) TerminalCleanup(_ context.Context) error {
	c.cleaned++
	return nil
}

func TestTerminalControllerPrivateHTTPContract(t *testing.T) {
	mock := &terminalHTTPTestController{events: make(chan TerminalFrame, 2)}
	handler, err := NewHTTPHandler(mock, HTTPConfig{Token: terminalTestToken})
	if err != nil {
		t.Fatal(err)
	}
	service := httptest.NewServer(handler)
	defer service.Close()
	unauthorized, err := http.Post(service.URL+"/v1/terminals", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	unauthorized.Body.Close()
	if unauthorized.StatusCode != http.StatusUnauthorized || mock.opened != 0 {
		t.Fatalf("unauthenticated terminal opened: status=%d count=%d", unauthorized.StatusCode, mock.opened)
	}
	client, err := NewClient(service.URL, terminalTestToken, service.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	opened, err := client.TerminalOpen(ctx, 90, 30)
	if err != nil || opened.ID != terminalTestID || mock.opened != 1 {
		t.Fatalf("open: %+v err=%v", opened, err)
	}
	if err := client.TerminalWrite(ctx, opened.ID, TerminalFrame{Type: "resize", Cols: 120, Rows: 40}); err != nil {
		t.Fatal(err)
	}
	if len(mock.writes) != 1 || mock.writes[0].Cols != 120 {
		t.Fatalf("resize lost: %+v", mock.writes)
	}
	mock.events <- TerminalFrame{Type: "output", Data: "YWJj"}
	close(mock.events)
	frames := 0
	if err := client.TerminalEvents(ctx, opened.ID, func(f TerminalFrame) error {
		if f.Data != "YWJj" {
			t.Errorf("unexpected frame: %+v", f)
		}
		frames++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if frames != 1 {
		t.Fatalf("got %d streamed frames", frames)
	}
	if err := client.TerminalClose(ctx, opened.ID); err != nil {
		t.Fatal(err)
	}
	if err := client.TerminalCleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if mock.closed != 1 || mock.cleaned != 1 {
		t.Fatalf("close/cleanup not called: %+v", mock)
	}
}

func TestTerminalStreamAllowsExactlyOneConsumerUntilRelease(t *testing.T) {
	controller := &DockerController{terminals: map[string]*terminalProcess{
		terminalTestID: {id: terminalTestID, events: make(chan TerminalFrame, 2)},
	}}
	if _, err := controller.TerminalEvents(context.Background(), terminalTestID); err != nil {
		t.Fatal(err)
	}
	if _, err := controller.TerminalEvents(context.Background(), terminalTestID); err == nil {
		t.Fatal("concurrent terminal consumers accepted")
	}
	controller.TerminalReleaseEvents(terminalTestID)
	if _, err := controller.TerminalEvents(context.Background(), terminalTestID); err != nil {
		t.Fatalf("detached Core stream could not reconnect: %v", err)
	}
}
