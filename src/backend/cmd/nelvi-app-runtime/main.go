// Native Linux Runtime provider — isolated development fixture, not enabled in Compose.
package main

import (
	"context"
	"errors"
	"log"
	"nelvi/internal/buildinfo"
	"nelvi/internal/nativeprovider"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func required(k string) string {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		log.Fatalf("%s is required", k)
	}
	return v
}
func main() {
	installedRegistered := os.Getenv("NELVI_NATIVE_INSTALLED_ENABLE") == "true"
	installedLab := os.Getenv("NELVI_NATIVE_INSTALLED_LAB_ENABLE") == "true"
	if installedRegistered && installedLab {
		log.Fatal("choose either installed lab or registered installed runtime")
	}
	installedMode := installedLab || installedRegistered
	if installedMode && os.Getenv("NELVI_NATIVE_FIXTURE_REGISTER") == "true" {
		log.Fatal("installed native lab must not register with Core")
	}
	if !installedMode && os.Getenv("NELVI_NATIVE_FIXTURE_ENABLE") != "true" {
		log.Fatal("native runtime fixture disabled; not for production")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	token := required("NELVI_SERVICE_TOKEN")
	if len(token) < 32 {
		log.Fatal("service token too short")
	}
	client, err := servicecontroller.NewClient(required("NELVI_SERVICE_CONTROLLER_URL"), required("NELVI_SERVICE_CONTROLLER_TOKEN"), nil)
	if err != nil {
		log.Fatal(err)
	}
	id := required("NELVI_RUNTIME_PROVIDER_ID")
	handler := nativeprovider.Handler{Token: token, ID: id, Controller: client, Installed: installedMode, Registered: installedRegistered}
	server := &http.Server{Addr: required("NELVI_RUNTIME_ADDR"), Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	listenerErr := make(chan error, 1)
	go func() { listenerErr <- server.ListenAndServe() }()
	// Explicit lab opt-in only. Until native NAPP authorization, no production
	// registration or user-facing native capability may be enabled.
	registrationDone := make(chan struct{})
	if installedRegistered || os.Getenv("NELVI_NATIVE_FIXTURE_REGISTER") == "true" {
		endpoint := required("NELVI_RUNTIME_PROVIDER_ENDPOINT")
		core := runtimeprovider.ControllerClient{CoreURL: required("NELVI_RUNTIME_CORE_URL"), Token: token}
		p := runtimeprovider.Provider{ID: id, NodeID: id + "-node", Kind: "native-linux", Version: buildinfo.Version, Endpoint: endpoint, Capabilities: []string{"process.native", "display.wayland", "display.resize", "display.stream"}, MaxSessions: 4, Metadata: map[string]any{"developmentFixture": true}}
		if installedRegistered {
			p.Metadata = map[string]any{"managedNative": true}
			p.Capabilities = append(p.Capabilities, "app.native.installed", "input.pointer", "input.keyboard")
			if os.Getenv("NELVI_NATIVE_EGRESS_MANAGED") == "true" {
				p.Capabilities = append(p.Capabilities, runtimeprovider.NativePublicInternetCapability)
			}
		}
		go func() {
			defer close(registrationDone)
			if e := core.RunRegistration(ctx, p, 10*time.Second); e != nil {
				log.Printf("registration: %v", e)
			}
		}()
	} else {
		close(registrationDone)
	}
	select {
	case <-ctx.Done():
	case err := <-listenerErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Printf("runtime server: %v", err)
		}
		stop()
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	select {
	case <-registrationDone:
	case <-shutdown.Done():
	}
}
