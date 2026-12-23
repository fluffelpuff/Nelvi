package update

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"nelvi.host/internal/engine"
	"nelvi.host/internal/hostpath"
)

// RegistryImageArtifact is returned to the existing Git/file build registry;
// it does not reserve versions or change the Stable pointer.
type RegistryImageArtifact struct {
	Image          string `json:"image"`
	ImageID        string `json:"imageId"`
	Implementation string `json:"implementation,omitempty"`
	RegistryImage  string `json:"registryImage,omitempty"`
	Digest         string `json:"digest,omitempty"`
	Archive        string `json:"archive,omitempty"`
}

var registryPrefixPattern = regexp.MustCompile(`^[a-z0-9.-]+(?:/[a-z0-9._-]+)+$`)
var registryDigestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// BuildRegistryImages reuses the ordinary source compiler carrier, but keeps
// the existing registry-image Compose graph and immutable build attestations.
// A local-only build exports an explicit image archive, not outer-engine images.
func BuildRegistryImages(ctx context.Context, root, home, version, mode, dockerContext, output, publishPrefix string, includeCompose bool) ([]RegistryImageArtifact, error) {
	mode, err := ResolveBuildMode(mode)
	if err != nil {
		return nil, err
	}
	if _, err = ValidateSourceBuildSelection(root, version, mode); err != nil {
		return nil, err
	}
	source, err := sourceContract(root, version)
	if err != nil {
		return nil, err
	}
	artifact, err := ReleaseArtifact(version, mode)
	if err != nil {
		return nil, err
	}
	for _, rel := range []string{"VERSION", "src/VERSION"} {
		raw, e := hostpath.SafeFile(filepath.Join(root, rel))
		if e != nil || strings.TrimSpace(string(raw)) != version {
			return nil, errors.New("SOURCE_RELEASE_VERSION_MISMATCH")
		}
	}
	if !filepath.IsAbs(output) || hostpath.NoSymlinkPath(output) != nil {
		return nil, errors.New("REGISTRY_BUILD_OUTPUT_INVALID")
	}
	if publishPrefix != "" && !registryPrefixPattern.MatchString(publishPrefix) {
		return nil, errors.New("REGISTRY_BUILD_PREFIX_INVALID")
	}
	username, password := os.Getenv("NELVI_REGISTRY_USERNAME"), os.Getenv("NELVI_REGISTRY_PASSWORD")
	if publishPrefix != "" && (username == "") != (password == "") {
		return nil, errors.New("REGISTRY_BUILD_CREDENTIALS_INCOMPLETE")
	}
	if strings.ContainsAny(username, "\x00\r\n") || strings.ContainsAny(password, "\x00\r\n") {
		return nil, errors.New("REGISTRY_BUILD_CREDENTIALS_INVALID")
	}
	override := filepath.Join(output, "compose.build.override.yml")
	if _, err = hostpath.SafeFile(override); err != nil {
		return nil, err
	}
	before := func() error {
		for _, name := range []string{"registry-artifacts.json", "images.tar", "images.tar.part"} {
			if _, e := os.Lstat(filepath.Join(output, name)); e == nil {
				return errors.New("REGISTRY_BUILD_OUTPUT_EXISTS")
			} else if !os.IsNotExist(e) {
				return e
			}
		}
		return nil
	}
	return withCompilerCarrier(ctx, root, home, artifact, dockerContext, before, func(cli engine.Client, daemon string, session compilerSession, lock *os.File) ([]RegistryImageArtifact, error) {
		// The carrier is disposable; no runtime volume or host Docker socket is
		// mounted. Transfer only the required clean committed build context.
		cli.Timeout = 3 * time.Minute
		remote := session.remote()
		check := func(c context.Context) error {
			outer, e := cli.DaemonHost(c)
			if e != nil || outer != session.OuterDaemon {
				return errors.New("REGISTRY_BUILD_OUTER_DAEMON_CHANGED")
			}
			inner, e := cli.Daemon(c)
			if e != nil || inner != daemon {
				return errors.New("REGISTRY_BUILD_INNER_DAEMON_CHANGED")
			}
			return nil
		}
		if err := check(ctx); err != nil {
			return nil, err
		}
		if _, err := cli.RunHost(ctx, "exec", cli.InnerContainer, "mkdir", "-m", "700", remote); err != nil {
			return nil, err
		}
		for _, rel := range []string{"src", "docker", "compose.yml", ".dockerignore"} {
			if err := check(ctx); err != nil {
				return nil, err
			}
			c, cancel := context.WithTimeout(ctx, 10*time.Minute)
			args := []string{"cp", filepath.Join(root, rel), cli.InnerContainer + ":" + remote + "/"}
			if dockerContext != "" {
				args = append([]string{"--context", dockerContext}, args...)
			}
			cmd := exec.CommandContext(c, "docker", args...)
			cmd.ExtraFiles = []*os.File{lock}
			engine.InheritLifecycleLock(c, cmd)
			e := cmd.Run()
			cancel()
			if e != nil {
				return nil, fmt.Errorf("REGISTRY_BUILD_SOURCE_TRANSFER: %w", e)
			}
		}
		if _, err := cli.RunHost(ctx, "cp", override, cli.InnerContainer+":"+remote+"/compose.build.override.yml"); err != nil {
			return nil, err
		}
		// Compose interpolation is isolated from live instance settings. Only
		// fresh throwaway values are passed by name to the carrier's build CLI.
		env := []string{}
		for _, key := range []string{"NELVI_BUILD_AUTHORIZATION", "NELVI_INGRESS_PROXY_SECRET", "NELVI_POSTGRES_PASSWORD", "NELVI_S3_ACCESS_KEY", "NELVI_S3_SECRET_KEY", "NELVI_SERVICE_CONTROLLER_TOKEN", "NELVI_SERVICE_TOKEN", "NELVI_SECRETS_MASTER_KEY"} {
			var b [32]byte
			if _, err := rand.Read(b[:]); err != nil {
				return nil, err
			}
			value := hex.EncodeToString(b[:])
			if key == "NELVI_SECRETS_MASTER_KEY" {
				value = base64.StdEncoding.EncodeToString(b[:])
			}
			env = append(env, key+"="+value)
		}
		command := func(c context.Context, interactive bool, settings []string, args ...string) *exec.Cmd {
			prefix := []string{"exec"}
			if interactive {
				prefix = append(prefix, "-i")
			}
			for _, setting := range settings {
				prefix = append(prefix, "-e", strings.SplitN(setting, "=", 2)[0])
			}
			prefix = append(prefix, cli.InnerContainer, "docker")
			prefix = append(prefix, args...)
			if dockerContext != "" {
				prefix = append([]string{"--context", dockerContext}, prefix...)
			}
			cmd := exec.CommandContext(c, "docker", prefix...)
			cmd.ExtraFiles = []*os.File{lock}
			engine.InheritLifecycleLock(c, cmd)
			cmd.Env = append(os.Environ(), settings...)
			return cmd
		}
		logDir := filepath.Join(home, "management", "logs")
		runBuild := func(limit time.Duration, component string, settings []string, args ...string) error {
			if err := check(ctx); err != nil {
				return err
			}
			c, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			return runImageBuild(c, command(c, false, settings, args...), component, logDir)
		}
		if publishPrefix != "" && username != "" {
			if err := check(ctx); err != nil {
				return nil, err
			}
			c, cancel := context.WithTimeout(ctx, 2*time.Minute)
			cmd := command(c, true, nil, "login", strings.SplitN(publishPrefix, "/", 2)[0], "--username", username, "--password-stdin")
			cmd.Stdin = strings.NewReader(password + "\n")
			e := cmd.Run()
			cancel()
			if e != nil {
				return nil, errors.New("REGISTRY_BUILD_LOGIN_FAILED")
			}
		}
		names := []string{"nelvi-core", "nelvi-file-service", "nelvi-frontend", "nelvi-metrics-agent", "nelvi-docker-read-proxy", "nelvi-service-controller"}
		args := []string{"compose", "--project-name", "nelvi-release-build", "--project-directory", remote, "-f", remote + "/compose.yml", "-f", remote + "/compose.build.override.yml"}
		if includeCompose {
			args = append(args, "--profile", "compose")
			names = append(names, "nelvi-compose")
		}
		args = append(args, "build")
		args = append(args, names...)
		if err := runBuild(70*time.Minute, "REGISTRY_COMPOSE", env, args...); err != nil {
			return nil, err
		}
		result := make([]RegistryImageArtifact, 0, len(names))
		tags := make([]string, 0, len(names))
		for _, name := range names {
			if err := check(ctx); err != nil {
				return nil, err
			}
			tag := name + ":" + version
			id, e := cli.Run(ctx, "image", "inspect", "--format", "{{.Id}}", tag)
			if e != nil || !registryDigestPattern.MatchString(id) {
				return nil, errors.New("REGISTRY_BUILD_IMAGE_IDENTITY_INVALID")
			}
			a := RegistryImageArtifact{Image: tag, ImageID: id}
			if name == "nelvi-core" || name == "nelvi-frontend" || name == "nelvi-file-service" {
				v, e := cli.Run(ctx, "image", "inspect", "--format", `{{index .Config.Labels "org.nelvi.build-mode"}}|{{index .Config.Labels "org.nelvi.version"}}|{{index .Config.Labels "org.nelvi.implementation"}}`, tag)
				if e != nil || v != mode+"|"+version+"|"+source.Implementation {
					return nil, errors.New("REGISTRY_BUILD_CONTRACT_MISMATCH")
				}
				a.Implementation = source.Implementation
			}
			if publishPrefix != "" {
				a.RegistryImage = publishPrefix + "/" + tag
				if _, e = cli.Run(ctx, "tag", tag, a.RegistryImage); e != nil {
					return nil, e
				}
				if e = runBuild(20*time.Minute, "REGISTRY_PUSH", nil, "push", a.RegistryImage); e != nil {
					return nil, e
				}
				raw, e := cli.Run(ctx, "image", "inspect", "--format", `{{join .RepoDigests ","}}`, a.RegistryImage)
				if e != nil {
					return nil, e
				}
				repo := publishPrefix + "/" + name + "@"
				for _, d := range strings.Split(raw, ",") {
					if strings.HasPrefix(d, repo) && registryDigestPattern.MatchString(strings.TrimPrefix(d, repo)) {
						if a.Digest != "" && a.Digest != d {
							return nil, errors.New("REGISTRY_BUILD_DIGEST_AMBIGUOUS")
						}
						a.Digest = d
					}
				}
				if a.Digest == "" {
					return nil, errors.New("REGISTRY_BUILD_DIGEST_MISSING")
				}
			} else {
				a.Archive = "images.tar"
			}
			result = append(result, a)
			tags = append(tags, tag)
		}
		if publishPrefix == "" {
			if err := check(ctx); err != nil {
				return nil, err
			}
			part := filepath.Join(output, "images.tar.part")
			f, e := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return nil, e
			}
			defer os.Remove(part)
			c, cancel := context.WithTimeout(ctx, 20*time.Minute)
			cmd := command(c, false, nil, append([]string{"save"}, tags...)...)
			cmd.Stdout = f
			e = cmd.Run()
			cancel()
			if e == nil {
				e = f.Sync()
			}
			e = errors.Join(e, f.Close())
			if e != nil {
				return nil, e
			}
			if e = os.Rename(part, filepath.Join(output, "images.tar")); e != nil {
				return nil, e
			}
		}
		if err := check(ctx); err != nil {
			return nil, err
		}
		return result, nil
	})
}

func WriteRegistryBuildArtifacts(output string, artifacts []RegistryImageArtifact) error {
	raw, err := json.MarshalIndent(artifacts, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(output, "registry-artifacts.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
