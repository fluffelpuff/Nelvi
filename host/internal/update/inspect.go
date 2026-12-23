package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var releaseRe = hostpath.ArtifactReleasePattern

type Manifest struct {
	Schema          string                     `json:"schema"`
	Version         string                     `json:"version"`
	ArtifactID      string                     `json:"artifactId,omitempty"`
	Platform        string                     `json:"platform"`
	Architecture    string                     `json:"architecture"`
	ReleaseType     string                     `json:"releaseType,omitempty"`
	BuildMode       string                     `json:"buildMode,omitempty"`
	Implementation  string                     `json:"implementation,omitempty"`
	Deployment      bool                       `json:"deployment,omitempty"`
	Files           map[string]string          `json:"files"`
	Services        map[string]ServiceArtifact `json:"services,omitempty"`
	RuntimeContract string                     `json:"runtimeContract,omitempty"`
	RuntimeLauncher string                     `json:"runtimeLauncher,omitempty"`
}
type Release struct {
	Version        string `json:"version"`
	ArtifactID     string `json:"artifactId"`
	ReleaseType    string `json:"releaseType,omitempty"`
	BuildMode      string `json:"buildMode,omitempty"`
	Implementation string `json:"implementation,omitempty"`
	Verified       bool   `json:"verified"`
	Error          string `json:"error,omitempty"`
}

func VerifyRelease(home, version string) (Manifest, error) {
	return VerifyReleaseAt(filepath.Join(home, "shared", "releases", version), version)
}

func VerifyReleaseAt(base, version string) (Manifest, error) {
	if !releaseRe.MatchString(version) {
		return Manifest{}, fmt.Errorf("invalid release ID")
	}
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return Manifest{}, err
	}
	raw, err := hostpath.SafeFile(filepath.Join(base, "release.json"))
	if err != nil {
		return Manifest{}, err
	}
	var meta Manifest
	if err := json.Unmarshal(raw, &meta); err != nil {
		return Manifest{}, err
	}
	if (meta.Schema != "nelvi.host-release/v1" && meta.Schema != serviceReleaseSchema) || meta.Version != hostpath.ProductVersion(version) || meta.Platform != "linux" || (meta.Architecture != "arm64" && meta.Architecture != "amd64") || len(meta.Files) < 2 {
		return Manifest{}, fmt.Errorf("release manifest invalid")
	}
	if meta.ArtifactID != "" {
		ref, e := ReleaseArtifact(meta.Version, meta.BuildMode)
		if e != nil || ref != version || meta.ArtifactID != ref {
			return Manifest{}, errors.New("RELEASE_ARTIFACT_ID_MISMATCH")
		}
	} else if version != meta.Version {
		return Manifest{}, errors.New("RELEASE_ARTIFACT_ID_MISSING")
	}
	if meta.Schema == serviceReleaseSchema && !meta.Deployment || meta.Schema == "nelvi.host-release/v1" && len(meta.Services) != 0 {
		return Manifest{}, errors.New("RELEASE_SERVICE_CONTRACT_INVALID")
	}
	count := 0
	err = filepath.WalkDir(base, func(p string, e os.DirEntry, eErr error) error {
		if eErr != nil {
			return eErr
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if e.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink within release")
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("unexpected release entry")
		}
		count++
		info, err := e.Info()
		if err != nil {
			return err
		}
		if meta.Deployment && info.Mode().Perm()&0222 != 0 {
			return errors.New("WRITABLE_IMMUTABLE_RELEASE_FILE")
		}
		if rel == "release.json" {
			return nil
		}
		if !safeReleaseRelativePath(filepath.ToSlash(rel)) {
			return errors.New("UNSAFE_RELEASE_RELATIVE_PATH")
		}
		dig, ok := meta.Files[filepath.ToSlash(rel)]
		if !ok {
			return fmt.Errorf("undeclared release file")
		}
		if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(dig) {
			return fmt.Errorf("invalid digest")
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) {
			f.Close()
			return errors.New("RELEASE_FILE_CHANGED_DURING_VERIFICATION")
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if hex.EncodeToString(h.Sum(nil)) != dig {
			return fmt.Errorf("release integrity check failed: %s", rel)
		}
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}
	if count != len(meta.Files)+1 {
		return Manifest{}, fmt.Errorf("release manifest file count mismatch")
	}
	// A signed-off file digest does not prove the frontend belongs to this
	// release. Require an actual HTTP-visible build version descriptor.
	if _, ok := meta.Files["bin/nelvi-core"]; !ok {
		return Manifest{}, errors.New("RELEASE_CORE_MISSING")
	}
	if _, ok := meta.Files["frontend/index.html"]; !ok {
		return Manifest{}, errors.New("RELEASE_FRONTEND_ENTRYPOINT_MISSING")
	}
	if _, ok := meta.Files["frontend/nelvi-frontend-version.json"]; !ok {
		return Manifest{}, errors.New("RELEASE_FRONTEND_VERSION_MISSING")
	}
	hasJS := false
	for rel := range meta.Files {
		if strings.HasPrefix(rel, "frontend/") && strings.HasSuffix(rel, ".js") {
			hasJS = true
		}
	}
	if !hasJS {
		return Manifest{}, errors.New("RELEASE_FRONTEND_CODE_MISSING")
	}
	descriptor, err := readReleaseContract(filepath.Join(base, "frontend", "nelvi-frontend-version.json"), meta.Version, true)
	if err != nil {
		return Manifest{}, err
	}
	if descriptor.ReleaseType != meta.ReleaseType || descriptor.BuildMode != meta.BuildMode || descriptor.Implementation != meta.Implementation {
		return Manifest{}, errors.New("RELEASE_FRONTEND_BUILD_CONTRACT_MISMATCH")
	}
	if err := verifyCoreBuildMode(filepath.Join(base, "bin", "nelvi-core"), meta.BuildMode, meta.Implementation); err != nil {
		return Manifest{}, err
	}
	if meta.Deployment {
		if err := verifyDeploymentManifest(base, meta); err != nil {
			return Manifest{}, err
		}
	}
	if meta.Schema == serviceReleaseSchema {
		if err := verifyServiceArtifacts(base, meta); err != nil {
			return Manifest{}, err
		}
	}
	if meta.RuntimeContract != "" {
		if meta.Schema != serviceReleaseSchema || meta.RuntimeContract != serviceRuntimeContract {
			return Manifest{}, errors.New("RELEASE_RUNTIME_CONTRACT_INVALID")
		}
		if err := verifyServiceRuntimeRelease(base, meta); err != nil {
			return Manifest{}, err
		}
	}
	return meta, nil
}
func ListReleases(home string) ([]Release, error) {
	base := filepath.Join(home, "shared", "releases")
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return []Release{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Release{}
	for _, e := range entries {
		if !e.IsDir() || !releaseRe.MatchString(e.Name()) {
			continue
		}
		meta, err := VerifyRelease(home, e.Name())
		r := Release{Version: hostpath.ProductVersion(e.Name()), ArtifactID: e.Name(), Verified: err == nil, ReleaseType: meta.ReleaseType, BuildMode: meta.BuildMode, Implementation: meta.Implementation}
		if err != nil {
			r.Error = err.Error()
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ArtifactID < out[j].ArtifactID })
	return out, nil
}

type Assessment struct {
	Instance    string `json:"instance"`
	Locked      bool   `json:"locked"`
	OperationID string `json:"operationId,omitempty"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Action      string `json:"action"`
	Warning     string `json:"warning,omitempty"`
}

func Assess(reg instances.Registry, id string) (Assessment, error) {
	v, err := reg.Read(id)
	if err != nil {
		return Assessment{}, err
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return Assessment{}, err
	}
	ret := Assessment{Instance: id, Locked: locked, Action: "none"}
	if !locked {
		return ret, nil
	}
	j, err := reg.Journal(id)
	if err != nil {
		return ret, err
	}
	if j["schema"] == journalSchema {
		goJournal, err := (JournalStore{Registry: reg, InstanceID: id}).Read()
		if err != nil {
			return ret, err
		}
		project, err := v.Project()
		if err != nil {
			return ret, err
		}
		if goJournal.Project != project {
			return ret, fmt.Errorf("Go recovery journal project mismatches instance")
		}
		ret.OperationID = goJournal.OperationID
		ret.From = goJournal.SourceRelease
		ret.To = goJournal.TargetRelease
		ret.Phase = string(goJournal.Phase)
		ret.Action = "resume"
		ret.Warning = "The regular update command resumes this original Go transaction before starting another update; its original proofs remain mandatory."
		return ret, nil
	}
	if j["engine"] != v.Engine {
		return ret, fmt.Errorf("recovery journal engine mismatches instance")
	}
	ret.OperationID, _ = j["operationId"].(string)
	ret.From, _ = j["from"].(string)
	ret.To, _ = j["to"].(string)
	ret.Phase, _ = j["phase"].(string)
	ret.Action = "manual-recovery-required"
	ret.Warning = "Existing unfinished upgrade is locked. Go updater will not overwrite or dismiss the original maintenance journal."
	return ret, nil
}

type Diagnosis struct {
	Schema                    string `json:"schema"`
	Instance                  string `json:"instance"`
	Release                   string `json:"release"`
	DaemonID                  string `json:"daemonId"`
	OwnerVerified             bool   `json:"ownerVerified"`
	ActiveReleaseFile         string `json:"activeReleaseFile"`
	HostFrontendLink          string `json:"hostFrontendLink"`
	ContainerFrontendLink     string `json:"containerFrontendLink"`
	NginxServedVersion        string `json:"nginxServedVersion"`
	ReleaseType               string `json:"releaseType,omitempty"`
	BuildMode                 string `json:"buildMode,omitempty"`
	NginxServedReleaseType    string `json:"nginxServedReleaseType,omitempty"`
	NginxServedBuildMode      string `json:"nginxServedBuildMode,omitempty"`
	Implementation            string `json:"implementation,omitempty"`
	NginxServedImplementation string `json:"nginxServedImplementation,omitempty"`
	Ready                     bool   `json:"ready"`
}

func Diagnose(ctx context.Context, reg instances.Registry, c engine.Client, id string) (Diagnosis, error) {
	inst, err := reg.Read(id)
	if err != nil {
		return Diagnosis{}, err
	}
	own, err := c.Audit(ctx, reg.Home, inst, true)
	if err != nil {
		return Diagnosis{}, err
	}
	base, err := reg.Dir(id)
	if err != nil {
		return Diagnosis{}, err
	}
	d := Diagnosis{Schema: "nelvi.host-frontend-diagnosis/v1", Instance: id, DaemonID: own.DaemonID, OwnerVerified: true}
	if inst.ActiveRelease != nil {
		d.Release = *inst.ActiveRelease
	}
	runtimeDir := filepath.Join(base, "runtime")
	raw, err := hostpath.SafeFile(filepath.Join(runtimeDir, "active-release"))
	if err != nil {
		return d, err
	}
	d.ActiveReleaseFile = strings.TrimSpace(string(raw))
	d.HostFrontendLink, err = os.Readlink(filepath.Join(runtimeDir, "live-frontend"))
	if err != nil {
		return d, err
	}
	var frontendID string
	for _, v := range own.Observed {
		if v.Name == "frontend" {
			frontendID = v.ID
		}
	}
	if frontendID == "" {
		return d, fmt.Errorf("no owned frontend")
	}
	d.ContainerFrontendLink, err = c.Run(ctx, "exec", frontendID, "readlink", "/nelvi/instance/runtime/live-frontend")
	if err != nil {
		return d, err
	}
	rawVersion, err := c.Run(ctx, "exec", frontendID, "wget", "-q", "-O", "-", "http://127.0.0.1:8080/nelvi-frontend-version.json")
	if err != nil {
		return d, fmt.Errorf("frontend HTTP version request failed: %w", err)
	}
	var ver sourceReleaseContract
	if err := json.Unmarshal([]byte(rawVersion), &ver); err != nil {
		return d, fmt.Errorf("invalid frontend HTTP version response")
	}
	d.NginxServedVersion = ver.Version
	d.NginxServedReleaseType = ver.ReleaseType
	d.NginxServedBuildMode = ver.BuildMode
	d.NginxServedImplementation = ver.Implementation
	if d.Release == "" {
		return d, nil
	}
	meta, err := VerifyRelease(reg.Home, d.Release)
	if err != nil {
		return d, err
	}
	d.ReleaseType = meta.ReleaseType
	d.BuildMode = meta.BuildMode
	d.Implementation = meta.Implementation
	buildMatches := meta.VerifyServedBuild([]byte(rawVersion)) == nil
	expected := "/nelvi/releases/" + d.Release + "/frontend"
	d.Ready = buildMatches && d.Release != "" && d.ActiveReleaseFile == d.Release && d.HostFrontendLink == expected && d.ContainerFrontendLink == expected && d.NginxServedVersion == hostpath.ProductVersion(d.Release)
	return d, nil
}

type Plan struct {
	Schema   string   `json:"schema"`
	Instance string   `json:"instance"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Ready    bool     `json:"ready"`
	Blockers []string `json:"blockers"`
	Note     string   `json:"note"`
}

func PlanUpgrade(ctx context.Context, reg instances.Registry, c engine.Client, id, target string) (Plan, error) {
	return planUpgradeConfiguration(ctx, reg, c, id, target, nil, nil)
}

func planUpgradeConfiguration(ctx context.Context, reg instances.Registry, c engine.Client, id, target string, desired *instances.SystemConfiguration, takeover *DurableJournal) (Plan, error) {
	inst, err := reg.Read(id)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Schema: "nelvi.go-offline-update-plan/v1", Instance: id, To: target, Blockers: []string{}, Note: "Read-only plan. No maintenance, Docker or registry mutation."}
	if inst.ActiveRelease != nil {
		p.From = *inst.ActiveRelease
	}
	if inst.Status != "running" {
		p.Blockers = append(p.Blockers, "INSTANCE_NOT_RUNNING")
	}
	locked, err := reg.Locked(id)
	if err != nil {
		return p, err
	}
	if locked && takeover == nil {
		p.Blockers = append(p.Blockers, "UPGRADE_RECOVERY_REQUIRED")
	}
	if !releaseRe.MatchString(target) {
		return p, fmt.Errorf("invalid target release")
	}
	if p.From == target {
		if desired == nil {
			p.Blockers = append(p.Blockers, "SAME_RELEASE")
		} else if cutover, e := planConfigurationCutover(reg, inst, *desired); e != nil || cutover == nil {
			p.Blockers = append(p.Blockers, "SAME_RELEASE_CONFIGURATION_INVALID")
		}
	} else if newer, e := CanApplyRelease(target, p.From); e != nil || !newer {
		p.Blockers = append(p.Blockers, "TARGET_NOT_NEWER")
	}
	targetManifest, targetErr := VerifyRelease(reg.Home, target)
	if targetErr != nil {
		p.Blockers = append(p.Blockers, "RELEASE_NOT_VERIFIED")
	}
	sourceManifest, sourceErr := VerifyRelease(reg.Home, p.From)
	if sourceErr != nil {
		p.Blockers = append(p.Blockers, "SOURCE_RELEASE_NOT_VERIFIED")
	} else if targetErr == nil && targetManifest.Architecture != sourceManifest.Architecture {
		p.Blockers = append(p.Blockers, "CORE_ARCHITECTURE_MISMATCH")
	}
	if _, err := c.Audit(ctx, reg.Home, inst, true); err != nil {
		p.Blockers = append(p.Blockers, "DOCKER_OWNERSHIP_UNVERIFIED")
	}
	if targetErr == nil && targetManifest.RuntimeLauncher != runtimeLauncherV2 {
		p.Blockers = append(p.Blockers, "MANAGED_SERVICE_RUNTIME_RELEASE_REQUIRED")
	}
	if e := CheckCutover(reg, id, p.From, target, supersededReleases(takeover)...); e != nil {
		p.Blockers = append(p.Blockers, "RUNTIME_CUTOVER_NOT_PREPARED")
	}
	p.Ready = len(p.Blockers) == 0
	return p, nil
}

func (m Manifest) artifactRef() string {
	if m.ArtifactID != "" {
		return m.ArtifactID
	}
	return m.Version
}
