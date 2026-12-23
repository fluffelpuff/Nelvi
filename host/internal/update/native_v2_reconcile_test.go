package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/instances"
	"nelvi.host/internal/services"
	"nelvi.host/internal/services/native-runtime/sandbox"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"text/template"
)

func reconciliationFixture(t *testing.T) (JournalStore, DurableJournal, NativeV2Topology) {
	t.Helper()
	s, j := mountJournalFixture(t)
	j.NativeV2Reconcile = true
	p := *j.NativeV2Candidates
	old := p
	old.Release = j.SourceRelease
	old.Images = append([]NativeV2Candidate(nil), p.Images...)
	for i := range old.Images {
		old.Images[i].ImageID = "sha256:" + strings.Repeat(string(rune('e'+i)), 64)
		old.Images[i].Tag = strings.ReplaceAll(old.Images[i].Tag, strings.Repeat("b", 24), strings.Repeat("a", 24))
	}
	j.NativeV2Mounts.Staged = &NativeV2Topology{Candidates: old, RuntimeContainer: strings.Repeat("1", 64), GatewayContainer: strings.Repeat("2", 64), RuntimeVolume: "nelvi-native-runtime-v2-" + j.InstanceID, ControlVolume: j.NativeV2Mounts.ControlVolume, GatewayVolume: j.NativeV2Mounts.GatewayVolume, Staged: true}
	target := *j.NativeV2Mounts.Staged
	target.GatewayReader = true
	target.Active = true
	target.Candidates = p
	target.RuntimeContainer = strings.Repeat("3", 64)
	target.GatewayContainer = strings.Repeat("4", 64)
	return s, j, target
}

func TestNativeV2TargetJournalRequiresDurableIntent(t *testing.T) {
	s, j, target := reconciliationFixture(t)
	if err := s.Create(j); err != nil {
		t.Fatal(err)
	}
	j, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.bindNativeV2Target(j, target); err == nil {
		t.Fatal("early binding")
	}
	j, err = s.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("verified"))
	if err != nil {
		t.Fatal(err)
	}

	for _, phase := range []Phase{AppStopped} {
		j, err = s.RecordEvidence(j.OperationID, j.EngineID, phase, []byte("verified"))
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.RecordEvidence(j.OperationID, j.EngineID, FilesActivated, []byte("unverified")); err == nil {
		t.Fatal("completed without target")
	}
	j, err = s.PrepareStep(j.OperationID, j.EngineID, FilesActivated)
	if err != nil {
		t.Fatal(err)
	}
	bad := target
	bad.RuntimeContainer = j.NativeV2Mounts.Staged.RuntimeContainer
	if _, err = s.bindNativeV2Target(j, bad); err == nil {
		t.Fatal("old writer accepted")
	}
	bad = target
	bad.Candidates = j.NativeV2Mounts.Staged.Candidates
	if _, err = s.bindNativeV2Target(j, bad); err == nil {
		t.Fatal("old candidate accepted")
	}
	bound, err := s.bindNativeV2Target(j, target)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bound.ConfigurationCutover, j.ConfigurationCutover) || !reflect.DeepEqual(bound.NativeV2Mounts, j.NativeV2Mounts) {
		t.Fatal("physical observation changed immutable plan")
	}
	if _, err = s.bindNativeV2Target(j, target); err == nil {
		t.Fatal("binding replaced")
	}
	j, err = s.RecordEvidence(j.OperationID, j.EngineID, FilesActivated, []byte("target verified"))
	if err != nil {
		t.Fatal(err)
	}
	if j.Phase != FilesActivated || !sameNativeV2Topology(j.NativeV2Target, &target) {
		t.Fatal("lost target proof")
	}
}

func TestNativeV2WriterReconciliationForwardRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                                                              string
		fresh, failCreate, foreign, duplicate, reuseGateway, reuseRuntime, disabledSource, disabledTarget bool
	}{{name: "normal"}, {name: "interrupted-create", failCreate: true}, {name: "fresh", fresh: true}, {name: "enable-disabled", disabledSource: true}, {name: "disable-enabled", disabledTarget: true}, {name: "stay-disabled", disabledSource: true, disabledTarget: true}, {name: "foreign-consumer", foreign: true}, {name: "duplicate-writer", duplicate: true}, {name: "reuse-gateway", reuseGateway: true}, {name: "reuse-runtime", reuseRuntime: true}, {name: "reuse-both", reuseGateway: true, reuseRuntime: true}} {
		t.Run(tc.name, func(t *testing.T) {
			_, j, target := reconciliationFixture(t)
			j.Phase = AppStopped
			j.PendingStep = FilesActivated
			old := *j.NativeV2Mounts.Staged
			if tc.reuseGateway || tc.reuseRuntime {
				old.Active, old.GatewayReader = true, true
			}
			if tc.reuseGateway {
				a := &old.Candidates.Images[1]
				a.ArtifactSHA256 = strings.Repeat("d", 64)
				a.Tag = a.canonicalTag(old.Candidates.Release, old.Candidates.Architecture)
				target.Candidates.Images[1] = *a
				target.Candidates.Images[1].ArtifactSHA256 = strings.Repeat("e", 64)
				target.GatewayContainer = old.GatewayContainer
			}
			if tc.reuseRuntime {
				a := &old.Candidates.Images[0]
				a.ArtifactSHA256 = strings.Repeat("d", 64)
				a.Tag = a.canonicalTag(old.Candidates.Release, old.Candidates.Architecture)
				target.Candidates.Images[0] = *a
				target.Candidates.Images[0].ArtifactSHA256 = strings.Repeat("e", 64)
				target.RuntimeContainer = old.RuntimeContainer
			}
			if tc.reuseGateway || tc.reuseRuntime {
				j.NativeV2Mounts.Staged = &old
				j.NativeV2Candidates = &target.Candidates
			}
			ids := [2]string{old.RuntimeContainer, old.GatewayContainer}
			images := [2]NativeV2Candidates{old.Candidates, old.Candidates}
			runtimeVolume := true
			if tc.fresh {
				j.NativeV2Mounts.Staged = nil
				ids = [2]string{}
				runtimeVolume = false
			}
			if tc.disabledSource {
				old.Disabled, old.Active, old.Staged, old.GatewayReader = true, false, false, false
				old.RuntimeContainer, old.GatewayContainer = "", ""
				old.Candidates.Images = []NativeV2Candidate{}
				j.NativeV2Mounts.Staged = &old
				j.ConfigurationCutover = &ConfigurationCutover{Source: instances.SystemConfiguration{NativeRuntimeDisabled: true}}
				ids = [2]string{}
			}
			if tc.disabledTarget {
				target.Disabled, target.Active, target.Staged, target.GatewayReader = true, false, false, false
				target.RuntimeContainer, target.GatewayContainer = "", ""
				target.Candidates.Images = []NativeV2Candidate{}
				j.NativeV2Candidates = &target.Candidates
				j.ConfigurationCutover = &ConfigurationCutover{
					Source: instances.SystemConfiguration{NativeRuntimeDisabled: tc.disabledSource},
					Target: instances.SystemConfiguration{NativeRuntimeDisabled: true},
				}
			}
			volumes := map[string]string{target.RuntimeVolume: "native-runtime-system", target.ControlVolume: "native-runtime-control", target.GatewayVolume: "native-gateway-control"}
			controller := engine.ContainerEvidence{Service: "nelvi-service-controller", ID: strings.Repeat("9", 64)}
			for _, m := range j.NativeV2Mounts.specs() {
				controller.Mounts = append(controller.Mounts, engine.Mount{Type: "volume", Name: m.name, Source: m.source(), Destination: m.target})
			}
			mutations := 0
			fail := tc.failCreate
			asJSON := func(v any) string {
				b, e := json.Marshal(v)
				if e != nil {
					t.Fatal(e)
				}
				return string(b)
			}
			run := func(a ...string) (string, error) {
				switch a[0] {
				case "ps":
					filter := a[4]
					if strings.HasPrefix(filter, "label=") {
						if strings.HasSuffix(filter, "native-runtime-system") {
							if tc.duplicate {
								return ids[0] + "\n" + strings.Repeat("8", 64), nil
							}
							return ids[0], nil
						}
						return ids[1], nil
					}
					if strings.HasPrefix(filter, "name=") {
						if strings.Contains(filter, target.RuntimeVolume) {
							return ids[0], nil
						}
						return ids[1], nil
					}
					if strings.HasPrefix(filter, "volume=") {
						v := strings.TrimPrefix(filter, "volume=")
						users := []string{}
						if v != target.RuntimeVolume {
							users = append(users, controller.ID)
						}
						i := 0
						if v == target.GatewayVolume {
							i = 1
						}
						if ids[i] != "" {
							users = append(users, ids[i])
						}
						if v == target.GatewayVolume && ids[0] != "" && (images[0].Release == target.Candidates.Release || tc.reuseGateway || tc.reuseRuntime) {
							users = append(users, ids[0])
						}
						if tc.foreign && v == target.ControlVolume {
							users = append(users, strings.Repeat("7", 64))
						}
						return strings.Join(users, "\n"), nil
					}
				case "volume":
					switch a[1] {
					case "ls":
						v := strings.TrimPrefix(a[3], "name=")
						if v == target.RuntimeVolume && !runtimeVolume {
							return "", nil
						}
						return v, nil
					case "inspect":
						v := a[2]
						return asJSON([]nativeV2StageVolume{{Name: v, Driver: "local", Scope: "local", Mountpoint: "/var/lib/docker/volumes/" + v + "/_data", Labels: nativeV2VolumeLabels(j.InstanceID, volumes[v])}}), nil
					case "create":
						if a[len(a)-1] != target.RuntimeVolume {
							t.Fatal("unexpected volume create")
						}
						mutations++
						runtimeVolume = true
						return target.RuntimeVolume, nil
					}
				case "image":
					for _, p := range []NativeV2Candidates{old.Candidates, target.Candidates} {
						for i, im := range p.Images {
							if a[2] != im.ImageID {
								continue
							}
							entry := []string{"/usr/local/bin/nelvi-native-gateway"}
							if i == 0 {
								entry = []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
							}
							labels := map[string]string{"org.nelvi.component": im.Component, "org.nelvi.version": p.Release, "org.nelvi.native.runtime-contract": "nelvi.native-runtime/v2", "org.nelvi.native.v2-source": im.SourceSHA256, "org.nelvi.native.p2-source": im.SourceSHA256}
							if im.ArtifactSHA256 != "" {
								if i == 1 {
									entry = []string{"/usr/local/bin/nelvi-native-gateway-start"}
								}
								labels["org.nelvi.artifact-reference"] = "v1"
								labels["org.nelvi.version"] = im.imageVersion(p.Release)
							}
							return asJSON([]any{map[string]any{"Id": im.ImageID, "Os": "linux", "Architecture": p.Architecture, "Config": map[string]any{"Labels": labels, "User": "0:0", "Entrypoint": entry, "Env": []string{"PATH=/bin"}}}}), nil
						}
					}
				case "inspect":
					i := 0
					if a[1] == ids[1] {
						i = 1
					} else if a[1] != ids[0] {
						t.Fatal("unknown inspect")
					}
					im := images[i].Images[i]
					name := target.RuntimeVolume
					entry := []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
					user := ""
					labels := nativeV2VolumeLabels(j.InstanceID, im.Component)
					labels["org.nelvi.native.p2-source"] = im.SourceSHA256
					mounts := []engine.Mount{{Type: "volume", Name: target.RuntimeVolume, Destination: "/var/lib/nelvi/native", RW: true}, {Type: "volume", Name: target.ControlVolume, Destination: "/run/nelvi-native-control", RW: true}}
					if i == 0 && (images[i].Release == target.Candidates.Release || tc.reuseGateway || tc.reuseRuntime) {
						mounts = append(mounts, engine.Mount{Type: "volume", Name: target.GatewayVolume, Destination: "/run/nelvi-native-gateway"})
					}
					h := map[string]any{"NetworkMode": "none", "CgroupnsMode": "private", "IpcMode": "private", "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "CapAdd": sandbox.ManagerCapabilities(), "SecurityOpt": engine.SeccompOptions(sandbox.ManagerSeccomp()), "DeviceCgroupRules": services.NativeRuntimeDeviceRules(), "Memory": 0, "NanoCpus": 0, "PidsLimit": -1, "RestartPolicy": map[string]string{"Name": "no"}, "Tmpfs": map[string]string{"/run": "rw,nosuid,nodev,noexec,mode=0700"}}
					if images[i].Release == target.Candidates.Release || tc.reuseGateway || tc.reuseRuntime {
						h["RestartPolicy"] = map[string]string{"Name": "unless-stopped"}
					}
					if i == 0 && im.ArtifactSHA256 != "" {
						mounts = append(mounts, nativeGatewayReleaseMounts(j.InstanceID)...)
					}
					if i == 1 {
						name = target.GatewayVolume
						user = "0:0"
						entry = []string{"/usr/local/bin/nelvi-native-gateway"}
						mounts = []engine.Mount{{Type: "volume", Name: target.GatewayVolume, Destination: "/run/nelvi-native-gateway", RW: true}, {Type: "bind", Source: nativeEgressDir, Destination: nativeEgressDir}}
						if im.ArtifactSHA256 != "" {
							entry = []string{"/usr/local/bin/nelvi-native-gateway-start"}
							mounts = append(mounts, nativeGatewayReleaseMounts(j.InstanceID)...)
						}
						h["CapAdd"] = []string{"CHOWN"}
						h["SecurityOpt"] = engine.SeccompOptions(sandbox.GatewaySeccomp())
						h["GroupAdd"] = []string{"65532"}
						h["Memory"] = 128 << 20
						h["NanoCpus"] = 500000000
						h["PidsLimit"] = 64
						delete(h, "Tmpfs")
						delete(h, "DeviceCgroupRules")
					}
					return asJSON([]any{map[string]any{"Id": ids[i], "Name": "/" + name, "Image": im.ImageID, "State": map[string]any{"Status": "created", "Running": false}, "Config": map[string]any{"Image": im.ImageID, "User": user, "Env": []string{"PATH=/bin"}, "Entrypoint": entry, "Labels": labels, "Healthcheck": map[string]any{"Test": []string{"CMD-SHELL", "test -f /run/nelvi-native-ready"}}}, "Mounts": mounts, "HostConfig": h}}), nil
				case "container":
					if len(a) != 3 || a[1] != "rm" {
						t.Fatal("unsafe removal")
					}
					for i, id := range ids {
						if a[2] == id && id != "" {
							mutations++
							ids[i] = ""
							return id, nil
						}
					}
					t.Fatal("unknown remove")
				case "create":
					if tc.disabledTarget {
						t.Fatal("disabled target must not create Native writers")
					}
					mutations++
					if fail {
						fail = false
						return "", errors.New("interrupted")
					}
					i := 0
					if a[len(a)-1] == target.Candidates.Images[1].ImageID {
						i = 1
					} else if a[len(a)-1] != target.Candidates.Images[0].ImageID {
						t.Fatal("unapproved image")
					}
					if ids[i] != "" {
						t.Fatal("second writer")
					}
					ids[i] = []string{target.RuntimeContainer, target.GatewayContainer}[i]
					images[i] = target.Candidates
					return ids[i], nil
				}
				t.Fatalf("unexpected command %v", a)
				return "", nil
			}
			dir := func(string, bool, bool) error { return nil }
			_, done, e := reconcileNativeV2Writers(run, dir, j, controller, false)
			if tc.foreign || tc.duplicate {
				if e == nil || mutations != 0 {
					t.Fatal("foreign state accepted")
				}
				if _, _, e = reconcileNativeV2Writers(run, dir, j, controller, true); e == nil || mutations != 0 {
					t.Fatal("foreign state mutated")
				}
				return
			}
			if e != nil || done != ((tc.reuseGateway && tc.reuseRuntime) || (tc.disabledSource && tc.disabledTarget)) || mutations != 0 {
				t.Fatal("read-only inspect", done, e, mutations)
			}
			got, done, e := reconcileNativeV2Writers(run, dir, j, controller, true)
			if tc.failCreate {
				if e == nil || done {
					t.Fatal("interrupted create accepted")
				}
				got, done, e = reconcileNativeV2Writers(run, dir, j, controller, true)
			}
			if e != nil || !done || !sameNativeV2Topology(&got, &target) {
				t.Fatal("reconciliation failed", done, e)
			}
			if tc.reuseGateway || tc.reuseRuntime {
				want := 2
				if tc.reuseGateway && tc.reuseRuntime {
					want = 0
				}
				if mutations != want {
					t.Fatalf("writer was not reused, mutations=%d, want=%d", mutations, want)
				}
			}
			if tc.disabledTarget {
				want := 2
				if tc.disabledSource {
					want = 0
				}
				if mutations != want || ids[0] != "" || ids[1] != "" || !runtimeVolume {
					t.Fatalf("disabled cutover mutated storage or created writers: %d, %v", mutations, ids)
				}
			}
			before := mutations
			got, done, e = reconcileNativeV2Writers(run, dir, j, controller, true)
			if e != nil || !done || mutations != before || !sameNativeV2Topology(&got, &target) {
				t.Fatal("replayed completed operation", e)
			}
		})
	}
}

func TestNativeV2RetentionProtectsPreviousAndTargetCandidates(t *testing.T) {
	_, j, target := reconciliationFixture(t)
	j.Phase = Committed
	j.NativeV2Target = &target
	_, keep := retentionPlan(j, nil)
	for _, p := range []NativeV2Candidates{target.Candidates, j.NativeV2Mounts.Staged.Candidates} {
		for _, im := range p.Images {
			if !keep[im.ImageID] {
				t.Fatalf("unprotected candidate %s", im.ImageID)
			}
		}
	}
	ims := journalNativeV2Images(j)
	if len(ims) != 2 || ims[0].tag() != target.Candidates.Images[0].Tag || ims[0].SourceSHA256 != target.Candidates.Images[0].SourceSHA256 {
		t.Fatal("candidate image proof lost")
	}
}

func TestNativeV2ProfileFenceRequiredAndJournaled(t *testing.T) {
	s, j, target := reconciliationFixture(t)
	j.NativeV2ProfileFence = true
	if err := s.Create(j); err != nil {
		t.Fatal(err)
	}
	j, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	p := NativeV2ProfileProof{Volume: target.RuntimeVolume, Digest: strings.Repeat("a", 64), Count: 1}
	if _, err := s.bindNativeV2Profiles(j, p); err == nil {
		t.Fatal("early observation accepted")
	}
	j, err = s.RecordEvidence(j.OperationID, j.EngineID, BuiltVerified, []byte("verified"))
	if err != nil {
		t.Fatal(err)
	}

	for _, phase := range []Phase{AppStopped} {
		j, err = s.RecordEvidence(j.OperationID, j.EngineID, phase, []byte("verified"))
		if err != nil {
			t.Fatal(err)
		}
	}
	j, err = s.PrepareStep(j.OperationID, j.EngineID, FilesActivated)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.bindNativeV2Target(j, target); err == nil {
		t.Fatal("replacement without original observation")
	}
	bad := p
	bad.Volume = "foreign"
	if _, err = s.bindNativeV2Profiles(j, bad); err == nil {
		t.Fatal("foreign volume accepted")
	}
	bound, err := s.bindNativeV2Profiles(j, p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bound.ConfigurationCutover, j.ConfigurationCutover) || !reflect.DeepEqual(bound.NativeV2Mounts, j.NativeV2Mounts) {
		t.Fatal("observation changed plan")
	}
	if _, err = s.bindNativeV2Profiles(bound, p); err == nil {
		t.Fatal("proof overwritten")
	}
	bound, err = s.bindNativeV2Target(bound, target)
	if err != nil {
		t.Fatal(err)
	}
	bound, err = s.RecordEvidence(bound.OperationID, bound.EngineID, FilesActivated, []byte("verified"))
	if err != nil {
		t.Fatal(err)
	}
	if bound.NativeV2Profiles == nil || *bound.NativeV2Profiles != p {
		t.Fatal("profile proof lost")
	}
}

func TestNativeV2ProfileRootInitialization(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 || os.Getegid() != 0 {
		t.Skip("requires Linux root-owned volume fixture")
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "preserve")
	if err := os.WriteFile(file, []byte("user data"), 0640); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	run := func(p string) error { return exec.Command("sh", "-ec", nativeV2ProfileRootInit, "test", p).Run() }
	for i := 0; i < 2; i++ {
		if err := run(root); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(root)
		if err != nil || st.Mode().Perm() != 0700 {
			t.Fatal(st, err)
		}
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Fatal(after, err)
	}
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "user data" {
		t.Fatal(string(b), err)
	}
	if err = os.Chmod(root, 0777); err != nil {
		t.Fatal(err)
	}
	if run(root) == nil {
		t.Fatal("unexpected root mode accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err = os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	if run(link) == nil {
		t.Fatal("symlink accepted")
	}
	args := strings.Join(nativeV2ProfileRootArgs("owned", "sha256:test"), " ")
	for _, flag := range []string{"--network none", "--read-only", "--cap-drop ALL", "--pull never", "--user 0:0", "volume-nocopy", "mountpoint -q"} {
		if !strings.Contains(args, flag) {
			t.Fatal("missing boundary", flag)
		}
	}
}

func TestNativeV2OfflineInventoryUsesPrivateVerifiedBacking(t *testing.T) {
	_, j, target := reconciliationFixture(t)
	v := nativeV2StageVolume{Name: target.RuntimeVolume, Driver: "local", Scope: "local", Mountpoint: "/var/lib/docker/volumes/" + target.RuntimeVolume + "/_data", Labels: nativeV2VolumeLabels(j.InstanceID, "native-runtime-system")}
	image := j.NativeV2Candidates.Images[0].ImageID
	raw, err := json.Marshal([]nativeV2StageVolume{v})
	if err != nil {
		t.Fatal(err)
	}
	proof, err := nativeV2StageVolumeProof(string(raw), j.InstanceID, v.Name, "native-runtime-system")
	if err != nil {
		t.Fatal(err)
	}
	outer := strings.Repeat("d", 64)
	args := nativeV2ProfileInventoryArgs(outer, proof, image, j.EngineID, j.OperationID)
	if !reflect.DeepEqual(args[:4], []string{"exec", outer, "sh", "-ec"}) || !reflect.DeepEqual(args[len(args)-4:], []string{v.Mountpoint, image, j.EngineID, j.OperationID}) {
		t.Fatal("offline authority changed")
	}
	command := strings.Join(args, " ")
	if err := exec.Command("sh", "-n", "-c", nativeV2PrivateInventory).Run(); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"--network none", "--read-only", "--cap-drop ALL", "--pull never", "--security-opt no-new-privileges=true", "--user 0:0", `--mount "type=volume,source=$volume,target=/var/lib/nelvi/native,readonly,volume-nocopy"`, `--entrypoint /bin/sleep "$image" 120`, `nsenter --mount=/proc/self/fd/8 --pid=/proc/self/fd/6 --net=/proc/self/fd/5 --root=/proc/self/fd/7`, `mount --make-private "$root"`, `verify no`, `verify yes`, `check_handles`, `docker exec "$reader" /usr/local/bin/nelvi-native-manager profile-inventory`, `check_reader "$reader"`, `rmdir "$alias"`} {
		if !strings.Contains(command, required) {
			t.Fatalf("missing isolation or image pin: %s", required)
		}
	}
	for _, forbidden := range []string{"--cap-add", "--privileged", "mount --bind", "--network host", "bind-propagation=rslave", "--volume"} {
		if strings.Contains(command, forbidden) {
			t.Fatalf("unsafe inventory: %s", forbidden)
		}
	}
}

// Exercise the actual shell workflow with a simulated Docker boundary. This
// does not claim that a real Docker or Linux namespace transition was tested.
func TestNativeV2OfflineInventoryReaderWorkflow(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux /proc namespace handles required")
	}
	stat, err := exec.LookPath("stat")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "mount-failure", "foreign-reader", "pid-change", "proof-failure", "leftover-reader", "nested-mount", "writable-mount", "still-slave", "disabled-target", "manager-digest-changed"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "bin")
			daemonRoot := filepath.Join(root, "docker")
			volume := "nelvi-native-runtime-v2-test"
			source := filepath.Join(daemonRoot, "volumes", volume, "_data")
			base := filepath.Join(root, "inventory")
			for _, dir := range []string{bin, source, base} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			reader := strings.Repeat("d", 64)
			image := "sha256:" + strings.Repeat("e", 64)
			operation := "3630d27f-9e3a-41be-8d41-4843920dc24b"
			manager, managerDigest := "", ""
			if mode == "disabled-target" || mode == "manager-digest-changed" {
				manager = filepath.Join(root, "nelvi-native-manager")
				content := []byte("pinned manager fixture")
				if err := os.WriteFile(manager, content, 0700); err != nil {
					t.Fatal(err)
				}
				managerDigest = fmt.Sprintf("%x", sha256.Sum256(content))
				if mode == "manager-digest-changed" {
					managerDigest = strings.Repeat("0", 64)
				}
			}
			d := "daemon-test"
			state := filepath.Join(root, "reader")
			log := filepath.Join(root, "calls")
			private := filepath.Join(root, "private")
			mountinfo := filepath.Join(root, "mountinfo")
			fixture := "193 181 254:1 /docker/volumes/owned/_data " + source + " ro,relatime master:17 - ext4 /dev/vda1 rw,discard,noauto_da_alloc\n"
			if mode == "nested-mount" {
				fixture += strings.Replace(fixture, source, source+"/nested", 1)
			}
			if mode == "writable-mount" {
				fixture = strings.Replace(fixture, " ro,", " rw,", 1)
			}
			if err := os.WriteFile(mountinfo, []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			if mode == "foreign-reader" || mode == "leftover-reader" {
				if err := os.WriteFile(state, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write := func(name, script string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("stat", `
if test "$1" = -c && test "$2" = '%u:%g:%a'; then echo 0:0:700; exit 0; fi
case "$3" in /proc/self/ns/*) echo simulated-carrier-namespace; exit 0;; esac
exec "$REAL_STAT" "$@"
`)
			write("flock", `test "$1" = -w && test "$2" = 10 && test "$3" = 9`)
			write("docker", `
case "$1" in
info) case "$3" in '{{.ID}}') echo "$DAEMON";; '{{.DockerRootDir}}') echo "$DAEMON_ROOT";; *) exit 1;; esac;;
ps) if test -f "$STATE"; then echo "$READER"; fi;;
run)
  if test -n "$MANAGER"; then
    case " $* " in *" --mount type=bind,source=$MANAGER,target=/usr/local/bin/nelvi-native-manager,readonly "*) ;; *) exit 1;; esac
  fi
  echo run >> "$LOG"; test ! -f "$STATE"; touch "$STATE"; echo "$READER";;
inspect)
  test -f "$STATE" && test "$6" = "$READER"
  case "$5" in
  '{{if .State.Running}}{{.State.Pid}}{{end}}')
    if test "$MODE" = pid-change && test -f "$PRIVATE"; then echo 1; else echo "$PID"; fi;;
  *)
    if test "$MODE" = foreign-reader; then echo foreign; else
      printf '%s|/%s|%s|%s|%s\nfalse|true|none|0:0|["ALL"]|none|["no-new-privileges=true"]|true|["/bin/sleep"]|["120"]\n' "$READER" "nelvi-native-profile-inventory-$OPERATION" "$IMAGE" "$OPERATION" "$DAEMON"
      if test -n "$MANAGER"; then
        printf '2|volume|%s|%s|/var/lib/nelvi/native|false|bind||%s|/usr/local/bin/nelvi-native-manager|false\n' "$VOLUME" "$SOURCE" "$MANAGER"
      else
        printf '1|volume|%s|%s|/var/lib/nelvi/native|false\n' "$VOLUME" "$SOURCE"
      fi
    fi;;
  esac;;
exec)
  if test "$3" = sha256sum; then
    test "$2" = "$READER" && test "$4" = /usr/local/bin/nelvi-native-manager
    sha256sum "$MANAGER"
    exit 0
  fi
  test "$2" = "$READER" && test "$3" = /usr/local/bin/nelvi-native-manager && test "$4" = profile-inventory
  test -f "$PRIVATE" && test -f "$STATE"
  echo inventory >> "$LOG"
  test "$MODE" != proof-failure
  printf '{"digest":"%064d","count":0}\n' 0;;
rm) test "$2" = -f && test "$3" = "$READER"; echo remove >> "$LOG"; rm "$STATE";;
*) exit 1;;
esac
`)
			write("nsenter", `
test "$1" = --mount=/proc/self/fd/8 && test "$2" = --pid=/proc/self/fd/6 && test "$3" = --net=/proc/self/fd/5
shift 8
body=$(printf '%s' "$1" | sed "s|root=/var/lib/nelvi/native|root=$SOURCE|; s|/proc/self/mountinfo|$MOUNTINFO|g")
shift
exec sh -ec "$body" "$@"
`)
			write("mount", `
test "$1" = --make-private && test "$2" = "$SOURCE"
echo mount >> "$LOG"
test "$MODE" != mount-failure
if test "$MODE" != still-slave; then sed 's/ master:17//' "$MOUNTINFO" > "$MOUNTINFO.new"; mv "$MOUNTINFO.new" "$MOUNTINFO"; fi
touch "$PRIVATE"
`)
			script := strings.ReplaceAll(nativeV2PrivateInventory, "/var/lib/docker", daemonRoot)
			script = strings.ReplaceAll(script, "/run/nelvi-native-profile-inventory", base)
			cmd := exec.Command("sh", "-ec", script, "nelvi-profile-inventory", source, image, d, operation, manager, managerDigest)
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "REAL_STAT="+stat, "MODE="+mode,
				"DAEMON_ROOT="+daemonRoot, "DAEMON="+d, "READER="+reader, "IMAGE="+image,
				"OPERATION="+operation, "VOLUME="+volume, "SOURCE="+source, "STATE="+state,
				"LOG="+log, "PRIVATE="+private, "MOUNTINFO="+mountinfo, "MANAGER="+manager, fmt.Sprintf("PID=%d", os.Getpid()))
			out, err := cmd.CombinedOutput()
			calls, _ := os.ReadFile(log)
			var expected, diagnostic string
			switch mode {
			case "ok", "disabled-target":
				expected = "run\nmount\ninventory\nremove\n"
			case "manager-digest-changed":
				expected, diagnostic = "", "NATIVE_PROFILE_READER_AUTHORITY_INVALID"
			case "leftover-reader":
				expected = "remove\nrun\nmount\ninventory\nremove\n"
			case "mount-failure", "still-slave":
				expected, diagnostic = "run\nmount\nremove\n", "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED"
			case "nested-mount", "writable-mount":
				expected, diagnostic = "run\nremove\n", "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED"
			case "foreign-reader":
				expected, diagnostic = "", "NATIVE_PROFILE_READER_RECOVERY_FAILED"
			case "pid-change":
				expected, diagnostic = "run\nmount\nremove\n", "NATIVE_PROFILE_READER_PRIVATE_MOUNT_FAILED"
			case "proof-failure":
				expected, diagnostic = "run\nmount\ninventory\nremove\n", "NATIVE_PROFILE_READER_INVENTORY_FAILED"
			}
			if string(calls) != expected {
				t.Fatalf("unexpected calls %q, wanted %q; output %s: %v", calls, expected, out, err)
			}
			if diagnostic == "" {
				if err != nil || !strings.Contains(string(out), `"count":0`) {
					t.Fatalf("expected proof: %s: %v", out, err)
				}
			} else if err == nil || !strings.Contains(string(out), diagnostic) || strings.Contains(string(out), `"count":0`) {
				t.Fatalf("expected fail closed (%s): %s: %v", diagnostic, out, err)
			}
			if _, e := os.Stat(state); (mode == "foreign-reader" && e != nil) || (mode != "foreign-reader" && !os.IsNotExist(e)) {
				t.Fatalf("unexpected reader retention: %v", e)
			}
		})
	}
}

// Docker inspect first tries the typed API object (ID), then falls back to
// the raw JSON map (Id). The latter represents absent CapAdd as untyped nil.
// Execute the actual production template, not a hardcoded inspect response.
func TestNativeV2ReaderInspectRawDockerJSON(t *testing.T) {
	const marker = "details=$(docker inspect --type container --format '"
	_, tail, ok := strings.Cut(nativeV2PrivateInventory, marker)
	if !ok {
		t.Fatal("inspect template missing")
	}
	format, _, ok := strings.Cut(tail, "' \"$1\")")
	if !ok {
		t.Fatal("inspect template not delimited")
	}
	funcs := template.FuncMap{"json": func(v any) (string, error) { b, err := json.Marshal(v); return string(b), err }}
	oldFormat := strings.ReplaceAll(format, "{{if .HostConfig.CapAdd}}present{{else}}none{{end}}", "{{len .HostConfig.CapAdd}}")
	for _, tc := range []struct {
		caps     string
		expected string
	}{{"null", "none"}, {"[]", "none"}, {`["SYS_ADMIN"]`, "present"}} {
		t.Run(tc.caps, func(t *testing.T) {
			var raw map[string]any
			fixture := `{"Id":"reader","Name":"/reader","Image":"sha256:image","Config":{"Labels":{"org.nelvi.profile-inventory.operation":"operation","org.nelvi.profile-inventory.daemon":"daemon"},"User":"0:0","Entrypoint":["/bin/sleep"],"Cmd":["120"]},"HostConfig":{"Privileged":false,"ReadonlyRootfs":true,"NetworkMode":"none","CapDrop":["ALL"],"CapAdd":` + tc.caps + `,"SecurityOpt":["no-new-privileges=true"],"AutoRemove":true},"Mounts":[{"Type":"volume","Name":"volume","Source":"/var/lib/docker/volumes/volume/_data","Destination":"/var/lib/nelvi/native","RW":false,"Mode":"z","Propagation":""}]}`
			if err := json.Unmarshal([]byte(fixture), &raw); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := template.Must(template.New("inspect").Funcs(funcs).Option("missingkey=error").Parse(format)).Execute(&out, raw); err != nil {
				t.Fatal(err)
			}
			expected := "reader|/reader|sha256:image|operation|daemon\nfalse|true|none|0:0|[\"ALL\"]|" + tc.expected + "|[\"no-new-privileges=true\"]|true|[\"/bin/sleep\"]|[\"120\"]\n1|volume|volume|/var/lib/docker/volumes/volume/_data|/var/lib/nelvi/native|false"
			if out.String() != expected {
				t.Fatalf("inspect output: %q", out.String())
			}
			if tc.caps == "null" {
				out.Reset()
				if err := template.Must(template.New("old").Funcs(funcs).Option("missingkey=error").Parse(oldFormat)).Execute(&out, raw); err == nil {
					t.Fatal("old template must reject null with len")
				}
			}
		})
	}
}

// Obsolete DEV container policies must not be accepted by production updates,
// even when the previous writer is pinned and stopped.
func TestNativeV2RejectsObsoleteProductionRuntimePolicy(t *testing.T) {
	_, j, _ := reconciliationFixture(t)
	old := *j.NativeV2Mounts.Staged
	old.Candidates.Release = "26.11.0.2611306"
	old.Active, old.GatewayReader = true, true
	p := old.Candidates
	image := p.Images[0]
	labels := nativeV2VolumeLabels(j.InstanceID, image.Component)
	labels["org.nelvi.native.p2-source"] = image.SourceSHA256
	labels["org.nelvi.native.v2-source"] = image.SourceSHA256
	labels["org.nelvi.version"] = p.Release
	entry := []string{"/bin/bash", "/usr/local/bin/nelvi-native-system-start"}
	env := []string{"PATH=/bin"}
	h := map[string]any{"NetworkMode": "none", "CgroupnsMode": "private", "IpcMode": "private", "ReadonlyRootfs": true, "CapDrop": []string{"ALL"}, "CapAdd": sandbox.ManagerCapabilities(), "SecurityOpt": engine.SeccompOptions(sandbox.ManagerPreDiskQuotaSeccomp()), "Memory": 512 << 20, "NanoCpus": 1000000000, "PidsLimit": 128, "RestartPolicy": map[string]string{"Name": "unless-stopped"}, "Tmpfs": map[string]string{"/run": "rw,nosuid,nodev,noexec,mode=0700"}}
	state := map[string]any{"Status": "running", "Running": true}
	mounts := []engine.Mount{{Type: "volume", Name: old.RuntimeVolume, Destination: "/var/lib/nelvi/native", RW: true}, {Type: "volume", Name: old.ControlVolume, Destination: "/run/nelvi-native-control", RW: true}, {Type: "volume", Name: old.GatewayVolume, Destination: "/run/nelvi-native-gateway"}}
	asJSON := func(v any) (string, error) { b, e := json.Marshal(v); return string(b), e }
	run := func(a ...string) (string, error) {
		switch a[0] {
		case "ps":
			// The strict mount verification must reject the old runtime
			// before moving on to the gateway inventory.
			return old.RuntimeContainer, nil
		case "image":
			return asJSON([]any{map[string]any{"Id": image.ImageID, "Os": "linux", "Architecture": p.Architecture, "Config": map[string]any{"Labels": labels, "Entrypoint": entry, "Env": env}}})
		case "inspect":
			return asJSON([]any{map[string]any{"Id": old.RuntimeContainer, "Name": "/" + old.RuntimeVolume, "Image": image.ImageID, "State": state, "Config": map[string]any{"Image": image.ImageID, "Env": env, "Entrypoint": entry, "Labels": labels, "Healthcheck": map[string]any{"Test": []string{"CMD-SHELL", "test -f /run/nelvi-native-ready"}}}, "Mounts": mounts, "HostConfig": h}})
		default:
			t.Fatalf("unexpected command %v", a)
			return "", nil
		}
	}
	if e := verifyNativeV2Writer(run, p, old, 0, old.RuntimeContainer); e == nil {
		t.Fatal("obsolete policy accepted during planning")
	}
	if e := verifyNativeV2MountWriters(run, nativeV2PlanFor(old)); e == nil || !strings.Contains(e.Error(), "P2_CONTAINER_POLICY_MISMATCH") {
		t.Fatalf("strict activation mount check did not reject old policy: %v", e)
	}
	state["Running"], state["Status"] = false, "exited"
	if e := verifyNativeV2Writer(run, p, old, 0, old.RuntimeContainer, true); e == nil {
		t.Fatal("obsolete policy accepted during stopped cutover")
	}
}
