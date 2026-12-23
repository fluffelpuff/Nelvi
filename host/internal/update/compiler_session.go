package update

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
)

const compilerSessionLabel = "org.nelvi.compiler-session"

var compilerNonce = regexp.MustCompile(`^[0-9a-f]{24}$`)
var compilerFinishedDir = regexp.MustCompile(`^\.(pending|retired)-[0-9a-f]{24}$`)
var compilerCarrierName = regexp.MustCompile(`^nelvi-dind-[a-z][a-z0-9-]{0,59}$`)

// The source-build lock covers both carrier provisioning and inner compilation.
// A durable intent precedes all Docker mutations; only exact recorded resources
// on their original daemon may be retired. No global name-prefix pruning.
type compilerSession struct {
	ID             string `json:"id"`
	OuterDaemon    string `json:"outerDaemon"`
	InnerContainer string `json:"innerContainer,omitempty"`
	InnerDaemon    string `json:"innerDaemon,omitempty"`
}

func lockCompiler(home string) (*os.File, error) {
	dir := filepath.Join(home, "management", "locks")
	if !filepath.IsAbs(home) {
		return nil, errors.New("SOURCE_BUILD_PATHS_MUST_BE_ABSOLUTE")
	}
	if err := hostpath.NoSymlinkPath(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(dir, "source-build.flock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "source-build.flock")
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 {
		f.Close()
		return nil, errors.New("UNSAFE_SOURCE_BUILD_LOCK")
	}
	if err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("SOURCE_BUILD_CONCURRENT: %w", err)
	}
	// Close, rather than explicit unlock: surviving compiler client processes
	// inherit this descriptor and keep the lock until their command exits.
	return f, nil
}
func compilerSessionsDir(home string) string {
	return filepath.Join(home, "management", "compiler-sessions")
}
func (s compilerSession) dir(home string) string {
	return filepath.Join(compilerSessionsDir(home), s.ID)
}
func (s compilerSession) carrier() bool { return s.InnerContainer == "" }
func (s compilerSession) valid() bool {
	return compilerNonce.MatchString(s.ID) && s.OuterDaemon != "" && ((s.carrier() && s.InnerDaemon == "") || (compilerCarrierName.MatchString(s.InnerContainer) && s.InnerDaemon != ""))
}
func (s compilerSession) carrierName() string { return "nelvi-dind-build-" + s.ID }
func (s compilerSession) carrierTag() string  { return "nelvi-dind-compiler:temp-" + s.ID }
func (s compilerSession) buildName() string   { return "nelvi-host-build-" + s.ID }
func (s compilerSession) buildTag() string    { return "nelvi-host-compiler:temp-" + s.ID }
func (s compilerSession) remote() string      { return "/nelvi-source-" + s.ID }
func syncCompilerDir(path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}

func beginCompilerSession(home, outerDaemon, innerContainer, innerDaemon string) (compilerSession, error) {
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return compilerSession{}, err
	}
	s := compilerSession{hex.EncodeToString(nonce[:]), outerDaemon, innerContainer, innerDaemon}
	if !s.valid() {
		return s, errors.New("COMPILER_SESSION_INVALID")
	}
	parent := compilerSessionsDir(home)
	if err := hostpath.NoSymlinkPath(parent); err != nil {
		return s, err
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		return s, err
	}
	pending := filepath.Join(parent, ".pending-"+s.ID)
	if err := os.Mkdir(pending, 0700); err != nil {
		return s, err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return s, err
	}
	f, err := os.OpenFile(filepath.Join(pending, "session.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return s, err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return s, err
	}
	if err = syncCompilerDir(pending); err != nil {
		return s, err
	}
	if err = os.Rename(pending, s.dir(home)); err != nil {
		return s, err
	}
	return s, syncCompilerDir(parent)
}

// Never delete a same-named foreign object. Label and exact name/tag must
// both match the durable nonce, and removal uses the immutable container ID.
func retireCompilerObjects(ctx context.Context, run func(context.Context, ...string) (string, error), check func(context.Context) error, name, tag, id string, anonymousVolumes bool) error {
	if err := check(ctx); err != nil {
		return err
	}
	label := compilerSessionLabel + "=" + id
	ids, err := run(ctx, "ps", "-aq", "--no-trunc", "--filter", "name=^/"+name+"$", "--filter", "label="+label, "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	if ids != "" {
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(ids) {
			return errors.New("COMPILER_CLEANUP_CONTAINER_IDENTITY_INVALID")
		}
		if err = check(ctx); err != nil {
			return err
		}
		args := []string{"rm", "-f"}
		if anonymousVolumes {
			args = append(args, "-v")
		}
		args = append(args, ids)
		if _, err = run(ctx, args...); err != nil {
			return err
		}
	}
	images, err := run(ctx, "image", "ls", "--no-trunc", "--filter", "reference="+tag, "--filter", "label="+label, "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	if images != "" {
		if strings.ContainsAny(images, " \r\n\t") || !regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(images) {
			return errors.New("COMPILER_CLEANUP_IMAGE_IDENTITY_INVALID")
		}
		if err = check(ctx); err != nil {
			return err
		}
		if _, err = run(ctx, "image", "rm", "--no-prune", tag); err != nil {
			return err
		}
	}
	return nil
}
func (s compilerSession) retire(ctx context.Context, home string, outer engine.Client) error {
	if !s.valid() {
		return errors.New("COMPILER_SESSION_INVALID")
	}
	outer.InnerContainer = ""
	checkOuter := func(c context.Context) error {
		v, e := outer.DaemonHost(c)
		if e != nil {
			return e
		}
		if v != s.OuterDaemon {
			return errors.New("COMPILER_CLEANUP_DAEMON_CHANGED")
		}
		return nil
	}
	if s.carrier() {
		if err := retireCompilerObjects(ctx, outer.RunHost, checkOuter, s.carrierName(), s.carrierTag(), s.ID, true); err != nil {
			return err
		}
	} else {
		inner := outer
		inner.InnerContainer = s.InnerContainer
		checkInner := func(c context.Context) error {
			if e := checkOuter(c); e != nil {
				return e
			}
			v, e := inner.Daemon(c)
			if e != nil {
				return e
			}
			if v != s.InnerDaemon {
				return errors.New("COMPILER_CLEANUP_INNER_DAEMON_CHANGED")
			}
			return nil
		}
		if err := checkInner(ctx); err != nil {
			return err
		}
		// The transfer directory may not have been created before a crash.
		// Create the private lock directory if absent, never follow a link.
		outer.Timeout = 2 * time.Minute
		if _, err := outer.RunHost(ctx, "exec", s.InnerContainer, "sh", "-ec", `test "$(docker info --format '{{.ID}}')" = "$1"; if [ ! -e "$2" ]; then mkdir -m 700 "$2"; fi; test -d "$2" && test ! -L "$2" && test ! -L "$2/.compiler.flock"`, "nelvi-compiler-retire", s.InnerDaemon, s.remote()); err != nil {
			return err
		}
		lockedRun := func(c context.Context, args ...string) (string, error) {
			prefix := []string{"exec", s.InnerContainer, "flock", "-x", "-w", "30", s.remote() + "/.compiler.flock", "sh", "-ec", `test "$(docker info --format '{{.ID}}')" = "$1"; shift; exec docker "$@"`, "nelvi-compiler-retire", s.InnerDaemon}
			return outer.RunHost(c, append(prefix, args...)...)
		}
		if err := retireCompilerObjects(ctx, lockedRun, checkInner, s.buildName(), s.buildTag(), s.ID, false); err != nil {
			return err
		}
		if err := checkInner(ctx); err != nil {
			return err
		}
		if _, err := outer.RunHost(ctx, "exec", s.InnerContainer, "flock", "-x", "-w", "30", s.remote()+"/.compiler.flock", "sh", "-ec", `test "$(docker info --format '{{.ID}}')" = "$1"; rm -rf -- "$2"`, "nelvi-compiler-retire", s.InnerDaemon, s.remote()); err != nil {
			return err
		}
	}
	if err := hostpath.NoSymlinkPath(s.dir(home)); err != nil {
		return err
	}
	parent := compilerSessionsDir(home)
	retired := filepath.Join(parent, ".retired-"+s.ID)
	if err := os.Rename(s.dir(home), retired); err != nil {
		return err
	}
	if err := syncCompilerDir(parent); err != nil {
		return err
	}
	if err := os.RemoveAll(retired); err != nil {
		return err
	}
	return syncCompilerDir(parent)
}

// Retry only sessions in the selected daemon/instance. An unavailable or
// replaced daemon keeps its evidence; it never authorizes foreign deletion.
func recoverCompilerSessions(ctx context.Context, home string, cli engine.Client, outerDaemon, innerDaemon string) error {
	parent := compilerSessionsDir(home)
	if err := hostpath.NoSymlinkPath(parent); err != nil {
		return err
	}
	entries, err := os.ReadDir(parent)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	recoveredInner := false
	for _, entry := range entries {
		if entry.IsDir() && compilerFinishedDir.MatchString(entry.Name()) {
			// Pending directories have never authorized a Docker mutation;
			// retired directories have already completed Docker cleanup.
			if err := os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				return err
			}
			if err := syncCompilerDir(parent); err != nil {
				return err
			}
			continue
		}
		if !entry.IsDir() || !compilerNonce.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		raw, e := hostpath.SafeFile(filepath.Join(dir, "session.json"))
		if e != nil {
			return fmt.Errorf("COMPILER_RECOVERY_EVIDENCE: %w", e)
		}
		var s compilerSession
		if json.Unmarshal(raw, &s) != nil || !s.valid() || s.ID != entry.Name() {
			return errors.New("COMPILER_RECOVERY_EVIDENCE_INVALID")
		}
		if s.OuterDaemon != outerDaemon || (!s.carrier() && (s.InnerContainer != cli.InnerContainer || s.InnerDaemon != innerDaemon)) {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 3*time.Minute)
		e = s.retire(c, home, cli)
		cancel()
		if e != nil {
			return fmt.Errorf("COMPILER_RECOVERY_%s: %w", s.ID, e)
		}
		recoveredInner = recoveredInner || !s.carrier()
	}
	if recoveredInner {
		return retireSourceCompilerCache(ctx, home, cli, innerDaemon)
	}
	return nil
}

// RecoverSourceCompiler is called even if an immutable artifact already exists
// and compilation will be skipped. Instance selection has been verified by
// the existing ForInstance authority, or only outer carrier sessions are read.
func RecoverSourceCompiler(ctx context.Context, home string, cli engine.Client) error {
	if _, err := os.Stat(compilerSessionsDir(home)); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	lock, err := lockCompiler(home)
	if err != nil {
		return err
	}
	defer lock.Close()
	outerDaemon, err := cli.DaemonHost(ctx)
	if err != nil {
		return err
	}
	innerDaemon := ""
	if cli.InnerContainer != "" {
		innerDaemon, err = cli.Daemon(ctx)
		if err != nil {
			return err
		}
	}
	return recoverCompilerSessions(ctx, home, cli, outerDaemon, innerDaemon)
}

// Keep the existing instance-owned cache retirement authority. An open
// durable update may still pin prepared inputs; do not prune in that case.
func retireSourceCompilerCache(ctx context.Context, home string, cli engine.Client, daemon string) error {
	if cli.InnerContainer == "" || daemon == "" {
		return errors.New("COMPILER_CACHE_DAEMON_INVALID")
	}
	pins, err := openRetentionPins(instances.Registry{Home: home})
	if err != nil {
		return err
	}
	if len(pins.instances) != 0 {
		return nil
	}
	actual, err := cli.Daemon(ctx)
	if err != nil {
		return err
	}
	if actual != daemon {
		return errors.New("COMPILER_CACHE_DAEMON_CHANGED")
	}
	cli.Timeout = 3 * time.Minute
	_, err = cli.RunHost(ctx, "exec", cli.InnerContainer, "sh", "-ec", retireInnerCacheScript, "nelvi-retention-cache", daemon)
	return err
}
