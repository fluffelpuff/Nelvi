package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nelvi/internal/addonruntime"
	"nelvi/internal/authz"
	"nelvi/internal/buildinfo"
	"nelvi/internal/bundle"
	"nelvi/internal/cluster"
	"nelvi/internal/config"
	"nelvi/internal/distribution"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/jobqueue"
	"nelvi/internal/lockservice"
	"nelvi/internal/naddonruntime"
	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/networkgateway"
	"nelvi/internal/observability"
	"nelvi/internal/persistence"
	"nelvi/internal/protocol"
	"nelvi/internal/ratelimit"
	"nelvi/internal/registry"
	"nelvi/internal/repository"
	"nelvi/internal/runtimeprovider"
	secretservice "nelvi/internal/secrets"
	"nelvi/internal/servicecontroller"
	"nelvi/internal/serviceruntime"
	"nelvi/internal/store"
	"nelvi/internal/worker"
	"nelvi/internal/workerruntime"
	"nelvi/internal/workspace"
	"nelvi/internal/ws"
)

const (
	version                      = buildinfo.Version
	build                        = buildinfo.Build
	defaultRequestTimeout        = 30 * time.Second
	wsHandshakeTimeout           = 15 * time.Second
	distributionBrandingEndpoint = "/_nelvi/distribution/branding"
	distributionAssetPrefix      = "/_nelvi/distribution/assets/"
)

type session = store.PublicSession

type client struct {
	conn            *ws.Conn
	connectionID    string
	clientName      string
	clientInfo      protocol.ClientInfo
	remoteIP        string
	workspaceHost   string
	adminWorkspace  bool
	transportOrigin string
	oauthBrowser    string
	closed          atomic.Bool

	stateMu        sync.RWMutex
	user           *store.PublicUser
	sessionToken   string
	session        session
	workspaceGrant workspace.LeaseGrant
	composeGrants  map[string]composeAppGrant

	requestsMu sync.Mutex
	requests   map[string]context.CancelFunc

	streamsMu sync.Mutex
	streams   map[string]context.CancelFunc

	lastHeartbeatAck atomic.Int64
	heartbeatSeq     atomic.Uint64
}

type requestContext struct {
	context.Context
	visitorScope            *visitorEntityScope
	server                  *Server
	client                  *client
	request                 protocol.Request
	traceID                 string
	startedAt               time.Time
	progressSeq             atomic.Uint64
	nativeInstall           *nativeInstallIntent
	nativeInstallProgress   func(store.JobProgress)
	nativeInstallAttempt    int
	nativeInstallLeaseOwner string
	nativeAPKPublications   []nar.NativeAPKPublication
}

type dispatchResult struct {
	response  protocol.Response
	afterSend func()
}

type Server struct {
	repositoryInstallMu  sync.Mutex // serialize repository installs within one core
	repositorySyncMu     sync.Mutex
	repositorySyncLast   time.Time
	cfg                  config.Config
	distributionManifest distribution.Manifest
	store                persistence.Repository
	workspace            workspace.Store
	workspaceLeases      *workspace.LeaseManager
	oauth                *oauthManager
	authz                *authz.Engine
	startedAt            time.Time

	registryMu             sync.RWMutex
	registryPublishPending atomic.Bool
	registry               *registry.Registry
	bundleScan             int
	installer              bundle.Store
	narStore               *narstore.Store
	repositories           *repository.Service
	secrets                *secretservice.Service
	network                *networkgateway.Gateway
	addons                 *addonruntime.Runner
	narAddons              *naddonruntime.Manager
	narAddonPHP            *naddonruntime.PHPExecutor
	locks                  lockservice.Service
	workers                *worker.Engine
	workerPHP              *workerruntime.PHPExecutor
	services               *serviceruntime.Manager
	servicePHP             *serviceruntime.PHPExecutor
	jobs                   jobqueue.Queue
	fileBlobs              filestore.BlobStore
	fileTransfers          filetransfer.Registry
	cluster                cluster.Registry
	runtime                runtimeprovider.Registry
	runtimeClient          runtimeprovider.Client
	nativeReconcileCursor  string // guarded by registry native lifecycle lock
	nativeInventoryCursor  string // guarded by registry native lifecycle lock
	node                   cluster.Node

	clientsMu            sync.RWMutex
	clients              map[*client]struct{}
	terminalsMu          sync.Mutex
	terminals            map[string]*terminalSession
	terminalOpening      int
	terminalOpeningUsers map[string]int

	outboxMu sync.Mutex

	eventBus           eventbus.Bus
	eventConsumerGroup string

	serviceSecretBindingsMu sync.Mutex

	narScheduleMu    sync.RWMutex
	narSchedules     []narScheduleDefinition
	narEventWorkers  []narEventWorkerDefinition
	narScheduleReady bool
	narScheduleWake  chan struct{}

	health                *healthManager
	performance           *performanceHub
	metrics               *observability.Registry
	logger                *observability.Logger
	shuttingDown          atomic.Bool
	composeVisitors       composeVisitorSessions
	systemSurfaceMu       sync.Mutex
	systemSurfaceSessions map[string]systemSurfaceSession
	systemSurfaceWSMu     sync.Mutex
	systemSurfaceWSCount  map[string]int
	httpLimiter           *ratelimit.Limiter
	wsLimiter             *ratelimit.Limiter
	wsIPMu                sync.Mutex
	wsIPCount             map[string]int
	authAttempts          *authAttemptLimiter
	webTickets            webSessionTickets
}

// NewFileService constructs the RC6 file data-plane role without initializing
// control-plane-only subsystems such as NAR, bundles, locks, workers, schedulers,
// service runtimes, repositories, or secret management.
func NewFileService(cfg config.Config, infra Infrastructure) (*Server, error) {
	if infra.Persistence == nil {
		return nil, fmt.Errorf("persistence repository is required")
	}
	if infra.Blobs == nil {
		return nil, fmt.Errorf("blob store is required")
	}
	if infra.Events == nil {
		return nil, fmt.Errorf("event bus is required")
	}
	if infra.Cluster == nil {
		return nil, fmt.Errorf("cluster registry is required")
	}
	if infra.Transfers == nil {
		return nil, fmt.Errorf("file transfer registry is required")
	}
	if strings.TrimSpace(infra.Node.ID) == "" {
		return nil, fmt.Errorf("cluster node id is required")
	}
	if infra.Node.Kind != cluster.NodeFileService {
		return nil, fmt.Errorf("file service requires node kind %q", cluster.NodeFileService)
	}
	if cfg.ClusterHeartbeatInterval <= 0 {
		cfg.ClusterHeartbeatInterval = 10 * time.Second
	}
	if cfg.ClusterNodeTimeout <= cfg.ClusterHeartbeatInterval {
		cfg.ClusterNodeTimeout = 45 * time.Second
	}
	if cfg.RuntimeProviderTimeout <= 0 {
		cfg.RuntimeProviderTimeout = cfg.ClusterNodeTimeout
	}
	if cfg.RuntimeReconcileInterval <= 0 {
		cfg.RuntimeReconcileInterval = 10 * time.Second
	}
	if cfg.RuntimeRequestTimeout <= 0 {
		cfg.RuntimeRequestTimeout = 10 * time.Second
	}
	if cfg.BlobGCInterval <= 0 {
		cfg.BlobGCInterval = 30 * time.Minute
	}
	if cfg.BlobGCGrace <= 0 {
		cfg.BlobGCGrace = time.Hour
	}

	// The file-service role must resolve organization-scoped credentials at
	// operation time: tickets never carry raw credentials and rotations take
	// effect without restarting containers.
	key, configured, err := secretservice.LoadMasterKey(cfg.SecretsMasterKey, cfg.SecretsMasterKeyFile)
	if err != nil {
		return nil, fmt.Errorf("file service secrets master key: %w", err)
	}
	var protector secretservice.Protector
	if configured {
		protector, err = secretservice.NewAESGCMProtector(key)
		if err != nil {
			return nil, fmt.Errorf("file service secrets protector: %w", err)
		}
	}
	fileSecrets := secretservice.NewService(infra.Persistence, protector, cfg.SecretsMaxValueBytes, cfg.SecretsAuditRetention)
	srv := &Server{
		secrets:            fileSecrets,
		cfg:                cfg,
		store:              infra.Persistence,
		fileBlobs:          infra.Blobs,
		fileTransfers:      infra.Transfers,
		cluster:            infra.Cluster,
		node:               infra.Node,
		startedAt:          time.Now().UTC(),
		clients:            map[*client]struct{}{},
		eventBus:           infra.Events,
		eventConsumerGroup: "file-data-plane-" + infra.Node.ID,
		metrics:            observability.NewRegistry(),
		logger:             observability.NewLogger(os.Stderr, cfg.LogFormat, infra.Node.ID),
		httpLimiter:        ratelimit.New(cfg.HTTPRateLimitPerMinute, cfg.HTTPRateLimitBurst),
		wsLimiter:          ratelimit.New(cfg.WSRateLimitPerMinute, cfg.WSRateLimitBurst),
		wsIPCount:          map[string]int{},
	}
	srv.initializeHealthManager()
	return srv, nil
}

func New(cfg config.Config, infra Infrastructure) (*Server, error) {
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelStartup()
	dataStore := infra.Persistence
	if dataStore == nil {
		return nil, fmt.Errorf("persistence repository is required")
	}
	edition, editionErr := dataStore.Edition(startupCtx)
	if editionErr != nil {
		return nil, editionErr
	}
	basic := edition == store.EditionBasic
	cfg.Edition = edition
	adminWorkspace := cfg.WorkspaceAdminAddr != ""
	if adminWorkspace && (basic || cfg.WorkspaceAdminAddr == cfg.Addr || len(cfg.IngressProxySecret) < 32) {
		return nil, errors.New("invalid Enterprise Admin Workspace listener configuration")
	}
	installHost, isPublicInstallation, domainErr := installWorkspaceHost(cfg.WorkspacePublicOrigin, basic || adminWorkspace)
	if domainErr != nil {
		return nil, domainErr
	}
	if isPublicInstallation && len(cfg.IngressProxySecret) < 32 {
		return nil, errors.New("public Workspace requires NELVI_INGRESS_PROXY_SECRET with at least 32 characters")
	}
	if (isPublicInstallation || adminWorkspace) && len(cfg.WorkspaceSetupToken) > 0 && len(cfg.WorkspaceSetupToken) < 32 {
		return nil, fmt.Errorf("NELVI_WORKSPACE_SETUP_TOKEN must be at least 32 characters")
	}
	if isPublicInstallation || adminWorkspace {
		required, err := dataStore.SetupRequired(startupCtx)
		if err != nil {
			return nil, fmt.Errorf("installation setup state: %w", err)
		}
		if required && cfg.WorkspaceSetupToken == "" {
			return nil, fmt.Errorf("a public first-start setup requires NELVI_WORKSPACE_SETUP_TOKEN or NELVI_BOOTSTRAP_PASSWORD")
		}
	}
	if !basic && !adminWorkspace && installHost != "" {
		if _, err := dataStore.EnsureInstallationWorkspaceDomain(startupCtx, installHost); err != nil {
			return nil, fmt.Errorf("installation workspace domain: %w", err)
		}
		if cfg.PrimaryOrganizationName != "" {
			if err := dataStore.EnsurePrimaryInstallationOrganization(startupCtx, installHost, cfg.PrimaryOrganizationName); err != nil {
				return nil, fmt.Errorf("installation primary organization: %w", err)
			}
		}
	}
	oauth, oauthErr := loadOAuthManager(cfg.OAuthProvidersFile)
	if oauthErr != nil {
		return nil, fmt.Errorf("OAuth/OIDC configuration: %w", oauthErr)
	}
	// Surface sessions are process-bound; no persisted file capability may
	// survive a Core restart without its originating authenticated session.
	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelCleanup()
	if err := dataStore.RevokeAllFileDelegations(cleanupCtx); err != nil {
		return nil, fmt.Errorf("revoke stale file delegations: %w", err)
	}
	if infra.Workspace == nil {
		return nil, fmt.Errorf("workspace store is required")
	}
	if infra.Blobs == nil {
		return nil, fmt.Errorf("blob store is required")
	}
	if infra.Bundles == nil {
		return nil, fmt.Errorf("bundle store is required")
	}
	if infra.NAR == nil {
		return nil, fmt.Errorf("NAR component store is required")
	}
	if infra.Events == nil {
		return nil, fmt.Errorf("event bus is required")
	}
	if infra.Locks == nil {
		return nil, fmt.Errorf("lock service is required")
	}
	if infra.Cluster == nil {
		return nil, fmt.Errorf("cluster registry is required")
	}
	if infra.Transfers == nil {
		return nil, fmt.Errorf("file transfer registry is required")
	}
	if strings.TrimSpace(infra.Node.ID) == "" {
		return nil, fmt.Errorf("cluster node id is required")
	}
	if infra.Runtime == nil {
		policy, err := runtimeprovider.ParseNativeQuotaPolicy(cfg.NativeQuotaPolicy)
		if err != nil {
			return nil, err
		}
		infra.Runtime = runtimeprovider.NewLocalWithQuota(policy)
	}
	if infra.Jobs == nil {
		infra.Jobs = jobqueue.NewRepository(dataStore, "persistence")
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 12 * time.Hour
	}
	if cfg.DesktopSessionTTL <= 0 {
		cfg.DesktopSessionTTL = cfg.SessionTTL
	}
	if cfg.APITokenMaxTTL <= 0 {
		cfg.APITokenMaxTTL = 365 * 24 * time.Hour
	}
	if cfg.IdempotencyTTL <= 0 {
		cfg.IdempotencyTTL = 24 * time.Hour
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	if cfg.HeartbeatTimeout <= 0 {
		cfg.HeartbeatTimeout = 90 * time.Second
	}
	if cfg.WorkspaceRecoveryRetention <= 0 {
		cfg.WorkspaceRecoveryRetention = 24 * time.Hour
	}
	if cfg.WorkspaceLeaseTTL <= 0 {
		cfg.WorkspaceLeaseTTL = 120 * time.Second
	}
	if cfg.WorkspaceLeaseRenewBefore <= 0 || cfg.WorkspaceLeaseRenewBefore >= cfg.WorkspaceLeaseTTL {
		cfg.WorkspaceLeaseRenewBefore = cfg.WorkspaceLeaseTTL / 3
	}
	workspaceLeases, err := workspace.NewLeaseManager(infra.Workspace, workspace.LeasePolicy{TTL: cfg.WorkspaceLeaseTTL, RenewBefore: cfg.WorkspaceLeaseRenewBefore, RecoveryRetention: cfg.WorkspaceRecoveryRetention})
	if err != nil {
		return nil, fmt.Errorf("workspace lease manager: %w", err)
	}
	if cfg.ClusterHeartbeatInterval <= 0 {
		cfg.ClusterHeartbeatInterval = 10 * time.Second
	}
	if cfg.ClusterNodeTimeout <= cfg.ClusterHeartbeatInterval {
		cfg.ClusterNodeTimeout = 45 * time.Second
	}
	if cfg.RuntimeProviderTimeout <= 0 {
		cfg.RuntimeProviderTimeout = cfg.ClusterNodeTimeout
	}
	if cfg.RuntimeReconcileInterval <= 0 {
		cfg.RuntimeReconcileInterval = 10 * time.Second
	}
	if cfg.RuntimeRequestTimeout <= 0 {
		cfg.RuntimeRequestTimeout = 10 * time.Second
	}
	distributionManifest, err := distribution.Load(cfg.DistributionDir)
	if err != nil {
		return nil, fmt.Errorf("load runtime distribution: %w", err)
	}
	key, configured, err := secretservice.LoadMasterKey(cfg.SecretsMasterKey, cfg.SecretsMasterKeyFile)
	if err != nil {
		return nil, fmt.Errorf("secrets master key: %w", err)
	}
	var protector secretservice.Protector
	if configured {
		protector, err = secretservice.NewAESGCMProtector(key)
		clear(key)
		if err != nil {
			return nil, fmt.Errorf("secrets protector: %w", err)
		}
	}
	if err := oauth.bind(dataStore, protector); err != nil {
		return nil, fmt.Errorf("OAuth persistence: %w", err)
	}
	secretStore := secretservice.NewService(dataStore, protector, cfg.SecretsMaxValueBytes, cfg.SecretsAuditRetention)
	if !cfg.RecoveryMode {
		if err := secretStore.ValidateExisting(startupCtx); err != nil {
			return nil, fmt.Errorf("secrets service: %w", err)
		}
	}
	network := networkgateway.New(networkgateway.Config{
		Timeout: cfg.NetworkTimeout, DialTimeout: cfg.NetworkDialTimeout,
		MaxRequestBytes: int64(cfg.NetworkMaxRequestBytes), MaxResponseBytes: int64(cfg.NetworkMaxResponseBytes),
		MaxRedirects: cfg.NetworkMaxRedirects, RateLimitPerMinute: cfg.NetworkRateLimitPerMinute,
	})
	addons := addonruntime.New(addonruntime.Config{PHPBinary: cfg.AddonPHPBinary, TempDir: cfg.AddonTempDir, DefaultTimeout: cfg.AddonDefaultTimeout, DefaultMemory: cfg.AddonDefaultMemoryMB, MaxConcurrent: cfg.AddonMaxConcurrent})
	fileBlobs := infra.Blobs
	installer := infra.Bundles
	loaded := bundle.LoadResult{}
	if !isFileServiceRole(cfg) && !cfg.SafeMode && !cfg.RecoveryMode {
		if err := ensureSystemDistributionArtifacts(infra.NAR, cfg.DistributionDir, cfg.ComposeDeploymentEnabled); err != nil {
			return nil, err
		}
		if err := reconcileDeploymentNARArtifacts(infra.NAR, cfg.ManagedArtifacts); err != nil {
			return nil, fmt.Errorf("reconcile deployment-managed NAR artifacts: %w", err)
		}
		seeds := make([]store.OrganizationBundleSeed, 0)
		// Legacy registry packages remain a compatibility source for schema/entity/command
		// contracts until those contribution types are represented natively in NAR v1.
		if installations, listErr := installer.List(); listErr == nil {
			for _, item := range installations {
				seeds = append(seeds, store.OrganizationBundleSeed{InstallationID: item.ID, BundleID: item.BundleID})
			}
		}
		if installations, listErr := infra.NAR.List(); listErr == nil {
			for _, item := range installations {
				if item.Enabled && item.Status != "broken" && !item.Managed {
					seeds = append(seeds, store.OrganizationBundleSeed{InstallationID: item.ID, BundleID: item.BundleID})
				}
			}
		}
		if err := dataStore.InitializeOrganizationBundles(startupCtx, seeds); err != nil {
			return nil, fmt.Errorf("initialize organization bundles: %w", err)
		}
		var loadErr error
		loaded, loadErr = installer.ActiveManifests()
		if loadErr != nil {
			return nil, fmt.Errorf("load compatibility bundle registry: %w", loadErr)
		}
	}
	coreRegistry, err := registry.Build(loaded.Manifests, 1)
	if err != nil {
		return nil, fmt.Errorf("build core registry: %w", err)
	}
	if !isFileServiceRole(cfg) {
		if err := validateStoredEntities(context.Background(), dataStore, coreRegistry); err != nil {
			return nil, err
		}
	}
	var repositoryService *repository.Service
	if !isFileServiceRole(cfg) {
		repositoryService, err = repository.New(infra.NAR.Root())
		if err != nil {
			return nil, fmt.Errorf("repository service: %w", err)
		}
	}
	performance := newPerformanceHub(cfg.SystemMetricsAgentURL, cfg.ServiceToken, cfg.SystemMetricsInterval)
	srv := &Server{
		oauth:                oauth,
		cfg:                  cfg,
		distributionManifest: distributionManifest,
		store:                dataStore,
		workspace:            infra.Workspace,
		workspaceLeases:      workspaceLeases,
		authz:                authz.New(dataStore),
		registry:             coreRegistry,
		bundleScan:           loaded.Scanned,
		installer:            installer,
		narStore:             infra.NAR,
		repositories:         repositoryService,
		secrets:              secretStore,
		network:              network,
		addons:               addons,
		locks:                infra.Locks,
		jobs:                 infra.Jobs,
		fileBlobs:            fileBlobs,
		fileTransfers:        infra.Transfers,
		cluster:              infra.Cluster,
		runtime:              infra.Runtime,
		runtimeClient:        runtimeprovider.Client{Token: cfg.ServiceToken, HTTP: &http.Client{Timeout: cfg.RuntimeRequestTimeout}},
		node:                 infra.Node,
		startedAt:            time.Now().UTC(),
		clients:              map[*client]struct{}{},
		eventBus:             infra.Events,
		eventConsumerGroup:   "core-ws-" + infra.Node.ID,
		narScheduleWake:      make(chan struct{}, 1),
		performance:          performance,
		metrics:              observability.NewRegistry(),
		logger:               observability.NewLogger(os.Stderr, cfg.LogFormat, infra.Node.ID),
		httpLimiter:          ratelimit.New(cfg.HTTPRateLimitPerMinute, cfg.HTTPRateLimitBurst),
		wsLimiter:            ratelimit.New(cfg.WSRateLimitPerMinute, cfg.WSRateLimitBurst),
		wsIPCount:            map[string]int{},
	}
	authAttempts, authLimitErr := newAuthAttemptLimiter(cfg)
	if authLimitErr != nil {
		return nil, fmt.Errorf("authentication limiter: %w", authLimitErr)
	}
	srv.authAttempts = authAttempts
	srv.webTickets.redis = authAttempts.redis
	srv.webTickets.prefix = cfg.RedisPrefix
	performance.server = srv
	srv.narAddonPHP = naddonruntime.NewPHPExecutor(naddonruntime.PHPConfig{Binary: cfg.AddonPHPBinary, TempDir: cfg.AddonTempDir, DefaultTimeout: cfg.AddonDefaultTimeout, DefaultMemory: cfg.AddonDefaultMemoryMB, MaxConcurrent: cfg.AddonMaxConcurrent})
	srv.narAddons = naddonruntime.New(infra.NAR, srv.narAddonPHP, srv.narAddonHostCall, srv.narAddonEventAllowed)
	srv.workerPHP = workerruntime.NewPHPExecutor(workerruntime.PHPConfig{Binary: cfg.WorkerPHPBinary, TempDir: cfg.WorkerTempDir, DefaultMemory: cfg.WorkerDefaultMemoryMB, MaxConcurrent: cfg.WorkerPHPMaxConcurrent})
	srv.workers = worker.New(worker.Config{Concurrency: cfg.WorkerConcurrency, PollInterval: cfg.WorkerPollInterval, BaseBackoff: cfg.WorkerBaseBackoff, MaxBackoff: cfg.WorkerMaxBackoff, LeaseDuration: cfg.WorkerLeaseDuration, LeaseRenewInterval: cfg.WorkerLeaseRenewInterval, WorkerID: infra.Node.ID + "/worker"}, infra.Jobs, srv.executeWorkerJob, srv.workerJobUpdated)
	srv.servicePHP = serviceruntime.NewPHPExecutor(serviceruntime.PHPConfig{Binary: cfg.ServicePHPBinary, TempDir: cfg.ServiceTempDir, DefaultMemory: cfg.ServiceDefaultMemoryMB, MaxConcurrent: cfg.ServiceMaxConcurrent})
	var serviceControllerAPI servicecontroller.Controller
	if strings.TrimSpace(cfg.ServiceControllerURL) != "" {
		controllerClient, controllerErr := servicecontroller.NewClient(cfg.ServiceControllerURL, cfg.ServiceControllerToken, &http.Client{Timeout: 16 * time.Minute})
		if controllerErr != nil {
			return nil, fmt.Errorf("configure nservice Docker controller: %w", controllerErr)
		}
		serviceControllerAPI = controllerClient
	} else if strings.TrimSpace(cfg.ServiceControllerToken) != "" {
		return nil, errors.New("NELVI_SERVICE_CONTROLLER_TOKEN requires NELVI_SERVICE_CONTROLLER_URL")
	}
	srv.services = serviceruntime.New(serviceruntime.Config{ReconcileInterval: cfg.ServiceReconcileInterval, TimerResolution: cfg.ServiceTimerResolution, Controller: serviceControllerAPI,
		SystemImage: func(serviceID, sha string) (servicecontroller.SystemImageBinding, bool) {
			approved, ok := distributionManifest.SystemServiceImage(serviceID)
			if !ok || approved.ServiceSHA256 != sha {
				return servicecontroller.SystemImageBinding{}, false
			}
			return servicecontroller.SystemImageBinding{Reference: approved.Image, ArtifactSHA256: sha, DataPath: approved.DataPath}, true
		}}, infra.NAR, dataStore, srv.servicePHP, srv.serviceHostCall)
	if err := srv.refreshNARScheduleIndex(); err != nil {
		return nil, fmt.Errorf("build NAR schedule index: %w", err)
	}
	srv.initializeHealthManager()
	return srv, nil
}

func isFileServiceRole(cfg config.Config) bool {
	return strings.EqualFold(strings.TrimSpace(cfg.NodeKind), cluster.NodeFileService)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health/live", s.handleLive)
	mux.HandleFunc("/health/ready", s.handleReady)
	// Compatibility aliases retained for existing orchestrators and clients.
	mux.HandleFunc("/healthz", s.handleLive)
	mux.HandleFunc("/readyz", s.handleReady)
	mux.HandleFunc("/_nelvi/internal/status", s.handleInternalStatus)
	mux.HandleFunc("/_nelvi/internal/health/probe", s.handleInternalHealthProbe)
	mux.HandleFunc("/metrics", s.handleMetrics)

	// RC6.1 turns the existing File Service data plane into a real process/container
	// boundary. The file-service role intentionally exposes only transfer data and
	// observability endpoints; control-plane RPC remains owned by the core role.
	if isFileServiceRole(s.cfg) {
		mux.Handle(publicFileTransferPrefix, s.fileDataHandler())
		mux.Handle(serviceFileTransferPrefix, s.fileDataHandler())
		return s.securityHeaders(s.httpBoundary(mux))
	}
	mux.HandleFunc("/_nelvi/internal/services/host-call", s.handleServiceHostCall)

	mux.HandleFunc("/_nelvi/internal/compose/guest-view", s.handleComposeGuestView)
	mux.HandleFunc("/_nelvi/internal/compose/visitor", s.handleComposeVisitor)
	mux.HandleFunc("/_nelvi/internal/compose/submission", s.handleComposeSubmission)
	mux.HandleFunc("/_nelvi/internal/runtime/providers/register", s.handleRuntimeProviderRegister)
	mux.HandleFunc("/_nelvi/internal/runtime/providers/heartbeat", s.handleRuntimeProviderHeartbeat)
	mux.HandleFunc("/_nelvi/internal/runtime/providers/unregister", s.handleRuntimeProviderUnregister)
	mux.HandleFunc("/_nelvi/internal/runtime/sessions/report", s.handleRuntimeSessionReport)
	mux.HandleFunc(runtimeprovider.NativeEgressAuthorizationPath, s.handleNativeEgressAuthorization)
	mux.HandleFunc(runtimeprovider.NativeLifecycleAuthorizationPath, s.handleNativeLifecycleAuthorization)
	mux.HandleFunc(runtimeprovider.NativeAPKInstallAuthorizationPath, s.handleNativeAPKInstallAuthorization)
	mux.HandleFunc(runtimeprovider.NativeImageApprovalPath, s.handleNativeImageApproval)
	mux.HandleFunc(nativeFixtureStreamPrefix, s.handleNativeFixtureStream)
	mux.HandleFunc(nativeAppStreamPrefix, s.handleNativeAppStream)
	mux.HandleFunc("/ws", s.handleWebSocket)
	mux.HandleFunc("/_nelvi/auth/web-session", s.handleWebSession)
	mux.HandleFunc(systemSurfaceGatewayPrefix, s.handleSystemSurfaceGateway)
	mux.HandleFunc("/_nelvi/oauth/browser", s.handleOAuthBrowser)
	mux.HandleFunc("/_nelvi/oauth/providers", s.handleOAuthProviders)
	mux.HandleFunc("/_nelvi/oauth/start", s.handleOAuthStart)
	mux.HandleFunc("/_nelvi/oauth/connect", s.handleOAuthConnect)
	mux.HandleFunc("/_nelvi/oauth/callback", s.handleOAuthCallback)
	mux.HandleFunc(distributionBrandingEndpoint, s.handleDistributionBranding)
	mux.Handle(distributionAssetPrefix, s.distributionBrandingAssetHandler())
	mux.Handle("/", s.staticHandler())
	return s.securityHeaders(s.httpBoundary(s.workspaceDomainHTTPGuard(mux)))
}

func (s *Server) RunMaintenance(stop <-chan struct{}) {
	healthDone := make(chan struct{})
	go func() {
		defer close(healthDone)
		if s.health != nil {
			s.health.run(stop)
			return
		}
		<-stop
	}()
	defer func() { <-healthDone }()

	s.heartbeatNode()
	if isFileServiceRole(s.cfg) {
		s.runFileServiceMaintenance(stop)
		return
	}
	// A restarted Core has no live WebSocket owners for the preceding process's
	// PTYs. The trusted controller removes only this Nelvi instance's orphaned
	// terminal containers; database and NService instances are untouched.
	if strings.TrimSpace(s.cfg.ServiceControllerURL) != "" {
		if controller, err := s.terminalController(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := controller.TerminalCleanup(ctx); err != nil {
				s.logger.Warn("terminal.startup_cleanup_failed", map[string]any{"error": err.Error()})
			}
			cancel()
		}
	}
	if s.cfg.SafeMode || s.cfg.RecoveryMode {
		clusterTicker := time.NewTicker(s.cfg.ClusterHeartbeatInterval)
		defer clusterTicker.Stop()
		for {
			select {
			case <-clusterTicker.C:
				s.heartbeatNode()
			case <-stop:
				_ = s.cluster.Remove(context.Background(), s.node.ID)
				return
			}
		}
	}
	// The deadline transition must not queue behind repository, reconciliation
	// or blob cleanup work. Shut this worker down before the service workers.
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.updateTick()
			}
		}
	}()
	// One Core-owned metrics collector serves all Performance windows over the
	// existing WebSocket RPC/events, including after windows are closed.
	performanceCtx, stopPerformance := context.WithCancel(context.Background())
	performanceDone := make(chan struct{})
	go func() {
		defer close(performanceDone)
		s.performance.loop(performanceCtx)
	}()
	s.flushOutbox()
	s.flushOAuthCleanup()
	s.reconcileRuntimeProviders(context.Background())
	workerStop := make(chan struct{})
	workerDone := make(chan struct{})
	go func() {
		s.workers.Run(workerStop)
		close(workerDone)
	}()
	serviceStop := make(chan struct{})
	serviceDone := make(chan struct{})
	go func() {
		s.services.Run(serviceStop)
		close(serviceDone)
	}()
	eventCtx, cancelEvents := context.WithCancel(context.Background())
	eventDone := make(chan struct{})
	go func() {
		defer close(eventDone)
		s.consumeEvents(eventCtx)
	}()
	schedulerStop := make(chan struct{})
	schedulerDone := make(chan struct{})
	go func() { defer close(schedulerDone); s.runNARScheduler(schedulerStop) }()
	triggerCtx, cancelTriggers := context.WithCancel(context.Background())
	triggerDone := make(chan struct{})
	go func() { defer close(triggerDone); s.consumeNARWorkerEvents(triggerCtx) }()
	// A dedicated cancellable worker keeps outbound repository HTTP calls from
	// blocking the core heartbeat, job or session maintenance loop.
	repoCtx, stopRepos := context.WithCancel(context.Background())
	repoDone := make(chan struct{})
	go func() { defer close(repoDone); s.runRepositorySync(repoCtx) }()
	runtimeReconcileTicker := time.NewTicker(s.cfg.RuntimeReconcileInterval)
	clusterTicker := time.NewTicker(s.cfg.ClusterHeartbeatInterval)
	cleanupTicker := time.NewTicker(5 * time.Minute)
	workspaceTicker := time.NewTicker(30 * time.Second)
	blobGCTicker := time.NewTicker(s.cfg.BlobGCInterval)
	defer runtimeReconcileTicker.Stop()
	defer clusterTicker.Stop()
	defer cleanupTicker.Stop()
	defer workspaceTicker.Stop()
	defer blobGCTicker.Stop()
	// Startup cleanup ensures sessions left behind by a stopped Core are not
	// advertised as recoverable after their retention window.
	s.cleanupWorkspaceLifecycle()
	for {
		select {
		case <-workspaceTicker.C:
			if err := s.reconcileBundleRegistry(context.Background()); err != nil {
				s.logger.Error("bundle.registry_reconcile_failed", map[string]any{"error": err.Error()})
			}
			s.flushOutbox()
			s.flushOAuthCleanup()
			s.cleanupWorkspaceLifecycle()
		case <-runtimeReconcileTicker.C:
			s.reconcileRuntimeProviders(context.Background())
		case <-clusterTicker.C:
			s.heartbeatNode()
		case <-cleanupTicker.C:
			s.cleanupSessions()
			_, err := s.fileTransfers.Cleanup(context.Background(), time.Now().UTC())
			s.observeDependency("fileTransfers", err)
			s.cleanupExpiredFiles()
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if _, err := s.store.CleanupNotifications(cleanupCtx, time.Now().UTC().Add(-90*24*time.Hour)); err != nil {
				s.logger.Error("notifications.cleanup_failed", map[string]any{"error": err.Error()})
			}
			if _, err := s.store.CleanupReliability(cleanupCtx, time.Now().UTC()); err != nil {
				s.logger.Error("reliability.cleanup_failed", map[string]any{"error": err.Error()})
				cancel()
			}
			cancel()
			if s.cfg.EventRetention > 0 {
				_, err := s.eventBus.Cleanup(context.Background(), time.Now().UTC().Add(-s.cfg.EventRetention), s.cfg.EventCleanupMaxPerRun)
				s.observeDependency("eventBus", err)
			}
			if s.cfg.WorkerJobRetention > 0 {
				jobCleanupCtx, jobCleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
				_, err := s.jobs.Cleanup(jobCleanupCtx, time.Now().UTC().Add(-s.cfg.WorkerJobRetention))
				jobCleanupCancel()
				s.observeDependency("jobQueue", err)
				if err == nil {
					s.observeDependency("jobQueue", s.cleanupNativeInstallStages())
				}
			}
			s.reconcileNativeImageReferences()
			s.flushOutbox()
			s.installer.Cleanup(2*time.Hour, 24*time.Hour)
		case <-blobGCTicker.C:
			s.cleanupOrphanBlobs()
		case <-stop:
			<-maintenanceDone
			stopPerformance()
			<-performanceDone
			stopRepos()
			<-repoDone
			_ = s.cluster.Remove(context.Background(), s.node.ID)
			cancelEvents()
			cancelTriggers()
			close(schedulerStop)
			close(serviceStop)
			close(workerStop)
			<-serviceDone
			<-workerDone
			<-eventDone
			<-schedulerDone
			<-triggerDone
			return
		}
	}
}

func (s *Server) runFileServiceMaintenance(stop <-chan struct{}) {
	clusterTicker := time.NewTicker(s.cfg.ClusterHeartbeatInterval)
	cleanupTicker := time.NewTicker(5 * time.Minute)
	blobGCTicker := time.NewTicker(s.cfg.BlobGCInterval)
	defer clusterTicker.Stop()
	defer cleanupTicker.Stop()
	defer blobGCTicker.Stop()
	for {
		select {
		case <-clusterTicker.C:
			s.heartbeatNode()
		case <-cleanupTicker.C:
			_, err := s.fileTransfers.Cleanup(context.Background(), time.Now().UTC())
			s.observeDependency("fileTransfers", err)
			s.cleanupExpiredFiles()
		case <-blobGCTicker.C:
			s.cleanupOrphanBlobs()
		case <-stop:
			_ = s.cluster.Remove(context.Background(), s.node.ID)
			return
		}
	}
}

// handleWebSocket owns one Workspace connection from upgrade to close.
//
// Order of work:
//  1. reserve a per-IP connection slot (released by the deferred call);
//  2. check Origin and upgrade (ws.Upgrade); before this point errors are
//     plain HTTP responses, afterwards only WebSocket close frames;
//  3. resume a browser session from the HttpOnly cookie if one is present;
//  4. run the hello/welcome handshake under a short read timeout;
//  5. register the client for events and start the heartbeat;
//  6. read messages until the socket fails; each request runs in its own
//     goroutine (handleRequest), so a slow method never blocks the reader.
//
// On return every request and stream of the connection is cancelled and its
// system surfaces and terminal sessions are released.
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	// A stopping Core accepts no new connections. 503 makes the client retry
	// with backoff and reach the next instance once it is up.
	if s.shuttingDown.Load() {
		w.Header().Set("Retry-After", "2")
		http.Error(w, "server restarting", http.StatusServiceUnavailable)
		return
	}
	ip := s.clientIP(r)
	if !s.reserveWSIP(ip) {
		s.metrics.AddCounter("nelvi_rate_limit_rejections_total", "Rejected requests by rate-limit scope", map[string]string{"scope": "ws_connections"}, 1)
		s.logger.Warn("security.websocket_connection_limit", map[string]any{"remoteIp": ip})
		http.Error(w, "too many websocket connections", http.StatusTooManyRequests)
		return
	}
	reserved := true
	defer func() {
		if reserved {
			s.releaseWSIP(ip)
		}
	}()
	// The official Electron shell serves the live Workspace through the secure,
	// standard nelvi://app protocol. It needs the same explicitly approved origin
	// as the existing bundled desktop, but arbitrary http(s) pages may not claim
	// desktop credentials. Never enable a wildcard or missing-Origin fallback.
	allowedOrigins := append([]string{"nelvi://app"}, s.cfg.WSAllowedOrigins...)
	conn, err := ws.Upgrade(w, r, ws.OriginPolicy{AllowedOrigins: allowedOrigins, AllowMissingOrigin: s.cfg.WSAllowMissingOrigin})
	if err != nil {
		s.metrics.AddCounter("nelvi_security_events_total", "Security-relevant events", map[string]string{"type": "ws_upgrade_rejected"}, 1)
		s.logger.Warn("security.websocket_upgrade_rejected", map[string]any{"remoteIp": ip, "error": err.Error()})
		http.Error(w, "websocket upgrade rejected", http.StatusBadRequest)
		return
	}
	c := &client{
		conn:            conn,
		connectionID:    randomID("conn", 12),
		remoteIP:        ip,
		workspaceHost:   r.Host,
		adminWorkspace:  isAdminWorkspace(r.Context()),
		oauthBrowser:    oauthBrowserFromRequest(r),
		transportOrigin: r.Header.Get("Origin"),
		requests:        map[string]context.CancelFunc{},
		streams:         map[string]context.CancelFunc{},
	}
	webToken := s.webSessionToken(r)
	if webToken != "" {
		user, item, ok, readErr := s.resumeSession(r.Context(), webToken)
		if readErr != nil {
			_ = conn.CloseWith(1013, "state unavailable")
			return
		}
		if ok {
			allowed, hostErr := s.workspaceHostAllows(r.Context(), c.workspaceHost, item.OrganizationID)
			if hostErr != nil {
				_ = conn.CloseWith(1013, "state unavailable")
				return
			}
			if allowed {
				c.setAuth(user, webToken, item)
			}
		}
	}
	c.lastHeartbeatAck.Store(time.Now().UnixNano())

	// A client that opens a socket but never sends hello must not hold a
	// connection slot for the full idle timeout.
	conn.SetReadTimeout(wsHandshakeTimeout)
	if !s.handshake(c) {
		_ = conn.Close()
		return
	}
	// After the handshake the client answers every heartbeat. runHeartbeat
	// closes a silent connection after HeartbeatTimeout; the read timeout is
	// only the backstop one interval later.
	conn.SetReadTimeout(s.cfg.HeartbeatTimeout + s.cfg.HeartbeatInterval)

	s.clientsMu.Lock()
	s.clients[c] = struct{}{}
	s.clientsMu.Unlock()

	defer func() {
		c.closed.Store(true)
		if s.performance != nil {
			s.performance.unsubscribeClient(c)
		}
		s.revokeSystemSurfacesForConnection(c.connectionID)
		c.cancelAll()
		s.terminalReleaseConnection(c)
		_ = conn.Close()
		s.clientsMu.Lock()
		delete(s.clients, c)
		s.clientsMu.Unlock()
	}()

	heartbeatDone := make(chan struct{})
	defer close(heartbeatDone)
	go s.runHeartbeat(c, heartbeatDone)

	for {
		raw, err := conn.ReadText()
		if err != nil {
			return
		}
		if !s.handleClientMessage(c, raw) {
			return
		}
	}
}

// handshake reads the client's hello, validates protocol version and client
// metadata, resumes a session token and workspace lease if offered, and
// answers with welcome followed by the replayed events. Any violation is
// answered with protocol.error and close code 1002; a state read failure
// with 1013 so the client retries.
func (s *Server) handshake(c *client) bool {
	raw, err := c.conn.ReadText()
	if err != nil {
		return false
	}
	var header protocol.Header
	if err := json.Unmarshal(raw, &header); err != nil {
		_ = c.conn.WriteJSON(protocol.NewProtocolError("", "INVALID_JSON", "Die erste Nachricht ist kein gültiges JSON.", true))
		_ = c.conn.CloseWith(1002, "invalid protocol hello")
		return false
	}
	if header.Type != "hello" {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "HELLO_REQUIRED", "Nelvi Protocol v1 verlangt 'hello' als erste Nachricht.", true))
		_ = c.conn.CloseWith(1002, "hello required")
		return false
	}
	var hello protocol.Hello
	if err := decodeStrict(raw, &hello); err != nil {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "INVALID_HELLO", err.Error(), true))
		_ = c.conn.CloseWith(1002, "invalid hello")
		return false
	}
	if !protocol.ValidateID(hello.ID) {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_ID", "Ungültige Hello-ID.", true))
		_ = c.conn.CloseWith(1002, "invalid hello id")
		return false
	}
	if hello.Protocol != protocol.Name || !protocol.Supports(hello.Supported) {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "UNSUPPORTED_PROTOCOL", "Nelvi unterstützt diese Protokollversion nicht.", true))
		_ = c.conn.CloseWith(1002, "unsupported protocol")
		return false
	}
	if strings.TrimSpace(hello.Client.Name) == "" || strings.TrimSpace(hello.Client.Version) == "" {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_CLIENT", "Client-Name und Client-Version sind erforderlich.", true))
		_ = c.conn.CloseWith(1002, "invalid client")
		return false
	}
	hello.Client.Name = strings.TrimSpace(hello.Client.Name)
	hello.Client.Version = strings.TrimSpace(hello.Client.Version)
	hello.Client.Platform = strings.TrimSpace(hello.Client.Platform)
	hello.Client.InstallationID = strings.TrimSpace(hello.Client.InstallationID)
	hello.Client.ClientInstanceID = strings.TrimSpace(hello.Client.ClientInstanceID)
	if len(hello.Client.Name) > 120 || len(hello.Client.Version) > 120 || len(hello.Client.Platform) > 512 {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_CLIENT", "Client-Metadaten sind zu lang.", true))
		_ = c.conn.CloseWith(1002, "invalid client metadata")
		return false
	}
	hello.Client.Kind = strings.ToLower(strings.TrimSpace(hello.Client.Kind))
	if hello.Client.Kind == "" {
		hello.Client.Kind = "web"
	}
	if hello.Client.Kind != "web" && hello.Client.Kind != "desktop" && hello.Client.Kind != "service" {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_CLIENT_KIND", "Client-Kind muss web, desktop oder service sein.", true))
		_ = c.conn.CloseWith(1002, "invalid client kind")
		return false
	}
	// Client metadata is not proof of a native shell. A script on the Workspace
	// origin must never select the desktop response that carries a raw token.
	if !clientKindAllowedForOrigin(hello.Client.Kind, c.transportOrigin) {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_CLIENT_KIND", "Native client origin required.", true))
		_ = c.conn.CloseWith(1002, "native client origin required")
		return false
	}
	if len(hello.Client.InstallationID) > 160 {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_INSTALLATION_ID", "installationId ist zu lang.", true))
		_ = c.conn.CloseWith(1002, "invalid installation id")
		return false
	}
	if len(hello.Client.ClientInstanceID) > 160 {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_CLIENT_INSTANCE_ID", "clientInstanceId ist zu lang.", true))
		_ = c.conn.CloseWith(1002, "invalid client instance id")
		return false
	}
	if hello.Resume != nil && hello.Resume.Workspace != nil {
		hello.Resume.Workspace.SessionID = strings.TrimSpace(hello.Resume.Workspace.SessionID)
		if !protocol.ValidateID(hello.Resume.Workspace.SessionID) || hello.Resume.Workspace.LeaseGeneration == 0 || hello.Client.ClientInstanceID == "" {
			_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "INVALID_WORKSPACE_RESUME", "Workspace-Resume benötigt sessionId, clientInstanceId und leaseGeneration.", true))
			_ = c.conn.CloseWith(1002, "invalid workspace resume")
			return false
		}
	}
	c.clientInfo = hello.Client
	c.clientName = hello.Client.Name + "/" + hello.Client.Version

	requestedCursor := uint64(0)
	resumed := false
	if hello.Resume != nil {
		requestedCursor = hello.Resume.LastEventCursor
		if token := strings.TrimSpace(hello.Resume.SessionToken); token != "" {
			user, item, ok, readErr := s.resumeSession(adminWorkspaceContext(context.Background(), c.adminWorkspace), token)
			if readErr != nil {
				_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "SERVICE_UNAVAILABLE", "State unavailable; retry.", true))
				_ = c.conn.CloseWith(1013, "state unavailable")
				return false
			}
			if ok {
				allowed, hostErr := s.workspaceHostAllows(adminWorkspaceContext(context.Background(), c.adminWorkspace), c.workspaceHost, item.OrganizationID)
				if hostErr != nil {
					_ = c.conn.WriteJSON(protocol.NewProtocolError(hello.ID, "SERVICE_UNAVAILABLE", "State unavailable; retry.", true))
					_ = c.conn.CloseWith(1013, "state unavailable")
					return false
				}
				if allowed {
					c.setAuth(user, token, item)
					resumed = true
				}
			}
		}
	}
	if !resumed {
		_, _, _, resumed = c.authSnapshot()
	}

	replay, replayEvents := s.replaySince(requestedCursor, c, resumed)
	sessionContext := s.sessionContext(c, resumed)
	workspaceContext := protocol.WorkspaceContext{}
	if resumed && hello.Resume != nil && hello.Resume.Workspace != nil {
		user, _, _, authenticated := c.authSnapshot()
		if authenticated {
			workspaceContext = s.workspaceHandshakeContext(context.Background(), c, user, hello.Resume.Workspace)
		}
	}
	welcome := protocol.Welcome{
		Protocol:     protocol.Name,
		Type:         "welcome",
		ID:           hello.ID,
		Version:      protocol.SchemaVersion,
		ConnectionID: c.connectionID,
		Server:       protocol.ServerInfo{Version: version, Build: build, ReleaseType: buildinfo.ReleaseType, BuildMode: buildinfo.BuildMode, Implementation: buildinfo.Implementation},
		Capabilities: protocol.Capabilities{Requests: true, Events: true, Streams: true, Progress: true, Cancel: true, Reconnect: true, EventReplay: true, WorkspaceSession: true},
		Heartbeat:    protocol.HeartbeatConfig{IntervalMs: s.cfg.HeartbeatInterval.Milliseconds(), TimeoutMs: s.cfg.HeartbeatTimeout.Milliseconds()},
		Session:      sessionContext,
		Workspace:    workspaceContext,
		Replay:       replay,
		Time:         time.Now().UTC(),
	}
	if err := c.conn.WriteJSON(welcome); err != nil {
		return false
	}
	for _, event := range replayEvents {
		event.Replay = true
		event.Context = s.messageContext(c, nil)
		if err := c.conn.WriteJSON(event); err != nil {
			return false
		}
	}
	return true
}

func (s *Server) handleClientMessage(c *client, raw []byte) bool {
	var header protocol.Header
	if err := json.Unmarshal(raw, &header); err != nil {
		_ = c.conn.WriteJSON(protocol.NewProtocolError("", "INVALID_JSON", "Ungültige WebSocket-Nachricht.", false))
		return true
	}
	if header.Protocol != protocol.Name {
		_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "PROTOCOL_MISMATCH", "Nach dem Handshake muss jede Nachricht protocol='nelvi/1' verwenden.", true))
		_ = c.conn.CloseWith(1002, "protocol mismatch")
		return false
	}

	switch header.Type {
	case "request":
		var request protocol.Request
		if err := decodeStrict(raw, &request); err != nil {
			_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "INVALID_REQUEST", err.Error(), false))
			return true
		}
		s.handleRequest(c, request)
	case "cancel":
		var cancel protocol.Cancel
		if err := decodeStrict(raw, &cancel); err != nil {
			_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "INVALID_CANCEL", err.Error(), false))
			return true
		}
		s.handleCancel(c, cancel)
	case "stream.cancel":
		var cancel protocol.StreamCancel
		if err := decodeStrict(raw, &cancel); err != nil {
			_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "INVALID_STREAM_CANCEL", err.Error(), false))
			return true
		}
		s.handleStreamCancel(c, cancel)
	case "heartbeat.ack":
		var ack protocol.HeartbeatAck
		if err := decodeStrict(raw, &ack); err == nil {
			c.lastHeartbeatAck.Store(time.Now().UnixNano())
			if err := s.renewClientWorkspace(c); err != nil {
				failure := workspaceProtocolError(err)
				_ = c.conn.WriteJSON(protocol.NewProtocolError(ack.ID, failure.Code, failure.Message, true))
				_ = c.conn.CloseWith(4409, "workspace lease lost")
				return false
			}
		}
	default:
		_ = c.conn.WriteJSON(protocol.NewProtocolError(header.ID, "UNSUPPORTED_MESSAGE", "Dieser Nachrichtentyp ist in Nelvi Protocol v1 nicht erlaubt.", false))
	}
	return true
}

func (s *Server) handleRequest(c *client, request protocol.Request) {
	if request.Type != "request" || !protocol.ValidateID(request.ID) || !protocol.ValidateMethod(request.Method) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "INVALID_REQUEST", Message: "Ungültige Request-ID oder Methode.", Category: "validation", Retryable: false})
		response.Context = s.messageContext(c, request.Context)
		_ = c.conn.WriteJSON(response)
		return
	}
	if !protocol.ValidateIdempotencyKey(request.IdempotencyKey) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "INVALID_IDEMPOTENCY_KEY", Message: "Ungültiger Idempotency-Key.", Category: "validation", Retryable: false})
		response.Context = s.messageContext(c, request.Context)
		_ = c.conn.WriteJSON(response)
		return
	}
	if request.IdempotencyKey != "" && !idempotencyMethodSupported(request.Method) {
		response := protocol.FailWith(request.ID, protocol.Error{Code: "IDEMPOTENCY_NOT_SUPPORTED", Message: "Diese Methode unterstützt noch keinen Idempotency-Key.", Category: "validation", Retryable: false})
		response.Context = s.messageContext(c, request.Context)
		_ = c.conn.WriteJSON(response)
		return
	}
	if !s.wsLimiter.Allow(s.wsRateKey(c)) {
		s.rejectWSRate(c, request, "ws_requests")
		return
	}
	c.requestsMu.Lock()
	if s.cfg.WSMaxConcurrentRequests > 0 && len(c.requests) >= s.cfg.WSMaxConcurrentRequests {
		c.requestsMu.Unlock()
		s.rejectWSRate(c, request, "ws_concurrent")
		return
	}
	if _, exists := c.requests[request.ID]; exists {
		c.requestsMu.Unlock()
		response := protocol.FailWith(request.ID, protocol.Error{Code: "DUPLICATE_REQUEST_ID", Message: "Diese Request-ID ist auf der Verbindung bereits aktiv.", Category: "protocol", Retryable: false})
		response.Context = s.messageContext(c, request.Context)
		_ = c.conn.WriteJSON(response)
		return
	}

	timeout := defaultRequestTimeout
	if request.TimeoutMs > 0 {
		timeout = time.Duration(request.TimeoutMs) * time.Millisecond
	}
	if timeout > s.cfg.MaxRequestTimeout {
		timeout = s.cfg.MaxRequestTimeout
	}
	if timeout < time.Second {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(adminWorkspaceContext(context.Background(), c.adminWorkspace), timeout)
	c.requests[request.ID] = cancel
	c.requestsMu.Unlock()

	rc := &requestContext{
		Context:   ctx,
		server:    s,
		client:    c,
		request:   request,
		traceID:   randomID("trace", 12),
		startedAt: time.Now().UTC(),
	}

	// The request runs detached from the reader loop. Its response is always
	// written, also after a timeout or cancel (then as a failure), so the
	// client never waits for an answer that will not come.
	go func() {
		defer cancel()
		result := s.dispatchGuarded(rc)
		response := result.response
		if ctx.Err() != nil && response.OK {
			response = cancelledResponse(request.ID, ctx.Err())
		}
		response.Protocol = protocol.Name
		response.Type = "response"
		response.ID = request.ID
		response.Context = s.messageContext(c, request.Context)
		response.Meta = &protocol.ResponseMeta{TraceID: rc.traceID, StartedAt: rc.startedAt, DurationMs: time.Since(rc.startedAt).Milliseconds()}
		response.Time = time.Now().UTC()
		s.recordWSRequest(rc, response)

		c.requestsMu.Lock()
		delete(c.requests, request.ID)
		c.requestsMu.Unlock()

		if err := c.conn.WriteJSON(response); err != nil {
			return
		}
		if result.afterSend != nil && ctx.Err() == nil {
			result.afterSend()
		}
	}()
}

func (s *Server) handleCancel(c *client, message protocol.Cancel) {
	var cancel context.CancelFunc
	if protocol.ValidateID(message.ID) && protocol.ValidateID(message.RequestID) {
		c.requestsMu.Lock()
		cancel = c.requests[message.RequestID]
		c.requestsMu.Unlock()
	}
	accepted := cancel != nil
	_ = c.conn.WriteJSON(protocol.CancelAck{Protocol: protocol.Name, Type: "cancel.ack", ID: message.ID, RequestID: message.RequestID, Accepted: accepted, Time: time.Now().UTC()})
	if cancel != nil {
		cancel()
	}
}

func (s *Server) handleStreamCancel(c *client, message protocol.StreamCancel) {
	var cancel context.CancelFunc
	if protocol.ValidateID(message.ID) && protocol.ValidateID(message.StreamID) {
		c.streamsMu.Lock()
		cancel = c.streams[message.StreamID]
		c.streamsMu.Unlock()
	}
	accepted := cancel != nil
	_ = c.conn.WriteJSON(protocol.StreamCancelAck{Protocol: protocol.Name, Type: "stream.cancel.ack", ID: message.ID, StreamID: message.StreamID, Accepted: accepted, Time: time.Now().UTC()})
	if cancel != nil {
		cancel()
	}
}

func (s *Server) dispatch(rc *requestContext) dispatchResult {
	request := rc.request
	if s.isConsumerWorkspace(rc.Context) && !consumerMethodAllowed(request.Method) {
		return immediate(consumerWorkspaceDenied(request.ID))
	}
	c := rc.client
	switch request.Method {
	case "protocol.info":
		return immediate(protocol.OK(request.ID, map[string]any{
			"name":         protocol.Name,
			"version":      protocol.SchemaVersion,
			"capabilities": protocol.Capabilities{Requests: true, Events: true, Streams: true, Progress: true, Cancel: true, Reconnect: true, EventReplay: true, WorkspaceSession: true},
		}))
	case "auth.oauth2.providers":
		if strings.HasPrefix(c.transportOrigin, "http://") {
			return immediate(protocol.OK(request.ID, map[string]any{"providers": []any{}}))
		}
		providers, err := s.oauthPublicProviders(rc.Context, c.workspaceHost)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, providers))
	case "auth.oidc.exchange":
		return s.exchangeOIDCGrant(rc)
	case "workspace.domain.info":
		domain, err := s.workspaceDomainPublic(rc.Context, c.workspaceHost)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, domain))
	case "system.ping":
		return immediate(protocol.OK(request.ID, map[string]any{"pong": true, "time": time.Now().UTC().Format(time.RFC3339Nano)}))
	case "system.setup.status":
		required, readErr := s.store.SetupRequired(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		edition, readErr := s.store.Edition(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"required": required, "setupAllowed": !s.isConsumerWorkspace(rc.Context), "organizationRequired": edition != store.EditionBasic && !c.adminWorkspace && s.cfg.WorkspacePublicOrigin != "" && s.cfg.PrimaryOrganizationName == "", "setupTokenRequired": s.cfg.WorkspaceSetupToken != ""}))
	case "system.setup.complete":
		required, readErr := s.store.SetupRequired(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !required {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SETUP_ALREADY_COMPLETE", Message: "Die Einrichtung wurde bereits abgeschlossen.", Category: "conflict", Retryable: false}))
		}
		var input struct {
			Username         string `json:"username"`
			DisplayName      string `json:"displayName"`
			Password         string `json:"password"`
			OrganizationName string `json:"organizationName"`
			SetupToken       string `json:"setupToken"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if s.cfg.WorkspaceSetupToken != "" && subtle.ConstantTimeCompare([]byte(input.SetupToken), []byte(s.cfg.WorkspaceSetupToken)) != 1 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SETUP_TOKEN_INVALID", Message: "Ungültiger Einrichtungs-Schlüssel", Category: "authentication"}))
		}
		var user store.PublicUser
		var err error
		edition, readErr := s.store.Edition(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if edition == store.EditionBasic || c.adminWorkspace {
			_, _, recognized, hostErr := s.workspaceHostDomain(rc.Context, c.workspaceHost)
			if hostErr != nil {
				return immediate(stateFailure(request.ID, hostErr))
			}
			if !recognized {
				return immediate(permissionDenied(request.ID, "system.setup.complete"))
			}
			user, err = s.store.CompleteInitialSetup(rc.Context, input.Username, input.DisplayName, input.Password)
		} else if s.cfg.WorkspacePublicOrigin != "" {
			host, _, _ := installWorkspaceHost(s.cfg.WorkspacePublicOrigin)
			if c.workspaceHost != host {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "DOMAIN_ACCESS_DENIED", Message: "Setup nur über die konfigurierte Installationsdomain", Category: "permission"}))
			}
			organizationName := input.OrganizationName
			if s.cfg.PrimaryOrganizationName != "" {
				organizationName = s.cfg.PrimaryOrganizationName
			}
			user, err = s.store.CompleteInitialSetupForDomain(rc.Context, input.Username, input.DisplayName, input.Password, organizationName, host)
		} else {
			user, err = s.store.CompleteInitialSetup(rc.Context, input.Username, input.DisplayName, input.Password)
		}
		if err != nil {
			if response, ok := persistenceResponse(request.ID, err); ok {
				return immediate(response)
			}
			code := "SETUP_FAILED"
			category := "validation"
			required, readErr := s.store.SetupRequired(rc.Context)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr))
			}
			if !required {
				code = "SETUP_ALREADY_COMPLETE"
				category = "conflict"
			}
			return immediate(failureResponse(request.ID, protocol.Error{Code: code, Message: err.Error(), Category: category, Retryable: false}, err))
		}
		return s.finishLogin(rc, user, nil)
	case "auth.login":
		required, readErr := s.store.SetupRequired(rc.Context)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if required {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SETUP_REQUIRED", Message: "Nelvi muss zuerst eingerichtet werden.", Category: "authentication", Retryable: false}))
		}
		var input struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if !s.allowAuthAttempt(c, "login", input.Username) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "RATE_LIMITED", Message: "Zu viele Anmeldeversuche. Bitte später erneut versuchen.", Category: "authentication", Retryable: true}))
		}
		user, ok, readErr := s.store.Authenticate(rc.Context, input.Username, input.Password)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "AUTH_FAILED", Message: "Benutzername oder Passwort ist ungültig", Category: "authentication", Retryable: false}))
		}
		return s.finishLogin(rc, user, nil)
	case "auth.session":
		var input struct {
			Token string `json:"token"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if !s.allowAuthAttempt(c, "session", input.Token) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "RATE_LIMITED", Message: "Zu viele Anmeldeversuche. Bitte später erneut versuchen.", Category: "authentication", Retryable: true}))
		}
		user, item, ok, readErr := s.resumeSession(rc.Context, input.Token)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SESSION_INVALID", Message: "Nelvi-Sitzung ist abgelaufen oder ungültig", Category: "authentication", Retryable: false}))
		}
		allowed, hostErr := s.workspaceHostAllows(rc.Context, c.workspaceHost, item.OrganizationID)
		if hostErr != nil {
			return immediate(stateFailure(request.ID, hostErr))
		}
		if !allowed {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "DOMAIN_ACCESS_DENIED", Message: "Diese Domain ist für deine Organisation nicht freigegeben.", Category: "permission"}))
		}
		c.setAuth(user, strings.TrimSpace(input.Token), item)
		return immediate(protocol.OK(request.ID, map[string]any{"user": user, "session": item}))
	case "auth.token":
		var input struct {
			Token string `json:"token"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if !s.allowAuthAttempt(c, "api-token", input.Token) {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "RATE_LIMITED", Message: "Zu viele Anmeldeversuche. Bitte später erneut versuchen.", Category: "authentication", Retryable: true}))
		}
		user, apiToken, ok, readErr := s.store.ResolveAPIToken(rc.Context, input.Token)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		if !ok {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "API_TOKEN_INVALID", Message: "API-Token ist abgelaufen oder ungültig", Category: "authentication", Retryable: false}))
		}
		return s.finishLogin(rc, user, &apiToken)
	}

	// Serialize privilege-bearing IAM mutations before identity/permission reads.
	// The existing distributed lock also fences the Store write. A group cannot
	// become privileged between another management request's check and commit.
	switch request.Method {
	case "groups.create", "groups.update", "groups.delete", "organizations.groups.create", "organizations.groups.update", "organizations.groups.delete",
		"users.create", "users.update", "users.delete", "users.password", "users.organization.move",
		"organizations.users.create", "organizations.users.update", "organizations.users.delete", "organizations.users.password", "organizations.users.assignment.update",
		"service-accounts.create", "service-accounts.update", "service-accounts.delete", "tokens.create", "tokens.revoke":
		guard, lockErr := s.locks.Acquire(rc.Context, "iam.membership")
		if lockErr != nil {
			return immediate(lockFailure(request.ID, lockErr))
		}
		parent := rc.Context
		rc.Context = guard.Context()
		defer func() { guard.Release(); rc.Context = parent }()
		if err := lockservice.ContextError(rc.Context); err != nil {
			return immediate(guardFailure(request.ID, err))
		}
	}
	user, authenticated, readErr := s.currentAuthenticatedUser(rc.Context, c)
	if readErr != nil {
		return immediate(stateFailure(request.ID, readErr))
	}
	if !authenticated {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "AUTH_REQUIRED", Message: "Anmeldung erforderlich oder Sitzung wurde entzogen.", Category: "authentication", Retryable: false}))
	}

	if request.Method != "auth.logout" && request.Method != "organizations.select" {
		allowed, hostErr := s.workspaceHostAllows(rc.Context, c.workspaceHost, user.OrganizationID)
		if hostErr != nil {
			return immediate(stateFailure(request.ID, hostErr))
		}
		if !allowed {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "DOMAIN_ACCESS_DENIED", Message: "Diese Domain ist für deine Organisation nicht freigegeben.", Category: "permission"}))
		}
	}
	if s.cfg.RecoveryMode && !technicalAdmin(user) {
		return immediate(permissionDenied(request.ID, "nelvi.system.read"))
	}
	if (s.cfg.SafeMode || s.cfg.RecoveryMode) && !safeModeMethodAllowed(request.Method) {
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "SAFE_MODE_READ_ONLY", Message: "Nelvi läuft im Safe-/Recovery-Mode; schreibende Operationen sind deaktiviert.", Category: "configuration", Retryable: false}))
	}

	if denied := s.authorizeComposeGrantContext(c, request, user); denied != nil {
		return immediate(*denied)
	}
	if request.Method == "runtime.sessions.terminate" && s.isBoundNativeTermination(rc, user) {
		if result, handled := s.dispatchRuntimeProviders(rc, user); handled {
			return result
		}
	}
	if denied := s.authorizeAppContext(rc.Context, request, user); denied != nil {
		return immediate(*denied)
	}

	if result, handled := s.dispatchDeveloper(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchTestCenter(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchWorkspaceExecution(rc, user); handled {
		return result
	}
	if result, handled := s.dispatchWorkspace(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchWorkspaceDomains(rc, user); handled {
		return result
	}
	if result, handled := s.dispatchOrganizations(rc, user); handled {
		// Permissions, organization audiences and installed artifact changes
		// may affect any active surface. Fail closed with conservative global
		// revocation until P1-05 introduces the browser data plane.
		if result.response.OK {
			if definition, ok := coreMethod(request.Method); ok && !definition.ReadOnly {
				s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
			}
		}
		return result
	}

	if result, handled := s.dispatchComposeSites(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchIAM(rc, user); handled {
		// Permissions, organization audiences and installed artifact changes
		// may affect any active surface. Fail closed with conservative global
		// revocation until P1-05 introduces the browser data plane.
		if result.response.OK {
			if definition, ok := coreMethod(request.Method); ok && !definition.ReadOnly {
				s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
			}
		}
		return result
	}

	if result, handled := s.dispatchSecrets(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchOAuthAdministration(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchOAuthConnections(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNetwork(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchAddons(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchRepositories(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchRuntimeProviders(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNAR(rc, user); handled {
		// Permissions, organization audiences and installed artifact changes
		// may affect any active surface. Fail closed with conservative global
		// revocation until P1-05 introduces the browser data plane.
		if result.response.OK {
			if definition, ok := coreMethod(request.Method); ok && !definition.ReadOnly {
				s.revokeSystemSurfaces(func(systemSurfaceSession) bool { return true })
			}
		}
		return result
	}

	if result, handled := s.dispatchSystemSurfaces(rc, user); handled {
		return result
	}
	if result, handled := s.dispatchServices(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNARAddons(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNARWorkers(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNARScheduler(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchWorkers(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchFiles(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchNotifications(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchUnsplashWallpapers(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchSettings(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchAppServices(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchAppResources(rc, user); handled {
		return result
	}

	if result, handled := s.dispatchCoreModel(rc, user); handled {
		return result
	}

	switch request.Method {
	case "auth.logout":
		_, _, currentAuth, _ := c.authSnapshot()
		s.terminalCloseAuthSession(currentAuth.ID)
		s.releaseClientWorkspace(rc.Context, c)
		_, _, item, _ := c.authSnapshot()
		if item.ID != "" {
			s.revokeSystemSurfacesForSession(item.ID)
			if _, err := s.store.RevokeSession(rc.Context, item.ID); err != nil {
				c.clearAuth()
				return immediate(applicationError(request.ID, "SESSION_REVOKE_FAILED", err))
			}
		}
		c.clearAuth()
		return immediate(protocol.OK(request.ID, map[string]any{"loggedOut": true}))
	case "system.bootstrap":
		rc.Progress(protocol.ProgressValue{Current: 1, Total: 3, Percent: 33, Phase: "identity", Message: "Identität geladen"})
		if err := rc.Err(); err != nil {
			return immediate(cancelledResponse(request.ID, err))
		}
		rc.Progress(protocol.ProgressValue{Current: 2, Total: 3, Percent: 67, Phase: "settings", Message: "Einstellungen geladen"})
		payload, err := s.bootstrap(rc.Context, user, requestLocale(request), c.workspaceHost)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		rc.Progress(protocol.ProgressValue{Current: 3, Total: 3, Percent: 100, Phase: "complete", Message: "Bootstrap abgeschlossen"})
		return immediate(protocol.OK(request.ID, payload))
	case "system.info":
		permissionAuthority2, permissionAuthorityErr2 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr2 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr2))
		}
		if !permissionAuthority2.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority2.User
		if !authz.DecideSnapshot(permissionAuthority2, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		info, err := s.systemInfo(rc.Context)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, info))
	case "system.recovery":
		permissionAuthority3, permissionAuthorityErr3 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr3 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr3))
		}
		if !permissionAuthority3.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority3.User
		if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority3, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"safeMode": s.cfg.SafeMode, "recoveryMode": s.cfg.RecoveryMode, "backupDir": s.cfg.BackupDir, "restore": "offline-cli", "command": "nelvi backup restore <file>"}))
	case "system.cluster":
		permissionAuthority4, permissionAuthorityErr4 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr4 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr4))
		}
		if !permissionAuthority4.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority4.User
		if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority4, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"node": s.node, "backend": s.cluster.Backend(), "nodes": s.clusterNodes(), "heartbeatIntervalMs": s.cfg.ClusterHeartbeatInterval.Milliseconds(), "nodeTimeoutMs": s.cfg.ClusterNodeTimeout.Milliseconds()}))
	case "system.observability":
		permissionAuthority5, permissionAuthorityErr5 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr5 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr5))
		}
		if !permissionAuthority5.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority5.User
		if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority5, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		status, err := s.observabilityStatus(rc)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, status))
	case "system.activity.snapshot":
		permissionAuthority6, permissionAuthorityErr6 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr6 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr6))
		}
		if !permissionAuthority6.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority6.User
		if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority6, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		activity, err := s.systemActivitySnapshot(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, activity))
	case "system.health.probe":
		permissionAuthority7, permissionAuthorityErr7 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr7 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr7))
		}
		if !permissionAuthority7.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority7.User
		if !technicalAdmin(user) || !authz.DecideSnapshot(permissionAuthority7, "nelvi.system.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.system.read"))
		}
		return immediate(protocol.OK(request.ID, s.probeSystemHealth(context.Background())))
	case "system.performance.snapshot", "system.performance.subscribe", "system.performance.unsubscribe":
		return s.handleSystemPerformanceRequest(rc, user)
	case "system.api.describe":
		return immediate(protocol.OK(request.ID, map[string]any{
			"version": "1",
			"methods": s.workspaceCoreMethods(rc.Context, request.Context != nil && strings.TrimSpace(request.Context.AppID) != ""),
			"errors": map[string]any{
				"shape":      []string{"code", "message", "category", "retryable", "details"},
				"categories": []string{"authentication", "permission", "validation", "not_found", "conflict", "configuration", "application", "internal", "protocol"},
				"baseCodes":  []string{"AUTH_REQUIRED", "PERMISSION_DENIED", "INVALID_REQUEST", "VALIDATION_FAILED", "NOT_FOUND", "CONFLICT", "RATE_LIMITED", "QUOTA_EXCEEDED", "SERVICE_UNAVAILABLE", "INTERNAL_ERROR"},
			},
		}))
	case "background.status":
		permissionAuthority8, permissionAuthorityErr8 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr8 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr8))
		}
		if !permissionAuthority8.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority8.User
		if !authz.DecideSnapshot(permissionAuthority8, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.background.read"))
		}
		status, err := s.runtimeStatusFor(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, status))
	case "background.stream":
		permissionAuthority9, permissionAuthorityErr9 := s.store.AuthorizationSnapshot(rc.Context, user.ID, user.OrganizationID, "")
		if permissionAuthorityErr9 != nil {
			return immediate(stateFailure(rc.request.ID, permissionAuthorityErr9))
		}
		if !permissionAuthority9.Found {
			return immediate(permissionDenied(rc.request.ID, "authenticated identity"))
		}
		user = permissionAuthority9.User
		if !authz.DecideSnapshot(permissionAuthority9, "nelvi.background.read").Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.background.read"))
		}
		var input struct {
			IntervalMs int `json:"intervalMs"`
			Samples    int `json:"samples"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if input.IntervalMs == 0 {
			input.IntervalMs = 1000
		}
		if input.IntervalMs < 250 {
			input.IntervalMs = 250
		}
		if input.IntervalMs > 10000 {
			input.IntervalMs = 10000
		}
		if input.Samples < 0 || input.Samples > 3600 {
			return immediate(invalidParams(request.ID, fmt.Errorf("samples muss zwischen 0 und 3600 liegen")))
		}
		descriptor, start := s.prepareRuntimeStream(c, user, time.Duration(input.IntervalMs)*time.Millisecond, input.Samples)
		return dispatchResult{response: protocol.OK(request.ID, descriptor), afterSend: start}
	case "protocol.wait":
		var input struct {
			DurationMs int `json:"durationMs"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if input.DurationMs <= 0 {
			input.DurationMs = 1000
		}
		if input.DurationMs > 30000 {
			input.DurationMs = 30000
		}
		duration := time.Duration(input.DurationMs) * time.Millisecond
		started := time.Now()
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-rc.Done():
				return immediate(cancelledResponse(request.ID, rc.Err()))
			case <-ticker.C:
				elapsed := time.Since(started)
				if elapsed >= duration {
					rc.Progress(protocol.ProgressValue{Current: float64(duration.Milliseconds()), Total: float64(duration.Milliseconds()), Percent: 100, Phase: "complete", Message: "Warteoperation abgeschlossen"})
					return immediate(protocol.OK(request.ID, map[string]any{"waitedMs": input.DurationMs}))
				}
				percent := float64(elapsed) / float64(duration) * 100
				rc.Progress(protocol.ProgressValue{Current: float64(elapsed.Milliseconds()), Total: float64(duration.Milliseconds()), Percent: percent, Phase: "waiting", Message: "Nelvi Protocol wartet"})
			}
		}

	case "organizations.users.list", "organizations.users.create", "organizations.users.update", "organizations.users.password", "organizations.users.delete", "organizations.users.assignment.update":
		// Scoped organization management is an adapter over the canonical IAM store.
		// It never accepts another organization, including descendants or siblings.
		authority, err := s.actorAuthority(rc.Context, user)
		if err != nil {
			return immediate(stateFailure(request.ID, err))
		}
		if !authority.Found || !organizationAdmin(authority.User) || authority.User.OrganizationID == "" {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage"))
		}
		user = authority.User
		orgID := user.OrganizationID
		var input struct {
			ID                   string   `json:"id"`
			UserID               string   `json:"userId"`
			Username             string   `json:"username"`
			DisplayName          string   `json:"displayName"`
			Password             string   `json:"password"`
			Enabled              *bool    `json:"enabled"`
			Role                 string   `json:"role"`
			GroupIDs             []string `json:"groupIds"`
			OrganizationID       string   `json:"organizationId"`
			OrganizationRole     string   `json:"organizationRole"`
			OrganizationGroupIDs []string `json:"organizationGroupIds"`
			Limit                int      `json:"limit"`
			Cursor               string   `json:"cursor"`
			Query                string   `json:"query"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		if requested := strings.TrimSpace(input.OrganizationID); requested != "" && requested != orgID {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage"))
		}
		if request.Method == "organizations.users.list" {
			users := make([]store.PublicUser, 0)
			candidates, identityErr := s.store.ListUsers(rc.Context)
			if identityErr != nil {
				return immediate(stateFailure(request.ID, identityErr))
			}
			for _, candidate := range candidates {
				assignment, assigned, assignmentErr := s.store.OrganizationAssignment(rc.Context, candidate.ID)
				if assignmentErr != nil {
					return immediate(stateFailure(request.ID, assignmentErr))
				}
				if !assigned || assignment.OrganizationID != orgID || !assignment.Enabled || candidate.Kind != store.PrincipalHuman {
					continue
				}
				if input.Query != "" && !matchesListQuery(input.Query, candidate.Username, candidate.DisplayName) {
					continue
				}
				candidate.OrganizationID = orgID
				candidate.OrganizationRole = assignment.Role
				candidate.OrganizationGroupIDs = append([]string(nil), assignment.GroupIDs...)
				users = append(users, candidate)
			}
			page, err := paginate(users, input.Limit, input.Cursor)
			if err != nil {
				return immediate(invalidParams(request.ID, err))
			}
			return immediate(protocol.OK(request.ID, page))
		}
		if request.Method == "organizations.users.create" {
			if input.Role != "" && input.Role != "user" {
				return immediate(privilegeDenied(request.ID))
			}
			if len(input.GroupIDs) > 0 {
				return immediate(privilegeDenied(request.ID))
			}
			organizationRole := strings.TrimSpace(input.OrganizationRole)
			if organizationRole == "" {
				organizationRole = "member"
			}
			if organizationRole != "member" && organizationRole != "admin" {
				return immediate(invalidParams(request.ID, fmt.Errorf("Ungültige Organisationsrolle")))
			}
			created, err := s.store.CreateUserInOrganization(rc.Context, input.Username, input.DisplayName, "user", input.Password, nil, orgID, organizationRole, input.OrganizationGroupIDs)
			if err != nil {
				return immediate(applicationError(request.ID, "USER_CREATE_FAILED", err))
			}
			s.wakeRuntimeScopes()
			s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": created.ID, "organizationId": orgID})
			return immediate(protocol.OK(request.ID, created))
		}
		id := strings.TrimSpace(input.ID)
		if id == "" {
			id = strings.TrimSpace(input.UserID)
		}
		target, found, identityErr := s.userByIDAny(rc.Context, id)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		if !found {
			return immediate(notFound(request.ID, "USER_NOT_FOUND", "Benutzer wurde nicht gefunden."))
		}
		assignment, assigned, assignmentErr := s.store.OrganizationAssignment(rc.Context, id)
		if assignmentErr != nil {
			return immediate(stateFailure(request.ID, assignmentErr))
		}
		if !assigned || assignment.OrganizationID != orgID || target.Kind != store.PrincipalHuman {
			return immediate(permissionDenied(request.ID, "nelvi.organizations.manage"))
		}
		// Platform admins and globally privileged accounts can only be edited in Admin Center.
		privileged1 := s.userPrivilegedIn(s.currentRegistry(), authority.Groups, target)
		if privileged1 || target.Role == "admin" {
			return immediate(privilegeDenied(request.ID))
		}
		switch request.Method {
		case "organizations.users.update":
			if input.Role != "" && input.Role != target.Role {
				return immediate(privilegeDenied(request.ID))
			}
			if input.GroupIDs != nil {
				return immediate(privilegeDenied(request.ID))
			}
			enabled := target.Enabled
			if input.Enabled != nil {
				enabled = *input.Enabled
			}
			name := strings.TrimSpace(input.DisplayName)
			if name == "" {
				name = target.DisplayName
			}
			updated, err := s.store.UpdateUser(rc.Context, id, name, target.Role, enabled, target.GroupIDs)
			if err != nil {
				return immediate(applicationError(request.ID, "USER_UPDATE_FAILED", err))
			}
			if !updated.Enabled {
				s.revokeUserSessions(updated.ID)
			}
			s.wakeRuntimeScopes()
			s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": id, "organizationId": orgID})
			return immediate(protocol.OK(request.ID, updated))
		case "organizations.users.password":
			if err := s.store.SetPassword(rc.Context, id, input.Password); err != nil {
				return immediate(applicationError(request.ID, "PASSWORD_FAILED", err))
			}
			s.closeUserSessionSurfaces(id)
			s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": id, "organizationId": orgID})
			return immediate(protocol.OK(request.ID, map[string]any{"changed": true, "sessionsRevoked": true}))
		case "organizations.users.delete":
			if err := s.store.DeleteUser(rc.Context, id, user.ID); err != nil {
				return immediate(applicationError(request.ID, "USER_DELETE_FAILED", err))
			}
			s.revokeUserSessions(id)
			s.wakeRuntimeScopes()
			s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": id, "organizationId": orgID})
			return immediate(protocol.OK(request.ID, map[string]any{"deleted": true}))
		case "organizations.users.assignment.update":
			role := strings.TrimSpace(input.OrganizationRole)
			if role == "" {
				role = assignment.Role
			}
			if role != "admin" && role != "member" {
				return immediate(invalidParams(request.ID, fmt.Errorf("Ungültige Organisationsrolle")))
			}
			groups := input.OrganizationGroupIDs
			if groups == nil {
				groups = assignment.GroupIDs
			}
			updated, err := s.store.SetOrganizationAssignment(rc.Context, orgID, id, role, groups)
			if err != nil {
				return immediate(applicationError(request.ID, "USER_ORGANIZATION_UPDATE_FAILED", err))
			}
			s.wakeRuntimeScopes()
			s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user-organization", "userId": id, "organizationId": orgID})
			return immediate(protocol.OK(request.ID, map[string]any{"assignment": updated}))
		}
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "METHOD_NOT_FOUND", Message: "Unbekannte Nelvi-Methode", Category: "not_found"}))
	case "users.list":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input listQuery
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		users, identityErr := s.store.ListUsers(rc.Context)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		scoped := users[:0]
		for _, item := range users {
			var orgCondition1 bool
			var orgReadErr1 error
			orgCondition1, orgReadErr1 = s.principalScopeAllowed(rc.Context, user, item.ID)
			if orgReadErr1 != nil {
				return immediate(stateFailure(request.ID, orgReadErr1))
			}
			if orgCondition1 {
				scoped = append(scoped, item)
			}
		}
		users = scoped
		if strings.TrimSpace(input.Query) != "" {
			filtered := users[:0]
			for _, item := range users {
				if matchesListQuery(input.Query, item.ID, item.Username, item.DisplayName, item.Role) {
					filtered = append(filtered, item)
				}
			}
			users = filtered
		}
		page, err := paginate(users, input.Limit, input.Cursor)
		if err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		return immediate(protocol.OK(request.ID, page))
	case "users.organizations.list":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct {
			UserID string `json:"userId"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		id := strings.TrimSpace(input.UserID)
		if id == "" {
			id = user.ID
		}
		var orgCondition2 bool
		var orgReadErr2 error
		orgCondition2 = id != user.ID
		if orgCondition2 {
			orgCondition2, orgReadErr2 = s.principalScopeAllowed(rc.Context, user, id)
			if orgReadErr2 != nil {
				return immediate(stateFailure(request.ID, orgReadErr2))
			}
			orgCondition2 = !orgCondition2
		}
		if orgCondition2 {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		items := []store.Organization{}
		var assignment any
		current, ok, assignmentErr := s.store.OrganizationAssignment(rc.Context, id)
		if assignmentErr != nil {
			return immediate(stateFailure(request.ID, assignmentErr))
		}
		if ok {
			assignment = current
			organization, found, readErr := s.store.OrganizationByID(rc.Context, current.OrganizationID)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr))
			}
			if found {
				items = append(items, organization)
			}
		}
		return immediate(protocol.OK(request.ID, map[string]any{"items": items, "assignment": assignment}))
	case "users.create":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct {
			Username             string   `json:"username"`
			DisplayName          string   `json:"displayName"`
			Role                 string   `json:"role"`
			Password             string   `json:"password"`
			GroupIDs             []string `json:"groupIds"`
			OrganizationID       string   `json:"organizationId"`
			OrganizationRole     string   `json:"organizationRole"`
			OrganizationGroupIDs []string `json:"organizationGroupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		reg := s.currentRegistry()
		privileged1 := s.groupIDsPrivilegedIn(reg, authority.Groups, input.GroupIDs)
		if !technicalAdmin(user) && (strings.EqualFold(strings.TrimSpace(input.Role), "admin") || privileged1) {
			return immediate(privilegeDenied(request.ID))
		}
		unknown := validateGroupIDsIn(authority.Groups, input.GroupIDs)
		if len(unknown) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "UNKNOWN_GROUP", Message: "Mindestens eine Rechtegruppe existiert nicht.", Category: "validation", Retryable: false, Details: map[string]any{"groupIds": unknown}}))
		}
		targetOrganizationID := strings.TrimSpace(input.OrganizationID)
		if targetOrganizationID == "" {
			targetOrganizationID = strings.TrimSpace(user.OrganizationID)
		}
		if targetOrganizationID == "" {
			targetOrganizationID = strings.TrimSpace(user.HomeOrganizationID)
		}
		if targetOrganizationID == "" {
			targetOrganizationID = store.DefaultOrganizationID
		}
		if _, denied := s.organizationTarget(rc.Context, user, targetOrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID))
		}
		organizationRole := strings.TrimSpace(input.OrganizationRole)
		if organizationRole == "" {
			organizationRole = "member"
		}
		created, err := s.store.CreateUserInOrganization(rc.Context, input.Username, input.DisplayName, input.Role, input.Password, input.GroupIDs, targetOrganizationID, organizationRole, input.OrganizationGroupIDs)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "USER_CREATE_FAILED", Message: err.Error(), Category: "validation", Retryable: false}, err))
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": created.ID, "organizationId": targetOrganizationID})
		return immediate(protocol.OK(request.ID, created))
	case "users.organization.move":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct {
			UserID         string   `json:"userId"`
			Username       string   `json:"username"`
			OrganizationID string   `json:"organizationId"`
			Role           string   `json:"role"`
			GroupIDs       []string `json:"groupIds"`
			GroupIDsText   string   `json:"groupIdsText"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		targetUserID := strings.TrimSpace(input.UserID)
		if targetUserID == "" && strings.TrimSpace(input.Username) != "" {
			resolved, ok, readErr := s.store.UserByUsername(rc.Context, input.Username)
			if readErr != nil {
				return immediate(stateFailure(request.ID, readErr))
			}
			if ok {
				targetUserID = resolved.ID
			}
		}
		targetOrganizationID := strings.TrimSpace(input.OrganizationID)
		if targetOrganizationID == "" {
			targetOrganizationID = strings.TrimSpace(user.OrganizationID)
		}
		if targetUserID == "" || targetOrganizationID == "" {
			return immediate(invalidParams(request.ID, fmt.Errorf("Benutzer und Zielorganisation sind erforderlich")))
		}
		_, ok, identityErr := s.store.UserByID(rc.Context, targetUserID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		if !ok {
			return immediate(notFound(request.ID, "USER_NOT_FOUND", "Benutzer wurde nicht gefunden."))
		}
		if _, denied := s.organizationTarget(rc.Context, user, targetOrganizationID, true); denied != nil {
			return immediate(*withRequestID(denied, request.ID))
		}
		currentAssignment, assigned, assignmentErr := s.store.OrganizationAssignment(rc.Context, targetUserID)
		if assignmentErr != nil {
			return immediate(stateFailure(request.ID, assignmentErr))
		}
		if !assigned {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_ASSIGNMENT_NOT_FOUND", Message: "Organisationszuordnung wurde nicht gefunden.", Category: "conflict", Retryable: false}))
		}
		if currentAssignment.OrganizationID != targetOrganizationID {
			if _, denied := s.organizationTarget(rc.Context, user, currentAssignment.OrganizationID, true); denied != nil {
				return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "ORGANIZATION_REASSIGN_SOURCE_DENIED", Message: "Der Benutzer ist einer Organisation außerhalb deines verwaltbaren Organisationsbaums zugeordnet.", Category: "permission", Retryable: false}))
			}
		}
		role := strings.TrimSpace(input.Role)
		if role == "" {
			role = currentAssignment.Role
		}
		organizationGroupIDs := append([]string(nil), input.GroupIDs...)
		organizationGroupIDs = append(organizationGroupIDs, splitOrganizationList(input.GroupIDsText)...)
		if input.GroupIDs == nil && strings.TrimSpace(input.GroupIDsText) == "" && currentAssignment.OrganizationID == targetOrganizationID {
			organizationGroupIDs = append([]string(nil), currentAssignment.GroupIDs...)
		}
		assignment, err := s.store.SetOrganizationAssignment(rc.Context, targetOrganizationID, targetUserID, role, organizationGroupIDs)
		if err != nil {
			return immediate(applicationError(request.ID, "USER_ORGANIZATION_MOVE_FAILED", err))
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user-organization", "userId": targetUserID, "organizationId": targetOrganizationID})
		organization, _, readErr := s.store.OrganizationByID(rc.Context, targetOrganizationID)
		if readErr != nil {
			return immediate(stateFailure(request.ID, readErr))
		}
		return immediate(protocol.OK(request.ID, map[string]any{"assignment": assignment, "organization": organization}))
	case "users.update":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct {
			ID          string   `json:"id"`
			DisplayName string   `json:"displayName"`
			Role        string   `json:"role"`
			Enabled     bool     `json:"enabled"`
			GroupIDs    []string `json:"groupIds"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		reg := s.currentRegistry()
		target, targetFound, identityErr := s.userByIDAny(rc.Context, input.ID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		if !targetFound {
			return immediate(notFound(request.ID, "USER_NOT_FOUND", "Benutzer wurde nicht gefunden."))
		}
		var orgCondition3 bool
		var orgReadErr3 error
		orgCondition3, orgReadErr3 = s.principalScopeAllowed(rc.Context, user, target.ID)
		if orgReadErr3 != nil {
			return immediate(stateFailure(request.ID, orgReadErr3))
		}
		orgCondition3 = !orgCondition3
		if orgCondition3 {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		if !technicalAdmin(user) {
			privileged1 := s.userPrivilegedIn(reg, authority.Groups, target)
			privileged2 := s.groupIDsPrivilegedIn(reg, authority.Groups, input.GroupIDs)
			if !targetFound || privileged1 || strings.EqualFold(strings.TrimSpace(input.Role), "admin") || privileged2 {
				return immediate(privilegeDenied(request.ID))
			}
		}
		unknown := validateGroupIDsIn(authority.Groups, input.GroupIDs)
		if len(unknown) > 0 {
			return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "UNKNOWN_GROUP", Message: "Mindestens eine Rechtegruppe existiert nicht.", Category: "validation", Retryable: false, Details: map[string]any{"groupIds": unknown}}))
		}
		updated, err := s.store.UpdateUser(rc.Context, input.ID, input.DisplayName, input.Role, input.Enabled, input.GroupIDs)
		if err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "USER_UPDATE_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err))
		}
		if !updated.Enabled {
			s.revokeUserSessions(updated.ID)
		}
		if user.ID == updated.ID {
			if updated.Enabled {
				c.updateUser(updated)
			} else {
				c.clearAuth()
			}
		}
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": updated.ID})
		return immediate(protocol.OK(request.ID, updated))
	case "users.password":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct{ ID, Password string }
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		target, found, identityErr := s.userByIDAny(rc.Context, input.ID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		if !found {
			return immediate(notFound(request.ID, "USER_NOT_FOUND", "Benutzer wurde nicht gefunden."))
		}
		var orgCondition4 bool
		var orgReadErr4 error
		orgCondition4, orgReadErr4 = s.principalScopeAllowed(rc.Context, user, target.ID)
		if orgReadErr4 != nil {
			return immediate(stateFailure(request.ID, orgReadErr4))
		}
		orgCondition4 = !orgCondition4
		if orgCondition4 {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		privileged1 := s.userPrivilegedIn(s.currentRegistry(), authority.Groups, target)
		if !technicalAdmin(user) && privileged1 {
			return immediate(privilegeDenied(request.ID))
		}
		if err := s.store.SetPassword(rc.Context, input.ID, input.Password); err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "PASSWORD_FAILED", Message: err.Error(), Category: "validation", Retryable: false}, err))
		}
		s.closeUserSessionSurfaces(input.ID)
		if user.ID == input.ID {
			c.clearAuth()
		}
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": input.ID})
		return immediate(protocol.OK(request.ID, map[string]any{"changed": true, "sessionsRevoked": true}))
	case "users.delete":
		authority, authzErr := s.actorAuthority(rc.Context, user)
		if authzErr != nil {
			return immediate(stateFailure(request.ID, authzErr))
		}
		if !authority.Found {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		user = authority.User
		decision := authz.DecideSnapshot(authority, "nelvi.users.manage")
		if !decision.Allowed {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		var input struct {
			ID string `json:"id"`
		}
		if err := decode(request.Params, &input); err != nil {
			return immediate(invalidParams(request.ID, err))
		}
		target, found, identityErr := s.userByIDAny(rc.Context, input.ID)
		if identityErr != nil {
			return immediate(stateFailure(request.ID, identityErr))
		}
		if !found {
			return immediate(notFound(request.ID, "USER_NOT_FOUND", "Benutzer wurde nicht gefunden."))
		}
		var orgCondition5 bool
		var orgReadErr5 error
		orgCondition5, orgReadErr5 = s.principalScopeAllowed(rc.Context, user, target.ID)
		if orgReadErr5 != nil {
			return immediate(stateFailure(request.ID, orgReadErr5))
		}
		orgCondition5 = !orgCondition5
		if orgCondition5 {
			return immediate(permissionDenied(request.ID, "nelvi.users.manage"))
		}
		privileged1 := s.userPrivilegedIn(s.currentRegistry(), authority.Groups, target)
		if !technicalAdmin(user) && privileged1 {
			return immediate(privilegeDenied(request.ID))
		}
		if err := s.store.DeleteUser(rc.Context, input.ID, user.ID); err != nil {
			return immediate(failureResponse(request.ID, protocol.Error{Code: "USER_DELETE_FAILED", Message: err.Error(), Category: "conflict", Retryable: false}, err))
		}
		s.revokeUserSessions(input.ID)
		s.wakeRuntimeScopes()
		s.broadcast("nelvi.identity.updated", map[string]any{"kind": "user", "id": input.ID})
		return immediate(protocol.OK(request.ID, map[string]any{"deleted": true, "sessionsRevoked": true}))
	case "terminal.session.open", "terminal.session.restore", "terminal.session.write", "terminal.session.resize", "terminal.session.close", "terminal.session.action.respond":
		result, _ := s.dispatchTerminalSession(rc, user)
		return result
	default:
		return immediate(protocol.FailWith(request.ID, protocol.Error{Code: "METHOD_NOT_FOUND", Message: "Unbekannte Nelvi-Methode", Category: "not_found", Retryable: false}))
	}
}

func immediate(response protocol.Response) dispatchResult { return dispatchResult{response: response} }

func (rc *requestContext) Progress(value protocol.ProgressValue) {
	if rc.Err() != nil || rc.client.closed.Load() {
		return
	}
	sequence := rc.progressSeq.Add(1)
	_ = rc.client.conn.WriteJSON(protocol.Progress{Protocol: protocol.Name, Type: "progress", RequestID: rc.request.ID, Sequence: sequence, Progress: value, Time: time.Now().UTC()})
}

func (s *Server) prepareRuntimeStream(c *client, user store.PublicUser, interval time.Duration, samples int) (protocol.StreamDescriptor, func()) {
	streamID := randomID("stream", 12)
	ctx, cancel := context.WithCancel(context.Background())
	c.streamsMu.Lock()
	c.streams[streamID] = cancel
	c.streamsMu.Unlock()

	descriptor := protocol.StreamDescriptor{
		StreamID:    streamID,
		Direction:   "server-to-client",
		ContentType: "application/nelvi+json",
		Metadata:    map[string]any{"topic": "runtime.status", "intervalMs": interval.Milliseconds(), "samples": samples},
	}
	start := func() {
		go func() {
			defer s.guardGoroutine("ws.stream.runtime", c)
			defer cancel()
			defer func() {
				c.streamsMu.Lock()
				delete(c.streams, streamID)
				c.streamsMu.Unlock()
			}()
			sequence := uint64(0)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			send := func() bool {
				sequence++
				status, err := s.runtimeStatusFor(ctx, user)
				if err != nil {
					s.observeDependency("persistence", err)
					return false
				}
				return c.conn.WriteJSON(protocol.StreamChunk{Protocol: protocol.Name, Type: "stream.chunk", StreamID: streamID, Sequence: sequence, Data: status, Time: time.Now().UTC()}) == nil
			}
			if !send() {
				return
			}
			if samples == 1 {
				_ = c.conn.WriteJSON(protocol.StreamEnd{Protocol: protocol.Name, Type: "stream.end", StreamID: streamID, Sequence: sequence, Summary: map[string]any{"reason": "completed", "samples": sequence}, Time: time.Now().UTC()})
				return
			}
			for {
				select {
				case <-ctx.Done():
					_ = c.conn.WriteJSON(protocol.StreamEnd{Protocol: protocol.Name, Type: "stream.end", StreamID: streamID, Sequence: sequence, Summary: map[string]any{"reason": "cancelled", "samples": sequence}, Time: time.Now().UTC()})
					return
				case <-ticker.C:
					if !send() {
						return
					}
					if samples > 0 && int(sequence) >= samples {
						_ = c.conn.WriteJSON(protocol.StreamEnd{Protocol: protocol.Name, Type: "stream.end", StreamID: streamID, Sequence: sequence, Summary: map[string]any{"reason": "completed", "samples": sequence}, Time: time.Now().UTC()})
						return
					}
				}
			}
		}()
	}
	return descriptor, start
}

// runHeartbeat sends a heartbeat every HeartbeatInterval and closes the
// connection with 4001 when the last heartbeat.ack is older than
// HeartbeatTimeout. The client reconnects and resumes with its event cursor.
func (s *Server) runHeartbeat(c *client, done <-chan struct{}) {
	ticker := time.NewTicker(s.cfg.HeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			last := time.Unix(0, c.lastHeartbeatAck.Load())
			if time.Since(last) > s.cfg.HeartbeatTimeout {
				_ = c.conn.CloseWith(4001, "heartbeat timeout")
				return
			}
			sequence := c.heartbeatSeq.Add(1)
			if err := c.conn.WriteJSON(protocol.Heartbeat{Protocol: protocol.Name, Type: "heartbeat", ID: "hb-" + strconv.FormatUint(sequence, 10), Sequence: sequence, Time: time.Now().UTC()}); err != nil {
				return
			}
		case <-done:
			return
		}
	}
}

func (s *Server) distributionDefaultWallpaper() string {
	if value := strings.TrimSpace(s.distributionManifest.Defaults.Wallpaper); value != "" {
		return value
	}
	return "silk"
}

func (s *Server) userSettings(ctx context.Context, userID string) (store.UserSettings, error) {
	settings, err := s.store.SettingsWithDefaults(ctx, userID, s.distributionManifest.Defaults.Theme, s.distributionManifest.Defaults.BackgroundColor)
	if err != nil {
		return store.UserSettings{}, err
	}
	if _, ok, err := s.store.Setting(ctx, store.SettingScopeUser, userID, "ui", "wallpaper"); err != nil {
		return store.UserSettings{}, err
	} else if !ok {
		settings.WallpaperID = s.distributionDefaultWallpaper()
	}
	return settings, nil
}

func (s *Server) userSettingsFor(ctx context.Context, user store.PublicUser) (store.UserSettings, error) {
	background := s.distributionManifest.Defaults.BackgroundColor
	overlay, err := s.organizationBranding(ctx, user.OrganizationID)
	if err != nil {
		return store.UserSettings{}, err
	}
	if overlay.BackgroundColor != "" {
		background = overlay.BackgroundColor
	}
	settings, err := s.store.SettingsWithDefaults(ctx, user.ID, s.distributionManifest.Defaults.Theme, background)
	if err != nil {
		return store.UserSettings{}, err
	}
	if _, ok, err := s.store.Setting(ctx, store.SettingScopeUser, user.ID, "ui", "wallpaper"); err != nil {
		return store.UserSettings{}, err
	} else if !ok {
		settings.WallpaperID = s.distributionDefaultWallpaper()
	}
	return settings, nil
}

func (s *Server) updateUserSettings(ctx context.Context, userID, theme, backgroundColor, wallpaperID string) (store.UserSettings, error) {
	settings, err := s.store.UpdateSettingsWithDefaults(ctx, userID, theme, backgroundColor, s.distributionManifest.Defaults.Theme, s.distributionManifest.Defaults.BackgroundColor)
	if err != nil {
		return store.UserSettings{}, err
	}
	if strings.TrimSpace(wallpaperID) != "" {
		if !validWallpaperID(wallpaperID) {
			return store.UserSettings{}, errors.New("Ungültiger Hintergrund")
		}
		if _, err := s.store.SetSetting(ctx, store.SettingScopeUser, userID, "ui", "wallpaper", wallpaperID); err != nil {
			return store.UserSettings{}, err
		}
		settings.WallpaperID = wallpaperID
	} else if _, ok, err := s.store.Setting(ctx, store.SettingScopeUser, userID, "ui", "wallpaper"); err != nil {
		return store.UserSettings{}, err
	} else if !ok {
		settings.WallpaperID = s.distributionDefaultWallpaper()
	}
	return settings, nil
}

func (s *Server) updateUserSettingsFor(ctx context.Context, user store.PublicUser, theme, backgroundColor, wallpaperID string) (store.UserSettings, error) {
	background := s.distributionManifest.Defaults.BackgroundColor
	overlay, err := s.organizationBranding(ctx, user.OrganizationID)
	if err != nil {
		return store.UserSettings{}, err
	}
	if overlay.BackgroundColor != "" {
		background = overlay.BackgroundColor
	}
	settings, err := s.store.UpdateSettingsWithDefaults(ctx, user.ID, theme, backgroundColor, s.distributionManifest.Defaults.Theme, background)
	if err != nil {
		return store.UserSettings{}, err
	}
	if strings.TrimSpace(wallpaperID) != "" {
		if !validWallpaperID(wallpaperID) {
			return store.UserSettings{}, errors.New("Ungültiger Hintergrund")
		}
		if _, err := s.store.SetSetting(ctx, store.SettingScopeUser, user.ID, "ui", "wallpaper", wallpaperID); err != nil {
			return store.UserSettings{}, err
		}
		settings.WallpaperID = wallpaperID
	} else if _, ok, err := s.store.Setting(ctx, store.SettingScopeUser, user.ID, "ui", "wallpaper"); err != nil {
		return store.UserSettings{}, err
	} else if !ok {
		settings.WallpaperID = s.distributionDefaultWallpaper()
	}
	return settings, nil
}

func (s *Server) bootstrap(ctx context.Context, user store.PublicUser, browserLocale, host string) (map[string]any, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return nil, err
	}
	if !authority.Found {
		return nil, errors.New("bootstrap identity is no longer authorized")
	}
	user = authority.User
	organization, err := s.workspaceHostSummary(ctx, host, user)
	if err != nil {
		return nil, err
	}
	permissions := authz.EffectiveSnapshot(authority)
	snapshot := s.registrySnapshotForAuthority(authority)
	settings, err := s.userSettingsFor(ctx, user)
	if err != nil {
		return nil, err
	}
	resolvedLocale, localeSource, err := s.resolveLocaleWithSource(ctx, user, browserLocale)
	if err != nil {
		return nil, err
	}
	settings.ResolvedLocale = resolvedLocale
	branding, err := s.effectiveBranding(ctx, user)
	if err != nil {
		return nil, err
	}
	runtimeStatus, err := s.runtimeStatusFor(ctx, user)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"version":      version,
		"protocol":     map[string]any{"name": protocol.Name, "version": protocol.SchemaVersion},
		"coreModel":    map[string]any{"version": snapshot.CoreModel, "registryGeneration": snapshot.Generation},
		"user":         user,
		"organization": organization,
		"permissions":  permissions,
		"settings":     settings,
		"locale":       localeContext(settings.Locale, settings.ResolvedLocale, localeSource),
		"branding":     branding,
		"runtime":      runtimeStatus,
		"registry":     map[string]any{"bundles": len(snapshot.Bundles), "addons": len(snapshot.Addons), "entities": len(snapshot.Entities), "commands": len(snapshot.Commands), "events": len(snapshot.Events), "permissions": len(snapshot.Permissions), "capabilities": len(snapshot.Capabilities), "schemas": len(snapshot.Schemas)},
	}, nil
}

func (s *Server) systemInfo(ctx context.Context) (map[string]any, error) {
	runtimeStatus, err := s.runtimeStatus(ctx)
	if err != nil {
		return nil, err
	}
	edition, err := s.store.Edition(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := s.currentRegistry().Snapshot()
	// Apps hide Native Runtime surfaces while the host plan has it off.
	return map[string]any{
		"edition":          edition,
		"version":          version,
		"nativeRuntime":    disabledNativeProviderID() == "",
		"installedVersion": buildinfo.InstalledVersion(),
		"releaseType":      buildinfo.ReleaseType,
		"buildMode":        buildinfo.BuildMode,
		"implementation":   buildinfo.Implementation,
		"build":            build,
		"architecture":     "Nelvi Core / Angular Shell + NAR Component Store + Worker + File Service + Addon Runtime + Network Gateway + Runtime Provider Control Plane",
		"backend":          "Go " + runtime.Version(),
		"transport":        "Nelvi Core API",
		"protocol":         map[string]any{"name": protocol.Name, "version": protocol.SchemaVersion},
		"coreModel":        map[string]any{"version": snapshot.CoreModel, "registryGeneration": snapshot.Generation},
		"dataStore":        "Nelvi JSON transactional base store",
		"runtime":          runtimeStatus,
		"nar":              s.narRuntimeStatus(),
		"registry":         map[string]any{"bundles": len(snapshot.Bundles), "addons": len(snapshot.Addons), "entities": len(snapshot.Entities), "commands": len(snapshot.Commands), "events": len(snapshot.Events), "permissions": len(snapshot.Permissions), "capabilities": len(snapshot.Capabilities), "providers": len(snapshot.Providers), "schemas": len(snapshot.Schemas)},
		"branding":         s.distributionBranding(),
	}, nil
}

func (s *Server) narRuntimeStatus() map[string]any {
	items, err := s.narStore.List()
	if err != nil {
		return map[string]any{"status": "error", "error": err.Error()}
	}
	bundles, enabled, broken := len(items), 0, 0
	apps, services, addons := 0, 0, 0
	for _, item := range items {
		if item.Enabled && item.Status != "broken" {
			enabled++
		}
		if item.Status == "broken" {
			broken++
		}
		for _, component := range item.Components {
			switch component.Kind {
			case "app":
				apps++
			case "service":
				services++
			case "addon":
				addons++
			}
		}
	}
	return map[string]any{"status": "ok", "bundles": bundles, "enabledBundles": enabled, "brokenBundles": broken, "apps": apps, "services": services, "addons": addons, "store": s.narStore.Root()}
}

func (s *Server) runtimeStatus(ctx context.Context) (map[string]any, error) {
	s.clientsMu.RLock()
	connections := len(s.clients)
	s.clientsMu.RUnlock()
	snapshot := s.currentRegistry().Snapshot()
	outboxPending, idempotencyRecords, err := s.store.ReliabilityCounts(ctx)
	if err != nil {
		return nil, err
	}
	commandAuditRecords, err := s.store.CommandAuditCount(ctx)
	if err != nil {
		return nil, err
	}
	addonAuditRecords, err := s.store.AddonAuditCount(ctx)
	if err != nil {
		return nil, err
	}
	addonStatus := s.addons.Status()
	workerStatus := s.workers.Status()
	workerCounts, err := s.jobs.Counts(ctx)
	if err != nil {
		return nil, err
	}
	serviceStatus := s.services.Status()
	narAddonStatus := s.narAddons.Status()
	fileCount, folderCount, fileBytes, storageReadErr1 := s.store.FileCounts(ctx)
	if storageReadErr1 != nil {
		return nil, storageReadErr1
	}

	activeNodes := 1
	if nodes, err := s.cluster.List(context.Background(), time.Now().UTC().Add(-s.cfg.ClusterNodeTimeout)); err == nil {
		activeNodes = len(nodes)
	}
	runtimeProviders, runtimeSessions := 0, 0
	if s.runtime != nil {
		if providers, err := s.runtime.ListProviders(context.Background(), time.Now().UTC().Add(-s.cfg.RuntimeProviderTimeout)); err == nil {
			runtimeProviders = len(providers)
		}
		if sessions, err := s.runtime.ListSessions(context.Background(), "", ""); err == nil {
			runtimeSessions = len(sessions)
		}
	}
	return map[string]any{
		"version":             version,
		"nodeId":              s.node.ID,
		"nodeKind":            s.node.Kind,
		"clusterBackend":      s.cluster.Backend(),
		"activeNodes":         activeNodes,
		"runtimeProviders":    runtimeProviders,
		"runtimeSessions":     runtimeSessions,
		"fileTransferBackend": s.fileTransfers.Backend(),
		"protocol":            protocol.Name,
		"goVersion":           runtime.Version(),
		"startedAt":           s.startedAt.Format(time.RFC3339),
		"uptimeSeconds":       int64(time.Since(s.startedAt).Seconds()),
		"connections":         connections,
		"goroutines":          runtime.NumGoroutine(),
		"workers":             workerStatus.Concurrency,
		"workerRuntime":       workerStatus,
		"workerPHP":           s.workerPHP.Status(),
		"workerCounts":        workerCounts,
		"serviceRuntime":      serviceStatus,
		"servicePHP":          s.servicePHP.Status(),
		"services":            len(serviceStatus.Definitions),
		"serviceInstances":    len(serviceStatus.Instances),
		"addons":              len(snapshot.Addons),
		"addonRuntime":        addonStatus,
		"narAddonRuntime":     narAddonStatus,
		"narAddonPHP":         s.narAddonPHP.Status(),
		"addonAuditRecords":   addonAuditRecords,
		"queuedJobs":          workerCounts[store.JobQueued] + workerCounts[store.JobRetry],
		"scheduledTasks":      s.narScheduledTaskCount(ctx),
		"bundles":             len(snapshot.Bundles),
		"nar":                 s.narRuntimeStatus(),
		"entities":            len(snapshot.Entities),
		"commands":            len(snapshot.Commands),
		"registryGeneration":  snapshot.Generation,
		"outboxPending":       outboxPending,
		"idempotencyRecords":  idempotencyRecords,
		"commandAuditRecords": commandAuditRecords,
		"files":               fileCount,
		"fileFolders":         folderCount,
		"fileBytes":           fileBytes,
		"blobBackend":         s.fileBlobs.Backend(),
		"eventBusBackend":     s.eventBus.Backend(),
		"jobQueueBackend":     s.jobs.Backend(),
		"lockBackend":         lockBackendName(s.locks),
		"safeMode":            s.cfg.SafeMode,
		"recoveryMode":        s.cfg.RecoveryMode,
		"backupDir":           s.cfg.BackupDir,
		"websocketOnly":       false,
		"controlPlane":        "nelvi/1",
		"fileDataPlane":       "http",
	}, nil
}

func (s *Server) runtimeStatusFor(ctx context.Context, user store.PublicUser) (map[string]any, error) {
	authority, err := s.actorAuthority(ctx, user)
	if err != nil {
		return nil, err
	}
	if !authority.Found {
		return nil, errors.New("runtime status authority revoked")
	}
	user = authority.User
	status, err := s.runtimeStatus(ctx)
	if err != nil {
		return nil, err
	}
	if user.OrganizationID == "" {
		return status, nil
	}
	workerCounts, err := s.jobs.CountsForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	files, folders, fileBytes, storageReadErr1 := s.store.FileCountsForOrganization(ctx, user.OrganizationID)
	if storageReadErr1 != nil {
		return nil, storageReadErr1
	}

	snapshot := s.registrySnapshotForAuthority(authority)
	status["organizationId"] = user.OrganizationID
	status["workerCounts"] = workerCounts
	status["queuedJobs"] = workerCounts[store.JobQueued] + workerCounts[store.JobRetry]
	status["files"] = files
	status["fileFolders"] = folders
	status["fileBytes"] = fileBytes
	commandAuditRecords, err := s.store.CommandAuditCountForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	status["commandAuditRecords"] = commandAuditRecords
	addonAuditRecords, err := s.store.AddonAuditCountForOrganization(ctx, user.OrganizationID)
	if err != nil {
		return nil, err
	}
	status["addonAuditRecords"] = addonAuditRecords
	status["bundles"] = len(snapshot.Bundles)
	status["entities"] = len(snapshot.Entities)
	status["commands"] = len(snapshot.Commands)
	status["addons"] = len(snapshot.Addons)
	serviceStatus, err := s.serviceStatusForUser(ctx, user)
	if err != nil {
		return nil, err
	}
	status["serviceRuntime"] = serviceStatus
	status["serviceInstances"] = len(serviceStatus.Instances)
	for _, key := range []string{"connections", "goroutines", "activeNodes", "nodeId", "nodeKind", "clusterBackend", "fileTransferBackend", "outboxPending", "idempotencyRecords"} {
		delete(status, key)
	}
	return status, nil
}

func (s *Server) heartbeatNode() {
	node := s.node
	node.LastSeenAt = time.Now().UTC()
	node.Metadata = s.nodeHeartbeatMetadata()
	if err := s.cluster.Heartbeat(context.Background(), node); err != nil {
		s.observeDependency("cluster", err)
		s.logger.Error("cluster.heartbeat_failed", map[string]any{"error": err.Error(), "nodeId": s.node.ID})
		return
	}
	s.observeDependency("cluster", nil)
	s.node.LastSeenAt = node.LastSeenAt
	s.broadcast("nelvi.cluster.node.updated", node)
	if s.cfg.ClusterNodeTimeout > 0 {
		// The file data plane intentionally has no distributed lock service. Cluster
		// cleanup is safe without it; the control plane keeps the serialized path.
		if s.locks != nil {
			guard, lockErr := s.locks.Acquire(context.Background(), "cluster.node.cleanup")
			if lockErr != nil {
				s.observeDependency("locks", lockErr)
				return
			}
			unlock := guard.Release
			_, err := s.cluster.Cleanup(guard.Context(), time.Now().UTC().Add(-s.cfg.ClusterNodeTimeout))
			s.observeDependency("cluster", err)
			unlock()
		} else {
			_, err := s.cluster.Cleanup(context.Background(), time.Now().UTC().Add(-s.cfg.ClusterNodeTimeout))
			s.observeDependency("cluster", err)
		}
	}
}

func (s *Server) nodeHeartbeatMetadata() map[string]any {
	metadata := map[string]any{}
	if s.eventBus != nil {
		metadata["eventBus"] = s.eventBus.Backend()
	}
	if s.fileBlobs != nil {
		metadata["blob"] = s.fileBlobs.Backend()
	}
	if s.fileTransfers != nil {
		metadata["fileTransfers"] = s.fileTransfers.Backend()
	}
	if isFileServiceRole(s.cfg) {
		metadata["dataPlane"] = "files"
		return metadata
	}
	metadata["connections"] = s.connectionCount()
	if s.jobs != nil {
		metadata["jobQueue"] = s.jobs.Backend()
	}
	if s.locks != nil {
		metadata["locks"] = lockBackendName(s.locks)
	}
	return metadata
}

func (s *Server) connectionCount() int {
	s.clientsMu.RLock()
	defer s.clientsMu.RUnlock()
	return len(s.clients)
}

func (s *Server) clusterNodes() []cluster.Node {
	nodes, err := s.cluster.List(context.Background(), time.Now().UTC().Add(-s.cfg.ClusterNodeTimeout))
	if err != nil {
		return nil
	}
	return nodes
}

func (s *Server) handleClusterEvent(event protocol.Event) error {
	packagesChanged := strings.HasPrefix(event.Topic, "nelvi.nar.artifact.")
	if !packagesChanged && event.Topic != "nelvi.registry.reloaded" {
		return nil
	}
	data, _ := event.Data.(map[string]any)
	origin, _ := data["originNode"].(string)
	if origin == "" || origin == s.node.ID {
		return nil
	}
	if s.services != nil {
		s.services.Wake()
	}
	if packagesChanged {
		return nil
	}
	guard, err := s.locks.Acquire(context.Background(), "bundle.registry")
	if err != nil {
		s.logger.Error("cluster.registry_lock_failed", map[string]any{"originNode": origin, "error": err.Error()})
		return fmt.Errorf("cluster registry lock unavailable: %v", err)
	}
	defer guard.Release()
	if _, err := s.reloadRegistry(guard.Context()); err != nil {
		s.logger.Error("cluster.registry_reload_failed", map[string]any{"originNode": origin, "error": err.Error()})
		return fmt.Errorf("cluster registry reload failed: %v", err)
	}
	return nil
}

func lockBackendName(service lockservice.Service) string {
	if named, ok := service.(interface{ Backend() string }); ok {
		if value := strings.TrimSpace(named.Backend()); value != "" {
			return value
		}
	}
	if named, ok := service.(interface{ Name() string }); ok {
		if value := strings.TrimSpace(named.Name()); value != "" {
			return value
		}
	}
	return "local"
}

func (s *Server) handleDistributionBranding(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Nelvi-Workspace-Access", s.workspaceAccessKind(r.Context()))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"distribution": map[string]any{
			"id":      s.distributionManifest.ID,
			"name":    s.distributionManifest.Name,
			"version": s.distributionManifest.Version,
		},
		"branding":     s.distributionManifest.Branding,
		"defaults":     s.distributionManifest.Defaults,
		"assetBaseUrl": distributionAssetPrefix,
	})
}

func (s *Server) distributionBrandingAssetHandler() http.Handler {
	allowed := map[string]struct{}{}
	for _, rel := range s.distributionManifest.BrandingAssetPaths() {
		allowed[rel] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rel := strings.TrimPrefix(pathpkg.Clean("/"+strings.TrimPrefix(r.URL.Path, distributionAssetPrefix)), "/")
		if _, ok := allowed[rel]; !ok {
			http.NotFound(w, r)
			return
		}
		assetPath, normalized, err := distribution.BrandingAssetPath(s.cfg.DistributionDir, rel, brandingAssetKind(s.distributionManifest, rel))
		if err != nil || normalized != rel {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.ServeFile(w, r, assetPath)
	})
}

func brandingAssetKind(manifest distribution.Manifest, rel string) string {
	if rel == manifest.Branding.Logo {
		return "logo"
	}
	if rel == manifest.Branding.Icon {
		return "icon"
	}
	return ""
}

func (s *Server) broadcast(topic string, data any) {
	if _, err := s.publishEvent("", topic, "", data); err != nil {
		s.logger.Error("event.publish_failed", map[string]any{"topic": topic, "error": err.Error()})
	}
}

func (s *Server) publishEvent(eventID, topic, organizationID string, data any) (protocol.Event, error) {
	return s.publishEventContext(context.Background(), eventID, topic, organizationID, data)
}

func (s *Server) publishEventContext(parent context.Context, eventID, topic, organizationID string, data any) (protocol.Event, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	event, err := s.eventBus.PublishScoped(ctx, eventID, topic, organizationID, data)
	s.observeDependency("eventBus", err)
	if err == nil {
		backend := s.eventBus.Backend()
		s.metrics.AddCounter("nelvi_events_published_total", "Events published to the configured EventBus", map[string]string{"backend": backend}, 1)
		s.metrics.AddCounter("nelvi_events_published_by_topic_total", "Events published to the configured EventBus by topic", map[string]string{"backend": backend, "topic": eventMetricTopic(topic)}, 1)
	}
	return event, err
}

func eventMetricTopic(topic string) string {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return "unknown"
	}
	// Topics are semantic names, not entity IDs. Bound the label size so a bad
	// addon cannot create oversized metric payloads. Truncate by rune to keep
	// UTF-8 labels valid.
	runes := []rune(topic)
	if len(runes) > 96 {
		return string(runes[:96])
	}
	return topic
}

// deliverEvent passes one EventBus event to the local consumers and then to
// every connected client that may see it. Clients are written one after the
// other to keep the event order per connection. A client whose socket does
// not accept the frame within the write deadline is closed by ws.Conn, so a
// stalled client delays delivery at most once.
func (s *Server) deliverEvent(event protocol.Event) error {
	s.metrics.AddCounter("nelvi_events_consumed_total", "Events consumed from the configured EventBus", map[string]string{"backend": s.eventBus.Backend()}, 1)
	if err := s.handleClusterEvent(event); err != nil {
		return err
	}
	if s.narAddons != nil {
		if err := s.narAddons.HandleEvent(event); err != nil {
			return err
		}
	}
	if s.services != nil {
		s.services.HandleEvent(event)
	}
	s.clientsMu.RLock()
	clients := make([]*client, 0, len(s.clients))
	for c := range s.clients {
		allowed, err := s.eventAllowed(c, event)
		if err != nil {
			s.clientsMu.RUnlock()
			return err
		}
		if allowed {
			clients = append(clients, c)
		}
	}
	s.clientsMu.RUnlock()
	if len(clients) > 0 {
		s.metrics.AddCounter("nelvi_event_client_deliveries_total", "Event deliveries to connected WebSocket clients", nil, float64(len(clients)))
	}
	for _, c := range clients {
		payload := event
		payload.Context = s.messageContext(c, nil)
		_ = c.conn.WriteJSON(payload)
	}
	return nil
}

func (s *Server) consumeEvents(ctx context.Context) {
	_, latest, err := s.eventBus.Bounds(ctx)
	s.observeDependency("eventBus", err)
	if err != nil {
		s.logger.Error("event.consumer_bounds_failed", map[string]any{"error": err.Error()})
		latest = 0
	}
	// Keep the initial cursor on retry: the consumer group records successful
	// deliveries. Re-reading the latest cursor would skip failed local events.
	s.consumeEventsWithRetry(ctx, eventbus.ConsumerOptions{
		Group: s.eventConsumerGroup, AfterCursor: latest, BatchSize: 128, PollInterval: s.cfg.EventPollInterval,
	}, s.deliverEvent)
}

func (s *Server) consumeEventsWithRetry(ctx context.Context, opts eventbus.ConsumerOptions, handler eventbus.Handler) {
	retry := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.eventBus.Consume(ctx, opts, handler)
		if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			s.observeDependency("eventBus", err)
		}
		if err == nil || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return
		}
		s.logger.Error("event.consumer_interrupted", map[string]any{"error": err.Error(), "retryMs": retry.Milliseconds(), "group": opts.Group})
		timer := time.NewTimer(retry)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
		if retry < 10*time.Second {
			retry *= 2
			if retry > 10*time.Second {
				retry = 10 * time.Second
			}
		}
	}
}

func (s *Server) replaySince(cursor uint64, c *client, authenticated bool) (protocol.ReplayInfo, []protocol.Event) {
	info := protocol.ReplayInfo{RequestedCursor: cursor}
	if !authenticated || cursor == 0 {
		return info, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	earliest, latest, err := s.eventBus.Bounds(ctx)
	if err != nil {
		return info, nil
	}
	info.EarliestCursor = earliest
	info.LatestCursor = latest
	// Events between the client's cursor and the oldest retained event are
	// gone. A cursor beyond the latest event comes from an earlier event store
	// (for example after a reset); the client cannot tell what it missed.
	// Both cases are a gap: the client reloads its state and adopts
	// LatestCursor.
	if (earliest > 0 && cursor+1 < earliest) || cursor > latest {
		info.Gap = true
	}
	events, err := s.eventBus.Replay(ctx, cursor, s.cfg.EventReplayCapacity)
	if err != nil {
		return info, nil
	}
	result := make([]protocol.Event, 0, len(events))
	for _, item := range events {
		allowed, err := s.eventAllowed(c, item)
		if err != nil {
			info.Gap = true
			return info, nil
		}
		if allowed {
			result = append(result, item)
		}
	}
	info.Count = len(result)
	return info, result
}

// finishLogin is the shared session initialization contract after credential
// validation for initial setup, password, OIDC and API-token authentication.
func (s *Server) finishLogin(rc *requestContext, user store.PublicUser, apiToken *store.PublicAPIToken) dispatchResult {
	c, id := rc.client, rc.request.ID
	if c.adminWorkspace && !adminWorkspaceUserAllowed(user) {
		return immediate(permissionDenied(id, "nelvi-administrators"))
	}
	target, readErr := s.workspaceHostLoginOrganization(rc.Context, c.workspaceHost, user.ID)
	if readErr != nil {
		return immediate(stateFailure(id, readErr))
	}
	if target == "" {
		return immediate(protocol.FailWith(id, protocol.Error{Code: "DOMAIN_ACCESS_DENIED", Message: "Diese Domain ist für deine Organisation nicht freigegeben.", Category: "permission"}))
	}
	token, item, err := s.createSession(rc.Context, user.ID, c.clientInfo)
	if err != nil {
		if response, ok := persistenceResponse(id, err); ok {
			return immediate(response)
		}
		return immediate(applicationError(id, "SESSION_CREATE_FAILED", err))
	}
	if item.OrganizationID != target {
		originalID := item.ID
		item, err = s.store.SetSessionOrganization(rc.Context, item.ID, user.ID, target)
		if err != nil {
			if _, cleanupErr := s.discardUnpublishedSession(originalID); cleanupErr != nil {
				s.observeDependency("persistence", cleanupErr)
			}
			return immediate(applicationError(id, "DOMAIN_SESSION_FAILED", err))
		}
	}
	contextual, ok, readErr := s.store.ContextualUser(rc.Context, user.ID, item.OrganizationID)
	if readErr != nil {
		if _, cleanupErr := s.discardUnpublishedSession(item.ID); cleanupErr != nil {
			s.observeDependency("persistence", cleanupErr)
		}
		return immediate(stateFailure(id, readErr))
	}
	if !ok || (c.adminWorkspace && !adminWorkspaceUserAllowed(contextual)) {
		if _, cleanupErr := s.discardUnpublishedSession(item.ID); cleanupErr != nil {
			s.observeDependency("persistence", cleanupErr)
		}
		return immediate(applicationError(id, "DOMAIN_SESSION_FAILED", errors.New("session organization authority unavailable")))
	}
	user = contextual
	organization, readErr := s.workspaceHostSummary(rc.Context, c.workspaceHost, user)
	if readErr != nil {
		if _, cleanupErr := s.discardUnpublishedSession(item.ID); cleanupErr != nil {
			s.observeDependency("persistence", cleanupErr)
		}
		return immediate(stateFailure(id, readErr))
	}
	payload := map[string]any{"user": user, "session": item, "organization": organization}
	if apiToken != nil {
		_ = s.store.TouchAPIToken(rc.Context, apiToken.ID)
		payload["apiToken"] = *apiToken
	}
	c.setAuth(user, token, item)
	if err := s.addSessionCredential(c, token, payload); err != nil {
		if _, cleanupErr := s.discardUnpublishedSession(item.ID); cleanupErr != nil {
			s.observeDependency("persistence", cleanupErr)
		}
		c.clearAuth()
		return immediate(applicationError(id, "SESSION_BIND_FAILED", err))
	}
	return immediate(protocol.OK(id, payload))
}

func (s *Server) createSession(ctx context.Context, userID string, clientInfo protocol.ClientInfo) (string, session, error) {
	ttl := s.cfg.SessionTTL
	if clientInfo.Kind == "desktop" {
		ttl = s.cfg.DesktopSessionTTL
	}
	_, ok, err := s.store.ContextualUser(ctx, userID, "")
	if err != nil {
		return "", session{}, err
	}
	if !ok {
		return "", session{}, errors.New("session principal unavailable")
	}
	return s.store.CreateSessionForClient(ctx, userID, store.SessionClient{
		Name: clientInfo.Name, Version: clientInfo.Version, Kind: clientInfo.Kind,
		Platform: clientInfo.Platform, InstallationID: clientInfo.InstallationID,
	}, ttl)
}

func (s *Server) resumeSession(ctx context.Context, token string) (store.PublicUser, session, bool, error) {
	user, item, ok, err := s.store.ResolveSession(ctx, strings.TrimSpace(token))
	if err != nil {
		return store.PublicUser{}, session{}, false, err
	}
	if ok && isAdminWorkspace(ctx) && !adminWorkspaceUserAllowed(user) {
		return store.PublicUser{}, session{}, false, nil
	}
	return user, item, ok, nil
}

func (s *Server) cleanupSessions() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.store.CleanupAuthArtifacts(ctx); err != nil {
		s.logger.Error("auth.cleanup_failed", map[string]any{"error": err.Error()})
		s.observeDependency("persistence", err)
	}
}

func (s *Server) sessionContext(c *client, resumed bool) protocol.SessionContext {
	user, _, item, authenticated := c.authSnapshot()
	if !authenticated {
		return protocol.SessionContext{Authenticated: false}
	}
	identity := identity(user)
	return protocol.SessionContext{ID: item.ID, OrganizationID: item.OrganizationID, Authenticated: true, Resumed: resumed, ExpiresAt: item.ExpiresAt, User: &identity}
}

func (s *Server) messageContext(c *client, clientContext *protocol.ClientContext) *protocol.MessageContext {
	user, _, item, authenticated := c.authSnapshot()
	auth := protocol.AuthContext{Authenticated: authenticated}
	if authenticated {
		value := identity(user)
		auth.User = &value
		auth.SessionID = item.ID
		auth.OrganizationID = item.OrganizationID
		auth.ExpiresAt = item.ExpiresAt
	}
	return &protocol.MessageContext{ConnectionID: c.connectionID, Auth: auth, Client: clientContext}
}

func identity(user store.PublicUser) protocol.Identity {
	return protocol.Identity{ID: user.ID, Kind: user.Kind, Username: user.Username, DisplayName: user.DisplayName, Role: user.Role}
}

func (c *client) setAuth(user store.PublicUser, token string, item session) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.user == nil || c.user.ID != user.ID || c.user.OrganizationID != user.OrganizationID || c.sessionToken != token || c.session.ID != item.ID || c.session.OrganizationID != item.OrganizationID {
		c.composeGrants = nil // Identity, session or tenant changes revoke grants.
	}
	copy := user
	c.user = &copy
	c.sessionToken = token
	c.session = item
}

func (c *client) clearAuth() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.user = nil
	c.sessionToken = ""
	c.session = session{}
	c.composeGrants = nil
}

func (c *client) updateUser(user store.PublicUser) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	copy := user
	c.user = &copy
}

func (c *client) authSnapshot() (store.PublicUser, string, session, bool) {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.user == nil {
		return store.PublicUser{}, "", session{}, false
	}
	return *c.user, c.sessionToken, c.session, true
}

func (c *client) cancelAll() {
	c.requestsMu.Lock()
	for _, cancel := range c.requests {
		cancel()
	}
	c.requests = map[string]context.CancelFunc{}
	c.requestsMu.Unlock()
	c.streamsMu.Lock()
	for _, cancel := range c.streams {
		cancel()
	}
	c.streams = map[string]context.CancelFunc{}
	c.streamsMu.Unlock()
}

func cancelledResponse(id string, err error) protocol.Response {
	message := "Nelvi-Anfrage wurde abgebrochen"
	code := "CANCELLED"
	category := "cancelled"
	if errors.Is(err, context.DeadlineExceeded) {
		message = "Nelvi-Anfrage hat das serverseitige Zeitlimit überschritten"
		code = "DEADLINE_EXCEEDED"
		category = "timeout"
	}
	return protocol.FailWith(id, protocol.Error{Code: code, Message: message, Category: category, Retryable: true})
}

func invalidParams(id string, err error) protocol.Response {
	return failureResponse(id, protocol.Error{Code: "INVALID_PARAMS", Message: err.Error(), Category: "validation", Retryable: false}, err)
}

func forbidden(id string) protocol.Response {
	return protocol.FailWith(id, protocol.Error{Code: "PERMISSION_DENIED", Message: "Administratorrechte erforderlich", Category: "permission", Retryable: false})
}

func (s *Server) staticHandler() http.Handler {
	root := s.cfg.StaticDir
	files := http.FileServer(http.Dir(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		cleanPath := strings.TrimPrefix(pathpkg.Clean("/"+r.URL.Path), "/")
		if cleanPath == "." || cleanPath == "" {
			cleanPath = "index.html"
		}
		candidate := filepath.Join(root, cleanPath)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			if strings.HasSuffix(cleanPath, ".html") || cleanPath == "ngsw.json" || cleanPath == "ngsw-worker.js" || cleanPath == "safety-worker.js" {
				w.Header().Set("Cache-Control", "no-store")
			}
			files.ServeHTTP(w, r)
			return
		}
		// SPA routing only applies to extensionless navigation paths. Missing JS/CSS/
		// font/image assets must be real 404s; returning index.html here hides broken
		// frontend builds and, together with nosniff, results in an unstyled shell.
		if pathpkg.Ext(cleanPath) != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, filepath.Join(root, "index.html"))
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), serial=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		w.Header().Set("X-Permitted-Cross-Domain-Policies", "none")
		w.Header().Set("X-DNS-Prefetch-Control", "off")
		if r.TLS != nil {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		if strings.HasPrefix(r.URL.Path, systemSurfaceGatewayPrefix) {
			// Surface response headers are intentionally different from the
			// Workspace shell. This route is restricted by an exact host and
			// by revocable Core authorization before any service access.
			w.Header().Del("X-Frame-Options")
			frameAncestor := "'none'"
			socketTarget := "'none'"
			if origin, ok := configuredSystemUIOrigins(s.cfg); ok {
				frameAncestor = origin.Workspace
				socketTarget = "wss://" + origin.SurfaceHost
			}
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; script-src-attr 'none'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'self' "+socketTarget+"; media-src 'self'; object-src 'none'; worker-src 'self'; frame-src 'none'; frame-ancestors "+frameAncestor+"; base-uri 'none'; form-action 'self'")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; script-src 'self'; script-src-attr 'none'; worker-src 'self'; connect-src 'self' ws: wss:; img-src 'self' data:; media-src 'self'; object-src 'none'; child-src 'none'; frame-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		}
		next.ServeHTTP(w, r)
	})
}

func decode(raw json.RawMessage, target any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return decodeStrict(raw, target)
}

func decodeStrict(raw []byte, target any) error {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("Ungültige Parameter: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("Ungültige Parameter: zusätzliche JSON-Daten")
		}
		return fmt.Errorf("Ungültige Parameter: zusätzliche JSON-Daten: %w", err)
	}
	return nil
}

func randomID(prefix string, bytes int) string { return prefix + "-" + randomHex(bytes) }
func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

func LogStartup(cfg config.Config) {
	observability.NewLogger(os.Stderr, cfg.LogFormat, cfg.NodeID).Info("server.starting", map[string]any{"version": version, "build": build, "addr": cfg.Addr, "protocol": protocol.Name, "safeMode": cfg.SafeMode, "recoveryMode": cfg.RecoveryMode})
}
