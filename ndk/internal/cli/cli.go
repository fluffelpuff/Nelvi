// Package cli contains the standalone Nelvi Developer Kit commands.
// The NDK links the same NAR validator/builder as Nelvi Core at compile time;
// the resulting binary does not need a running Nelvi server.
package cli

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"nelvi/internal/nar"
	"nelvi/internal/narsource"
	"nelvi/internal/nexarelease"
	"nelvi/ndk/internal/compatibility"
	"nelvi/ndk/internal/llmkit"
	"nelvi/ndk/internal/preview"
)

const Version = "1.0.15"

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

const help = `Nelvi Developer Kit (NDK) ` + Version + `

Commands:
  ndk create [--type app|service] [--runtime go|node|python|php] [--id ID] [--name NAME] [--publisher NAME] [--target workspace|compose|both] [--guest-access] DIR
  ndk build [--source DIR] [--output FILE.napp|FILE.nservice]
  ndk package [--source DIR] [--output FILE.napp|FILE.nservice]
  ndk validate [--require-signature] [DIR|FILE.napp|FILE.nbundle|FILE.nservice|FILE.naddon]
  ndk native-image inspect REGISTRY/REPOSITORY@sha256:DIGEST
  ndk native-image build REGISTRY/REPOSITORY:TAG linux/amd64|linux/arm64 DIRECTORY
  ndk native-image publish REGISTRY/REPOSITORY:TAG
  ndk inspect FILE.napp|FILE.nbundle|FILE.nservice|FILE.naddon
  ndk dev [--source DIR] [--output FILE.napp|FILE.nservice] [--artifacts DIR] [--check] [--preview] [--port 4173]
  ndk keygen --private FILE [--public FILE]
  ndk sign --key FILE [--key-id ID] ARTIFACT
  ndk verify [--public-key FILE] [--key-id ID] ARTIFACT
  ndk dependencies [--source DIR|ARTIFACT] [--artifacts DIR] [--json]
  ndk doctor [--source DIR] [--artifacts DIR] [--json]
  ndk compatibility [--source DIR|FILE.napp] [--target 1.0.0] [--json]
  ndk llm export [--output FILE.zip]  (offline AI reference kit)
  ndk version

Build and validate run offline. 'dev --preview' serves a browser preview on localhost (not Nelvi OS).
`

func Run(args []string, out io.Writer) error {
	if len(args) == 0 {
		_, _ = io.WriteString(out, help)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		_, _ = io.WriteString(out, help)
		return nil
	case "version", "--version":
		_, _ = fmt.Fprintf(out, "Nelvi NDK %s (%s/%s)\n", Version, runtime.GOOS, runtime.GOARCH)
		return nil
	case "create":
		return create(args[1:], out)
	case "build", "package":
		return build(args[1:], out)
	case "validate":
		return validate(args[1:], out)
	case "native-image":
		return nativeImage(args[1:], out)
	case "inspect":
		return inspect(args[1:], out)
	case "keygen":
		return keygen(args[1:], out)
	case "sign":
		return sign(args[1:], out)
	case "verify":
		return verify(args[1:], out)
	case "dependencies", "deps":
		return dependencies(args[1:], out)
	case "doctor":
		return doctor(args[1:], out)
	case "compatibility", "compat":
		return checkCompatibility(args[1:], out)
	case "dev":
		return dev(args[1:], out)
	case "llm":
		return llm(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q (run 'ndk help')", args[0])
	}
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// appTemplate is the program of a new app.
const appTemplate = `@use nelvi "nelvi"

component Main() {
	viewnml {
		<section title="Welcome" description="" icon="" variant="">
			<text value="Created with the Nelvi NDK." tone="" />
		</section>
	}
}
`

func create(args []string, out io.Writer) error {
	fs := newFlags("create")
	typeName := fs.String("type", "app", "project type: app or service")
	runtimeName := fs.String("runtime", "go", "container service runtime: go, node, python or php")
	id := fs.String("id", "", "reverse-domain component ID")
	name := fs.String("name", "", "display name")
	publisher := fs.String("publisher", "Example Developer", "publisher")
	target := fs.String("target", "workspace", "app runtime target: workspace, compose, both")
	guestAccess := fs.Bool("guest-access", false, "developer opt-in for public Compose guest local UI (admin must also approve)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: ndk create [--type app|service] [--runtime go|node|python|php] [--id ID] [--name NAME] [--publisher NAME] [--target workspace|compose|both] [--guest-access] DIR")
	}
	dir := filepath.Clean(fs.Arg(0))
	slug := strings.ToLower(filepath.Base(dir))
	if !slugPattern.MatchString(slug) {
		return fmt.Errorf("invalid project name %q: use lowercase letters, numbers and hyphens", slug)
	}
	if *id == "" {
		*id = "org.example." + strings.ReplaceAll(slug, "-", ".")
	}
	if !nar.ValidIdentifier(*id) {
		return fmt.Errorf("invalid component ID %q", *id)
	}
	if strings.TrimSpace(*name) == "" {
		*name = slug
	}
	if strings.TrimSpace(*publisher) == "" {
		return errors.New("publisher cannot be empty")
	}
	if *typeName == "service" {
		if *target != "workspace" || *guestAccess {
			return errors.New("--target and --guest-access apply only to app projects")
		}
		return createServiceProject(dir, *id, *name, *publisher, strings.ToLower(strings.TrimSpace(*runtimeName)), out)
	}
	if *typeName != "app" {
		return errors.New("type must be app or service")
	}
	if *target != "workspace" && *target != "compose" && *target != "both" {
		return errors.New("target must be workspace, compose or both")
	}
	if *guestAccess && *target == "workspace" {
		return errors.New("guest access requires compose or both as target")
	}
	targets := []string{*target}
	if *target == "both" {
		targets = []string{"workspace", "compose"}
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("destination already exists: %s", dir)
	} else if !os.IsNotExist(err) {
		return err
	}
	manifest := narsource.AppManifest{
		Schema: narsource.AppSourceSchema, ID: *id, Name: *name, Version: "0.1.0",
		Publisher: *publisher, Description: "Created with Nelvi NDK", Icon: "code",
		Entry: "ui/main.nxsh", LaunchPermission: *id + ".launch", Permissions: []string{*id + ".launch"},
		SingleInstance: true, Delivery: "prebuilt", Targets: targets, GuestAccess: *guestAccess,
		Windows: []narsource.WindowDefinition{{ID: "main", Title: *name, Initial: true, Singleton: true, Width: 850, Height: 580}},
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	tasks := fmt.Sprintf(`{"version":"2.0.0","tasks":[{"label":"NDK: Build","type":"process","command":"ndk","args":["build"],"group":"build","problemMatcher":[]},{"label":"NDK: Validate","type":"process","command":"ndk","args":["validate","."],"problemMatcher":[]},{"label":"NDK: Verify Artifact","type":"process","command":"ndk","args":["verify","dist/%s.napp"],"problemMatcher":[]},{"label":"NDK: Resolve Service Dependencies","type":"process","command":"ndk","args":["dependencies","--source",".","--artifacts","service-artifacts"],"problemMatcher":[]},{"label":"NDK: Preview","type":"process","command":"ndk","args":["dev","--preview"],"isBackground":true,"problemMatcher":[]},{"label":"NDK: Doctor","type":"process","command":"ndk","args":["doctor"],"problemMatcher":[]},{"label":"NDK: Compatibility","type":"process","command":"ndk","args":["compatibility"],"problemMatcher":[]}]}`+"\n", *id)
	files := map[string][]byte{
		"app.json": body, "ui/main.nxsh": []byte(appTemplate),
		".vscode/tasks.json":          []byte(tasks),
		".vscode/extensions.json":     []byte(`{"recommendations":["nelvi.nelvi-ndk"]}` + "\n"),
		"README.md":                   []byte("# " + *name + "\n\nBuild: `ndk build`\n\nValidate: `ndk validate .`\n\nDependencies: `ndk dependencies --source . --artifacts ./service-artifacts`\n\nOutput: `dist/" + *id + ".napp`\n\nSign and verify with `ndk sign` / `ndk verify`. The app is written in Nexa; building needs the Nexa compiler `nexac` in PATH (or NELVI_NEXAC). `sdk/nexa` declares the functions and tags of Nelvi. Run `ndk dev --preview` to open the offline browser preview. To run the complete UI and Core APIs, install the .napp in Nelvi OS.\n"),
		".gitignore":                  []byte("dist/\nservice-artifacts/*.nservice\n"),
		"service-artifacts/README.md": []byte("Place required dependency .nservice artifacts here for `ndk dependencies`. Keep publisher private keys outside this directory.\n"),
	}
	sdk, err := llmkit.Declarations()
	if err != nil {
		return err
	}
	for name, content := range sdk {
		files["sdk/nexa/"+name] = content
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	success := false
	defer func() {
		if !success {
			_ = os.RemoveAll(dir)
		}
	}()
	for file, content := range files {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return err
		}
	}
	if _, err := narsource.BuildApp(dir); err != nil {
		return fmt.Errorf("build the new project: %w", err)
	}
	success = true
	_, _ = fmt.Fprintf(out, "Created %s (%s)\nNext: cd %s && ndk build\n", dir, *id, dir)
	return nil
}

func buildArgs(args []string) (string, string, error) {
	fs := newFlags("build")
	source := fs.String("source", ".", "source project directory")
	output := fs.String("output", "", "output .napp or .nservice file")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if fs.NArg() != 0 {
		return "", "", errors.New("usage: ndk build [--source DIR] [--output FILE.napp|FILE.nservice]")
	}
	componentID, extension, err := sourceArtifactInfo(*source)
	if err != nil {
		return "", "", err
	}
	if *output == "" {
		*output = filepath.Join(*source, "dist", componentID+extension)
	}
	if strings.ToLower(filepath.Ext(*output)) != extension {
		return "", "", fmt.Errorf("output must have %s extension for this project", extension)
	}
	return *source, *output, nil
}

func sourceArtifactInfo(source string) (string, string, error) {
	appPath := filepath.Join(source, "app.json")
	servicePath := filepath.Join(source, "service.json")
	_, appErr := os.Stat(appPath)
	_, serviceErr := os.Stat(servicePath)
	for _, err := range []error{appErr, serviceErr} {
		if err != nil && !os.IsNotExist(err) {
			return "", "", err
		}
	}
	if (appErr == nil) == (serviceErr == nil) {
		return "", "", errors.New("source directory must contain exactly one of app.json or service.json")
	}
	if serviceErr == nil {
		manifest, err := narsource.ReadServiceManifest(source)
		if err != nil {
			return "", "", err
		}
		return manifest.ID, nar.ExtensionService, nil
	}
	manifest, err := narsource.ReadAppManifest(source)
	if err != nil {
		return "", "", err
	}
	return manifest.ID, nar.ExtensionApp, nil
}

func doBuild(source, output string, out io.Writer) error {
	_, extension, err := sourceArtifactInfo(source)
	if err != nil {
		return fmt.Errorf("inspect source project %s: %w", source, err)
	}
	var doc *nar.Document
	if extension == nar.ExtensionService {
		doc, err = narsource.BuildService(source)
		if err != nil {
			return fmt.Errorf("build NService source %s: %w", source, err)
		}
	} else {
		doc, err = narsource.BuildApp(source)
		if err != nil {
			return fmt.Errorf("build app source %s: %w", source, err)
		}
		if err := ensureCompatibility(doc, out); err != nil {
			return fmt.Errorf("check app compatibility: %w", err)
		}
	}
	if err := nar.WriteFile(output, doc); err != nil {
		return fmt.Errorf("write NAR artifact %s: %w", output, err)
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		return fmt.Errorf("read back built artifact %s: %w", output, err)
	}
	if _, err := nar.Decode(raw); err != nil {
		return fmt.Errorf("verify built artifact %s: %w", output, err)
	}
	sum := sha256.Sum256(raw)
	_, _ = fmt.Fprintf(out, "Built %s (%d bytes)\nFormat: %s\nComponent: %s @ %s\nSHA-256: %s\n", output, len(raw), doc.Format, doc.ID, doc.Version, hex.EncodeToString(sum[:]))
	return nil
}

func build(args []string, out io.Writer) error {
	source, output, err := buildArgs(args)
	if err != nil {
		return err
	}
	return doBuild(source, output, out)
}
func validate(args []string, out io.Writer) error {
	fs := newFlags("validate")
	requireSignature := fs.Bool("require-signature", false, "require a valid cryptographic NAR signature (artifact files only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New("usage: ndk validate [--require-signature] [DIR|ARTIFACT]")
	}
	path := "."
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if *requireSignature {
			return errors.New("--require-signature requires a built NAR artifact, not a source directory")
		}
		_, extension, err := sourceArtifactInfo(path)
		if err != nil {
			return err
		}
		var doc *nar.Document
		if extension == nar.ExtensionService {
			doc, err = narsource.BuildService(path)
		} else {
			doc, err = narsource.BuildApp(path)
		}
		if err != nil {
			return err
		}
		if doc.Format == nar.FormatApp {
			if err := ensureCompatibility(doc, out); err != nil {
				return err
			}
		}
		_, _ = fmt.Fprintf(out, "OK source %s (format=%s id=%s version=%s)\n", path, doc.Format, doc.ID, doc.Version)
		return nil
	}
	doc, err := nar.ReadFile(path)
	if err != nil {
		return err
	}
	if *requireSignature && doc.Signature == nil {
		return errors.New("artifact is unsigned; a valid NAR signature is required")
	}
	if doc.Format == nar.FormatApp {
		if err := ensureCompatibility(doc, out); err != nil {
			return err
		}
	}
	if doc.Signature != nil {
		if err := nar.Verify(doc); err != nil {
			return fmt.Errorf("verify artifact signature: %w", err)
		}
	}
	_, _ = fmt.Fprintf(out, "OK %s (format=%s id=%s version=%s signed=%t)\n", path, doc.Format, doc.ID, doc.Version, doc.Signature != nil)
	return nil
}

func inspect(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: ndk inspect ARTIFACT")
	}
	doc, err := nar.ReadFile(args[0])
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Format        string                 `json:"format"`
		ID            string                 `json:"id"`
		Name          string                 `json:"name"`
		Version       string                 `json:"version"`
		Signed        bool                   `json:"signed"`
		Resources     int                    `json:"resources"`
		Windows       int                    `json:"windows,omitempty"`
		AppType       string                 `json:"appType,omitempty"`
		Native        *nar.NativeAppSpec     `json:"native,omitempty"`
		NativeInstall *nar.NativeInstallSpec `json:"nativeInstall,omitempty"`
		Runtime       string                 `json:"runtime,omitempty"`
		Execution     string                 `json:"execution,omitempty"`
		APIMethods    []string               `json:"apiMethods,omitempty"`
	}{Format: doc.Format, ID: doc.ID, Name: doc.Metadata.Name, Version: doc.Version, Signed: doc.Signature != nil, Resources: len(doc.Resources), AppType: func() string {
		if doc.App != nil {
			return doc.App.Type
		}
		return ""
	}(), Native: func() *nar.NativeAppSpec {
		if doc.App != nil {
			return doc.App.Native
		}
		return nil
	}(), NativeInstall: func() *nar.NativeInstallSpec {
		if doc.App != nil {
			return doc.App.NativeInstall
		}
		return nil
	}(), Runtime: func() string {
		if doc.Service != nil {
			return doc.Service.Runtime
		}
		return ""
	}(), Execution: func() string {
		if doc.Service != nil {
			return doc.Service.Execution
		}
		return ""
	}(), APIMethods: func() []string {
		if doc.Service == nil {
			return nil
		}
		methods := make([]string, 0, len(doc.Service.APIMethods))
		for _, method := range doc.Service.APIMethods {
			methods = append(methods, method.ID)
		}
		return methods
	}(), Windows: func() int {
		if doc.App != nil {
			return len(doc.App.Windows)
		}
		return 0
	}()}, "", "  ")
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, string(data))
	return nil
}
func keygen(args []string, out io.Writer) error {
	fs := newFlags("keygen")
	private := fs.String("private", "", "private Ed25519 key output")
	public := fs.String("public", "", "public Ed25519 key output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *private == "" {
		return errors.New("usage: ndk keygen --private FILE [--public FILE]")
	}
	if *public != "" {
		privatePath, err := filepath.Abs(*private)
		if err != nil {
			return err
		}
		publicPath, err := filepath.Abs(*public)
		if err != nil {
			return err
		}
		if filepath.Clean(privatePath) == filepath.Clean(publicPath) {
			return errors.New("private and public key paths must be different")
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privateBytes := []byte(base64.StdEncoding.EncodeToString(priv) + "\n")
	if err := writeExclusiveKey(*private, privateBytes, 0o600); err != nil {
		return err
	}
	if *public != "" {
		publicBytes := []byte(base64.StdEncoding.EncodeToString(pub) + "\n")
		if err := writeExclusiveKey(*public, publicBytes, 0o644); err != nil {
			_ = os.Remove(*private)
			return err
		}
	}
	_, _ = fmt.Fprintf(out, "Created Ed25519 key pair (%s)\n", *private)
	return nil
}

func sign(args []string, out io.Writer) error {
	fs := newFlags("sign")
	key := fs.String("key", "", "base64 Ed25519 private key")
	keyID := fs.String("key-id", "", "publisher key ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *key == "" {
		return errors.New("usage: ndk sign --key FILE [--key-id ID] ARTIFACT")
	}
	raw, err := os.ReadFile(*key)
	if err != nil {
		return err
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return fmt.Errorf("decode signing key: %w", err)
	}
	if len(decoded) != ed25519.PrivateKeySize {
		return errors.New("invalid Ed25519 private key length")
	}
	doc, err := nar.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := nar.Sign(doc, ed25519.PrivateKey(decoded), *keyID); err != nil {
		return err
	}
	if err := nar.WriteFile(fs.Arg(0), doc); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Signed %s (key ID: %s)\n", fs.Arg(0), *keyID)
	return nil
}
func doctor(args []string, out io.Writer) error {
	fs := newFlags("doctor")
	source := fs.String("source", ".", "source project directory")
	artifacts := fs.String("artifacts", "", "directory containing candidate .nservice artifacts")
	jsonOutput := fs.Bool("json", false, "print machine-readable diagnostic report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: ndk doctor [--source DIR] [--artifacts DIR] [--json]")
	}
	type check struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	checks := []check{{Name: "ndk", Status: "ok", Detail: Version + " on " + runtime.GOOS + "/" + runtime.GOARCH}}
	if compiler, err := nexarelease.Compiler(); err == nil {
		checks = append(checks, check{Name: "nexac", Status: "ok", Detail: compiler})
	} else {
		checks = append(checks, check{Name: "nexac", Status: "warning", Detail: err.Error() + "; needed to build apps"})
	}
	document, err := readDependencySource(*source)
	if err != nil {
		if strings.Contains(err.Error(), "must contain app.json or service.json") {
			checks = append(checks, check{Name: "project", Status: "info", Detail: "no project found; run ndk create"})
		} else {
			return err
		}
	} else {
		checks = append(checks, check{Name: "nar", Status: "ok", Detail: fmt.Sprintf("format=%s id=%s version=%s validates", document.Format, document.ID, document.Version)})
		if document.Service != nil {
			if resolved, lookupErr := findRuntimeTool(document.Service.Runtime); lookupErr == nil {
				checks = append(checks, check{Name: "runtime-toolchain", Status: "ok", Detail: document.Service.Runtime + " available at " + resolved})
			} else if document.Service.Runtime != "binary" {
				checks = append(checks, check{Name: "runtime-toolchain", Status: "warning", Detail: lookupErr.Error() + "; NAR packaging works, local source checks are unavailable"})
			}
		}
		declaredDependencies := 0
		if owners, ownerErr := dependencyOwners(document); ownerErr == nil {
			for _, owner := range owners {
				declaredDependencies += len(ownerDependencies(owner))
			}
		}
		if strings.TrimSpace(*artifacts) == "" && declaredDependencies > 0 {
			checks = append(checks, check{Name: "service-dependencies", Status: "warning", Detail: fmt.Sprintf("%d dependency(ies) declared; pass --artifacts DIR to resolve local service artifacts", declaredDependencies)})
		}
		if strings.TrimSpace(*artifacts) != "" {
			report, resolveErr := resolveDependencyReport(*source, *artifacts, document)
			if resolveErr != nil {
				return resolveErr
			}
			if report.Unresolved > 0 {
				checks = append(checks, check{Name: "service-dependencies", Status: "error", Detail: fmt.Sprintf("%d unresolved dependency(ies)", report.Unresolved)})
			} else {
				checks = append(checks, check{Name: "service-dependencies", Status: "ok", Detail: fmt.Sprintf("%d dependency(ies) resolved", report.Resolved)})
			}
		}
	}
	if *jsonOutput {
		payload, err := json.MarshalIndent(map[string]any{"version": Version, "checks": checks}, "", "  ")
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(out, string(payload))
	} else {
		_, _ = fmt.Fprintf(out, "Nelvi NDK %s\nPlatform: %s/%s\nOffline build: available\nNAR v1 validator: available\n", Version, runtime.GOOS, runtime.GOARCH)
		for _, item := range checks {
			_, _ = fmt.Fprintf(out, "%s %s: %s\n", strings.ToUpper(item.Status), item.Name, item.Detail)
		}
	}
	for _, item := range checks {
		if item.Status == "error" {
			return errors.New("NDK doctor found unresolved project dependencies")
		}
	}
	return nil
}

func dev(args []string, out io.Writer) error {
	fs := newFlags("dev")
	source := fs.String("source", ".", "source project directory")
	output := fs.String("output", "", "output .napp or .nservice path")
	artifacts := fs.String("artifacts", "", "directory containing required .nservice dependencies")
	checkSource := fs.Bool("check", false, "run the local runtime syntax/build check before packaging (services only)")
	showPreview := fs.Bool("preview", false, "serve local browser UI preview")
	port := fs.Int("port", 4173, "loopback preview server port (0 = random)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: ndk dev [--source DIR] [--output FILE.napp|FILE.nservice] [--artifacts DIR] [--check] [--preview] [--port 4173]")
	}
	if !*showPreview && *port != 4173 {
		return errors.New("--port requires --preview")
	}
	if *port < 0 || *port > 65535 {
		return errors.New("invalid preview port")
	}
	_, resolved, err := buildArgs([]string{"--source", *source})
	if err != nil {
		return err
	}
	_, extension, err := sourceArtifactInfo(*source)
	if err != nil {
		return err
	}
	if *showPreview && extension == nar.ExtensionService {
		return errors.New("service projects do not have a UI preview; use ndk dev to rebuild on source changes")
	}
	if *checkSource && extension != nar.ExtensionService {
		return errors.New("--check currently applies only to container service projects")
	}
	if *output != "" {
		if strings.ToLower(filepath.Ext(*output)) != extension {
			return fmt.Errorf("output must have %s extension for this project", extension)
		}
		resolved = *output
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *showPreview {
		return preview.Run(ctx, *source, resolved, *port, out, doBuild)
	}
	buildCurrent := func() error {
		document, err := readDependencySource(*source)
		if err != nil {
			return err
		}
		if extension == nar.ExtensionService {
			if *checkSource {
				if err := checkServiceSource(*source, document.Service.Runtime); err != nil {
					return err
				}
			}
			if strings.TrimSpace(*artifacts) != "" {
				report, err := resolveDependencyReport(*source, *artifacts, document)
				if err != nil {
					return err
				}
				if report.Unresolved > 0 {
					return fmt.Errorf("dependency resolution failed: %d unresolved dependency(ies)", report.Unresolved)
				}
			}
		}
		return doBuild(*source, resolved, out)
	}
	if err := buildCurrent(); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "Watching project sources (Ctrl+C to stop). Local checks and dependency resolution run on each change; this does not launch a Nelvi service runtime.")
	last, err := sourceDigest(*source)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			current, err := sourceDigest(*source)
			if err != nil {
				_, _ = fmt.Fprintf(out, "Source scan error: %v\n", err)
				continue
			}
			if current == last {
				continue
			}
			last = current
			if err := buildCurrent(); err != nil {
				_, _ = fmt.Fprintf(out, "Build/check failed: %v\n", err)
			}
		}
	}
}

func sourceDigest(dir string) ([32]byte, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "dist" || d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return [32]byte{}, err
	}
	// WalkDir is lexicographic and therefore digest order is deterministic.
	h := sha256.New()
	for _, path := range paths {
		if _, err := io.WriteString(h, path+"\x00"); err != nil {
			return [32]byte{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return [32]byte{}, err
		}
		if _, err := h.Write(data); err != nil {
			return [32]byte{}, err
		}
	}
	var digest [32]byte
	copy(digest[:], h.Sum(nil))
	return digest, nil
}

// llm exports the embedded, canonical Nelvi 1.0.0 LLM reference ZIP.
func llm(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "export" {
		return errors.New("usage: ndk llm export [--output FILE.zip]")
	}
	fs := newFlags("llm export")
	output := fs.String("output", llmkit.DefaultFileName, "output .zip path")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: ndk llm export [--output FILE.zip]")
	}
	bytes, sha, err := llmkit.Export(*output)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Nelvi %s LLM kit: %s (%d bytes)\nSHA-256: %s\n", llmkit.ProductVersion, *output, bytes, sha)
	return nil
}

func printCompatibility(report compatibility.Report, out io.Writer) {
	for _, issue := range report.Issues {
		_, _ = fmt.Fprintf(out, "%s [%s] %s: %s\n", strings.ToUpper(issue.Level), issue.Code, issue.File, issue.Message)
	}
	_, _ = fmt.Fprintf(out, "Compatibility: Nelvi %s, app %s, %d error(s), %d warning(s)\n", report.Target, report.AppID, report.Errors, report.Warnings)
}
func ensureCompatibility(doc *nar.Document, out io.Writer) error {
	report, err := compatibility.Check(doc, compatibility.ProductVersion)
	if err != nil {
		return err
	}
	if report.Errors > 0 || report.Warnings > 0 {
		printCompatibility(report, out)
	}
	if report.Errors > 0 {
		return fmt.Errorf("app compatibility failed: %d issue(s)", report.Errors)
	}
	return nil
}
func checkCompatibility(args []string, out io.Writer) error {
	fs := newFlags("compatibility")
	source := fs.String("source", ".", "app source directory or .napp artifact")
	target := fs.String("target", compatibility.ProductVersion, "target Nelvi OS version")
	jsonOutput := fs.Bool("json", false, "print machine-readable report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: ndk compatibility [--source DIR|FILE.napp] [--target 1.0.0] [--json]")
	}
	info, err := os.Stat(*source)
	if err != nil {
		return err
	}
	var doc *nar.Document
	if info.IsDir() {
		doc, err = narsource.BuildApp(*source)
	} else {
		doc, err = nar.ReadFile(*source)
	}
	if err != nil {
		return err
	}
	report, err := compatibility.Check(doc, *target)
	if err != nil {
		return err
	}
	if *jsonOutput {
		payload, e := json.MarshalIndent(report, "", "  ")
		if e != nil {
			return e
		}
		_, _ = fmt.Fprintln(out, string(payload))
	} else {
		printCompatibility(report, out)
	}
	if report.Errors > 0 {
		return fmt.Errorf("app is not compatible with Nelvi %s (%d errors)", *target, report.Errors)
	}
	return nil
}
