package main

import (
	"context"
	"errors"
	"nelvi/internal/runtimeprovider"
	"reflect"
	"testing"
	"time"
)

const oldOutput = `[{"name":"HEADLESS-1","active":true,"current_mode":{"width":640,"height":480}}]`
const desiredOutput = `[{"name":"HEADLESS-1","active":true,"current_mode":{"width":1280,"height":720}}]`

var desired = runtimeprovider.NativeDisplaySize{Width: 1280, Height: 720}

func TestAlreadyCorrectSkipsResize(t *testing.T) {
	calls := 0
	err := resize(context.Background(), desired, func(_ context.Context, args ...string) ([]byte, error) {
		calls++
		if !reflect.DeepEqual(args, []string{"-r", "-t", "get_outputs"}) {
			t.Fatalf("unexpected command %v", args)
		}
		return []byte(desiredOutput), nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
func TestResizeConfirmsRealOutput(t *testing.T) {
	for _, commandErr := range []error{nil, errors.New("exit status 1")} {
		calls := 0
		err := resize(context.Background(), desired, func(_ context.Context, args ...string) ([]byte, error) {
			calls++
			switch calls {
			case 1:
				return []byte(oldOutput), nil
			case 2:
				if !reflect.DeepEqual(args, []string{"-r", "output HEADLESS-1 mode --custom 1280x720"}) {
					t.Fatalf("args: %v", args)
				}
				return []byte(`[{"success":true}]`), commandErr
			default:
				return []byte(desiredOutput), nil
			}
		})
		if err != nil || calls != 3 {
			t.Fatalf("calls=%d err=%v", calls, err)
		}
	}
}
func TestResizeFailsClosed(t *testing.T) {
	for _, reply := range []string{`[{"success":false}]`, `garbage`, `[{"success":true}]`} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		calls := 0
		err := resize(ctx, desired, func(_ context.Context, _ ...string) ([]byte, error) {
			calls++
			if calls == 2 {
				return []byte(reply), nil
			}
			return []byte(oldOutput), nil
		})
		cancel()
		if err == nil {
			t.Errorf("accepted %s", reply)
		}
		if reply == `[{"success":false}]` && !errors.Is(err, errDisplayRejected) {
			t.Errorf("expected permanent rejection: %v", err)
		}
	}
	err := resize(context.Background(), runtimeprovider.NativeDisplaySize{Width: 99999, Height: 500}, func(_ context.Context, _ ...string) ([]byte, error) {
		t.Fatal("invalid request reached sway")
		return nil, nil
	})
	if !errors.Is(err, errDisplayRejected) {
		t.Fatal("accepted oversized display")
	}
}
func TestMissingOutputIsTemporary(t *testing.T) {
	err := resize(context.Background(), desired, func(_ context.Context, _ ...string) ([]byte, error) { return []byte(`[]`), nil })
	if err == nil || errors.Is(err, errDisplayRejected) {
		t.Fatalf("unexpected: %v", err)
	}
}
