package narstore

import (
	"fmt"
	"os"
	"sort"

	"nelvi/internal/nar"
)

// runtimeComponentIndex is an immutable (after construction), validated snapshot.
// It contains package metadata, but intentionally never caches organization or
// user authorization: those decisions remain in the calling request handlers.
type runtimeComponentIndex struct {
	stateFile os.FileInfo
	byID      map[string][]indexedComponent
	byFormat  map[string][]indexedComponent
	visible   []indexedComponent
}

type indexedComponent struct {
	ResolvedComponent
	enabled bool
	view    Component
}

func sameStateFile(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// stateFileInfo includes the missing-state case on a first-run installation.
func (s *Store) stateFileInfo() (os.FileInfo, error) {
	info, err := os.Stat(s.statePath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return info, err
}

// Must hold s.mu. After a state-file replacement (including one made by another
// process), rebuild the whole snapshot. The first read after startup validates
// every artifact, and every successful mutation invalidates the snapshot.
// The per-request steady state is one cheap stat and one map lookup.
func (s *Store) runtimeIndexLocked() (*runtimeComponentIndex, error) {
	stat, err := s.stateFileInfo()
	if err != nil {
		return nil, err
	}
	if s.index != nil && sameStateFile(s.index.stateFile, stat) {
		return s.index, nil
	}
	s.index = nil
	state, err := s.loadState()
	if err != nil {
		return nil, err
	}
	index := &runtimeComponentIndex{
		stateFile: stat,
		byID:      make(map[string][]indexedComponent),
		byFormat:  make(map[string][]indexedComponent),
	}
	for _, installation := range state.Installations {
		checked := s.inspectInstallation(installation)
		if checked.Status == "broken" {
			// Never return a deceptively incomplete app catalog when an enabled
			// installation loses its artifact. A failed catalog request lets the
			// desktop retain its last valid state and surfaces the real failure.
			// Disabled, broken packages may still be diagnosed via List/Get and
			// must not prevent unrelated enabled apps from starting.
			// The same holds for intact packages in a dropped format.
			if installation.Enabled && !checked.outdated {
				return nil, fmt.Errorf("NAR installation %s is broken: %s", installation.ID, checked.Error)
			}
			continue
		}
		for _, component := range checked.Components {
			raw, err := os.ReadFile(s.artifactPath(component.SHA256, extensionForKind(component.Kind)))
			if err != nil {
				return nil, fmt.Errorf("read NAR component %s: %w", component.ID, err)
			}
			document, err := nar.Decode(raw)
			if err != nil {
				return nil, fmt.Errorf("decode NAR component %s: %w", component.ID, err)
			}
			if document.Format != component.Format {
				return nil, fmt.Errorf("NAR component %s has format %s, expected %s", component.ID, document.Format, component.Format)
			}
			if component.Kind == "app" && document.App == nil {
				return nil, fmt.Errorf("NAR component %s is not an app", component.ID)
			}
			view := component
			view.InstallationID = checked.ID
			view.OwnerName = checked.Name
			view.SourceType = checked.SourceType
			if checked.ArtifactKind == "bundle" || checked.Managed {
				view.BundleID = checked.BundleID
			}
			view.Managed = checked.Managed
			view.Enabled = checked.Enabled
			view.Status = checked.Status
			resolved := indexedComponent{
				ResolvedComponent: ResolvedComponent{NativeAPKPublication: checked.nativeAPKPublication(component.ID, component.SHA256), InstalledAt: checked.InstalledAt, Enabled: checked.Enabled, BundleID: checked.BundleID, BundleVersion: checked.Version, Managed: checked.Managed, Component: component, Document: document},
				enabled:           checked.Enabled,
				view:              view,
			}
			index.byID[component.ID] = append(index.byID[component.ID], resolved)
			index.byFormat[document.Format] = append(index.byFormat[document.Format], resolved)
			index.visible = append(index.visible, resolved)
		}
	}
	sort.Slice(index.visible, func(i, j int) bool {
		if index.visible[i].view.InstallationID == index.visible[j].view.InstallationID {
			return index.visible[i].view.ID < index.visible[j].view.ID
		}
		return index.visible[i].view.InstallationID < index.visible[j].view.InstallationID
	})
	for _, items := range index.byFormat {
		sort.Slice(items, func(i, j int) bool { return items[i].Component.ID < items[j].Component.ID })
	}
	// Guard against an external state replacement while we were building.
	after, err := s.stateFileInfo()
	if err != nil {
		return nil, err
	}
	if !sameStateFile(stat, after) {
		return nil, fmt.Errorf("NAR component store state changed during index construction; retry")
	}
	s.index = index
	return index, nil
}

func (index *runtimeComponentIndex) lookup(id string, enabledOnly bool, format string) (indexedComponent, bool) {
	for _, entry := range index.byID[id] {
		if enabledOnly && !entry.enabled {
			continue
		}
		if format != "" && entry.Document.Format != format {
			continue
		}
		return entry, true
	}
	return indexedComponent{}, false
}

func (index *runtimeComponentIndex) list(enabledOnly bool, format, kind string) []ResolvedComponent {
	var out []ResolvedComponent
	for _, entry := range index.byFormat[format] {
		if enabledOnly && !entry.enabled {
			continue
		}
		if entry.Component.Kind != kind && entry.Component.Format != format {
			continue
		}
		out = append(out, entry.ResolvedComponent)
	}
	return out
}

// VerifyRuntimeIntegrity forces explicit revalidation, independent of the
// file-revision check (e.g. after an operator requests an integrity audit).
// Readers after a failed audit do not use the old snapshot.
func (s *Store) VerifyRuntimeIntegrity() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.index = nil
	state, err := s.loadState()
	if err != nil {
		return err
	}
	for _, inst := range state.Installations {
		checked := s.inspectInstallation(inst)
		if checked.Status == "broken" && !checked.outdated {
			return fmt.Errorf("NAR installation %s is broken: %s", inst.ID, checked.Error)
		}
	}
	_, err = s.runtimeIndexLocked()
	return err
}

// componentViews returns API metadata without revalidating content on each
// request. Only filesystem-backed state and package metadata are cached.
func (index *runtimeComponentIndex) componentViews(enabledOnly bool) []Component {
	out := make([]Component, 0, len(index.visible))
	for _, entry := range index.visible {
		if enabledOnly && !entry.enabled {
			continue
		}
		out = append(out, entry.view)
	}
	return out
}
