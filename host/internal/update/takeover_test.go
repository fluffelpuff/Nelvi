package update

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nelvi.host/internal/engine"
)

const testTakeoverOperation = "99999999-9999-4999-8999-999999999999"

func TestTakeoverNeedsNewerReleaseAndPlainUpdate(t *testing.T) {
	stuck := DurableJournal{SourceRelease: "26.11.0.26112011", TargetRelease: "26.11.0.26112021", Phase: HandoverReady}
	if e := takeoverAllowed(stuck, "26.11.0.26112031"); e != nil {
		t.Fatal(e)
	}
	for _, target := range []string{"26.11.0.26112021", "26.11.0.26112011"} {
		if e := takeoverAllowed(stuck, target); e == nil {
			t.Fatal("takeover without a newer release accepted", target)
		}
	}
	stuck.ConfigurationCutover = &ConfigurationCutover{}
	if e := takeoverAllowed(stuck, "26.11.0.26112031"); e == nil {
		t.Fatal("half applied configuration change taken over")
	}
	if got := supersededReleases(&stuck); !slices.Equal(got, []string{stuck.TargetRelease}) {
		t.Fatal(got)
	}
	stuck.Phase = Committed
	if got := supersededReleases(&stuck); got != nil {
		t.Fatal("a committed journal has nothing partly active", got)
	}
}

func TestTakeoverCutsOverFromPartlyActiveRelease(t *testing.T) {
	reg, stuck := testCutoverFixture(t)
	source, hanging, newer := stuck.SourceRelease, stuck.TargetRelease, "26.11.0.26112031"
	testRelease(t, reg.Home, newer)
	if e := CheckCutover(reg, stuck.InstanceID, source, hanging); e != nil {
		t.Fatal(e)
	}
	// The interrupted update switched every host file to its own release.
	if e := ActivateCutover(reg, stuck); e != nil {
		t.Fatal(e)
	}
	if e := CheckCutover(reg, stuck.InstanceID, source, newer); e == nil {
		t.Fatal("an ordinary update accepted a foreign active release")
	}
	if e := CheckCutover(reg, stuck.InstanceID, source, newer, hanging); e != nil {
		t.Fatal(e)
	}
	next := stuck
	next.TargetRelease, next.SupersededReleases = newer, []string{hanging}
	if e := ActivateCutover(reg, next); e != nil {
		t.Fatal(e)
	}
	if e := VerifyCutover(reg, next); e != nil {
		t.Fatal(e)
	}
	base, _ := reg.Dir(next.InstanceID)
	env, e := os.ReadFile(filepath.Join(base, "runtime", "runtime-host.env"))
	if e != nil || !strings.Contains(string(env), newer) || strings.Contains(string(env), hanging) {
		t.Fatal("runtime environment not switched", string(env), e)
	}
	launch, e := os.ReadFile(filepath.Join(base, "deployment", "launch.json"))
	if e != nil || !strings.Contains(string(launch), `"previousRelease": "`+source+`"`) {
		t.Fatal("the last applied release is no longer the previous one", string(launch), e)
	}
}

func TestSupersedeReplacesJournalOnce(t *testing.T) {
	store, first := createJournalFixture(t)
	first.ControllerImageID = "sha256:" + strings.Repeat("a", 64)
	first.ControllerSource = t.TempDir()
	if e := store.Create(first); e != nil {
		t.Fatal(e)
	}
	stuck, e := store.Read()
	if e != nil {
		t.Fatal(e)
	}
	next := first
	next.OperationID = testTakeoverOperation
	next.TargetRelease = "26.11.0.26112031"
	if e = store.Supersede(stuck, next); e == nil {
		t.Fatal("journal that does not name the interrupted release accepted")
	}
	next.SupersededReleases = []string{stuck.TargetRelease}
	if e = store.Supersede(stuck, next); e != nil {
		t.Fatal(e)
	}
	current, e := store.Read()
	if e != nil || current.OperationID != next.OperationID || current.Phase != Planned {
		t.Fatal("takeover journal not published", current.OperationID, e)
	}
	replaced, e := supersededHistory(store.Registry, store.InstanceID)
	if e != nil || len(replaced) != 1 || replaced[0].OperationID != stuck.OperationID {
		t.Fatal("interrupted journal not kept", replaced, e)
	}
	if committed, e := committedHistory(store.Registry, store.InstanceID); e != nil || len(committed) != 0 {
		t.Fatal("interrupted update counted as applied", committed, e)
	}
	if e = store.Supersede(stuck, next); e == nil {
		t.Fatal("replaced an already replaced transaction")
	}
}

func TestUnresumableUpdateIsHandedToNewerRelease(t *testing.T) {
	store, stuck := createJournalFixture(t)
	if e := store.Create(stuck); e != nil {
		t.Fatal(e)
	}
	base, _ := store.Registry.Dir(store.InstanceID)
	testJSON(t, filepath.Join(base, "deployment", "launch.json"), map[string]any{"schema": "nelvi.host-launch/v1", "instance": "sample", "engine": "dind", "phase": "running", "dindContainer": "nelvi-dind-sample", "daemonId": "daemon-a"})
	bin := t.TempDir()
	// The carrier answers, but the pinned release of the journal is gone, so
	// the interrupted update cannot be resumed.
	stub := `#!/bin/sh
case "$*" in
 *"inspect nelvi-dind-sample") echo '[{"Name":"/nelvi-dind-sample","State":{"Running":true},"Config":{"Labels":{"org.nelvi.dind":"true","org.nelvi.instance":"sample","org.nelvi.managed":"true"}}}]';;
 *info*) echo daemon-a;;
 *) exit 1;;
esac
`
	if e := os.WriteFile(filepath.Join(bin, "docker"), []byte(stub), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ids := []string{store.InstanceID}
	report := func(string) {}

	if _, _, e := recoverBatch(context.Background(), store.Registry, engine.Client{}, ids, stuck.TargetRelease, report); e == nil || !strings.Contains(e.Error(), "UPDATE_TAKEOVER_REQUIRES_NEWER_RELEASE") {
		t.Fatal("the same release must keep resuming its own update", e)
	}
	results, takeovers, e := recoverBatch(context.Background(), store.Registry, engine.Client{}, ids, "26.11.0.26112031", report)
	if e != nil {
		t.Fatal(e)
	}
	if len(results) != 0 || takeovers[store.InstanceID] == nil || takeovers[store.InstanceID].OperationID != stuck.OperationID {
		t.Fatal("interrupted update not handed over", results, takeovers)
	}
	if locked, e := store.Registry.Locked(store.InstanceID); e != nil || !locked {
		t.Fatal("journal released before the new plan exists", e)
	}
}
