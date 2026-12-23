package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nelvi.host/internal/hostpath"
	"nelvi.host/internal/instances"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// FrontendLocationFile is the one nginx file the host writes for the frontend.
// Its name is fixed by the immutable frontend launcher image, which includes it.
const FrontendLocationFile = "nexa-location.conf"

// FrontendLocation is the content of that file and equals
// docker/frontend/nexa-location.conf.
const FrontendLocation = `# Included by the server block of nginx.conf. The Workspace document alone may
# load and run WebAssembly and start the embedded worker (blob:) of the Nexa VM;
# every other response keeps the stricter security-headers.conf.
# The host writes the same text (host/internal/update/cutover.go).
gzip_static on;
location = /index.html {
  add_header X-Content-Type-Options "nosniff" always;
  add_header X-Frame-Options "DENY" always;
  add_header Referrer-Policy "no-referrer" always;
  add_header Cross-Origin-Resource-Policy "same-origin" always;
  add_header Permissions-Policy "camera=(), microphone=(), geolocation=()" always;
  add_header Access-Control-Allow-Origin $nelvi_desktop_origin always;
  add_header Access-Control-Allow-Headers "Authorization, Content-Type, Accept" always;
  add_header Access-Control-Allow-Methods "GET, POST, PUT, PATCH, DELETE, OPTIONS" always;
  add_header Vary Origin always;
  add_header Content-Security-Policy "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; form-action $nelvi_system_ui_form_sources; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob: https:; font-src 'self' data:; media-src 'self' data: blob: https:; connect-src 'self' https: wss:; worker-src 'self' blob:; frame-src $nelvi_system_ui_frame_source" always;
}
`

func hashBytes(v []byte) string { h := sha256.Sum256(v); return hex.EncodeToString(h[:]) }

// CheckCutover is strictly read-only, and refuses missing or foreign runtime
// metadata. No new runtime plan is invented during an upgrade.
// superseded names releases of interrupted updates that may be partly active.
func CheckCutover(reg instances.Registry, id, from, to string, superseded ...string) error {
	inst, err := reg.Read(id)
	if err != nil {
		return err
	}
	if inst.Status != "running" || inst.ActiveRelease == nil || *inst.ActiveRelease != from || inst.SelectedRelease != from || inst.Legacy != nil {
		return errors.New("INSTANCE_NOT_NATIVE_RUNNING_RELEASE")
	}
	if _, err = VerifyRelease(reg.Home, to); err != nil {
		return err
	}
	base, err := reg.Dir(id)
	if err != nil {
		return err
	}
	runtime := filepath.Join(base, "runtime")
	for _, name := range []string{"active-release", FrontendLocationFile, "host-plan.json", "runtime-host.env"} {
		if _, err = hostpath.SafeFile(filepath.Join(runtime, name)); err != nil {
			return fmt.Errorf("RUNTIME_METADATA_INVALID: %s: %w", name, err)
		}
	}
	active, err := hostpath.SafeFile(filepath.Join(runtime, "active-release"))
	if err != nil {
		return err
	}
	present := append([]string{from}, superseded...)
	if !slices.Contains(present, strings.TrimSpace(string(active))) {
		return errors.New("ACTIVE_RELEASE_POINTER_CHANGED")
	}
	link, err := os.Readlink(filepath.Join(runtime, "live-frontend"))
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(present, func(r string) bool { return link == "/nelvi/releases/"+r+"/frontend" }) {
		return errors.New("FRONTEND_POINTER_CHANGED")
	}
	var plan struct {
		Schema             string `json:"schema"`
		Instance           string `json:"instance"`
		Release            string `json:"release"`
		WorkerConfigSHA256 string `json:"workerConfigSha256"`
	}
	raw, err := hostpath.SafeFile(filepath.Join(runtime, "host-plan.json"))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &plan); err != nil {
		return err
	}
	if plan.Schema != "nelvi.host-runtime-plan/v1" || plan.Instance != id || !slices.Contains(present, plan.Release) {
		return errors.New("RUNTIME_PLAN_CHANGED")
	}
	currentWorker, err := hostpath.SafeFile(filepath.Join(runtime, FrontendLocationFile))
	if err != nil {
		return err
	}
	// An interrupted cutover writes this file before the plan.
	if hashBytes(currentWorker) != plan.WorkerConfigSHA256 && len(superseded) == 0 {
		return errors.New("CURRENT_WORKER_CONFIG_TAMPERED")
	}
	var launch struct {
		Schema   string `json:"schema"`
		Instance string `json:"instance"`
		Engine   string `json:"engine"`
		Phase    string `json:"phase"`
		Release  string `json:"release"`
	}
	raw, err = hostpath.SafeFile(filepath.Join(base, "deployment", "launch.json"))
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, &launch) != nil || launch.Schema != "nelvi.host-launch/v1" || launch.Instance != id || launch.Engine != inst.Engine || launch.Phase != "running" || !slices.Contains(present, launch.Release) {
		return errors.New("LAUNCH_RELEASE_MISMATCH")
	}
	return nil
}

// atomicRuntimeFile replaces only an existing regular file and synchronizes
// its parent; all multi-file steps remain protected by the update journal.
func atomicRuntimeFile(path string, body []byte, mode os.FileMode) error {
	if _, err := hostpath.SafeFile(path); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".upgrade-file-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err = f.Write(body); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
func atomicRuntimeLink(path, target, old string) error {
	current, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if current != old && current != target {
		return errors.New("FRONTEND_LINK_TAMPERED")
	}
	if current == target {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".upgrade-link-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	f.Close()
	os.Remove(tmp)
	defer os.Remove(tmp)
	if err = os.Symlink(target, tmp); err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
func updatedJSON(path string, mutation func(map[string]any) error) error {
	return updatedJSONMode(path, 0600, mutation)
}
func updatedJSONMode(path string, mode os.FileMode, mutation func(map[string]any) error) error {
	raw, err := hostpath.SafeFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return errors.New("INVALID_RUNTIME_JSON")
	}
	if err = mutation(doc); err != nil {
		return err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicRuntimeFile(path, append(out, '\n'), mode)
}

// ActivateCutover requires a durable journal and independently checked stopped
// containers (the coordinator supplies those proofs). It is idempotent over
// a PARTIAL cutover, but accepts only exact old/target values for every field.
func ActivateCutover(reg instances.Registry, j DurableJournal) error {
	if j.Schema != journalSchema || (j.Phase != AppStopped && j.PendingStep != FilesActivated) || j.OperationID == "" {
		return errors.New("CUTOVER_NOT_AUTHORIZED")
	}
	if _, err := VerifyRelease(reg.Home, j.TargetRelease); err != nil {
		return err
	}
	base, err := reg.Dir(j.InstanceID)
	if err != nil {
		return err
	}
	rt := filepath.Join(base, "runtime")
	old, newID := j.SourceRelease, j.TargetRelease
	// present lists every release that a file may still name.
	present := append([]string{old, newID}, j.SupersededReleases...)
	// All files are inspected first. A process interruption leaves the journal;
	// resume is allowed to reconcile exactly the same two release identities.
	active, err := hostpath.SafeFile(filepath.Join(rt, "active-release"))
	if err != nil {
		return err
	}
	if !slices.Contains(present, strings.TrimSpace(string(active))) {
		return errors.New("CUTOVER_ACTIVE_RELEASE_TAMPERED")
	}
	link, err := os.Readlink(filepath.Join(rt, "live-frontend"))
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(present, func(r string) bool { return link == "/nelvi/releases/"+r+"/frontend" }) {
		return errors.New("CUTOVER_FRONTEND_TAMPERED")
	}
	if err = atomicRuntimeFile(filepath.Join(rt, FrontendLocationFile), []byte(FrontendLocation), 0444); err != nil {
		return err
	}
	if err = atomicRuntimeLink(filepath.Join(rt, "live-frontend"), "/nelvi/releases/"+newID+"/frontend", link); err != nil {
		return err
	}
	if err = atomicRuntimeFile(filepath.Join(rt, "active-release"), []byte(newID+"\n"), 0444); err != nil {
		return err
	}
	env := filepath.Join(rt, "runtime-host.env")
	current, err := hostpath.SafeFile(env)
	if err != nil {
		return err
	}
	text := string(current)
	if !slices.ContainsFunc(present, func(r string) bool { return strings.Contains(text, "/"+r+"\"") }) {
		return errors.New("RUNTIME_ENGINE_RELEASE_PATH_UNKNOWN")
	}
	for _, r := range present {
		text = strings.ReplaceAll(text, "/"+r+"\"", "/"+newID+"\"")
	}
	if err = atomicRuntimeFile(env, []byte(text), 0600); err != nil {
		return err
	}
	if err = updatedJSONMode(filepath.Join(rt, "host-plan.json"), 0444, func(doc map[string]any) error {
		if doc["schema"] != "nelvi.host-runtime-plan/v1" || doc["instance"] != j.InstanceID {
			return errors.New("RUNTIME_PLAN_TAMPERED")
		}
		if name, _ := doc["release"].(string); !slices.Contains(present, name) {
			return errors.New("RUNTIME_PLAN_RELEASE_CHANGED")
		}
		doc["release"] = newID
		doc["workerConfigSha256"] = hashBytes([]byte(FrontendLocation))
		doc["nativeRuntimeDisabled"] = j.nativeRuntimeDisabled()
		doc["terminalRuntimeDisabled"] = j.TerminalRuntimeDisabled
		if j.NativeImageMount && !j.nativeRuntimeDisabled() {
			doc["managedNativeProvider"] = true
		} else {
			delete(doc, "managedNativeProvider")
		}
		if j.NativeEgressMount && !j.nativeRuntimeDisabled() {
			doc["managedNativeEgress"] = true
		} else {
			delete(doc, "managedNativeEgress")
		}
		if j.NativeV2Target != nil && j.NativeV2Target.Active {
			doc["nativeRuntimeContract"] = "nelvi.native-runtime/v2"
		} else {
			delete(doc, "nativeRuntimeContract")
		}
		doc["lastUpgrade"] = map[string]any{"from": old, "at": time.Now().UTC().Format(time.RFC3339Nano)}
		return nil
	}); err != nil {
		return err
	}
	if err = updatedJSON(filepath.Join(base, "deployment", "launch.json"), func(doc map[string]any) error {
		if doc["schema"] != "nelvi.host-launch/v1" || doc["instance"] != j.InstanceID || doc["engine"] == nil {
			return errors.New("LAUNCH_IDENTITY_CHANGED")
		}
		if name, _ := doc["release"].(string); !slices.Contains(present, name) {
			return errors.New("LAUNCH_RELEASE_CHANGED")
		}
		doc["release"] = newID
		if j.ControllerImageID != "" {
			doc["controllerImageId"] = j.ControllerImageID
		}
		if j.TerminalRuntimeDisabled {
			delete(doc, "terminalImageId")
		} else if j.TerminalImageID != "" {
			doc["terminalImageId"] = j.TerminalImageID
		}
		if j.nativeRuntimeDisabled() {
			delete(doc, "nativeImageID")
		} else if j.NativeRuntimeImageID != "" {
			doc["nativeImageID"] = j.NativeRuntimeImageID
		}
		if j.DinDImageID != "" {
			doc["outerImageId"] = j.DinDImageID
		}
		doc["terminalRuntimeDisabled"] = j.TerminalRuntimeDisabled
		if old != newID {
			doc["previousRelease"] = old
		}
		if p := j.ConfigurationCutover; p != nil {
			doc["adminWorkspace"] = p.Target.AdminWorkspace
			doc["nativeRuntimeDisabled"] = p.Target.NativeRuntimeDisabled
			doc["hostPort"] = p.Target.WorkspacePort
			if p.Target.ComposeEnabled {
				doc["mode"] = "compose"
				doc["composeHostPort"] = p.Target.ComposePort
			} else {
				doc["mode"] = "workspace"
				delete(doc, "composeHostPort")
			}
			if p.Target.ConsumerPort == 0 {
				delete(doc, "consumerHostPort")
			} else {
				doc["consumerHostPort"] = p.Target.ConsumerPort
			}
		}
		if j.NativeV2Reconcile {
			if j.NativeV2Target == nil || j.NativeV2Mounts == nil {
				return errors.New("P11_TARGET_TOPOLOGY_MISSING")
			}
			var existing *NativeV2Topology
			raw, e := json.Marshal(doc["nativeV2Topology"])
			if e != nil || json.Unmarshal(raw, &existing) != nil {
				return errors.New("P11_LAUNCH_TOPOLOGY_INVALID")
			}
			original := j.NativeV2Mounts.Staged
			if !(existing == nil && original == nil) && !sameNativeV2Topology(existing, original) && !sameNativeV2Topology(existing, j.NativeV2Target) {
				return errors.New("P11_LAUNCH_TOPOLOGY_CHANGED")
			}
			doc["nativeV2Topology"] = j.NativeV2Target
		}
		return nil
	}); err != nil {
		return err
	}
	return j.verifyTargetConfiguration(reg)
}

func VerifyCutover(reg instances.Registry, j DurableJournal) error {
	base, err := reg.Dir(j.InstanceID)
	if err != nil {
		return err
	}
	rt := filepath.Join(base, "runtime")
	actual, err := hostpath.SafeFile(filepath.Join(rt, FrontendLocationFile))
	if err != nil {
		return err
	}
	if string(actual) != FrontendLocation {
		return errors.New("TARGET_WORKER_NOT_ACTIVE")
	}
	active, err := hostpath.SafeFile(filepath.Join(rt, "active-release"))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(active)) != j.TargetRelease {
		return errors.New("TARGET_RELEASE_NOT_ACTIVE")
	}
	link, err := os.Readlink(filepath.Join(rt, "live-frontend"))
	if err != nil {
		return err
	}
	if link != "/nelvi/releases/"+j.TargetRelease+"/frontend" {
		return errors.New("TARGET_FRONTEND_LINK_NOT_ACTIVE")
	}
	for _, relative := range []string{"runtime/host-plan.json", "deployment/launch.json"} {
		raw, err := hostpath.SafeFile(filepath.Join(base, relative))
		if err != nil {
			return err
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil || doc["release"] != j.TargetRelease {
			return errors.New("TARGET_RUNTIME_METADATA_NOT_ACTIVE")
		}
		if (doc["terminalRuntimeDisabled"] == true) != j.TerminalRuntimeDisabled {
			return errors.New("TERMINAL_RUNTIME_CUTOVER_MISMATCH")
		}
		if (doc["nativeRuntimeDisabled"] == true) != j.nativeRuntimeDisabled() {
			return errors.New("TARGET_NATIVE_SELECTION_NOT_ACTIVE")
		}
		if relative == "runtime/host-plan.json" && (doc["managedNativeProvider"] == true) != (j.NativeImageMount && !j.nativeRuntimeDisabled()) {
			return errors.New("TARGET_NATIVE_PROVIDER_PLAN_NOT_ACTIVE")
		}
		if relative == "runtime/host-plan.json" && (doc["managedNativeEgress"] == true) != (j.NativeEgressMount && !j.nativeRuntimeDisabled()) {
			return errors.New("TARGET_NATIVE_EGRESS_PLAN_NOT_ACTIVE")
		}
		if relative == "runtime/host-plan.json" && (doc["nativeRuntimeContract"] == "nelvi.native-runtime/v2") != (j.NativeV2Target != nil && j.NativeV2Target.Active) {
			return errors.New("TARGET_NATIVE_V2_PLAN_NOT_ACTIVE")
		}
		if relative == "deployment/launch.json" && j.NativeV2Reconcile {
			var launch struct {
				NativeV2Topology *NativeV2Topology `json:"nativeV2Topology"`
			}
			if json.Unmarshal(raw, &launch) != nil || !sameNativeV2Topology(launch.NativeV2Topology, j.NativeV2Target) {
				return errors.New("P11_TARGET_LAUNCH_TOPOLOGY_CHANGED")
			}
		}
	}
	return j.verifyTargetConfiguration(reg)
}
