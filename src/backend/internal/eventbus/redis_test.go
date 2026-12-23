package eventbus

import (
	"nelvi/internal/redisclient"
	"testing"
	"time"
)

func TestParseRedisStreamEntries(t *testing.T) {
	v := redisclient.Value{Type: redisclient.ReplyArray, Array: []redisclient.Value{{Type: redisclient.ReplyArray, Array: []redisclient.Value{{Type: redisclient.ReplyString, String: "12-0"}, {Type: redisclient.ReplyArray, Array: []redisclient.Value{{Type: redisclient.ReplyString, String: "eventId"}, {Type: redisclient.ReplyString, String: "evt-1"}, {Type: redisclient.ReplyString, String: "topic"}, {Type: redisclient.ReplyString, String: "user.created"}, {Type: redisclient.ReplyString, String: "organizationId"}, {Type: redisclient.ReplyString, String: "org-1"}, {Type: redisclient.ReplyString, String: "data"}, {Type: redisclient.ReplyString, String: "{\"ok\":true}"}, {Type: redisclient.ReplyString, String: "time"}, {Type: redisclient.ReplyString, String: "2026-09-27T20:00:00Z"}}}}}}}
	events, err := parseRedisStreamEntries(v)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Cursor != 12 || events[0].OrganizationID != "org-1" {
		t.Fatalf("unexpected events %#v", events)
	}
}

func TestRedisConsumerBlockBoundsIdleWakeups(t *testing.T) {
	cases := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{name: "legacy sub-second poll", in: 250 * time.Millisecond, want: 2 * time.Second},
		{name: "requested two seconds", in: 2 * time.Second, want: 2 * time.Second},
		{name: "bounded below socket timeout", in: 10 * time.Second, want: 4 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redisConsumerBlock(tc.in); got != tc.want {
				t.Fatalf("redisConsumerBlock(%s)=%s want=%s", tc.in, got, tc.want)
			}
		})
	}
}

func TestRedisAutoClaimIntervalIsMaintenanceCadence(t *testing.T) {
	if got := redisAutoClaimInterval(30 * time.Second); got != 30*time.Second {
		t.Fatalf("default cadence=%s", got)
	}
	if got := redisAutoClaimInterval(time.Second); got != 5*time.Second {
		t.Fatalf("minimum cadence=%s", got)
	}
	if got := redisAutoClaimInterval(2 * time.Minute); got != 30*time.Second {
		t.Fatalf("maximum cadence=%s", got)
	}
}
