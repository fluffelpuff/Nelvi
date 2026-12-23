// The system container local manager. The private P8 controller transport
// uses the existing Core admission authority; no guest listener is exposed.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

func main() {
	if sandbox.HandleDirectInit(os.Args) {
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "profile-inventory" {
		proof, err := sandbox.ReadOfflineProfileEvidence()
		if err != nil {
			switch err.Error() {
			case "NATIVE_PRIVATE_MOUNT_PATH", "NATIVE_PRIVATE_MOUNT_NESTED", "NATIVE_PRIVATE_MOUNT_MULTIPLE_MOUNTS", "NATIVE_PRIVATE_MOUNT_NOT_READONLY", "NATIVE_PRIVATE_MOUNT_PROPAGATION", "NATIVE_PRIVATE_MOUNT_MOUNT_REQUIRED", "NATIVE_PROFILE_MOUNT_CHANGED", "NATIVE_PROFILE_INVENTORY_CHANGED", "NATIVE_PROFILE_INVENTORY_MISSING", "NATIVE_PROFILE_INVENTORY_LIMIT":
				fmt.Fprintln(os.Stderr, err.Error())
			default:
				fmt.Fprintln(os.Stderr, "NATIVE_PROFILE_INVENTORY_UNVERIFIED")
			}
			os.Exit(1)
		}
		if err := json.NewEncoder(os.Stdout).Encode(proof); err != nil {
			os.Exit(1)
		}
		return
	}
	probe := len(os.Args) == 2 && os.Args[1] == "apk-oci-self-test"
	directProbe := len(os.Args) == 2 && os.Args[1] == "native-direct-self-test"
	if len(os.Args) != 1 && !probe && !directProbe {
		fmt.Fprintln(os.Stderr, "P3_MANAGER_UNEXPECTED_ARGUMENT")
		os.Exit(1)
	}
	stop, stopNotify := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopNotify()
	manager, err := sandbox.BootstrapManager()
	if err != nil || manager == nil {
		fmt.Fprintln(os.Stderr, "P5_MANAGER_BLOCKED:", err)
		os.Exit(1)
	}
	if probe {
		ctx, cancel := context.WithTimeout(stop, 90*time.Second)
		err = manager.ProbeAPKWorker(ctx)
		cancel()
		if err != nil {
			fmt.Println("P4_APK_OCI_SELF_TEST_FAILED:", sandbox.APKProbeFailureCodes(err))
			os.Exit(1)
		}
		fmt.Println("P4_APK_OCI_SELF_TEST_PASS")
		return
	}
	if directProbe {
		ctx, cancel := context.WithTimeout(stop, 90*time.Second)
		err = manager.ProbeDirectGuest(ctx)
		cancel()
		if err != nil {
			// Only stable internal error codes, never raw filesystem paths or
			// application output, leave the disposable manager.
			codes := regexp.MustCompile(`\b(?:NATIVE_DIRECT|P[0-9]+)_[A-Z0-9_]{2,100}\b`).FindAllString(err.Error(), 16)
			fmt.Println("NATIVE_DIRECT_SELF_TEST_FAILED:", strings.Join(codes, ","))
			os.Exit(1)
		}
		fmt.Println("NATIVE_DIRECT_SELF_TEST_PASS")
		return
	}
	closeControl, err := manager.StartProviderControl(stop)
	if err != nil {
		fmt.Fprintln(os.Stderr, "P8_CONTROL_BLOCKED:", err)
		os.Exit(1)
	}
	defer closeControl()
	if err = os.WriteFile("/run/nelvi-native-ready", nil, 0600); err != nil {
		fmt.Fprintln(os.Stderr, "P3_MANAGER_READY_MARKER:", err)
		os.Exit(1)
	}
	fmt.Println("P3_MANAGER_DELEGATION_PASS")
	fmt.Println("P5_MANAGER_RECOVERY_PASS")
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	blocked := false
	for {
		select {
		case <-stop.Done():
			_ = os.Remove("/run/nelvi-native-ready")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err = manager.ShutdownSessions(ctx, 5*time.Second)
			cancel()
			if err != nil {
				fmt.Fprintln(os.Stderr, "P5_MANAGER_SHUTDOWN_RECOVERY_REQUIRED")
				os.Exit(1)
			}
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(stop, 15*time.Second)
			err = manager.PollSessions(ctx)
			cancel()
			if err != nil && !blocked {
				_ = os.Remove("/run/nelvi-native-ready")
				fmt.Fprintln(os.Stderr, "P5_MANAGER_SESSION_RECOVERY_REQUIRED")
				blocked = true
			} else if err == nil && blocked && stop.Err() == nil {
				// An authorized scoped recovery can restore local manager
				// readiness. A blocked journal never returns a clean poll.
				if err = os.WriteFile("/run/nelvi-native-ready", nil, 0600); err == nil {
					blocked = false
					fmt.Println("P5_MANAGER_RECOVERY_PASS")
				}
			}
		}
	}
}
