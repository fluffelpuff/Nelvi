package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	OAuthProvidersFile             string
	WorkspacePublicOrigin          string
	WorkspaceAdminAddr             string
	SystemUIOrigin                 string
	WorkspaceSetupToken            string
	PrimaryOrganizationName        string
	Edition                        string
	NodeID                         string
	NodeKind                       string
	NodeAdvertiseAddr              string
	ClusterBackend                 string
	ClusterHeartbeatInterval       time.Duration
	ClusterNodeTimeout             time.Duration
	RuntimeProviderTimeout         time.Duration
	NativeQuotaPolicy              string
	NativeInstalledProviderEnabled bool // explicit DEV registration gate
	NativeFixtureStreamEnabled     bool // explicit development-only browser gateway
	RuntimeRequestTimeout          time.Duration
	RuntimeReconcileInterval       time.Duration
	FileTransferBackend            string
	PersistenceBackend             string
	PostgresDSN                    string
	PostgresPoolSize               int
	BackupDir                      string
	SafeMode                       bool
	RecoveryMode                   bool
	Addr                           string
	StaticDir                      string
	DataDir                        string
	BundleDir                      string
	NARStoreDir                    string
	NARInboxDir                    string
	RepositorySyncInterval         time.Duration
	DistributionDir                string
	ManagedArtifacts               []string
	ComposeDeploymentEnabled       bool
	BlobBackend                    string
	S3Endpoint                     string
	S3Region                       string
	S3Bucket                       string
	S3Prefix                       string
	S3AccessKey                    string
	S3AccessKeyFile                string
	S3SecretKey                    string
	S3SecretKeyFile                string
	S3SessionToken                 string
	S3SessionTokenFile             string
	S3PathStyle                    bool
	S3InsecureSkipVerify           bool
	S3TempDir                      string
	S3MultipartThreshold           int64
	S3MultipartPartSize            int64
	BlobGCInterval                 time.Duration
	BlobGCGrace                    time.Duration
	BlobGCMaxPerRun                int
	BootstrapUser                  string
	BootstrapPassword              string
	HeartbeatInterval              time.Duration
	HeartbeatTimeout               time.Duration
	WorkspaceLeaseTTL              time.Duration
	WorkspaceLeaseRenewBefore      time.Duration
	WorkspaceRecoveryRetention     time.Duration
	EventReplayCapacity            int
	EventBusBackend                string
	EventPollInterval              time.Duration
	EventRetention                 time.Duration
	EventCleanupMaxPerRun          int
	JobQueueBackend                string
	LockBackend                    string
	RedisURL                       string
	RedisPrefix                    string
	RedisPoolSize                  int
	RedisTimeout                   time.Duration
	RedisConsumerClaimIdle         time.Duration
	RedisLockTTL                   time.Duration
	RedisLockRetryInterval         time.Duration
	RedisJobMaxPending             int64
	MaxRequestTimeout              time.Duration
	RuntimeEventInterval           time.Duration
	SessionTTL                     time.Duration
	DesktopSessionTTL              time.Duration
	APITokenMaxTTL                 time.Duration
	IdempotencyTTL                 time.Duration
	CommandAuditRetention          int
	SecretsMasterKey               string
	SecretsMasterKeyFile           string
	SecretsMaxValueBytes           int
	SecretsAuditRetention          int
	NetworkTimeout                 time.Duration
	NetworkDialTimeout             time.Duration
	NetworkMaxRequestBytes         int
	NetworkMaxResponseBytes        int
	NetworkMaxRedirects            int
	NetworkRateLimitPerMinute      int
	NetworkAuditRetention          int
	NetworkAllowedHosts            []string
	NetworkAllowPrivateHosts       []string
	NetworkAllowHTTP               bool
	AddonPHPBinary                 string
	AddonTempDir                   string
	AddonDefaultTimeout            time.Duration
	AddonDefaultMemoryMB           int
	AddonMaxConcurrent             int
	AddonAuditRetention            int
	ServiceReconcileInterval       time.Duration
	ServiceTimerResolution         time.Duration
	ServicePHPBinary               string
	ServiceTempDir                 string
	ServiceDefaultMemoryMB         int
	ServiceMaxConcurrent           int
	ServiceControllerURL           string
	ServiceControllerToken         string
	WorkerPHPBinary                string
	WorkerTempDir                  string
	WorkerDefaultMemoryMB          int
	WorkerPHPMaxConcurrent         int
	WorkerConcurrency              int
	WorkerPollInterval             time.Duration
	WorkerDefaultTimeout           time.Duration
	WorkerBaseBackoff              time.Duration
	WorkerMaxBackoff               time.Duration
	WorkerJobRetention             time.Duration
	WorkerLeaseDuration            time.Duration
	WorkerLeaseRenewInterval       time.Duration
	FilesDir                       string
	FilesMaxUploadBytes            int64
	FilesUserQuotaBytes            int64
	FilesBundleQuotaBytes          int64
	FilesTransferTTL               time.Duration
	FilesTempTTL                   time.Duration
	FilesMaxVersions               int
	LogFormat                      string
	MetricsEnabled                 bool
	MetricsToken                   string
	MetricsTokenFile               string
	SystemMetricsAgentURL          string
	SystemMetricsInterval          time.Duration
	ServiceToken                   string
	ServiceTokenFile               string
	HealthDependencyTimeout        time.Duration
	HealthRecoveryMinInterval      time.Duration
	HealthRecoveryMaxInterval      time.Duration
	StartupRetryMinInterval        time.Duration
	StartupRetryMaxInterval        time.Duration
	ShutdownGracePeriod            time.Duration
	HTTPRateLimitPerMinute         int
	HTTPRateLimitBurst             int
	WSRateLimitPerMinute           int
	WSRateLimitBurst               int
	WSMaxConnectionsPerIP          int
	WSMaxConcurrentRequests        int
	HTTPMaxHeaderBytes             int
	WSAllowedOrigins               []string
	WSAllowMissingOrigin           bool
	IngressProxySecret             string
	UnsplashAccessKey              string
	UnsplashAccessKeyFile          string
	UnsplashAPIURL                 string
	UnsplashRequestTimeout         time.Duration
}

func Load() Config {
	dataDir := env("NELVI_DATA_DIR", "./data")
	interval := envDuration("NELVI_WS_HEARTBEAT_INTERVAL", 30*time.Second)
	timeout := envDuration("NELVI_WS_HEARTBEAT_TIMEOUT", 90*time.Second)
	sessionTTL := envDuration("NELVI_SESSION_TTL", 12*time.Hour)
	if timeout < interval*2 {
		timeout = interval * 3
	}
	defaultWorkspaceLeaseTTL := 120 * time.Second
	workspaceLeaseTTL := envDuration("NELVI_WORKSPACE_LEASE_TTL", defaultWorkspaceLeaseTTL)
	workspaceLeaseRenewBefore := envDuration("NELVI_WORKSPACE_LEASE_RENEW_BEFORE", workspaceLeaseTTL/3)
	if workspaceLeaseRenewBefore <= 0 || workspaceLeaseRenewBefore >= workspaceLeaseTTL {
		workspaceLeaseRenewBefore = workspaceLeaseTTL / 3
	}
	return Config{
		OAuthProvidersFile:             strings.TrimSpace(os.Getenv("NELVI_OAUTH_PROVIDERS_FILE")),
		WorkspacePublicOrigin:          strings.TrimSpace(os.Getenv("NELVI_WORKSPACE_PUBLIC_ORIGIN")),
		WorkspaceAdminAddr:             strings.TrimSpace(os.Getenv("NELVI_WORKSPACE_ADMIN_ADDR")),
		SystemUIOrigin:                 systemUIOriginForHost(strings.TrimSpace(os.Getenv("NELVI_SYSTEM_UI_HOST"))),
		WorkspaceSetupToken:            strings.TrimSpace(os.Getenv("NELVI_WORKSPACE_SETUP_TOKEN")),
		PrimaryOrganizationName:        strings.TrimSpace(os.Getenv("NELVI_PRIMARY_ORGANIZATION_NAME")),
		Edition:                        strings.TrimSpace(os.Getenv("NELVI_EDITION")),
		NodeID:                         strings.TrimSpace(os.Getenv("NELVI_NODE_ID")),
		NodeKind:                       strings.ToLower(env("NELVI_NODE_KIND", "core")),
		NodeAdvertiseAddr:              strings.TrimSpace(os.Getenv("NELVI_NODE_ADVERTISE_ADDR")),
		ClusterBackend:                 strings.ToLower(env("NELVI_CLUSTER_BACKEND", "auto")),
		ClusterHeartbeatInterval:       envDuration("NELVI_CLUSTER_HEARTBEAT_INTERVAL", 10*time.Second),
		ClusterNodeTimeout:             envDuration("NELVI_CLUSTER_NODE_TIMEOUT", 45*time.Second),
		RuntimeProviderTimeout:         envDuration("NELVI_RUNTIME_PROVIDER_TIMEOUT", 45*time.Second),
		NativeQuotaPolicy:              env("NELVI_NATIVE_QUOTA_POLICY", ""),
		NativeInstalledProviderEnabled: envBool("NELVI_NATIVE_INSTALLED_ENABLE", false),
		NativeFixtureStreamEnabled:     envBool("NELVI_NATIVE_FIXTURE_STREAM_ENABLE", false),
		RuntimeRequestTimeout:          envDuration("NELVI_RUNTIME_REQUEST_TIMEOUT", 10*time.Second),
		RuntimeReconcileInterval:       envDuration("NELVI_RUNTIME_RECONCILE_INTERVAL", 10*time.Second),
		FileTransferBackend:            strings.ToLower(env("NELVI_FILE_TRANSFER_BACKEND", "auto")),
		PersistenceBackend:             strings.ToLower(env("NELVI_PERSISTENCE_BACKEND", "local")),
		PostgresDSN:                    strings.TrimSpace(os.Getenv("NELVI_POSTGRES_DSN")),
		PostgresPoolSize:               envInt("NELVI_POSTGRES_POOL_SIZE", 8, 1, 64),
		BackupDir:                      env("NELVI_BACKUP_DIR", filepath.Join(dataDir, "backups")),
		SafeMode:                       envBool("NELVI_SAFE_MODE", false),
		RecoveryMode:                   envBool("NELVI_RECOVERY_MODE", false),
		Addr:                           env("NELVI_ADDR", ":8080"),
		StaticDir:                      env("NELVI_STATIC_DIR", "./web"),
		DataDir:                        dataDir,
		BundleDir:                      env("NELVI_BUNDLE_DIR", "./bundles"),
		NARStoreDir:                    env("NELVI_NAR_STORE_DIR", filepath.Join(dataDir, "nar-store")),
		NARInboxDir:                    strings.TrimSpace(os.Getenv("NELVI_NAR_INBOX_DIR")),
		RepositorySyncInterval:         repositorySyncInterval(),
		DistributionDir:                env("NELVI_DISTRIBUTION_DIR", "./distributions/nelvi"),
		ManagedArtifacts:               envList("NELVI_MANAGED_ARTIFACTS"),
		ComposeDeploymentEnabled:       strings.EqualFold(strings.TrimSpace(os.Getenv("NELVI_INSTALL_MODE")), "compose"),
		BlobBackend:                    strings.ToLower(env("NELVI_BLOB_BACKEND", "local")),
		S3Endpoint:                     strings.TrimSpace(os.Getenv("NELVI_S3_ENDPOINT")),
		S3Region:                       env("NELVI_S3_REGION", "us-east-1"),
		S3Bucket:                       strings.TrimSpace(os.Getenv("NELVI_S3_BUCKET")),
		S3Prefix:                       strings.Trim(strings.TrimSpace(os.Getenv("NELVI_S3_PREFIX")), "/"),
		S3AccessKey:                    strings.TrimSpace(os.Getenv("NELVI_S3_ACCESS_KEY")),
		S3AccessKeyFile:                strings.TrimSpace(os.Getenv("NELVI_S3_ACCESS_KEY_FILE")),
		S3SecretKey:                    strings.TrimSpace(os.Getenv("NELVI_S3_SECRET_KEY")),
		S3SecretKeyFile:                strings.TrimSpace(os.Getenv("NELVI_S3_SECRET_KEY_FILE")),
		S3SessionToken:                 strings.TrimSpace(os.Getenv("NELVI_S3_SESSION_TOKEN")),
		S3SessionTokenFile:             strings.TrimSpace(os.Getenv("NELVI_S3_SESSION_TOKEN_FILE")),
		S3PathStyle:                    envBool("NELVI_S3_PATH_STYLE", true),
		S3InsecureSkipVerify:           envBool("NELVI_S3_INSECURE_SKIP_VERIFY", false),
		S3TempDir:                      strings.TrimSpace(os.Getenv("NELVI_S3_TEMP_DIR")),
		S3MultipartThreshold:           envInt64("NELVI_S3_MULTIPART_THRESHOLD", 64*1024*1024, 5*1024*1024, 8*1024*1024*1024),
		S3MultipartPartSize:            envInt64("NELVI_S3_MULTIPART_PART_SIZE", 16*1024*1024, 5*1024*1024, 5*1024*1024*1024),
		BlobGCInterval:                 envDuration("NELVI_BLOB_GC_INTERVAL", time.Hour),
		BlobGCGrace:                    envDuration("NELVI_BLOB_GC_GRACE", 24*time.Hour),
		BlobGCMaxPerRun:                envInt("NELVI_BLOB_GC_MAX_PER_RUN", 256, 1, 10000),
		BootstrapUser:                  env("NELVI_BOOTSTRAP_USER", "admin"),
		BootstrapPassword:              strings.TrimSpace(os.Getenv("NELVI_BOOTSTRAP_PASSWORD")),
		HeartbeatInterval:              interval,
		HeartbeatTimeout:               timeout,
		WorkspaceLeaseTTL:              workspaceLeaseTTL,
		WorkspaceLeaseRenewBefore:      workspaceLeaseRenewBefore,
		WorkspaceRecoveryRetention:     envDuration("NELVI_WORKSPACE_RECOVERY_RETENTION", 24*time.Hour),
		EventReplayCapacity:            envInt("NELVI_WS_EVENT_REPLAY_CAPACITY", 512, 32, 10000),
		EventBusBackend:                strings.ToLower(env("NELVI_EVENT_BUS_BACKEND", "local")),
		EventPollInterval:              envDuration("NELVI_EVENT_POLL_INTERVAL", 250*time.Millisecond),
		EventRetention:                 envDuration("NELVI_EVENT_RETENTION", 24*time.Hour),
		EventCleanupMaxPerRun:          envInt("NELVI_EVENT_CLEANUP_MAX_PER_RUN", 1000, 1, 100000),
		JobQueueBackend:                strings.ToLower(env("NELVI_JOB_QUEUE_BACKEND", "persistence")),
		LockBackend:                    strings.ToLower(env("NELVI_LOCK_BACKEND", "auto")),
		RedisURL:                       strings.TrimSpace(os.Getenv("NELVI_REDIS_URL")),
		RedisPrefix:                    strings.Trim(strings.TrimSpace(env("NELVI_REDIS_PREFIX", "nelvi")), ":"),
		RedisPoolSize:                  envInt("NELVI_REDIS_POOL_SIZE", 8, 1, 128),
		RedisTimeout:                   envDuration("NELVI_REDIS_TIMEOUT", 5*time.Second),
		RedisConsumerClaimIdle:         envDuration("NELVI_REDIS_CONSUMER_CLAIM_IDLE", 30*time.Second),
		RedisLockTTL:                   envDuration("NELVI_REDIS_LOCK_TTL", 30*time.Second),
		RedisLockRetryInterval:         envDuration("NELVI_REDIS_LOCK_RETRY_INTERVAL", 100*time.Millisecond),
		RedisJobMaxPending:             envInt64("NELVI_REDIS_JOB_MAX_PENDING", 100000, 100, 10000000),
		MaxRequestTimeout:              envDuration("NELVI_WS_MAX_REQUEST_TIMEOUT", 2*time.Minute),
		RuntimeEventInterval:           envDuration("NELVI_RUNTIME_EVENT_INTERVAL", 2*time.Second),
		SessionTTL:                     sessionTTL,
		DesktopSessionTTL:              envDuration("NELVI_DESKTOP_SESSION_TTL", sessionTTL),
		APITokenMaxTTL:                 envDuration("NELVI_API_TOKEN_MAX_TTL", 365*24*time.Hour),
		IdempotencyTTL:                 envDuration("NELVI_IDEMPOTENCY_TTL", 24*time.Hour),
		CommandAuditRetention:          envInt("NELVI_COMMAND_AUDIT_RETENTION", 10000, 100, 1000000),
		SecretsMasterKey:               strings.TrimSpace(os.Getenv("NELVI_SECRETS_MASTER_KEY")),
		SecretsMasterKeyFile:           strings.TrimSpace(os.Getenv("NELVI_SECRETS_MASTER_KEY_FILE")),
		SecretsMaxValueBytes:           envInt("NELVI_SECRETS_MAX_VALUE_BYTES", 65536, 1, 1048576),
		SecretsAuditRetention:          envInt("NELVI_SECRETS_AUDIT_RETENTION", 10000, 100, 1000000),
		NetworkTimeout:                 envDuration("NELVI_NETWORK_TIMEOUT", 30*time.Second),
		NetworkDialTimeout:             envDuration("NELVI_NETWORK_DIAL_TIMEOUT", 10*time.Second),
		NetworkMaxRequestBytes:         envInt("NELVI_NETWORK_MAX_REQUEST_BYTES", 1048576, 1, 16777216),
		NetworkMaxResponseBytes:        envInt("NELVI_NETWORK_MAX_RESPONSE_BYTES", 4194304, 1, 67108864),
		NetworkMaxRedirects:            envInt("NELVI_NETWORK_MAX_REDIRECTS", 5, 1, 20),
		NetworkRateLimitPerMinute:      envInt("NELVI_NETWORK_RATE_LIMIT_PER_MINUTE", 60, 1, 100000),
		NetworkAuditRetention:          envInt("NELVI_NETWORK_AUDIT_RETENTION", 10000, 100, 1000000),
		NetworkAllowedHosts:            envList("NELVI_NETWORK_ALLOWED_HOSTS"),
		NetworkAllowPrivateHosts:       envList("NELVI_NETWORK_ALLOW_PRIVATE_HOSTS"),
		NetworkAllowHTTP:               envBool("NELVI_NETWORK_ALLOW_HTTP", false),
		AddonPHPBinary:                 env("NELVI_ADDON_PHP_BINARY", "php"),
		AddonTempDir:                   strings.TrimSpace(os.Getenv("NELVI_ADDON_TEMP_DIR")),
		AddonDefaultTimeout:            envDuration("NELVI_ADDON_DEFAULT_TIMEOUT", 30*time.Second),
		AddonDefaultMemoryMB:           envInt("NELVI_ADDON_DEFAULT_MEMORY_MB", 128, 16, 1024),
		AddonMaxConcurrent:             envInt("NELVI_ADDON_MAX_CONCURRENT", 4, 1, 64),
		AddonAuditRetention:            envInt("NELVI_ADDON_AUDIT_RETENTION", 10000, 100, 1000000),
		ServiceReconcileInterval:       envDuration("NELVI_SERVICE_RECONCILE_INTERVAL", 5*time.Minute),
		ServiceTimerResolution:         envDuration("NELVI_SERVICE_TIMER_RESOLUTION", 250*time.Millisecond),
		ServicePHPBinary:               env("NELVI_SERVICE_PHP_BINARY", env("NELVI_ADDON_PHP_BINARY", "php")),
		ServiceTempDir:                 strings.TrimSpace(env("NELVI_SERVICE_TEMP_DIR", os.Getenv("NELVI_ADDON_TEMP_DIR"))),
		ServiceDefaultMemoryMB:         envInt("NELVI_SERVICE_DEFAULT_MEMORY_MB", 128, 16, 4096),
		ServiceMaxConcurrent:           envInt("NELVI_SERVICE_MAX_CONCURRENT", 8, 1, 128),
		ServiceControllerURL:           strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_URL")),
		ServiceControllerToken:         strings.TrimSpace(os.Getenv("NELVI_SERVICE_CONTROLLER_TOKEN")),
		WorkerPHPBinary:                env("NELVI_WORKER_PHP_BINARY", env("NELVI_SERVICE_PHP_BINARY", env("NELVI_ADDON_PHP_BINARY", "php"))),
		WorkerTempDir:                  strings.TrimSpace(env("NELVI_WORKER_TEMP_DIR", os.Getenv("NELVI_SERVICE_TEMP_DIR"))),
		WorkerDefaultMemoryMB:          envInt("NELVI_WORKER_DEFAULT_MEMORY_MB", 128, 16, 4096),
		WorkerPHPMaxConcurrent:         envInt("NELVI_WORKER_PHP_MAX_CONCURRENT", 8, 1, 128),
		WorkerConcurrency:              envInt("NELVI_WORKER_CONCURRENCY", 4, 1, 64),
		WorkerPollInterval:             envDuration("NELVI_WORKER_POLL_INTERVAL", 500*time.Millisecond),
		WorkerDefaultTimeout:           envDuration("NELVI_WORKER_DEFAULT_TIMEOUT", 5*time.Minute),
		WorkerBaseBackoff:              envDuration("NELVI_WORKER_BASE_BACKOFF", time.Second),
		WorkerMaxBackoff:               envDuration("NELVI_WORKER_MAX_BACKOFF", 5*time.Minute),
		WorkerJobRetention:             envDuration("NELVI_WORKER_JOB_RETENTION", 7*24*time.Hour),
		WorkerLeaseDuration:            envDuration("NELVI_WORKER_LEASE_DURATION", 60*time.Second),
		WorkerLeaseRenewInterval:       envDuration("NELVI_WORKER_LEASE_RENEW_INTERVAL", 20*time.Second),
		FilesDir:                       strings.TrimSpace(os.Getenv("NELVI_FILES_DIR")),
		FilesMaxUploadBytes:            envInt64("NELVI_FILES_MAX_UPLOAD_BYTES", 512*1024*1024, 1024, 8*1024*1024*1024),
		FilesUserQuotaBytes:            envInt64("NELVI_FILES_USER_QUOTA_BYTES", 10*1024*1024*1024, 1024*1024, 1024*1024*1024*1024),
		FilesBundleQuotaBytes:          envInt64("NELVI_FILES_BUNDLE_QUOTA_BYTES", 10*1024*1024*1024, 1024*1024, 1024*1024*1024*1024),
		FilesTransferTTL:               envDuration("NELVI_FILES_TRANSFER_TTL", 5*time.Minute),
		FilesTempTTL:                   envDuration("NELVI_FILES_TEMP_TTL", 24*time.Hour),
		FilesMaxVersions:               envInt("NELVI_FILES_MAX_VERSIONS", 20, 1, 200),
		LogFormat:                      strings.ToLower(env("NELVI_LOG_FORMAT", "json")),
		MetricsEnabled:                 envBool("NELVI_METRICS_ENABLED", true),
		MetricsToken:                   strings.TrimSpace(os.Getenv("NELVI_METRICS_TOKEN")),
		MetricsTokenFile:               strings.TrimSpace(os.Getenv("NELVI_METRICS_TOKEN_FILE")),
		SystemMetricsAgentURL:          strings.TrimSpace(os.Getenv("NELVI_SYSTEM_METRICS_AGENT_URL")),
		SystemMetricsInterval:          envDuration("NELVI_SYSTEM_METRICS_INTERVAL", time.Second),
		ServiceToken:                   strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN")),
		ServiceTokenFile:               strings.TrimSpace(os.Getenv("NELVI_SERVICE_TOKEN_FILE")),
		HealthDependencyTimeout:        envDuration("NELVI_HEALTH_DEPENDENCY_TIMEOUT", 2*time.Second),
		HealthRecoveryMinInterval:      envDuration("NELVI_HEALTH_RECOVERY_MIN_INTERVAL", time.Second),
		HealthRecoveryMaxInterval:      envDuration("NELVI_HEALTH_RECOVERY_MAX_INTERVAL", 30*time.Second),
		StartupRetryMinInterval:        envDuration("NELVI_STARTUP_RETRY_MIN_INTERVAL", 250*time.Millisecond),
		StartupRetryMaxInterval:        envDuration("NELVI_STARTUP_RETRY_MAX_INTERVAL", 5*time.Second),
		ShutdownGracePeriod:            envDuration("NELVI_SHUTDOWN_GRACE_PERIOD", 20*time.Second),
		HTTPRateLimitPerMinute:         envInt("NELVI_HTTP_RATE_LIMIT_PER_MINUTE", 2400, 0, 1000000),
		HTTPRateLimitBurst:             envInt("NELVI_HTTP_RATE_LIMIT_BURST", 400, 0, 100000),
		WSRateLimitPerMinute:           envInt("NELVI_WS_RATE_LIMIT_PER_MINUTE", 1200, 0, 1000000),
		WSRateLimitBurst:               envInt("NELVI_WS_RATE_LIMIT_BURST", 200, 0, 100000),
		WSMaxConnectionsPerIP:          envInt("NELVI_WS_MAX_CONNECTIONS_PER_IP", 32, 0, 10000),
		WSMaxConcurrentRequests:        envInt("NELVI_WS_MAX_CONCURRENT_REQUESTS", 64, 0, 10000),
		HTTPMaxHeaderBytes:             envInt("NELVI_HTTP_MAX_HEADER_BYTES", 65536, 8192, 1048576),
		WSAllowedOrigins:               envList("NELVI_WS_ALLOWED_ORIGINS"),
		WSAllowMissingOrigin:           envBool("NELVI_WS_ALLOW_MISSING_ORIGIN", false),
		IngressProxySecret:             strings.TrimSpace(os.Getenv("NELVI_INGRESS_PROXY_SECRET")),
		UnsplashAccessKey:              strings.TrimSpace(os.Getenv("NELVI_UNSPLASH_ACCESS_KEY")),
		UnsplashAccessKeyFile:          strings.TrimSpace(os.Getenv("NELVI_UNSPLASH_ACCESS_KEY_FILE")),
		UnsplashAPIURL:                 env("NELVI_UNSPLASH_API_URL", "https://api.unsplash.com"),
		UnsplashRequestTimeout:         envDuration("NELVI_UNSPLASH_REQUEST_TIMEOUT", 8*time.Second),
	}
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envDuration(name string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func envInt(name string, fallback, min, max int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < min || parsed > max {
		return fallback
	}
	return parsed
}

func envList(name string) []string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil
	}
	seen := map[string]bool{}
	result := []string{}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" && !seen[part] {
			seen[part] = true
			result = append(result, part)
		}
	}
	return result
}

func envBool(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func envInt64(name string, fallback, min, max int64) int64 {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < min || parsed > max {
		return fallback
	}
	return parsed
}

// repositorySyncInterval allows explicit disabling without disabling the
// repository APIs.  Interval bounds avoid a tight refresh loop by mistake.
func repositorySyncInterval() time.Duration {
	value := strings.TrimSpace(os.Getenv("NELVI_REPOSITORY_SYNC_INTERVAL"))
	if value == "0" || strings.EqualFold(value, "off") || strings.EqualFold(value, "disabled") {
		return 0
	}
	if value == "" {
		return 15 * time.Minute
	}
	interval, err := time.ParseDuration(value)
	if err != nil || interval < time.Minute {
		return 15 * time.Minute
	}
	if interval > 24*time.Hour {
		return 24 * time.Hour
	}
	return interval
}

// SystemUIOrigin is derived from one operator-controlled hostname shared by
// Core and the public Nginx virtual host. A separate value would risk exposing
// the Workspace shell from the otherwise isolated browser Surface origin.
func systemUIOriginForHost(host string) string {
	if host == "" || host == "surface.disabled.invalid" {
		return ""
	}
	return "https://" + host
}
