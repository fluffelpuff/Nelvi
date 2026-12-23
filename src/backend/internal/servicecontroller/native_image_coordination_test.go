package servicecontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type coordinationImage struct {
	id            string
	tags, digests map[string]bool
	native        bool
}
type coordinationContainer struct{ id, image, owner, component, start string }
type coordinationEngine struct {
	images       map[string]*coordinationImage
	containers   map[string]coordinationContainer
	lock         sync.Mutex
	calls        [][]string
	daemon       string
	badInventory bool
	failTag      bool
}

func coordinationID(char string) string { return "sha256:" + strings.Repeat(char, 64) }
func coordinationKeys(m map[string]bool) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func (e *coordinationEngine) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !e.lock.TryLock() {
		return nil, errors.New("engine busy")
	}
	return e.lock.Unlock, nil
}
func (e *coordinationEngine) find(ref string) *coordinationImage {
	if im := e.images[ref]; im != nil {
		return im
	}
	for _, im := range e.images {
		if im.tags[ref] || im.digests[ref] {
			return im
		}
	}
	return nil
}
func (e *coordinationEngine) addImage(id string, native bool, tags, digests []string) {
	im := &coordinationImage{id: id, native: native, tags: map[string]bool{}, digests: map[string]bool{}}
	for _, tag := range tags {
		im.tags[tag] = true
	}
	for _, digest := range digests {
		im.digests[digest] = true
	}
	e.images[id] = im
}
func (e *coordinationEngine) Run(ctx context.Context, _ string, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.calls = append(e.calls, append([]string(nil), args...))
	if args[0] == "version" {
		return []byte("28.0.0"), nil
	}
	if args[0] == "info" {
		return []byte(e.daemon + "|/var/lib/docker"), nil
	}
	if args[0] == "container" {
		if args[1] == "ls" {
			ids := map[string]bool{}
			for id, container := range e.containers {
				match := true
				for _, a := range args {
					if strings.HasPrefix(a, "label="+componentLabel+"=") && strings.TrimPrefix(a, "label="+componentLabel+"=") != container.component {
						match = false
					}
					if strings.HasPrefix(a, "label="+coreInstanceLabel+"=") && strings.TrimPrefix(a, "label="+coreInstanceLabel+"=") != container.owner {
						match = false
					}
				}
				if match {
					ids[id] = true
				}
			}
			return []byte(strings.Join(coordinationKeys(ids), "\n")), nil
		}
		if args[1] == "inspect" {
			c, ok := e.containers[args[len(args)-1]]
			if !ok {
				return nil, errors.New("no container")
			}
			if strings.Contains(args[3], "StartedAt") {
				return []byte(strings.Join([]string{c.id, c.image, c.owner, c.component, c.start}, "|")), nil
			}
			return []byte(c.id + "|" + c.image), nil
		}
	}
	if args[0] != "image" {
		return nil, fmt.Errorf("unexpected command %v", args)
	}
	switch args[1] {
	case "ls":
		if e.badInventory {
			return []byte("broken"), nil
		}
		out := []string{}
		for _, im := range e.images {
			if len(im.tags) == 0 {
				out = append(out, "<none>:<none>|"+im.id)
			}
			for tag := range im.tags {
				out = append(out, tag+"|"+im.id)
			}
		}
		sort.Strings(out)
		return []byte(strings.Join(out, "\n")), nil
	case "pull":
		if args[2] != nativeTestRef {
			return nil, errors.New("unexpected pull")
		}
		if im := e.images[fixtureImage]; im != nil {
			im.digests[args[2]] = true
		} else {
			e.addImage(fixtureImage, true, nil, []string{args[2]})
		}
		return nil, nil
	case "tag":
		if e.failTag {
			return nil, errors.New("tag failed")
		}
		im := e.find(args[2])
		if im == nil {
			return nil, errors.New("missing tag source")
		}
		if old := e.find(args[3]); old != nil && old.id != im.id {
			return nil, errors.New("tag overwrite forbidden")
		}
		im.tags[args[3]] = true
		return nil, nil
	case "inspect":
		im := e.find(args[len(args)-1])
		if im == nil {
			return nil, errors.New("not found")
		}
		if len(args) == 5 && args[2] == "--format" {
			return []byte(im.id), nil
		}
		cfg := map[string]any{"Labels": map[string]string{componentLabel: "service-controller"}}
		if im.native {
			cfg = map[string]any{"Labels": map[string]string{componentLabel: nativeBaseComponent}, "User": "65532:65532", "Entrypoint": []string{"/usr/local/bin/nelvi-native-start"}}
		}
		return json.Marshal([]any{map[string]any{"Id": im.id, "RepoTags": coordinationKeys(im.tags), "RepoDigests": coordinationKeys(im.digests), "Os": "linux", "Architecture": "amd64", "Config": cfg}})
	case "rm":
		if len(args) != 4 || args[2] != "--no-prune" || validNativeImageID(args[3]) {
			return nil, errors.New("unsafe image removal")
		}
		im := e.find(args[3])
		if im == nil {
			return nil, errors.New("missing removal target")
		}
		if im.tags[args[3]] {
			delete(im.tags, args[3])
		} else if im.digests[args[3]] {
			delete(im.digests, args[3])
		} else {
			return nil, errors.New("not exact ref")
		}
		if len(im.tags)+len(im.digests) == 0 {
			for _, c := range e.containers {
				if c.image == im.id {
					return nil, errors.New("referenced container")
				}
			}
			delete(e.images, im.id)
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected image command %v", args)
}
func newCoordinationEngine(t *testing.T) (*coordinationEngine, *DockerController, *DockerController, time.Time) {
	t.Helper()
	e := &coordinationEngine{images: map[string]*coordinationImage{}, containers: map[string]coordinationContainer{}, daemon: "engine"}
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	e.addImage(coordinationID("1"), false, []string{"nelvi-core:dev"}, nil)
	e.addImage(coordinationID("2"), false, []string{"nelvi-service-controller:dev"}, nil)
	for i, owner := range []string{"alpha", "beta"} {
		for j, component := range []string{"core", "service-controller"} {
			id := strings.Repeat(fmt.Sprint(3+i*2+j), 64)
			image := coordinationID("1")
			if j == 1 {
				image = coordinationID("2")
			}
			e.containers[id] = coordinationContainer{id: id, image: image, owner: owner, component: component, start: start.Format(time.RFC3339Nano)}
		}
	}
	controller := func(owner string) *DockerController {
		return NewDockerControllerWithRunner(Config{CoreInstanceID: owner, ExpectedDaemonID: "engine", RequireExpectedDaemon: true, ManagedNativeEgress: true, NativeImageApprovals: map[string]string{nativeTestRef: fixtureImage}, NativeImageReferenceLock: e.acquire, TempDir: t.TempDir()}, e)
	}
	return e, controller("alpha"), controller("beta"), start.Add(time.Second)
}
func testReferenceSnapshot(start time.Time, claims ...NativeImageClaim) NativeImageReferenceSnapshot {
	return NativeImageReferenceSnapshot{CoreStartedAt: start, Claims: append([]NativeImageClaim{}, claims...)}
}
func TestNativeImageDaemonCoordinationRetainsIndependentInstallation(t *testing.T) {
	ctx := context.Background()
	e, a, b, start := newCoordinationEngine(t)
	claim := NativeImageClaim{Reference: nativeTestRef, ImageID: fixtureImage}
	// Beta's pending stage exists before the app image has been downloaded.
	if err := b.RetainNativeImageClaims(ctx, []NativeImageClaim{claim}); err != nil {
		t.Fatal(err)
	}
	if e.find(b.nativeIntentAlias(fixtureImage)) == nil || e.images[fixtureImage] != nil {
		t.Fatal("intent did not precede pull")
	}
	if _, err := a.PrepareNativeImage(ctx, installedTestSession().Native.Spec); err != nil {
		t.Fatal(err)
	}
	if e.find(nativeOwnedAlias(nativeTestRef, fixtureImage)) == nil || e.find(a.nativePinAlias(fixtureImage)) == nil {
		t.Fatal("prepare did not claim and pin new image")
	}
	if result, err := a.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start)); err != nil || result.Coordinated || result.Removed != 0 {
		t.Fatal("unenrolled peer must block GC", result, err)
	}
	if result, err := b.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start, claim)); err != nil || !result.Coordinated || result.Removed != 0 {
		t.Fatal("peer reference not retained", result, err)
	}
	if result, err := a.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start)); err != nil || result.Removed != 0 || e.images[fixtureImage] == nil {
		t.Fatal("independent durable reference lost", result, err)
	}
	if result, err := b.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start)); err != nil || !result.Coordinated || result.Removed != 1 || e.images[fixtureImage] != nil {
		t.Fatal("unreferenced owned image not reclaimed", result, err)
	}
}
func TestNativeImageDaemonCoordinationPreservesForeignAndPreexistingImages(t *testing.T) {
	for _, mode := range []string{"foreign-container", "foreign-tag", "foreign-digest", "preexisting", "restarted-peer", "inventory-error", "wrong-daemon", "busy", "tag-failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			e, a, b, start := newCoordinationEngine(t)
			if mode == "preexisting" {
				e.addImage(fixtureImage, true, nil, []string{nativeTestRef})
			}
			if _, err := a.PrepareNativeImage(ctx, installedTestSession().Native.Spec); err != nil {
				t.Fatal(err)
			}
			// Enroll both peers with A still retaining the package reference.
			if _, err := a.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start, NativeImageClaim{Reference: nativeTestRef, ImageID: fixtureImage})); err != nil {
				t.Fatal(err)
			}
			if _, err := b.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start)); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "foreign-container":
				id := strings.Repeat("9", 64)
				e.containers[id] = coordinationContainer{id: id, image: fixtureImage}
			case "foreign-tag":
				e.images[fixtureImage].tags["foreign/app:latest"] = true
			case "foreign-digest":
				e.images[fixtureImage].digests["registry.example/foreign@sha256:"+strings.Repeat("d", 64)] = true
			case "restarted-peer":
				id := strings.Repeat("5", 64)
				c := e.containers[id]
				c.start = time.Now().UTC().Format(time.RFC3339Nano)
				e.containers[id] = c
			case "inventory-error":
				e.badInventory = true
			case "wrong-daemon":
				e.daemon = "other"
			case "busy":
				e.lock.Lock()
				defer e.lock.Unlock()
			case "tag-failure":
				e.failTag = true
				start = time.Now().Add(-time.Second)
				id := strings.Repeat("3", 64)
				c := e.containers[id]
				c.start = start.Add(-time.Millisecond).Format(time.RFC3339Nano)
				e.containers[id] = c
			}
			result, err := a.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start))
			if result.Removed != 0 || e.images[fixtureImage] == nil {
				t.Fatal("image removed despite missing proof", result, err)
			}
			if (mode == "inventory-error" || mode == "wrong-daemon" || mode == "busy" || mode == "tag-failure") && err == nil {
				t.Fatal("failure accepted")
			}
			if mode == "restarted-peer" && result.Coordinated {
				t.Fatal("old peer generation accepted")
			}
		})
	}
}
func TestNativeImageCoordinationPrivateAPI(t *testing.T) {
	e, a, _, start := newCoordinationEngine(t)
	token := strings.Repeat("p", 32)
	h, err := NewHTTPHandler(a, HTTPConfig{Token: token})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	bad, _ := NewClient(srv.URL, strings.Repeat("x", 32), srv.Client())
	good, _ := NewClient(srv.URL, token, srv.Client())
	ctx := context.Background()
	claim := NativeImageClaim{Reference: nativeTestRef, ImageID: fixtureImage}
	if err = bad.RetainNativeImageClaims(ctx, []NativeImageClaim{claim}); err == nil || len(e.calls) != 0 {
		t.Fatal("unauthorized retention")
	}
	if _, err = bad.ReconcileNativeImageReferences(ctx, testReferenceSnapshot(start)); err == nil || len(e.calls) != 0 {
		t.Fatal("unauthorized reconciliation")
	}
	if err = good.RetainNativeImageClaims(ctx, []NativeImageClaim{{Reference: "--force"}}); err == nil || len(e.calls) != 0 {
		t.Fatal("invalid retention accepted")
	}
	if err = good.RetainNativeImageClaims(ctx, []NativeImageClaim{claim}); err != nil {
		t.Fatal(err)
	}
	if _, err = good.ReconcileNativeImageReferences(ctx, NativeImageReferenceSnapshot{CoreStartedAt: start}); err == nil {
		t.Fatal("absent snapshot accepted")
	}
	if e.find(a.nativeIntentAlias(fixtureImage)) == nil {
		t.Fatal("invalid snapshot released reference")
	}
}
