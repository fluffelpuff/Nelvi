package update

import (
	"context"
	"nelvi.host/internal/engine"
)

// Physical writer shutdown belongs to the host; logical session closure and
// all database changes belong to Core.
func (d liveDriver) applicationWritersStopped(ctx context.Context, j DurableJournal, snap engine.Snapshot) (bool, error) {
	for _, c := range snap.Containers {
		if !isInfrastructure(c.Service) && c.Running {
			return false, nil
		}
	}
	if j.NativeV2Mounts != nil {
		ok, err := nativeV2WritersRunning(ctx, d.host.Docker, j.NativeV2Mounts.Staged, false)
		if err != nil || !ok {
			return ok, err
		}
	}
	return true, nil
}
