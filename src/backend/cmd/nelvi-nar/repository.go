package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nelvi/internal/coreapps/registry"
	"nelvi/internal/distribution"
	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"nelvi/internal/releasebuild"
	"nelvi/internal/systemapps"
)

// Repository builds use the same validated NAR source compiler as the public
// app command. No generated NAPP is an input to a source-only release.
func repositoryCommand(args []string) {
	fs := flag.NewFlagSet("repo-apps", flag.ExitOnError)
	root := fs.String("root", "", "repository src directory")
	core := fs.Bool("core", false, "build Core-owned embedded apps")
	selected := fs.String("distribution", "", "build selected distribution inputs")
	all := fs.Bool("all", false, "build every first-party distribution input for developer checks")
	check := fs.Bool("check", false, "verify existing packages byte-for-byte against source")
	fs.Parse(args)
	if *root == "" || fs.NArg() != 0 || (!*core && *selected == "" && !*all) || (*all && *selected != "") {
		fs.Usage()
		os.Exit(2)
	}
	if err := buildRepositoryApps(*root, *core, *selected, *all, *check); err != nil {
		log.Fatal(err)
	}
}

func buildRepositoryApps(root string, core bool, selected string, all, check bool) error {
	selection, err := releasebuild.Read(root)
	if err != nil {
		return err
	}
	apps := map[string]string{}
	ids := make([]string, 0, len(selection.Apps))
	for id := range selection.Apps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		dir := filepath.Join(root, "apps", selection.Apps[id])
		m, err := narsource.ReadAppManifest(dir)
		if err != nil {
			return fmt.Errorf("release application %s: %w", id, err)
		}
		if m.ID != id || m.Version != selection.Version {
			return fmt.Errorf("release application identity mismatch: %s", id)
		}
		apps[id] = dir
	}
	// Registry ownership stays independent of the selected source implementation.
	// Reject stale transitional catalogs before compiling any embedded Core apps.
	if core {
		if err := systemapps.VerifySelection(selection.Implementation, selection.Version, selection.Apps); err != nil {
			return err
		}
	}
	docs := map[string]*nar.Document{}
	written := map[string]bool{}
	build := func(id, output string) error {
		if written[output] {
			return nil
		}
		dir, ok := apps[id]
		if !ok {
			return fmt.Errorf("missing source for %s", id)
		}
		doc := docs[id]
		if doc == nil {
			var err error
			doc, err = narsource.BuildApp(dir)
			if err != nil {
				return err
			}
			docs[id] = doc
		}
		if err := verifyOrWrite(output, doc, check); err != nil {
			return err
		}
		written[output] = true
		fmt.Printf("%s matches source %s\n", output, id)
		return nil
	}
	if core {
		// Read the same registry used at runtime (the embed file is not needed to
		// build the NAR compiler). These are the only Core-owned package sources.
		for _, id := range registry.IDs() {
			if err := build(id, filepath.Join(root, "backend", "internal", "coreapps", "assets", id+nar.ExtensionApp)); err != nil {
				return err
			}
		}
	}
	if selected == "" && !all {
		return nil
	}
	distRoot := filepath.Join(root, "distributions")
	recipes := []string{selected}
	if all {
		recipes = nil
		es, err := os.ReadDir(distRoot)
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.IsDir() {
				if _, err := os.Stat(filepath.Join(distRoot, e.Name(), "distribution.json")); err == nil {
					recipes = append(recipes, e.Name())
				} else if !os.IsNotExist(err) {
					return err
				}
			}
		}
	}
	for _, name := range recipes {
		if !nar.ValidIdentifier(name) || filepath.Base(name) != name {
			return fmt.Errorf("invalid distribution name %q", name)
		}
		dir := filepath.Join(distRoot, name)
		manifest, err := distribution.Load(dir)
		if err != nil {
			return err
		}
		for _, artifact := range manifest.Artifacts {
			output, _, err := distribution.ArtifactPath(dir, artifact.Path)
			if err != nil {
				return err
			}
			switch filepath.Ext(output) {
			case nar.ExtensionApp:
				id := strings.TrimSuffix(filepath.Base(output), nar.ExtensionApp)
				if err := build(id, output); err != nil {
					return err
				}
			case nar.ExtensionService:
				// The existing opt-in smoke service has a canonical source. Never
				// synthesize a replacement for an unknown package or change its policy.
				if name != "nelvi-phase6-smoke" || artifact.Path != "artifacts/org.nelvi.system-surface-smoke.nservice" {
					return fmt.Errorf("no repository source for %s", artifact.Path)
				}
				doc, err := narsource.BuildService(filepath.Join(root, "examples", "nservice", "system-surface"))
				if err != nil {
					return err
				}
				if err := verifyOrWrite(output, doc, check); err != nil {
					return err
				}
				if all {
					if err := verifyOrWrite(filepath.Join(root, "examples", "nservice", "system-surface", "service-artifacts", filepath.Base(output)), doc, check); err != nil {
						return err
					}
				}
			default:
				return fmt.Errorf("no repository source for %s", artifact.Path)
			}
		}
		// Retired, unselected first-party packages are only needed by existing
		// offline developer contracts, never by the normal production recipe.
		if all {
			ids := []string{"nelvi.admin-center", "nelvi.files", "nelvi.settings"}
			if name != "nelvi-minimal" {
				ids = append(ids, "nelvi.addons", "nelvi.apps", "nelvi.background", "nelvi.compose", "nelvi.music", "nelvi.network", "nelvi.organizations", "nelvi.performance", "nelvi.preview", "nelvi.secrets", "nelvi.users", "nelvi.video")
			}
			for _, id := range ids {
				if _, exists := apps[id]; !exists {
					continue
				}
				if err := build(id, filepath.Join(dir, "artifacts", id+nar.ExtensionApp)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func verifyOrWrite(output string, doc *nar.Document, check bool) error {
	if !check {
		return nar.WriteFile(output, doc)
	}
	actual, err := os.ReadFile(output)
	if err != nil {
		return err
	}
	expected, err := nar.Encode(doc)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("generated package differs from source: %s", output)
	}
	return nil
}

// Reference NARs are test fixtures, not a second application source format.
// Keep their original document fields and readable resource text in source;
// Source names a Nexa file that is compiled. Hashes and embedded packages are
// computed with the canonical NAR encoder.
type fixtureResource struct{ ID, Type, MediaType, Text, Source string }
type fixtureSource struct {
	Document   nar.Document      `json:"document"`
	Resources  []fixtureResource `json:"resources,omitempty"`
	Components []fixtureSource   `json:"components,omitempty"`
}

func (s fixtureSource) build(dir string) (*nar.Document, error) {
	d := s.Document
	if d.Signature != nil || len(d.Resources) != 0 || d.Bundle != nil {
		return nil, fmt.Errorf("reference fixture contains prebuilt fields: %s", d.ID)
	}
	for _, r := range s.Resources {
		content := []byte(r.Text)
		if r.Source != "" {
			var err error
			if content, err = narsource.CompileNexa(filepath.Join(dir, r.Source)); err != nil {
				return nil, err
			}
		}
		d.Resources = append(d.Resources, nar.NewResource(r.ID, r.Type, r.MediaType, content))
	}
	if d.Format == nar.FormatBundle {
		d.Bundle = &nar.BundleSpec{}
		for _, child := range s.Components {
			doc, err := child.build(dir)
			if err != nil {
				return nil, err
			}
			embedded, err := nar.Embed(doc)
			if err != nil {
				return nil, err
			}
			d.Bundle.Components = append(d.Bundle.Components, embedded)
		}
	} else if len(s.Components) != 0 {
		return nil, fmt.Errorf("unexpected components: %s", d.ID)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return &d, nil
}
func referenceCommand(args []string) {
	fs := flag.NewFlagSet("reference-fixtures", flag.ExitOnError)
	root := fs.String("root", "", "repository src directory")
	fs.Parse(args)
	if *root == "" || fs.NArg() != 0 {
		fs.Usage()
		os.Exit(2)
	}
	dir := filepath.Join(*root, "examples", "nar")
	for _, name := range []string{"example-notes.napp", "example-mail-sync.nservice", "example-echo.naddon", "example-product.nbundle"} {
		raw, err := os.ReadFile(filepath.Join(dir, "source", name+".json"))
		if err != nil {
			log.Fatal(err)
		}
		var source fixtureSource
		if err := json.Unmarshal(raw, &source); err != nil {
			log.Fatal(err)
		}
		doc, err := source.build(filepath.Join(dir, "source"))
		if err != nil {
			log.Fatal(err)
		}
		if err := nar.WriteFile(filepath.Join(dir, name), doc); err != nil {
			log.Fatal(err)
		}
	}
}
