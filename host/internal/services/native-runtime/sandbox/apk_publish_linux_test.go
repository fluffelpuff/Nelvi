package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func publicationFixture(t *testing.T) (string, string, Request, apkWorkspaceBudget) {
	t.Helper()
	root := cacheFixture(t)
	r := fixture()
	var err error
	r.Revision, err = planFixture().RevisionID()
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "stage")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(source, "bin")
	if err := os.Mkdir(bin, 0755); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(bin, "app")
	if err := os.WriteFile(f, []byte("app-content"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f, filepath.Join(bin, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/app", filepath.Join(bin, "link")); err != nil {
		t.Fatal(err)
	}
	testAPKLaunchRoot(t, source)
	err = filepath.WalkDir(source, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		return os.Lchown(p, int(r.Mapping.Base), int(r.Mapping.Base))
	})
	if err != nil {
		t.Skipf("mapped ownership unavailable: %v", err)
	}
	return root, source, r, apkWorkspaceBudget{Bytes: 4096, Inodes: 32}
}
func TestAPKPublicationIntegrity(t *testing.T) {
	root, source, r, budget := publicationFixture(t)
	ctx := context.Background()
	dest, err := apkRevisionDir(root, r, true)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	pub, err := publishAPKTree(ctx, root, r, source, budget, planFixture(), func() error {
		called = true
		if _, e := os.Lstat(dest); !os.IsNotExist(e) {
			t.Fatal("publication visible before release")
		}
		return nil
	})
	if err != nil || !called || pub.Revision != r.Revision || !digest.MatchString(pub.RootDigest) {
		t.Fatal(pub, err)
	}
	if err = verifyAPKPublishedTree(ctx, dest, r.Revision); err != nil {
		t.Fatal(err)
	}
	stored, err := readAPKPublicationRecord(ctx, dest, r.Revision)
	if err != nil || !slices.Equal(stored.Plan.Launcher, planFixture().Launcher) || stored.Plan.ArtifactDigest != planFixture().ArtifactDigest {
		t.Fatalf("published launch plan not recovered: %v", err)
	}
	metadata := filepath.Join(dest, "publication.json")
	original, err := os.ReadFile(metadata)
	if err != nil {
		t.Fatal(err)
	}
	stored.Plan.Launcher = []string{"/usr/bin/foreign"}
	tampered, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(metadata, tampered, 0400); err != nil {
		t.Fatal(err)
	}
	if _, err = readAPKPublicationRecord(ctx, dest, r.Revision); err == nil {
		t.Fatal("tampered launcher accepted")
	}
	if err = os.WriteFile(metadata, original, 0400); err != nil {
		t.Fatal(err)
	}
	if err = verifyAPKPublishedTree(ctx, dest, strings.Repeat("d", 64)); err == nil {
		t.Fatal("wrong revision accepted")
	}
	if _, err = publishAPKTree(ctx, root, r, source, budget, planFixture(), func() error { t.Fatal("duplicate committed"); return nil }); err == nil {
		t.Fatal("revision replaced")
	}
	f := filepath.Join(dest, "rootfs", "bin", "app")
	s, err := os.Stat(f)
	if err != nil || s.Mode().Perm() != 0555 {
		t.Fatal(s, err)
	}
	alias, err := os.Stat(filepath.Join(dest, "rootfs", "bin", "alias"))
	if err != nil || os.SameFile(s, alias) {
		t.Fatal("hardlink not materialized", err)
	}
	link, err := os.Readlink(filepath.Join(dest, "rootfs", "bin", "link"))
	if err != nil || link != "/bin/app" {
		t.Fatal(link, err)
	}
	if err = os.Chmod(f, 0755); err != nil {
		t.Fatal(err)
	}
	if verifyAPKPublishedTree(ctx, dest, r.Revision) == nil {
		t.Fatal("writable root accepted")
	}
	if err = os.WriteFile(f, []byte("tampered"), 0555); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(f, 0555); err != nil {
		t.Fatal(err)
	}
	if verifyAPKPublishedTree(ctx, dest, r.Revision) == nil {
		t.Fatal("tampered root accepted")
	}
}
func TestAPKPublicationFailures(t *testing.T) {
	for _, tc := range []string{"release", "bytes", "inodes", "foreign", "cancel", "special"} {
		t.Run(tc, func(t *testing.T) {
			root, source, r, budget := publicationFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			release := func() error { return nil }
			switch tc {
			case "release":
				release = func() error { return errors.New("test release failure") }
			case "bytes":
				budget.Bytes = 1
			case "inodes":
				budget.Inodes = 1
			case "foreign":
				if e := os.Chown(filepath.Join(source, "bin", "app"), 0, 0); e != nil {
					t.Fatal(e)
				}
			case "cancel":
				cancel()
			case "special":
				p := filepath.Join(source, "fifo")
				if e := syscall.Mkfifo(p, 0600); e != nil {
					t.Fatal(e)
				}
				if e := os.Chown(p, int(r.Mapping.Base), int(r.Mapping.Base)); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := publishAPKTree(ctx, root, r, source, budget, planFixture(), release); e == nil {
				t.Fatal("invalid root published")
			}
			dest, e := apkRevisionDir(root, r, false)
			if e == nil {
				if _, e = os.Lstat(dest); !os.IsNotExist(e) {
					t.Fatal("failed publication visible", e)
				}
				if dirs, e := filepath.Glob(filepath.Join(filepath.Dir(dest), ".install-*")); e != nil || len(dirs) != 0 {
					t.Fatal("uncommitted copy retained", dirs, e)
				}
			}
		})
	}
}

func TestAPKPublicationNormalizesPrivilegeBits(t *testing.T) {
	root, source, r, budget := publicationFixture(t)
	ctx := context.Background()
	// Prove the canonical publication digest is identical with or without
	// staging-only privileges, including a hardlink and sticky directory.
	app := filepath.Join(source, "bin", "app")
	bin := filepath.Join(source, "bin")
	if err := os.Chmod(bin, 0755|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	baseline, err := apkRootTree(ctx, source, filepath.Join(root, "baseline"), &r.Mapping, budget)
	if err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{
		app: 0755 | os.ModeSetuid | os.ModeSetgid,
		bin: 0755 | os.ModeSetgid | os.ModeSticky,
	} {
		if err = os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if st, e := os.Lstat(path); e != nil || st.Mode()&^os.ModeDir != mode {
			t.Fatal("source bits not present", st, e)
		}
	}
	// No normalization for a mapped tree if not actually creating a copy.
	if _, err = apkRootTree(ctx, source, "", &r.Mapping, budget); err == nil {
		t.Fatal("mapped readback accepted")
	}
	pub, err := publishAPKTree(ctx, root, r, source, budget, planFixture(), func() error { return nil })
	if err != nil || pub.RootDigest != baseline {
		t.Fatal(pub, baseline, err)
	}
	dest, err := apkRevisionDir(root, r, false)
	if err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{
		"bin":     os.ModeDir | os.ModeSticky | 0555,
		"bin/app": 0555, "bin/alias": 0555,
	} {
		path := filepath.Join(dest, "rootfs", name)
		st, e := os.Lstat(path)
		if e != nil || st.Mode() != mode {
			t.Fatal(name, st, e)
		}
		if e = noAPKXattrs(path); e != nil {
			t.Fatal(e)
		}
	}
	if st, e := os.Lstat(app); e != nil || st.Mode() != 0755|os.ModeSetuid|os.ModeSetgid {
		t.Fatal("staging source was modified", st, e)
	}
	if err = verifyAPKPublishedTree(ctx, dest, r.Revision); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path string
		bit  os.FileMode
	}{
		{"bin/app", os.ModeSetuid}, {"bin/app", os.ModeSetgid}, {"bin", os.ModeSetgid},
	} {
		path := filepath.Join(dest, "rootfs", test.path)
		st, e := os.Lstat(path)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.Chmod(path, st.Mode()|test.bit); e != nil {
			t.Fatal(e)
		}
		e = verifyAPKPublishedTree(ctx, dest, r.Revision)
		if e == nil || !slices.Contains(apkDiagnosticCodes(e), "P4_ROOT_PRIVILEGE_BITS") || !strings.Contains(e.Error(), test.path) {
			t.Fatal("privileged published root accepted or lost diagnostic", e)
		}
		if e = os.Chmod(path, st.Mode()); e != nil {
			t.Fatal(e)
		}
	}
}

func TestAPKPublicationFailureDiagnosticIsPrivateAndBounded(t *testing.T) {
	l, r := lifecycleFixture(t)
	id := r.Status.Binding.Session
	for _, cause := range []error{
		fmt.Errorf("P4_ROOT_PRIVILEGE_BITS: entry=%q", "usr/lib/dbus\nforged log"),
		fmt.Errorf("P4_ROOT_PRIVILEGE_BITS: entry=%q", strings.Repeat("x", rawDiagnosticLimit*2)),
	} {
		if err := recordAPKPublicationFailure(l.root, id, cause); err != nil {
			t.Fatal(err)
		}
		if got := apkDiagnosticCodes(cause); !slices.Equal(got, []string{"P4_ROOT_PRIVILEGE_BITS"}) {
			t.Fatal("raw path escaped fixed code transport", got)
		}
	}
	paths, err := filepath.Glob(filepath.Join(l.root, "sessions", ".diagnostics", id+"-apk-publish-*-create.log"))
	if err != nil || len(paths) != 2 {
		t.Fatal(paths, err)
	}
	var escaped, truncated bool
	for _, path := range paths {
		if err = checkRawDiagnostic(path); err != nil {
			t.Fatal(err)
		}
		raw, e := os.ReadFile(path)
		if e != nil || len(raw) > rawDiagnosticLimit || strings.Contains(string(raw), "\nforged log") {
			t.Fatal("unsafe publication evidence", e)
		}
		escaped = escaped || strings.Contains(string(raw), "usr/lib/dbus")
		truncated = truncated || strings.Contains(string(raw), "diagnostic truncated")
	}
	if !escaped || !truncated {
		t.Fatal("missing diagnostic evidence")
	}
}
func TestAPKWorkerExitStatus(t *testing.T) {
	c := exec.Command("/bin/sh", "-c", "exit 7")
	if e := c.Start(); e != nil {
		t.Fatal(e)
	}
	defer c.Process.Release()
	if e := checkAPKWorkerChild(c.Process.Pid); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	status, e := waitAPKWorker(ctx, c.Process.Pid)
	if e != nil || !status.Exited() || status.ExitStatus() != 7 {
		t.Fatal(status, e)
	}
}
func TestAPKAcquisitionPinnedCache(t *testing.T) {
	root := cacheFixture(t)
	p := planFixture()
	blob := "pinned"
	id := hashAPK(blob)
	p.Repositories[0].IndexDigest = id
	p.Repositories[0].Keys[0].Digest = id
	for i := range p.Packages {
		p.Packages[i].Digest = id
	}
	trust := apkTrust{artifact: p.ArtifactDigest, base: p.RuntimeBaseDigest, app: p.App, arch: p.Architecture, distribution: p.Distribution, keys: map[string][]APKKey{"main": p.Repositories[0].Keys}}
	ctx := context.Background()
	calls := 0
	src := func(_ context.Context, got string) (io.ReadCloser, error) {
		calls++
		if got != id {
			t.Fatal(got)
		}
		return io.NopCloser(strings.NewReader(blob)), nil
	}
	if e := acquireAPKInputs(ctx, root, p, apkTrust{}, 1024, src); e == nil || calls != 0 {
		t.Fatal("unapproved acquisition", e, calls)
	}
	if e := acquireAPKInputs(ctx, root, p, trust, 1024, nil); e == nil {
		t.Fatal("missing source accepted")
	}
	if e := acquireAPKInputs(ctx, root, p, trust, 1024, src); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	if e := acquireAPKInputs(ctx, root, p, trust, 1024, nil); e != nil {
		t.Fatal(e)
	}
	if e := acquireAPKInputs(ctx, root, p, trust, 1, nil); e == nil {
		t.Fatal("budget ignored")
	}
}
func waitAPKWorker(ctx context.Context, pid int) (syscall.WaitStatus, error) {
	var status syscall.WaitStatus
	for {
		got, err := syscall.Wait4(pid, &status, syscall.WNOHANG, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return status, err
		}
		if got == pid {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func TestAPKPublicationRejectsMissingGraphicalBootstrap(t *testing.T) {
	root, source, r, budget := publicationFixture(t)
	if err := os.Remove(filepath.Join(source, "bin/bash")); err != nil {
		t.Fatal(err)
	}
	dest, err := apkRevisionDir(root, r, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = publishAPKTree(context.Background(), root, r, source, budget, planFixture(), func() error { t.Error("incomplete graphical root committed"); return nil })
	if err == nil || !strings.Contains(err.Error(), "P4_RUNTIME_EXEC_BASH") {
		t.Fatal(err)
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("invalid revision published", err)
	}
}
