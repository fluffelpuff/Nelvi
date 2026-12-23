//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"nelvi/internal/networkgateway"
)

func main() {
	if len(os.Args) != 1 || os.Geteuid() != 0 || !confined() {
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	// The system container's existing Docker log transport receives only
	// bounded structured scope evidence, not destinations or raw errors.
	if err := networkgateway.ServeNativeGateway(ctx, func(e networkgateway.NativeGatewayEvidence) {
		raw, err := json.Marshal(e)
		if err != nil {
			log.Print("P10_GATEWAY_EVIDENCE_ENCODING_FAILED")
			return
		}
		log.Print("P10_GATEWAY_EVIDENCE " + string(raw))
	}); err != nil {
		fmt.Fprintln(os.Stderr, "P6_GATEWAY_START_FAILED")
		os.Exit(1)
	}
}

func confined() bool {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	return confinedStatus(string(raw))
}
func confinedStatus(raw string) bool {
	filters := 0
	filterSeen := false
	want := map[string]string{"NoNewPrivs": "1", "Seccomp": "2", "CapEff": "0000000000000001", "CapPrm": "0000000000000001", "CapBnd": "0000000000000001", "CapAmb": "0000000000000000", "CapInh": "0000000000000000"}
	for _, line := range strings.Split(raw, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok && key == "Seccomp_filters" {
			if filterSeen {
				return false
			}
			filterSeen = true
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n <= 0 {
				return false
			}
			filters = n
		}
		if v, needed := want[key]; ok && needed {
			if strings.TrimSpace(value) != v {
				return false
			}
			delete(want, key)
		}
	}
	return len(want) == 0 && filters > 0
}
