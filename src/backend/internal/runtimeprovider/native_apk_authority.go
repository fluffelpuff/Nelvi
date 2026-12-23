package runtimeprovider

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"nelvi/internal/nar"
)

const NativeAPKInstallAuthorizationPath = "/_nelvi/internal/runtime/native-installations/authorize"

// NativeAPKInstallProof identifies a claimed canonical job and one exact
// signed component. Repository URLs, keys and resource budgets are never
// supplied by the UI or by this proof.
type NativeAPKInstallProof struct {
	JobID          string                    `json:"jobId"`
	Attempt        int                       `json:"attempt"`
	LeaseOwner     string                    `json:"leaseOwner"`
	ProviderID     string                    `json:"providerId"`
	Generation     NativeLifecycle           `json:"generation"`
	AppID          string                    `json:"appId"`
	ArtifactSHA256 string                    `json:"artifactSha256"`
	Phase          NativeAPKPhase            `json:"phase,omitempty"`
	Migration      *nar.NativeAPKPublication `json:"migration,omitempty"`
}

var nativeAPKJobPattern = regexp.MustCompile(`^job-[a-f0-9]{32}$`)
var nativeAPKDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Used only for reading diagnostics for an already authorized canonical job.
func ValidNativeAPKJobID(id string) bool { return nativeAPKJobPattern.MatchString(id) }

func (p NativeAPKInstallProof) Valid() bool {
	if r := p.Migration; r != nil && (p.Phase != "" || r.AppID != p.AppID || r.ProviderID != p.ProviderID || r.ArtifactSHA256 != p.ArtifactSHA256 || !nativeAPKDigestPattern.MatchString(r.RevisionSHA256) || !nativeAPKDigestPattern.MatchString(r.RootSHA256)) {
		return false
	}
	if p.Phase != "" {
		if _, _, ok := p.Phase.Progress(); !ok {
			return false
		}
	}
	return ValidNativeAPKJobID(p.JobID) && p.Attempt > 0 && p.LeaseOwner != "" && len(p.LeaseOwner) <= 512 && p.ProviderID != "" && len(p.ProviderID) <= 512 && p.Generation.Known() && p.Generation.RecoveryTarget == "" && p.AppID != "" && len(p.AppID) <= 512 && nativeAPKDigestPattern.MatchString(p.ArtifactSHA256)
}

// The existing service credential and Core job store are the only authority.
func (c ControllerClient) AuthorizeNativeAPKInstall(ctx context.Context, p NativeAPKInstallProof) (nar.NativeInstallDeclaration, error) {
	var out nar.NativeInstallDeclaration
	denied := errors.New("native APK install authorization denied")
	if !p.Valid() || ctx.Err() != nil {
		return out, denied
	}
	client := http.Client{Timeout: 2 * time.Second}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.HTTP = &client
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if c.post(ctx, NativeAPKInstallAuthorizationPath, p, &out) != nil || out.AppID != p.AppID || out.ArtifactSHA256 != p.ArtifactSHA256 || out.Runtime.ValidateInstall(out.Install) != nil || ctx.Err() != nil {
		return nar.NativeInstallDeclaration{}, denied
	}
	return out, nil
}
