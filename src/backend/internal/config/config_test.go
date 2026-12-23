package config

import (
	"testing"
	"time"
)

func TestWorkspaceLifecycleDefaults(t *testing.T) {
	t.Setenv("NELVI_WS_HEARTBEAT_INTERVAL", "")
	t.Setenv("NELVI_WS_HEARTBEAT_TIMEOUT", "")
	t.Setenv("NELVI_WORKSPACE_LEASE_TTL", "")
	t.Setenv("NELVI_WORKSPACE_LEASE_RENEW_BEFORE", "")
	t.Setenv("NELVI_WORKSPACE_RECOVERY_RETENTION", "")
	cfg := Load()
	if cfg.HeartbeatInterval != 30*time.Second || cfg.WorkspaceLeaseTTL != 120*time.Second || cfg.WorkspaceRecoveryRetention != 24*time.Hour {
		t.Fatalf("unexpected workspace defaults: heartbeat=%s lease=%s retention=%s", cfg.HeartbeatInterval, cfg.WorkspaceLeaseTTL, cfg.WorkspaceRecoveryRetention)
	}
	if cfg.HeartbeatTimeout >= cfg.WorkspaceLeaseTTL {
		t.Fatal("heartbeat failure must be detected before the lease ends")
	}
}

func TestWorkspaceLeaseConfigNormalizesInvalidRenewWindow(t *testing.T) {
	t.Setenv("NELVI_WORKSPACE_LEASE_TTL", "2m")
	t.Setenv("NELVI_WORKSPACE_LEASE_RENEW_BEFORE", "3m")
	cfg := Load()
	if cfg.WorkspaceLeaseTTL != 2*time.Minute || cfg.WorkspaceLeaseRenewBefore != 40*time.Second {
		t.Fatalf("unexpected normalized lease config: ttl=%s renewBefore=%s", cfg.WorkspaceLeaseTTL, cfg.WorkspaceLeaseRenewBefore)
	}
}

func TestRC1040RepositorySyncConfiguration(t *testing.T) {
	cases := []struct {
		value string
		want  time.Duration
	}{
		{"", 15 * time.Minute}, {"off", 0}, {"0", 0}, {"1m", time.Minute}, {"45m", 45 * time.Minute}, {"3s", 15 * time.Minute}, {"wrong", 15 * time.Minute}, {"36h", 24 * time.Hour},
	}
	for _, tt := range cases {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv("NELVI_REPOSITORY_SYNC_INTERVAL", tt.value)
			if got := Load().RepositorySyncInterval; got != tt.want {
				t.Fatalf("value=%q: got %s, want %s", tt.value, got, tt.want)
			}
		})
	}
}
