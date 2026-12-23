package instances

import (
	"encoding/json"
	"fmt"
	"nelvi.host/internal/hostpath"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Legacy struct {
	DockerProject string `json:"dockerProject"`
}
type Instance struct {
	Schema          string               `json:"schema"`
	ID              string               `json:"id"`
	Engine          string               `json:"engine"`
	Status          string               `json:"status"`
	ActiveRelease   *string              `json:"activeRelease"`
	SelectedRelease string               `json:"selectedRelease,omitempty"`
	BuildMode       string               `json:"buildMode,omitempty"`
	DockerProject   string               `json:"dockerProject,omitempty"`
	Legacy          *Legacy              `json:"legacy,omitempty"`
	Configuration   *SystemConfiguration `json:"configuration,omitempty"`
}
type Registry struct{ Home string }

func (r Registry) Dir(id string) (string, error) {
	if err := hostpath.ValidateID(id); err != nil {
		return "", err
	}
	base := filepath.Join(r.Home, "instances", id)
	if err := hostpath.NoSymlinkPath(base); err != nil {
		return "", err
	}
	return base, nil
}
func (r Registry) Read(id string) (Instance, error) {
	dir, err := r.Dir(id)
	if err != nil {
		return Instance{}, err
	}
	f := filepath.Join(dir, "config", "instance.json")
	b, err := hostpath.SafeFile(f)
	if err != nil {
		return Instance{}, err
	}
	var v Instance
	if err := json.Unmarshal(b, &v); err != nil {
		return Instance{}, err
	}
	if v.Schema != "nelvi.host-instance/v1" || v.ID != id || (v.Engine != "dind") {
		return Instance{}, fmt.Errorf("invalid instance registry contract")
	}
	if v.BuildMode != "" && v.BuildMode != "MAIN" && v.BuildMode != "DEV" {
		return Instance{}, fmt.Errorf("invalid instance build mode")
	}
	if v.Configuration != nil {
		if err := v.Configuration.Validate(); err != nil {
			return Instance{}, err
		}
	}
	if _, err := v.Project(); err != nil {
		return Instance{}, err
	}
	return v, nil
}

var projectPattern = regexp.MustCompile(`^nelvi-[a-z][a-z0-9-]{0,59}$`)

func (v Instance) Project() (string, error) {
	p := v.DockerProject
	if p == "" {
		p = "nelvi-" + v.ID
	}
	if v.Legacy != nil && v.Legacy.DockerProject != "" && strings.HasPrefix(v.Status, "legacy-") {
		p = v.Legacy.DockerProject
	}
	if p == "nelvi" {
		return p, nil
	}
	if !projectPattern.MatchString(p) || len(p) > 75 {
		return "", fmt.Errorf("invalid Docker project")
	}
	return p, nil
}
func (r Registry) List() ([]Instance, error) {
	base := filepath.Join(r.Home, "instances")
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return []Instance{}, nil
	}
	if err != nil {
		return nil, err
	}
	result := []Instance{}
	for _, e := range entries {
		if !e.IsDir() || hostpath.ValidateID(e.Name()) != nil {
			continue
		}
		v, err := r.Read(e.Name())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		result = append(result, v)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}
func (r Registry) Journal(id string) (map[string]any, error) {
	dir, err := r.Dir(id)
	if err != nil {
		return nil, err
	}
	f := filepath.Join(dir, "maintenance", "host-upgrade.lock", "journal.json")
	b, err := hostpath.SafeFile(f)
	if err != nil {
		return nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	switch obj["schema"] {
	case "nelvi.host-upgrade-journal/v1":
		if obj["instance"] != id {
			return nil, fmt.Errorf("invalid legacy upgrade journal identity")
		}
	case "nelvi.host-update/v2":
		if obj["instanceId"] != id {
			return nil, fmt.Errorf("invalid Go update journal identity")
		}
	default:
		return nil, fmt.Errorf("invalid upgrade recovery journal schema")
	}
	return obj, nil
}
func (r Registry) Locked(id string) (bool, error) {
	dir, err := r.Dir(id)
	if err != nil {
		return false, err
	}
	p := filepath.Join(dir, "maintenance", "host-upgrade.lock")
	s, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
		return true, fmt.Errorf("unsafe upgrade lock")
	}
	if err := hostpath.NoSymlinkPath(p); err != nil {
		return true, err
	}
	if _, err := r.Journal(id); err != nil {
		return true, err
	}
	return true, nil
}
