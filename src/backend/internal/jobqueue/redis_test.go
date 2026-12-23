package jobqueue

import (
	"testing"
	"time"
)

func TestRedisJobAutoClaimIntervalIsBoundedMaintenance(t *testing.T) {
	if got := redisJobAutoClaimInterval(30 * time.Second); got != 30*time.Second {
		t.Fatalf("default cadence=%s", got)
	}
	if got := redisJobAutoClaimInterval(time.Second); got != 5*time.Second {
		t.Fatalf("minimum cadence=%s", got)
	}
	if got := redisJobAutoClaimInterval(2 * time.Minute); got != 30*time.Second {
		t.Fatalf("maximum cadence=%s", got)
	}
}

func TestRedisJobIdleCadences(t *testing.T) {
	if redisJobReadBlock != time.Second {
		t.Fatalf("read block=%s", redisJobReadBlock)
	}
	if redisJobPromotionInterval != time.Second {
		t.Fatalf("promotion interval=%s", redisJobPromotionInterval)
	}
	if redisJobResyncInterval != 30*time.Second {
		t.Fatalf("resync interval=%s", redisJobResyncInterval)
	}
}
