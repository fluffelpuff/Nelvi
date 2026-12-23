package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"nelvi/internal/narstore"
)

type inspection struct {
	Format              string            `json:"format"`
	FormatVersion       uint64            `json:"formatVersion"`
	ID                  string            `json:"id"`
	Version             string            `json:"version"`
	Name                string            `json:"name"`
	Permissions         []string          `json:"permissions,omitempty"`
	Resources           []inspectResource `json:"resources,omitempty"`
	Windows             int               `json:"windows,omitempty"`
	SingleInstance      bool              `json:"singleInstance,omitempty"`
	Workers             int               `json:"workers,omitempty"`
	Schedules           int               `json:"schedules,omitempty"`
	WorkerSubscriptions int               `json:"workerSubscriptions,omitempty"`
	Components          int               `json:"components,omitempty"`
	ServiceScope        string            `json:"serviceScope,omitempty"`
	AddonCommands       int               `json:"addonCommands,omitempty"`
	AddonAPIs           int               `json:"addonApis,omitempty"`
	AddonSubscriptions  int               `json:"addonSubscriptions,omitempty"`
	Signed              bool              `json:"signed"`
	SignatureKey        string            `json:"signatureKeyId,omitempty"`
}

type inspectResource struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Media  string `json:"mediaType,omitempty"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "repo-apps":
		repositoryCommand(os.Args[2:])
	case "reference-fixtures":
		referenceCommand(os.Args[2:])
	case "app":
		appCommand(os.Args[2:])
	case "validate":
		validateCommand(os.Args[2:])
	case "inspect":
		inspectCommand(os.Args[2:])
	case "bundle":
		bundleCommand(os.Args[2:])
	case "sign":
		signCommand(os.Args[2:])
	case "keygen":
		keygenCommand(os.Args[2:])
	case "store-install":
		storeInstallCommand(os.Args[2:])
	case "store-list":
		storeListCommand(os.Args[2:])
	case "store-enable":
		storeStateCommand(os.Args[2:], true)
	case "store-disable":
		storeStateCommand(os.Args[2:], false)
	case "store-uninstall":
		storeUninstallCommand(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Nelvi NAR v1 tool")
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  nelvi-nar app -source APP_SOURCE_DIR -output FILE.napp")
	fmt.Fprintln(os.Stderr, "  nelvi-nar repo-apps -root SRC [-core] [-distribution ID | -all]")
	fmt.Fprintln(os.Stderr, "  nelvi-nar reference-fixtures -root SRC")
	fmt.Fprintln(os.Stderr, "  nelvi-nar validate <artifact.napp|nservice|naddon|nbundle>")
	fmt.Fprintln(os.Stderr, "  nelvi-nar inspect <artifact>")
	fmt.Fprintln(os.Stderr, "  nelvi-nar bundle -id ID -version VERSION -name NAME -output FILE.nbundle COMPONENT...")
	fmt.Fprintln(os.Stderr, "  nelvi-nar sign -key PRIVATE_KEY_FILE [-key-id ID] <artifact>")
	fmt.Fprintln(os.Stderr, "  nelvi-nar keygen -private PRIVATE_KEY_FILE [-public PUBLIC_KEY_FILE]")
	fmt.Fprintln(os.Stderr, "  nelvi-nar store-install -store DIR ARTIFACT.napp|nservice|naddon|nbundle")
	fmt.Fprintln(os.Stderr, "  nelvi-nar store-list -store DIR")
	fmt.Fprintln(os.Stderr, "  nelvi-nar store-enable -store DIR BUNDLE_ID")
	fmt.Fprintln(os.Stderr, "  nelvi-nar store-disable -store DIR BUNDLE_ID")
	fmt.Fprintln(os.Stderr, "  nelvi-nar store-uninstall -store DIR [-delete-artifacts] BUNDLE_ID")
	os.Exit(2)
}

func appCommand(args []string) {
	fs := flag.NewFlagSet("app", flag.ExitOnError)
	source := fs.String("source", "", "nelvi.app-source/v1 package directory")
	output := fs.String("output", "", "output .napp")
	fs.Parse(args)
	if strings.TrimSpace(*source) == "" || strings.TrimSpace(*output) == "" || fs.NArg() != 0 {
		usage()
	}
	if strings.ToLower(filepath.Ext(*output)) != nar.ExtensionApp {
		log.Fatalf("app output must use %s extension", nar.ExtensionApp)
	}
	raw, doc, err := narsource.BuildAppBytes(*source)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(*output), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*output, raw, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s (app=%s version=%s bytes=%d)\n", *output, doc.ID, doc.Version, len(raw))
}

func validateCommand(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	path := fs.Arg(0)
	doc, err := nar.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("OK %s format=%s id=%s version=%s bytes=%d signed=%t\n", filepath.Base(path), doc.Format, doc.ID, doc.Version, len(raw), doc.Signature != nil)
}

func inspectCommand(args []string) {
	fs := flag.NewFlagSet("inspect", flag.ExitOnError)
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	doc, err := nar.ReadFile(fs.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	out := inspection{Format: doc.Format, FormatVersion: doc.FormatVersion, ID: doc.ID, Version: doc.Version, Name: doc.Metadata.Name, Permissions: doc.Permissions, Signed: doc.Signature != nil}
	for _, resource := range doc.Resources {
		out.Resources = append(out.Resources, inspectResource{ID: resource.ID, Type: resource.Type, Media: resource.MediaType, Bytes: len(resource.Content), SHA256: hex.EncodeToString(resource.SHA256)})
	}
	if doc.App != nil {
		out.Windows = len(doc.App.Windows)
		out.SingleInstance = doc.App.SingleInstance
		out.Workers = len(doc.App.Workers)
		out.Schedules = len(doc.App.Schedules)
		out.WorkerSubscriptions = len(doc.App.WorkerSubscriptions)
	}
	if doc.Service != nil {
		out.ServiceScope = doc.Service.Scope
		out.Workers = len(doc.Service.Workers)
		out.Schedules = len(doc.Service.Schedules)
		out.WorkerSubscriptions = len(doc.Service.WorkerSubscriptions)
	}
	if doc.Addon != nil {
		out.Workers = len(doc.Addon.Workers)
		out.Schedules = len(doc.Addon.Schedules)
		out.WorkerSubscriptions = len(doc.Addon.WorkerSubscriptions)
		out.AddonCommands = len(doc.Addon.Commands)
		out.AddonAPIs = len(doc.Addon.APIs)
		out.AddonSubscriptions = len(doc.Addon.Subscriptions)
	}
	if doc.Bundle != nil {
		out.Components = len(doc.Bundle.Components)
	}
	if doc.Signature != nil {
		out.SignatureKey = doc.Signature.KeyID
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(encoded))
}

func bundleCommand(args []string) {
	fs := flag.NewFlagSet("bundle", flag.ExitOnError)
	id := fs.String("id", "", "bundle id")
	version := fs.String("version", "", "bundle version")
	name := fs.String("name", "", "bundle display name")
	publisher := fs.String("publisher", "", "optional publisher")
	output := fs.String("output", "", "output .nbundle")
	fs.Parse(args)
	if *id == "" || *version == "" || *name == "" || *output == "" || fs.NArg() == 0 {
		usage()
	}
	bundle := nar.NewDocument(nar.FormatBundle, *id, *version, *name)
	bundle.Metadata.Publisher = strings.TrimSpace(*publisher)
	bundle.Bundle = &nar.BundleSpec{}
	for _, path := range fs.Args() {
		component, err := nar.ReadFile(path)
		if err != nil {
			log.Fatalf("%s: %v", path, err)
		}
		embedded, err := nar.Embed(component)
		if err != nil {
			log.Fatalf("%s: %v", path, err)
		}
		bundle.Bundle.Components = append(bundle.Bundle.Components, embedded)
	}
	if err := nar.WriteFile(*output, bundle); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s (%d components)\n", *output, len(bundle.Bundle.Components))
}

func signCommand(args []string) {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyPath := fs.String("key", "", "base64 Ed25519 private key file")
	keyID := fs.String("key-id", "", "optional signing key id")
	fs.Parse(args)
	if *keyPath == "" || fs.NArg() != 1 {
		usage()
	}
	encoded, err := os.ReadFile(*keyPath)
	if err != nil {
		log.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil {
		log.Fatal("invalid base64 private key")
	}
	if len(raw) != ed25519.PrivateKeySize {
		log.Fatalf("private key must contain %d bytes", ed25519.PrivateKeySize)
	}
	path := fs.Arg(0)
	doc, err := nar.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	if err := nar.Sign(doc, ed25519.PrivateKey(raw), *keyID); err != nil {
		log.Fatal(err)
	}
	if err := nar.WriteFile(path, doc); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("signed %s keyId=%s\n", path, *keyID)
}

func keygenCommand(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	privatePath := fs.String("private", "", "private key output file")
	publicPath := fs.String("public", "", "optional public key output file")
	fs.Parse(args)
	if *privatePath == "" || fs.NArg() != 0 {
		usage()
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*privatePath, []byte(base64.StdEncoding.EncodeToString(private)+"\n"), 0o600); err != nil {
		log.Fatal(err)
	}
	if *publicPath != "" {
		if err := os.WriteFile(*publicPath, []byte(base64.StdEncoding.EncodeToString(public)+"\n"), 0o644); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Printf("wrote Ed25519 private key %s\n", *privatePath)
}

func openComponentStore(path string) *narstore.Store {
	if strings.TrimSpace(path) == "" {
		log.Fatal("-store is required")
	}
	store, err := narstore.New(path)
	if err != nil {
		log.Fatal(err)
	}
	return store
}

func printJSON(value any) {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(encoded))
}

func storeInstallCommand(args []string) {
	fs := flag.NewFlagSet("store-install", flag.ExitOnError)
	storePath := fs.String("store", "", "NAR component store directory")
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	path := fs.Arg(0)
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	inst, err := openComponentStore(*storePath).InstallArtifact(filepath.Base(path), raw)
	if err != nil {
		log.Fatal(err)
	}
	printJSON(inst)
}

func storeListCommand(args []string) {
	fs := flag.NewFlagSet("store-list", flag.ExitOnError)
	storePath := fs.String("store", "", "NAR component store directory")
	fs.Parse(args)
	if fs.NArg() != 0 {
		usage()
	}
	items, err := openComponentStore(*storePath).List()
	if err != nil {
		log.Fatal(err)
	}
	printJSON(items)
}

func storeStateCommand(args []string, enabled bool) {
	name := "store-disable"
	if enabled {
		name = "store-enable"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	storePath := fs.String("store", "", "NAR component store directory")
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	inst, err := openComponentStore(*storePath).SetEnabled(context.Background(), fs.Arg(0), enabled)
	if err != nil {
		log.Fatal(err)
	}
	printJSON(inst)
}

func storeUninstallCommand(args []string) {
	fs := flag.NewFlagSet("store-uninstall", flag.ExitOnError)
	storePath := fs.String("store", "", "NAR component store directory")
	deleteArtifacts := fs.Bool("delete-artifacts", false, "garbage collect unreferenced NAR artifacts")
	fs.Parse(args)
	if fs.NArg() != 1 {
		usage()
	}
	inst, err := openComponentStore(*storePath).Uninstall(fs.Arg(0), *deleteArtifacts)
	if err != nil {
		log.Fatal(err)
	}
	printJSON(inst)
}
