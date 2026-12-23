// Local, session-scoped Sway resize adapter. No listener or Docker access.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"nelvi/internal/runtimeprovider"
)

const output = "HEADLESS-1"

type runCommand func(context.Context, ...string) ([]byte, error)

// A valid, active output is authoritative. A failed IPC call or an output
// that has not appeared yet is retryable; an explicit rejection with a
// verified wrong geometry is not.
var errDisplayRejected = errors.New("compositor rejected requested geometry")

func outputMatches(ctx context.Context, size runtimeprovider.NativeDisplaySize, run runCommand) (bool, bool, error) {
	raw, err := run(ctx, "-r", "-t", "get_outputs")
	if err != nil {
		return false, false, fmt.Errorf("sway outputs: %w", err)
	}
	var outputs []struct {
		Name        string `json:"name"`
		Active      bool   `json:"active"`
		CurrentMode struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"current_mode"`
	}
	if err := json.Unmarshal(raw, &outputs); err != nil {
		return false, false, fmt.Errorf("invalid compositor output response: %w", err)
	}
	for _, o := range outputs {
		if o.Name == output && o.Active && o.CurrentMode.Width > 0 && o.CurrentMode.Height > 0 {
			return o.CurrentMode.Width == size.Width && o.CurrentMode.Height == size.Height, true, nil
		}
	}
	return false, false, nil
}

func resize(ctx context.Context, size runtimeprovider.NativeDisplaySize, run runCommand) error {
	if err := size.Validate(); err != nil {
		return fmt.Errorf("%w: %v", errDisplayRejected, err)
	}
	matches, active, err := outputMatches(ctx, size, run)
	if err != nil {
		return err
	}
	if matches {
		return nil
	}
	if !active {
		return fmt.Errorf("compositor output not available yet")
	}
	raw, _ := run(ctx, "-r", fmt.Sprintf("output %s mode --custom %dx%d", output, size.Width, size.Height))
	var replies []struct {
		Success bool `json:"success"`
	}
	rejected := json.Unmarshal(raw, &replies) == nil && len(replies) == 1 && !replies[0].Success
	// Even an unsuccessful command may have applied the mode. Recheck the
	// actual geometry before treating the operation as failed.
	for {
		matches, active, err = outputMatches(ctx, size, run)
		if err != nil {
			return err
		}
		if matches {
			return nil
		}
		if rejected && active && ctx.Err() == nil {
			return errDisplayRejected
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("compositor did not confirm requested geometry: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: nelvi-native-display WIDTH HEIGHT")
		os.Exit(2)
	}
	w, e1 := strconv.Atoi(os.Args[1])
	h, e2 := strconv.Atoi(os.Args[2])
	if e1 != nil || e2 != nil {
		fmt.Fprintln(os.Stderr, "invalid dimensions")
		os.Exit(2)
	}
	if os.Getenv("SWAYSOCK") == "" {
		sockets, err := filepath.Glob("/tmp/nelvi-wayland/sway-ipc.*.sock")
		if err != nil || len(sockets) != 1 {
			fmt.Fprintln(os.Stderr, "session compositor socket unavailable or ambiguous")
			os.Exit(1)
		}
		if err := os.Setenv("SWAYSOCK", sockets[0]); err != nil {
			os.Exit(1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := resize(ctx, runtimeprovider.NativeDisplaySize{Width: w, Height: h}, func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/bin/swaymsg", args...).Output()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errDisplayRejected) {
			os.Exit(2)
		}
		os.Exit(1)
	}
	fmt.Printf("%dx%d\n", w, h)
}
