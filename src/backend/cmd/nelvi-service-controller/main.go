package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"nelvi/internal/buildinfo"
	"nelvi/internal/nativeprovider"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/servicecontroller"
)

func main() {
	token := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_TOKEN"))
	if len(token) < 32 {
		log.Fatal("NELVI_SERVICE_CONTROLLER_TOKEN must contain at least 32 characters")
	}
	addr := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_ADDR"))
	if addr == "" {
		addr = ":8091"
	}
	dockerBinary := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_DOCKER_BINARY"))
	if dockerBinary == "" {
		dockerBinary = "docker"
	}
	dockerHost := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_DOCKER_HOST"))
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	if err := servicecontroller.ValidateDockerHost(dockerHost); err != nil {
		log.Fatalf("invalid NELVI_SERVICE_CONTROLLER_DOCKER_HOST: %v", err)
	}
	expectedDaemonID := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_DOCKER_DAEMON_ID"))
	requireExpectedDaemon := strings.EqualFold(strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_REQUIRE_DAEMON_ID")), "true")
	tempDir := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_TEMP_DIR"))
	if tempDir == "" {
		tempDir = "/tmp/nelvi-service-controller"
	}
	coreInstanceID := strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_CORE_INSTANCE"))
	if coreInstanceID == "" {
		coreInstanceID = "nelvi"
	}
	approvals, err := servicecontroller.ParseNativeImageApprovals(os.Getenv("NELVI_NATIVE_IMAGE_APPROVALS"))
	if err != nil {
		log.Fatal(err)
	}
	lifetime, cancelLifetime := context.WithCancel(context.Background())
	defer cancelLifetime()
	terminalSelection := os.Getenv("NELVI_TERMINAL_RUNTIME_DISABLED")
	if terminalSelection != "" && terminalSelection != "true" && terminalSelection != "false" {
		log.Fatal("invalid NELVI_TERMINAL_RUNTIME_DISABLED")
	}
	terminalDisabled := terminalSelection == "true"
	managed := os.Getenv("NELVI_NATIVE_EGRESS_MANAGED") == "true"
	images := os.Getenv("NELVI_NATIVE_IMAGE_PROVIDER") == "true"
	if managed || images {
		if err := servicecontroller.VerifyNativeV2ReleaseTrust(); err != nil {
			log.Fatalf("native APK release trust: %v", err)
		}
	}
	var imageLock func(context.Context) (func(), error)
	if images {
		imageLock = servicecontroller.LockNativeImages
	} else if managed {
		imageLock = servicecontroller.LockManagedNativeImages
	}
	var authorize func(context.Context, runtimeprovider.Session) error
	var core runtimeprovider.ControllerClient
	var lifecycleAuthorize func(context.Context, runtimeprovider.NativeLifecycleAuthorization) error
	var generation runtimeprovider.NativeLifecycle
	providerID := runtimeprovider.ManagedNativeProviderID(coreInstanceID)
	if managed || images {
		coreURL := strings.TrimSpace(os.Getenv("NELVI_NATIVE_EGRESS_CORE_URL"))
		coreToken := strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN"))
		if coreURL == "" || len(coreToken) < 32 {
			log.Fatal("managed native egress requires Core service authority")
		}
		core = runtimeprovider.ControllerClient{CoreURL: coreURL, Token: coreToken}
		if managed {
			authorize = core.AuthorizeNativeEgress
		}
		lifecycleAuthorize = core.AuthorizeNativeLifecycle
		boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
		generation = runtimeprovider.NativeLifecycle{BootID: strings.TrimSpace(string(boot)), ControllerID: runtimeprovider.NewID("controller")}
		if !generation.Known() {
			log.Fatal("managed native provider requires Linux boot identity")
		}
	}
	var controller *servicecontroller.DockerController
	var v2 *servicecontroller.NativeV2Adapter
	if managed || images {
		deployment := servicecontroller.NativeV2Deployment{RuntimeContainer: os.Getenv("NELVI_NATIVE_V2_RUNTIME_CONTAINER"), GatewayContainer: os.Getenv("NELVI_NATIVE_V2_GATEWAY_CONTAINER"), RuntimeImage: os.Getenv("NELVI_NATIVE_V2_RUNTIME_IMAGE"), GatewayImage: os.Getenv("NELVI_NATIVE_V2_GATEWAY_IMAGE")}
		verify := func(ctx context.Context) error { return controller.VerifyNativeV2Deployment(ctx, deployment) }
		v2, err = servicecontroller.NewNativeV2Adapter(verify, func(ctx context.Context) (string, error) {
			return deployment.RuntimeImage, nil
		})
		if err != nil {
			log.Fatal(err)
		}
	}
	controller = servicecontroller.NewDockerController(servicecontroller.Config{NativeV2: v2, ManagedNativeEgress: managed, NativeImageProvider: images, NativeRuntimeRelease: strings.TrimSpace(os.Getenv("NELVI_VERSION")), NativeRuntimeImageID: strings.TrimSpace(os.Getenv("NELVI_NATIVE_RUNTIME_IMAGE_ID")), NativeEgressParent: lifetime, NativeEgressAuthorize: authorize, NativeLifecycleAuthorize: lifecycleAuthorize, NativeAPKAuthorize: core.AuthorizeNativeAPKInstall, NativeGeneration: generation, NativeProviderID: providerID, DockerBinary: dockerBinary, DockerHost: dockerHost, ExpectedDaemonID: expectedDaemonID, RequireExpectedDaemon: requireExpectedDaemon, TempDir: tempDir, HealthWait: 45 * time.Second, TerminalImageVersion: strings.TrimSpace(os.Getenv("NELVI_VERSION")), TerminalRuntimeDisabled: terminalDisabled, NativeImageApprovals: approvals, NativeImageApproval: core.NativeImageApproval, NativeImageReferenceLock: imageLock, NativeFixtureImageID: strings.TrimSpace(os.Getenv("NELVI_NATIVE_FIXTURE_IMAGE_ID")), CoreInstanceID: coreInstanceID, HostID: strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_NODE_ID"))})
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 20*time.Second)
	if err := controller.TerminalCleanup(cleanupCtx); err != nil {
		if terminalDisabled {
			log.Fatalf("terminal orphan cleanup failed: %v", err)
		}
		log.Printf("terminal orphan cleanup failed: %v", err)
	}
	cleanupCancel()
	handler, err := servicecontroller.NewHTTPHandler(controller, servicecontroller.HTTPConfig{Token: token})
	if err != nil {
		log.Fatal(err)
	}
	if managed || images {
		id := providerID
		capabilities := append(runtimeprovider.InstalledNativeCapabilities(), runtimeprovider.NativeSessionStatusCapability, runtimeprovider.NativeResourceMetricsCapability, runtimeprovider.NativeInventoryCapability)
		if managed {
			capabilities = append(capabilities, runtimeprovider.NativePublicInternetCapability)
		}
		provider := runtimeprovider.Provider{ID: id, NodeID: id + "-node", Kind: "native-linux", Version: buildinfo.Version, Endpoint: runtimeprovider.ManagedNativeEndpoint, Capabilities: capabilities, MaxSessions: 4, Metadata: map[string]any{"managedNative": true, "nativeRuntimeContract": runtimeprovider.NativeRuntimeV2Contract, "nativeBootId": generation.BootID, "nativeControllerId": generation.ControllerID, "nativeRuntimeImageId": strings.TrimSpace(os.Getenv("NELVI_NATIVE_V2_RUNTIME_IMAGE"))}}
		mux := http.NewServeMux()
		adapter := nativeprovider.Handler{Token: core.Token, ID: id, Controller: controller, Installed: true, Registered: true}
		mux.Handle("/_nelvi/runtime/v1/sessions", adapter)
		mux.Handle("/_nelvi/runtime/v1/sessions/", adapter)
		var registeredAt atomic.Int64
		core.RegistrationObserved = func(p runtimeprovider.Provider) {
			if p.ID == provider.ID && p.Endpoint == provider.Endpoint && p.Version == provider.Version && p.State == runtimeprovider.ProviderOnline && p.Metadata["nativeRuntimeContract"] == runtimeprovider.NativeRuntimeV2Contract && p.Metadata["nativeControllerId"] == generation.ControllerID && runtimeprovider.HasCapabilities(p, provider.Capabilities) {
				registeredAt.Store(time.Now().UnixNano())
			} else {
				registeredAt.Store(0)
			}
		}
		mux.HandleFunc("/native-registeredz", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || time.Since(time.Unix(0, registeredAt.Load())) > 45*time.Second {
				http.Error(w, "native registration unavailable", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		mux.Handle("/", handler)
		handler = mux
		go func() {
			if e := core.RunRegistration(lifetime, provider, 10*time.Second, controller.NativePublicInternetReady, controller.NativeImageBuildReady, controller.NativeV2RegistrationReady); e != nil {
				log.Printf("managed native registration: %v", e)
			}
		}()
	}

	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 16 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-stop
		cancelLifetime()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	log.Printf("service controller listening on %s (service runtime network defaults to none)", addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
