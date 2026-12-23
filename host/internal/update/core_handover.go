package update

import (
	"context"
	"encoding/json"
	"errors"
	"nelvi.host/internal/deployment"
	"slices"
)

type coreUpdateMarker struct {
	OperationID   string `json:"operationId"`
	TargetRelease string `json:"targetRelease"`
	Completed     bool   `json:"completed,omitempty"`
	Attempt       int    `json:"attempt,omitempty"`
}

func coreUpdateSignal(j DurableJournal) ([]byte, error) {
	return json.Marshal(coreUpdateMarker{OperationID: j.OperationID, TargetRelease: j.TargetRelease})
}
func readCoreUpdate(ctx context.Context, cli deployment.Runner, coreID string) (coreUpdateMarker, string, error) {
	var p coreUpdateMarker
	raw, err := cli.Run(ctx, "exec", "--user", "65532:65532", coreID, "sh", "-ec", `f=/data/update-pending.json; if [ -e "$f" ] || [ -L "$f" ]; then [ -f "$f" ]; [ ! -L "$f" ]; cat "$f"; fi`)
	if err != nil || raw == "" {
		return p, raw, err
	}
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return p, raw, err
	}
	if p.OperationID == "" || p.TargetRelease == "" {
		return p, raw, errors.New("INVALID_CORE_UPDATE_MARKER")
	}
	return p, raw, nil
}
func signalCoreUpdate(ctx context.Context, cli deployment.Runner, coreID string, j DurableJournal) error {
	p, old, err := readCoreUpdate(ctx, cli, coreID)
	if err != nil {
		return err
	}
	if p.OperationID == j.OperationID && p.TargetRelease == j.TargetRelease {
		return nil
	}
	// A marker of a superseded release is never completed and may be replaced.
	if old != "" && !p.Completed && !slices.Contains(j.SupersededReleases, p.TargetRelease) {
		return errors.New("CORE_UPDATE_ALREADY_PENDING")
	}
	raw, err := coreUpdateSignal(j)
	if err != nil {
		return err
	}
	return writeCoreUpdate(ctx, cli, coreID, raw, old)
}

// retryCoreFinalization hands a failed update to the Core once more. Writing
// the same operation without its recorded finalization makes the Core plan the
// remaining work again.
func retryCoreFinalization(ctx context.Context, cli deployment.Runner, coreID string, j DurableJournal) error {
	p, old, err := readCoreUpdate(ctx, cli, coreID)
	if err != nil {
		return err
	}
	if p.OperationID != j.OperationID || p.TargetRelease != j.TargetRelease || p.Completed {
		return errors.New("CORE_UPDATE_MARKER_CHANGED")
	}
	p.Attempt++
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeCoreUpdate(ctx, cli, coreID, raw, old)
}

// writeCoreUpdate replaces the marker only while it still holds old.
func writeCoreUpdate(ctx context.Context, cli deployment.Runner, coreID string, raw []byte, old string) error {
	const script = `umask 077
 f=/data/update-pending.json
 if [ -e "$f" ] || [ -L "$f" ]; then [ -f "$f" ]; [ ! -L "$f" ]; [ "$(cat "$f")" = "$2" ]; else [ -z "$2" ]; fi
 tmp=$(mktemp /data/.update-pending.XXXXXX)
 trap 'rm -f "$tmp"' EXIT
 printf '%s\n' "$1" > "$tmp"
 sync "$tmp"
 mv "$tmp" "$f"
 sync /data`
	_, err := cli.Run(ctx, "exec", "--user", "65532:65532", coreID, "sh", "-ec", script, "nelvi-update", string(raw), old)
	return err
}
func coreUpdateSignaled(ctx context.Context, cli deployment.Runner, coreID string, j DurableJournal) (bool, error) {
	p, _, err := readCoreUpdate(ctx, cli, coreID)
	return p.OperationID == j.OperationID && p.TargetRelease == j.TargetRelease, err
}
func coreAcceptedUpdate(st deployment.Status) bool {
	return st.Phase == "pending" || st.Phase == "completed" || st.Phase == "failed"
}
