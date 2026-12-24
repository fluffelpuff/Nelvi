package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
)

// NexaFile is one file of a Nexa release with its SHA-256 from the release's own SHA256SUMS.
type NexaFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

type nexaRelease struct {
	Schema     int        `json:"schema"`
	Repository string     `json:"repository"`
	Tag        string     `json:"tag"`
	Version    string     `json:"version"`
	Files      []NexaFile `json:"files"`
}

// NexaUpdate reports what ./nelvi.sh update-nexa did: the old and new version and every checksum it wrote.
type NexaUpdate struct {
	From    string     `json:"from"`
	To      string     `json:"to"`
	Changed bool       `json:"changed"`
	Files   []NexaFile `json:"files"`
}

var (
	nexaRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	nexaVersionPattern    = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
	nexaSumLine           = regexp.MustCompile(`^([0-9a-f]{64})\s+\*?(\S+)$`)
	// The GitHub endpoints; tests replace them with a local server.
	nexaAPIBase      = "https://api.github.com"
	nexaDownloadBase = "https://github.com"
	nexaHTTP         = &http.Client{Timeout: 2 * time.Minute}
)

// The npm packages pinned next to the compiler, by the stem of their release file.
var nexaPackages = []struct{ stem, dependency string }{{"nexa-web", "@nexa/web"}, {"nexa-angular", "@nexa/angular"}}

func (r nexaRelease) fileNames() []string {
	return []string{
		fmt.Sprintf("nexa-%s-x86_64-unknown-linux-gnu.tar.gz", r.Version),
		fmt.Sprintf("nexa-%s-aarch64-unknown-linux-gnu.tar.gz", r.Version),
		fmt.Sprintf("nexa-web-%s.tgz", r.Version),
		fmt.Sprintf("nexa-angular-%s.tgz", r.Version),
	}
}

func (r nexaRelease) downloadURL(name string) string {
	return "https://github.com/" + r.Repository + "/releases/download/" + r.Tag + "/" + name
}

// UpdateNexa takes the newest release of the Nexa repository named in src/nexa-release.json.
// The checksums come from that release's own SHA256SUMS. On a copy of
// the source tree, inside the temporary compiler carrier, it locks the npm packages, installs
// the new compiler and runs check:nexa, which compiles every application and example. Only
// then are package-lock.json, package.json and nexa-release.json written; nothing changes
// when any step fails. Running it again after an interruption starts over.
func UpdateNexa(ctx context.Context, root, home, architecture, dockerContext string) (NexaUpdate, error) {
	var result NexaUpdate
	if !filepath.IsAbs(root) || !filepath.IsAbs(home) || hostpath.NoSymlinkPath(root) != nil || hostpath.NoSymlinkPath(home) != nil {
		return result, errors.New("SOURCE_BUILD_PATHS_INVALID")
	}
	if architecture != "amd64" && architecture != "arm64" {
		return result, errors.New("INVALID_SOURCE_BUILD_TARGET")
	}
	source := filepath.Join(root, "src")
	releasePath, packagePath, lockPath := filepath.Join(source, "nexa-release.json"), filepath.Join(source, "package.json"), filepath.Join(source, "package-lock.json")
	raw, err := hostpath.SafeFile(releasePath)
	if err != nil {
		return result, err
	}
	current, err := parseNexaRelease(raw)
	if err != nil {
		return result, err
	}
	pkg, err := hostpath.SafeFile(packagePath)
	if err != nil {
		return result, err
	}
	if _, err = hostpath.SafeFile(lockPath); err != nil {
		return result, err
	}
	next, err := latestNexaRelease(ctx, current.Repository)
	if err != nil {
		return result, err
	}
	result = NexaUpdate{From: current.Version, To: next.Version, Files: next.Files}
	if next.Tag == current.Tag && nexaPackagesPinned(pkg, next) {
		return result, nil
	}
	nextRelease := next.encode()
	nextPackage, err := pinNexaPackages(pkg, next)
	if err != nil {
		return result, err
	}
	version, err := hostpath.SafeFile(filepath.Join(root, "VERSION"))
	if err != nil {
		return result, err
	}
	nextLock, err := withCompilerCarrier(ctx, root, home, strings.TrimSpace(string(version)), dockerContext, nil, func(cli engine.Client, daemon string, session compilerSession, lock *os.File) ([]byte, error) {
		return checkNexaUpdate(ctx, root, home, architecture, cli, daemon, session, lock, next, nextRelease, nextPackage)
	})
	if err != nil {
		return result, err
	}
	// The release file last: until it is written, a new run sees the old release and starts over.
	for _, f := range []struct {
		path string
		data []byte
	}{{lockPath, nextLock}, {packagePath, nextPackage}, {releasePath, nextRelease}} {
		if err = replaceFile(f.path, f.data); err != nil {
			return result, err
		}
	}
	result.Changed = true
	return result, nil
}

// encode writes the release file in its usual layout: one line per file.
func (r nexaRelease) encode() []byte {
	text := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var out strings.Builder
	fmt.Fprintf(&out, "{\n  \"schema\": %d,\n  \"repository\": %s,\n  \"tag\": %s,\n  \"version\": %s,\n  \"files\": [\n", r.Schema, text(r.Repository), text(r.Tag), text(r.Version))
	for i, f := range r.Files {
		separator := ","
		if i == len(r.Files)-1 {
			separator = ""
		}
		fmt.Fprintf(&out, "    { \"name\": %s, \"sha256\": %s }%s\n", text(f.Name), text(f.SHA256), separator)
	}
	out.WriteString("  ]\n}\n")
	return []byte(out.String())
}

// nexaTagMatches reports whether a release tag belongs to the version in its file
// names: the tag is v<version>, or v<version>-<label> for a version without a label
// of its own. Nexa keeps 1.0.0 during its beta and names only the tag, so
// v1.0.0-beta.2 publishes nexa-1.0.0-… files; Tag and checksums tell the betas apart.
func nexaTagMatches(tag, version string) bool {
	if !nexaVersionPattern.MatchString(version) {
		return false
	}
	if tag == "v"+version {
		return true
	}
	label, ok := strings.CutPrefix(tag, "v"+version+"-")
	return ok && !strings.Contains(version, "-") && nexaVersionPattern.MatchString(version+"-"+label)
}

func parseNexaRelease(raw []byte) (nexaRelease, error) {
	var r nexaRelease
	if err := json.Unmarshal(raw, &r); err != nil {
		return r, fmt.Errorf("NEXA_RELEASE_INVALID: %w", err)
	}
	if r.Schema != 1 || !nexaRepositoryPattern.MatchString(r.Repository) || !nexaTagMatches(r.Tag, r.Version) {
		return r, errors.New("NEXA_RELEASE_INVALID")
	}
	return r, nil
}

func nexaGet(ctx context.Context, url string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "nelvi-host")
	response, err := nexaHTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("NEXA_DOWNLOAD_FAILED: %s: %s", url, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("NEXA_DOWNLOAD_TOO_LARGE: %s", url)
	}
	return body, nil
}

// nexaFilesPublished reports whether the release lists every file Nelvi needs for r.Version.
func nexaFilesPublished(r nexaRelease, digests map[string]string) bool {
	for _, name := range r.fileNames() {
		if _, ok := digests[name]; !ok {
			return false
		}
	}
	return true
}

// latestNexaRelease reads the newest published release and its SHA256SUMS. Nexa publishes
// pre-releases too, so the newest one by publication date counts, drafts excepted.
func latestNexaRelease(ctx context.Context, repository string) (nexaRelease, error) {
	raw, err := nexaGet(ctx, nexaAPIBase+"/repos/"+repository+"/releases?per_page=30", 4<<20)
	if err != nil {
		return nexaRelease{}, err
	}
	var listing []struct {
		Tag       string    `json:"tag_name"`
		Draft     bool      `json:"draft"`
		Published time.Time `json:"published_at"`
		Assets    []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err = json.Unmarshal(raw, &listing); err != nil {
		return nexaRelease{}, fmt.Errorf("NEXA_RELEASE_LIST_INVALID: %w", err)
	}
	newest := -1
	for i, r := range listing {
		if !r.Draft && (newest < 0 || r.Published.After(listing[newest].Published)) {
			newest = i
		}
	}
	if newest < 0 {
		return nexaRelease{}, errors.New("NEXA_RELEASE_NOT_FOUND")
	}
	latest := listing[newest]
	full := strings.TrimPrefix(latest.Tag, "v")
	if !nexaTagMatches(latest.Tag, full) {
		return nexaRelease{}, fmt.Errorf("NEXA_RELEASE_TAG_INVALID: %q", latest.Tag)
	}
	digests := map[string]string{}
	for _, asset := range latest.Assets {
		digests[asset.Name] = asset.Digest
	}
	// The files carry the full version of the tag, or for a labelled tag such as
	// v1.0.0-beta.2 the version without the label (see nexaTagMatches).
	next := nexaRelease{Schema: 1, Repository: repository, Tag: latest.Tag, Version: full}
	if base, _, labelled := strings.Cut(full, "-"); labelled && !nexaFilesPublished(next, digests) {
		if candidate := (nexaRelease{Version: base}); nexaFilesPublished(candidate, digests) {
			next.Version = base
		}
	}
	sumsDigest, ok := digests["SHA256SUMS"]
	if !ok {
		return nexaRelease{}, fmt.Errorf("NEXA_RELEASE_INCOMPLETE: %s has no SHA256SUMS", next.Tag)
	}
	sums, err := nexaGet(ctx, nexaDownloadBase+"/"+repository+"/releases/download/"+next.Tag+"/SHA256SUMS", 64<<10)
	if err != nil {
		return nexaRelease{}, err
	}
	if sumsDigest != "" {
		actual := sha256.Sum256(sums)
		if sumsDigest != "sha256:"+hex.EncodeToString(actual[:]) {
			return nexaRelease{}, errors.New("NEXA_SHA256SUMS_DIGEST_MISMATCH")
		}
	}
	table := map[string]string{}
	for _, line := range strings.Split(string(sums), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		match := nexaSumLine.FindStringSubmatch(line)
		if match == nil {
			return nexaRelease{}, errors.New("NEXA_SHA256SUMS_INVALID")
		}
		table[match[2]] = match[1]
	}
	for _, name := range next.fileNames() {
		sum, listed := table[name]
		if _, published := digests[name]; !listed || !published {
			return nexaRelease{}, fmt.Errorf("NEXA_RELEASE_INCOMPLETE: %s lacks %s", next.Tag, name)
		}
		next.Files = append(next.Files, NexaFile{Name: name, SHA256: sum})
	}
	return next, nil
}

func nexaDependency(dependency string) *regexp.Regexp {
	return regexp.MustCompile(`("` + regexp.QuoteMeta(dependency) + `"\s*:\s*")[^"]*(")`)
}

func nexaPackagesPinned(pkg []byte, r nexaRelease) bool {
	for _, p := range nexaPackages {
		want := `"` + r.downloadURL(p.stem+"-"+r.Version+".tgz") + `"`
		if !bytes.Contains(pkg, []byte(want)) {
			return false
		}
	}
	return true
}

// pinNexaPackages points both npm dependencies at the release files; the rest of package.json stays byte for byte.
func pinNexaPackages(pkg []byte, r nexaRelease) ([]byte, error) {
	out := pkg
	for _, p := range nexaPackages {
		pattern := nexaDependency(p.dependency)
		if len(pattern.FindAllIndex(out, -1)) != 1 {
			return nil, fmt.Errorf("NEXA_PACKAGE_PIN_INVALID: %s", p.dependency)
		}
		out = pattern.ReplaceAll(out, []byte("${1}"+r.downloadURL(p.stem+"-"+r.Version+".tgz")+"${2}"))
	}
	return out, nil
}

// replaceFile writes data next to path and renames it over path, keeping the file mode.
func replaceFile(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("NEXA_TARGET_NOT_REGULAR")
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(name, info.Mode().Perm())
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}

// The commands that prove the new release: lock the npm packages, install them, install the
// compiler from the new release file (checksum verified) and compile every application and example.
const nexaCheckScript = `npm install --package-lock-only --ignore-scripts --no-audit --no-fund
npm ci --no-audit --no-fund
go run -C backend ./cmd/nelvi-nexa-fetch -release "$PWD/nexa-release.json" -out /tmp/nexa
NELVI_NEXAC=/tmp/nexa/nexac npm run check:nexa`

func checkNexaUpdate(ctx context.Context, root, home, architecture string, cli engine.Client, daemon string, session compilerSession, lock *os.File, next nexaRelease, nextRelease, nextPackage []byte) ([]byte, error) {
	if cli.InnerContainer == "" || daemon == "" {
		return nil, errors.New("DIND_REQUIRES_INNER_ENGINE")
	}
	dockerfile, err := hostpath.SafeFile(filepath.Join(root, "docker", "nexa-update", "Dockerfile"))
	if err != nil {
		return nil, fmt.Errorf("MISSING_SOURCE_COMPILER_INPUT: Dockerfile: %w", err)
	}
	temp := filepath.Join(session.dir(home), "workspace")
	if err = os.Mkdir(temp, 0700); err != nil {
		return nil, err
	}
	workspace := filepath.Join(temp, "src")
	if err = copyCompilerSource(ctx, filepath.Join(root, "src"), workspace); err != nil {
		return nil, err
	}
	for name, data := range map[string][]byte{"nexa-release.json": nextRelease, "package.json": nextPackage} {
		if err = os.WriteFile(filepath.Join(workspace, name), data, 0600); err != nil {
			return nil, err
		}
	}
	buildContext := filepath.Join(temp, "nexa-update")
	if err = os.Mkdir(buildContext, 0700); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(buildContext, "Dockerfile"), dockerfile, 0600); err != nil {
		return nil, err
	}
	logDir := filepath.Join(home, "management", "logs")
	if err = hostpath.NoSymlinkPath(logDir); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(logDir, 0700); err != nil {
		return nil, err
	}
	logPath := filepath.Join(logDir, "nexa-update-"+session.ID+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "Nexa update check for %s\n", next.Tag)
	job := carrierJob{ctx: ctx, root: root, cli: cli, daemon: daemon, lock: lock, remote: session.remote(), log: logFile, logPath: logPath}
	remote, name, tag, platform := job.remote, session.buildName(), session.buildTag(), "linux/"+architecture
	if err = job.checkDaemon(ctx); err != nil {
		return nil, err
	}
	if err = job.outer(time.Minute, nil, "exec", cli.InnerContainer, "mkdir", "-m", "700", remote); err != nil {
		return nil, err
	}
	if err = job.outer(15*time.Minute, nil, "cp", "-a", workspace, cli.InnerContainer+":"+remote+"/"); err != nil {
		return nil, err
	}
	if err = job.outer(time.Minute, nil, "cp", buildContext, cli.InnerContainer+":"+remote+"/"); err != nil {
		return nil, err
	}
	if err = job.inner(30*time.Minute, nil, "build", "--platform", platform, "--progress=plain", "--tag", tag, "--label", compilerSessionLabel+"="+session.ID,
		"--file", remote+"/nexa-update/Dockerfile", remote+"/nexa-update"); err != nil {
		return nil, err
	}
	args := []string{"create", "--init", "--name", name, "--platform", platform, "--label", compilerSessionLabel + "=" + session.ID,
		"--security-opt", "no-new-privileges", "--cap-drop=ALL", "--workdir", "/work/src",
		"--env", "HOME=/tmp", "--env", "npm_config_cache=/tmp/npm", "--env", "GOCACHE=/tmp/go-build", "--env", "GOMODCACHE=/tmp/go-mod", "--env", "CGO_ENABLED=0"}
	if runtime.GOOS != "windows" {
		args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
	}
	args = append(args, tag, "sh", "-euc", nexaCheckScript)
	if err = job.inner(time.Minute, nil, args...); err != nil {
		return nil, err
	}
	if err = job.inner(15*time.Minute, nil, "cp", "-a", remote+"/src", name+":/work/"); err != nil {
		return nil, err
	}
	if err = job.inner(45*time.Minute, nil, "start", "-a", name); err != nil {
		return nil, err
	}
	if err = job.exitStatus(name); err != nil {
		return nil, err
	}
	if err = job.inner(time.Minute, nil, "cp", name+":/work/src/package-lock.json", remote+"/package-lock.json"); err != nil {
		return nil, err
	}
	lockCopy := filepath.Join(temp, "package-lock.json")
	if err = job.outer(time.Minute, nil, "cp", cli.InnerContainer+":"+remote+"/package-lock.json", lockCopy); err != nil {
		return nil, err
	}
	if err = job.checkDaemon(ctx); err != nil {
		return nil, err
	}
	return checkedNexaLock(lockCopy, next)
}

// checkedNexaLock accepts the lock file only if it pins both packages to the new release files.
func checkedNexaLock(path string, next nexaRelease) ([]byte, error) {
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Resolved  string `json:"resolved"`
			Integrity string `json:"integrity"`
		} `json:"packages"`
	}
	if err = json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("NEXA_LOCK_INVALID: %w", err)
	}
	for _, p := range nexaPackages {
		entry := lock.Packages["node_modules/"+p.dependency]
		if entry.Resolved != next.downloadURL(p.stem+"-"+next.Version+".tgz") || !strings.HasPrefix(entry.Integrity, "sha512-") {
			return nil, fmt.Errorf("NEXA_LOCK_INVALID: %s", p.dependency)
		}
	}
	return raw, nil
}
