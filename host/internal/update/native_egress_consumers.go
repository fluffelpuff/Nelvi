package update

import (
	"context"
	"errors"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
)

func phaseAtLeast(current, required Phase) bool {
	for p := required; p != ""; p = succession[p] {
		if p == current {
			return true
		}
	}
	return false
}

func nativeEgressConsumer(cli engine.Client, snap engine.Snapshot) (string, error) {
	if cli.InnerContainer != "nelvi-dind-"+snap.Instance {
		return "", errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	return cli.InnerContainer, nil
}

func selectedNativeEgressConsumers(ctx context.Context, reg instances.Registry, outer engine.Client, ids []string) ([]string, error) {
	var consumers []string
	for _, id := range ids {
		inst, e := reg.Read(id)
		if e != nil {
			return nil, e
		}
		cli, e := outer.ForInstance(ctx, reg.Home, inst)
		if e != nil {
			return nil, e
		}
		snap, e := cli.SnapshotProject(ctx, reg.Home, inst)
		if e != nil {
			return nil, e
		}
		_, mounts := containerIdentity(snap)
		planned, e := planNativeEgressMount(ctx, cli, mounts)
		if e != nil {
			return nil, e
		}
		if !planned {
			continue
		}
		consumer, e := nativeEgressConsumer(cli, snap)
		if e != nil {
			return nil, e
		}
		consumers = append(consumers, consumer)
	}
	return consumers, nil
}
