package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRC85StartupRetryRecoversWithoutDockerHealthcheck(t *testing.T) {
	attempts := 0
	got, err := retryStartup(context.Background(), "test", time.Millisecond, 2*time.Millisecond, func() (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("not ready")
		}
		return "ready", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got != "ready" || attempts != 3 {
		t.Fatalf("got=%q attempts=%d", got, attempts)
	}
}
