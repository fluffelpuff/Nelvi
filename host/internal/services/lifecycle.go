// Package services is the instance-scoped, fail-closed Docker service lifecycle.
// This is NOT an updater. It never changes release pointers or volumes.
package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var stopOrder = []string{"nelvi-frontend", "nelvi-compose", "nelvi-file-service", "nelvi-metrics-agent", "nelvi-service-controller", "nelvi-docker-read-proxy", "nelvi-core"}
var startOrder = []string{"nelvi-docker-read-proxy", "nelvi-service-controller", "nelvi-file-service", "nelvi-core", "nelvi-metrics-agent", "nelvi-compose", "nelvi-frontend"}

func known(service string) bool {
	for _, s := range stopOrder {
		if service == s {
			return true
		}
	}
	return false
}

type NativeLifecycle interface {
	Plan(context.Context, instances.Instance, engine.Snapshot) (json.RawMessage, error)
	Reconcile(context.Context, instances.Instance, engine.Snapshot, json.RawMessage, bool, bool) error
}

type Planned struct {
	Native   json.RawMessage  `json:"nativeSystem,omitempty"`
	Schema   string           `json:"schema"`
	Instance string           `json:"instance"`
	Action   string           `json:"action"`
	DaemonID string           `json:"daemonId"`
	Project  string           `json:"project"`
	Services []engine.Service `json:"services"`
	Blocked  []string         `json:"blockers"`
}

func Plan(ctx context.Context, reg instances.Registry, c engine.Client, id, action string, native ...NativeLifecycle) (Planned, error) {
	if action != "stop" && action != "start" {
		return Planned{}, fmt.Errorf("unsupported lifecycle action")
	}
	inst, err := reg.Read(id)
	if err != nil {
		return Planned{}, err
	}
	p := Planned{Schema: "nelvi.host-service-plan/v1", Instance: id, Action: action, Services: []engine.Service{}, Blocked: []string{}}
	if inst.Status != "running" {
		p.Blocked = append(p.Blocked, "INSTANCE_NOT_RUNNING")
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return p, err
	}
	if locked {
		p.Blocked = append(p.Blocked, "UPGRADE_RECOVERY_REQUIRED")
	}
	owner, err := c.Audit(ctx, reg.Home, inst, false)
	if err != nil {
		return p, err
	}
	p.DaemonID = owner.DaemonID
	p.Project = owner.Project
	containers, err := c.Project(ctx, owner.Project)
	if err != nil {
		return p, err
	}
	for _, v := range containers {
		service := v.Config.Labels["com.docker.compose.service"]
		if !known(service) {
			continue
		}
		if v.Config.Labels["org.nelvi.instance"] != id || v.Config.Labels["org.nelvi.managed"] != "true" {
			return p, fmt.Errorf("FOREIGN_OR_UNLABELED_SERVICE: %s", service)
		}
		p.Services = append(p.Services, engine.Service{Name: service, ID: v.ID, Running: v.State.Running})
	}
	if len(p.Services) < 2 {
		return p, fmt.Errorf("missing application service inventory")
	}
	// Refuse incomplete or ambiguous app inventory before executing any
	// Docker command. The core and frontend must both participate.
	names := map[string]bool{}
	for _, service := range p.Services {
		if names[service.Name] {
			return p, errors.New("DUPLICATE_APPLICATION_SERVICE")
		}
		names[service.Name] = true
	}
	if !names["nelvi-core"] || !names["nelvi-frontend"] {
		return p, errors.New("MISSING_CRITICAL_APPLICATION_SERVICE")
	}
	if len(native) > 0 {
		snap, e := c.SnapshotProject(ctx, reg.Home, inst)
		if e != nil {
			return p, e
		}
		p.Native, e = native[0].Plan(ctx, inst, snap)
		if e != nil {
			return p, e
		}
	}
	return p, nil
}

type Journal struct {
	Native      json.RawMessage  `json:"nativeSystem,omitempty"`
	Schema      string           `json:"schema"`
	Instance    string           `json:"instance"`
	Action      string           `json:"action"`
	DaemonID    string           `json:"daemonId"`
	Phase       string           `json:"phase"`
	StartedAt   string           `json:"startedAt"`
	LastService string           `json:"lastService,omitempty"`
	Services    []engine.Service `json:"services"`
	Snapshot    engine.Snapshot  `json:"snapshot"`
}

func durable(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
func replace(path string, data any) error {
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	f, err := os.CreateTemp(filepath.Dir(path), ".service-journal-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncParent(filepath.Dir(path))
}

// Advisory file locks survive process death without requiring manual removal.
// An interrupted Docker operation still retains its durable journal, while a
// second updater cannot race an in-flight recovery attempt.
func exclusiveProcessLock(dir string) (func(), error) {
	path := filepath.Join(dir, "operation.flock")
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		_ = f.Close()
		return nil, errors.New("SERVICE_LOCK_UNSAFE")
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("SERVICE_OPERATION_CONCURRENT: %w", err)
	}
	return func() { _ = syscall.Flock(fd, syscall.LOCK_UN); _ = f.Close() }, nil
}

// Apply creates one durable lock for a selected service action. The lock
// carries a full original volume/container snapshot, so Resume can reconcile a
// process crash without recreating any existing container.
func Apply(ctx context.Context, reg instances.Registry, c engine.Client, id, action, expectedDaemon string, confirm bool, native ...NativeLifecycle) (Journal, error) {
	if !confirm {
		return Journal{}, errors.New("CONFIRM_REQUIRED")
	}
	if expectedDaemon == "" {
		return Journal{}, errors.New("EXPECTED_DAEMON_REQUIRED")
	}
	pref, err := Plan(ctx, reg, c, id, action, native...)
	if err != nil {
		return Journal{}, err
	}
	if len(pref.Blocked) > 0 {
		return Journal{}, fmt.Errorf("PREFLIGHT_BLOCKED: %s", strings.Join(pref.Blocked, ","))
	}
	if pref.DaemonID != expectedDaemon {
		return Journal{}, errors.New("DOCKER_ENGINE_CHANGED")
	}
	inst, err := reg.Read(id)
	if err != nil {
		return Journal{}, err
	}
	snapshot, err := c.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return Journal{}, err
	}
	if snapshot.DaemonID != expectedDaemon || snapshot.Project != pref.Project {
		return Journal{}, errors.New("DOCKER_SNAPSHOT_CHANGED")
	}
	dir, err := reg.Dir(id)
	if err != nil {
		return Journal{}, err
	}
	lock := filepath.Join(dir, "maintenance", "go-services.lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		return Journal{}, fmt.Errorf("OPERATION_LOCKED: %w", err)
	}
	if err := syncParent(filepath.Dir(lock)); err != nil {
		return Journal{}, err
	}
	if err := durable(filepath.Join(lock, "started.json"), map[string]string{"instance": id, "action": action, "daemonId": expectedDaemon, "phase": "initializing"}); err != nil {
		return Journal{}, err
	}
	// After lock creation, re-read all authority and mount identities: concurrent
	// Docker changes between Plan and lock acquisition are not trusted.
	again, err := Plan(ctx, reg, c, id, action, native...)
	if err != nil {
		return Journal{}, err
	}
	if len(again.Blocked) > 0 || again.DaemonID != expectedDaemon || !bytes.Equal(pref.Native, again.Native) {
		return Journal{}, errors.New("DOCKER_AUTHORIZATION_CHANGED")
	}
	now, err := c.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return Journal{}, err
	}
	if err := snapshot.SameIdentities(now); err != nil {
		return Journal{}, err
	}
	j := Journal{Native: pref.Native, Schema: "nelvi.host-service-operation/v2", Instance: id, Action: action, DaemonID: expectedDaemon, Services: pref.Services, Snapshot: snapshot, Phase: "prepared", StartedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if err := durable(filepath.Join(lock, "journal.json"), j); err != nil {
		return j, err
	}
	return continueOperation(ctx, reg, c, j, lock, native...)
}

// Resume is a deliberate, explicitly confirmed recovery on the ORIGINAL
// journal. It never trusts a user-supplied new service inventory or operation
// ID and never removes an unverified operation lock.
func Resume(ctx context.Context, reg instances.Registry, c engine.Client, id, expectedDaemon string, confirm bool, native ...NativeLifecycle) (Journal, error) {
	if !confirm {
		return Journal{}, errors.New("CONFIRM_REQUIRED")
	}
	dir, err := reg.Dir(id)
	if err != nil {
		return Journal{}, err
	}
	lock := filepath.Join(dir, "maintenance", "go-services.lock")
	if err := hostpath.NoSymlinkPath(lock); err != nil {
		return Journal{}, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(lock, "journal.json"))
	if err != nil {
		return Journal{}, fmt.Errorf("SERVICE_RECOVERY_LOCK_UNREADABLE: %w", err)
	}
	if len(raw) > 2<<20 {
		return Journal{}, errors.New("SERVICE_JOURNAL_TOO_LARGE")
	}
	var j Journal
	if err := json.Unmarshal(raw, &j); err != nil {
		return Journal{}, errors.New("SERVICE_JOURNAL_INVALID")
	}
	if j.Schema != "nelvi.host-service-operation/v2" || j.Instance != id || j.DaemonID == "" || j.DaemonID != expectedDaemon ||
		(j.Action != "start" && j.Action != "stop") || (j.Phase != "prepared" && j.Phase != "changing" && j.Phase != "verified") ||
		j.Snapshot.Instance != id || j.Snapshot.DaemonID != expectedDaemon || len(j.Snapshot.Containers) < 2 {
		return Journal{}, errors.New("SERVICE_JOURNAL_IDENTITY_INVALID")
	}
	return continueOperation(ctx, reg, c, j, lock, native...)
}

func continueOperation(ctx context.Context, reg instances.Registry, c engine.Client, j Journal, lock string, native ...NativeLifecycle) (Journal, error) {
	unlock, err := exclusiveProcessLock(lock)
	if err != nil {
		return j, err
	}
	defer unlock()
	// Docker's stop grace may legitimately require 120 seconds; an ordinary
	// 15-second read-only timeout incorrectly creates uncertain outcomes.
	if c.Timeout < 150*time.Second {
		c.Timeout = 150 * time.Second
	}
	inst, err := reg.Read(j.Instance)
	if err != nil {
		return j, err
	}
	if inst.Status != "running" {
		return j, errors.New("INSTANCE_STATUS_CHANGED")
	}
	recoveryLocked, err := reg.Locked(j.Instance)
	if err != nil {
		return j, err
	}
	if recoveryLocked {
		return j, errors.New("UPGRADE_RECOVERY_REQUIRED")
	}
	live, err := c.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return j, err
	}
	if err := j.Snapshot.SameIdentities(live); err != nil {
		return j, err
	}
	// Explicitly validate the exact original service set against the pinned
	// container inventory; a tampered journal may never authorize new IDs.
	expected := map[string]string{}
	for _, c := range j.Snapshot.AppServices {
		expected[c.Name] = c.ID
	}
	if len(expected) != len(j.Services) {
		return j, errors.New("SERVICE_JOURNAL_INVENTORY_CHANGED")
	}
	for _, c := range j.Services {
		if !known(c.Name) || expected[c.Name] != c.ID {
			return j, errors.New("SERVICE_JOURNAL_CONTAINER_CHANGED")
		}
	}
	ordered := stopOrder
	targetRunning := false
	if j.Action == "start" {
		ordered = startOrder
		targetRunning = true
	}
	if (len(j.Native) > 0) != (len(native) > 0) {
		return j, errors.New("NATIVE_SERVICE_JOURNAL_AUTHORITY_MISSING")
	}
	transitionNative := func(s engine.Snapshot, final bool) error {
		if len(native) == 0 {
			return nil
		}
		if !final {
			j.Phase = "changing"
			j.LastService = "native-runtime-v2"
			if e := replace(filepath.Join(lock, "journal.json"), j); e != nil {
				return e
			}
		}
		return native[0].Reconcile(ctx, inst, s, j.Native, targetRunning, final)
	}
	if targetRunning {
		if e := transitionNative(live, false); e != nil {
			return j, e
		}
	}
	for _, name := range ordered {
		for _, item := range j.Services {
			if item.Name != name {
				continue
			}
			// Reconciliation is read-only until an action still needs to run.
			snap, err := c.SnapshotProject(ctx, reg.Home, inst)
			if err != nil {
				return j, err
			}
			if err := j.Snapshot.SameIdentities(snap); err != nil {
				return j, err
			}
			found := false
			for _, observed := range snap.AppServices {
				if observed.Name != item.Name {
					continue
				}
				if observed.ID != item.ID {
					return j, errors.New("CONTAINER_ID_CHANGED")
				}
				found = true
				if observed.Running == targetRunning {
					break
				}
				j.Phase = "changing"
				j.LastService = item.Name
				if err := replace(filepath.Join(lock, "journal.json"), j); err != nil {
					return j, err
				}
				args := []string{j.Action}
				if j.Action == "stop" {
					args = append(args, "--time", "120")
				}
				args = append(args, item.ID)
				if _, err := c.Run(ctx, args...); err != nil {
					return j, fmt.Errorf("SERVICE_RECOVERY_REQUIRED: %w", err)
				}
				after, err := c.SnapshotProject(ctx, reg.Home, inst)
				if err != nil {
					return j, err
				}
				if err := j.Snapshot.SameIdentities(after); err != nil {
					return j, err
				}
				changed := false
				for _, v := range after.AppServices {
					if v.Name == item.Name && v.ID == item.ID && v.Running == targetRunning {
						changed = true
					}
				}
				if !changed {
					return j, errors.New("SERVICE_RECOVERY_REQUIRED: state not verified")
				}
				break
			}
			if !found {
				return j, errors.New("SERVICE_DISAPPEARED")
			}
		}
	}
	final, err := c.SnapshotProject(ctx, reg.Home, inst)
	if err != nil {
		return j, err
	}
	if err := j.Snapshot.SameIdentities(final); err != nil {
		return j, err
	}
	for _, v := range final.AppServices {
		if _, ok := expected[v.Name]; ok && v.Running != targetRunning {
			return j, errors.New("SERVICE_FINAL_STATE_UNVERIFIED")
		}
	}
	if !targetRunning {
		if e := transitionNative(final, false); e != nil {
			return j, e
		}
	}
	if e := transitionNative(final, true); e != nil {
		return j, e
	}
	j.Phase = "verified"
	if err := replace(filepath.Join(lock, "journal.json"), j); err != nil {
		return j, err
	}
	completed := filepath.Join(filepath.Dir(lock), "completed-go-services-"+strings.ReplaceAll(j.StartedAt, ":", "-"))
	if err := os.Rename(lock, completed); err != nil {
		return j, err
	}
	if err := syncParent(filepath.Dir(lock)); err != nil {
		return j, err
	}
	return j, nil
}

func syncParent(p string) error {
	d, err := os.Open(p)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
