package nar

import (
	"testing"
	"time"
)

func TestCronMatches(t *testing.T) {
	at := time.Date(2026, 9, 28, 22, 15, 0, 0, time.UTC)
	ok, err := CronMatches("*/5 22 * * *", at)
	if err != nil || !ok {
		t.Fatalf("match=%v err=%v", ok, err)
	}
	ok, err = CronMatches("0 3 * * *", at)
	if err != nil || ok {
		t.Fatalf("match=%v err=%v", ok, err)
	}
	if err := ValidateCron("61 * * * *"); err == nil {
		t.Fatal("expected invalid cron")
	}
}

func TestNextCronMatch(t *testing.T) {
	after := time.Date(2026, 9, 28, 22, 15, 42, 0, time.UTC)
	next, err := NextCronMatch("*/5 22 * * *", after)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 9, 28, 22, 20, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("next=%s want=%s", next, want)
	}
}
