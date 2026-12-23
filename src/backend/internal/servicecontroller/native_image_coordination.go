package servicecontroller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"nelvi/internal/nar"
)

// The engine's own image aliases are durable retention evidence, not a second
// package registry. The Core's NAR inventory remains authoritative. Aliases
// survive stopped/replaced controllers and do not create running services.
const nativeCachePrefix = "nelvi-native-cache/"
const nativeCacheOwned = nativeCachePrefix + "owned-"
const nativeCachePin = nativeCachePrefix + "pin-"
const nativeCacheIntent = nativeCachePrefix + "intent-"
const nativeCacheEnrolled = nativeCachePrefix + "enrolled-"

var errNativeImageCoordinationBusy = errors.New("native image coordination busy")

// NativeImageClaim includes the immutable registry digest even when an older
// explicitly approved package did not declare an image ID.
type NativeImageClaim struct {
	Reference string `json:"reference"`
	ImageID   string `json:"imageId,omitempty"`
}

type NativeImageReferenceSnapshot struct {
	CoreStartedAt time.Time          `json:"coreStartedAt"`
	Claims        []NativeImageClaim `json:"claims"`
}

type NativeImageCollection struct {
	Coordinated bool `json:"coordinated"`
	Removed     int  `json:"removed"`
}

func nativeCacheHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func nativeImageHex(id string) string { return strings.TrimPrefix(id, "sha256:") }
func nativeOwnedAlias(ref, id string) string {
	return nativeCacheOwned + nativeCacheHash(ref) + ":" + nativeImageHex(id)
}
func (c *DockerController) nativePinPrefix() string {
	return nativeCachePin + nativeCacheHash(c.cfg.CoreInstanceID) + ":"
}
func (c *DockerController) nativePinAlias(id string) string {
	return c.nativePinPrefix() + nativeImageHex(id)
}
func (c *DockerController) nativeIntentPrefix() string {
	return nativeCacheIntent + nativeCacheHash(c.cfg.CoreInstanceID) + ":"
}
func (c *DockerController) nativeIntentAlias(id string) string {
	return c.nativeIntentPrefix() + nativeImageHex(id)
}

func (c *DockerController) nativeReferenceLock(ctx context.Context) (func(), error) {
	if c.cfg.NativeImageReferenceLock == nil {
		return nil, errors.New("native image coordination unavailable")
	}
	if !c.nativeImageProviderEnabled() || !c.cfg.RequireExpectedDaemon || c.cfg.ExpectedDaemonID == "" {
		return nil, errors.New("managed native image provider unavailable")
	}
	return c.cfg.NativeImageReferenceLock(ctx)
}

func (c *DockerController) nativeTag(ctx context.Context, id, tag string) error {
	if !validNativeImageID(id) {
		return errors.New("invalid native image retention identity")
	}
	aliases, _, err := c.nativeImageAliases(ctx)
	if err != nil {
		return err
	}
	if existing, ok := aliases[tag]; ok {
		if existing != id {
			return errors.New("native image retention alias conflict")
		}
		return nil
	}
	if _, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "tag", id, tag); err != nil {
		return err
	}
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", "--format", "{{.Id}}", tag)
	if err != nil || strings.TrimSpace(string(raw)) != id {
		return errors.New("native image alias identity not verified")
	}
	return nil
}

// Complete daemon image observation also distinguishes an actual new download
// from attaching a registry digest to an already present foreign image.
func (c *DockerController) nativeImageAliases(ctx context.Context) (map[string]string, map[string]bool, error) {
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "ls", "--all", "--no-trunc", "--format", "{{.Repository}}:{{.Tag}}|{{.ID}}")
	if err != nil {
		return nil, nil, err
	}
	aliases := map[string]string{}
	ids := map[string]bool{}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) > 8192 {
		return nil, nil, errors.New("daemon image inventory exceeds bound")
	}
	for _, line := range lines {
		if line == "" {
			continue
		}
		p := strings.Split(line, "|")
		if len(p) != 2 || !validNativeImageID(p[1]) || p[0] == "" {
			return nil, nil, errors.New("invalid daemon image inventory")
		}
		ids[p[1]] = true
		if strings.Contains(p[0], "<none>") {
			continue
		}
		if old, ok := aliases[p[0]]; ok && old != p[1] {
			return nil, nil, errors.New("ambiguous daemon image alias")
		}
		aliases[p[0]] = p[1]
		if strings.HasPrefix(p[0], nativeCacheOwned) {
			parts := strings.Split(strings.TrimPrefix(p[0], nativeCacheOwned), ":")
			if len(parts) != 2 || !containerIDPattern.MatchString(parts[0]) || parts[1] != nativeImageHex(p[1]) {
				return nil, nil, errors.New("invalid managed cache ownership alias")
			}
		}
		if strings.HasPrefix(p[0], nativeCachePin) {
			parts := strings.Split(strings.TrimPrefix(p[0], nativeCachePin), ":")
			if len(parts) != 2 || !containerIDPattern.MatchString(parts[0]) || parts[1] != nativeImageHex(p[1]) {
				return nil, nil, errors.New("invalid managed retention alias")
			}
		}
		if strings.HasPrefix(p[0], nativeCacheIntent) {
			parts := strings.Split(strings.TrimPrefix(p[0], nativeCacheIntent), ":")
			if len(parts) != 2 || !containerIDPattern.MatchString(parts[0]) || !containerIDPattern.MatchString(parts[1]) {
				return nil, nil, errors.New("invalid managed intent alias")
			}
		}
	}
	return aliases, ids, nil
}

type nativeImageAliasInspection struct {
	ID          string `json:"Id"`
	RepoTags    []string
	RepoDigests []string
}

func (c *DockerController) nativeInspectAliases(ctx context.Context, id string) (nativeImageAliasInspection, error) {
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", id)
	if err != nil {
		return nativeImageAliasInspection{}, err
	}
	var list []nativeImageAliasInspection
	if json.Unmarshal(raw, &list) != nil || len(list) != 1 || list[0].ID != id {
		return nativeImageAliasInspection{}, errors.New("invalid image alias inspection")
	}
	return list[0], nil
}

func (c *DockerController) nativeInspectOwned(ctx context.Context, id string) (nativeImageAliasInspection, error) {
	raw, err := c.runner.Run(ctx, c.cfg.TempDir, "image", "inspect", id)
	if err != nil {
		return nativeImageAliasInspection{}, err
	}
	im, err := nar.InspectNativeImageConfiguration(raw)
	if err != nil || im.ID != id {
		return nativeImageAliasInspection{}, errors.New("managed cache image runtime identity no longer verified")
	}
	var aliases []nativeImageAliasInspection
	if json.Unmarshal(raw, &aliases) != nil || len(aliases) != 1 || aliases[0].ID != id {
		return nativeImageAliasInspection{}, errors.New("invalid managed cache image aliases")
	}
	return aliases[0], nil
}

// Releasing a Nelvi retention alias must not delete an independently present
// image. Check the exact alias and another remaining reference first.
func (c *DockerController) releaseNativeRetentionAlias(ctx context.Context, alias, id string) error {
	im, err := c.nativeInspectAliases(ctx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(im.RepoTags, alias) {
		return errors.New("native image retention alias changed")
	}
	if len(im.RepoTags) == 1 && len(im.RepoDigests) == 0 {
		return nil
	}
	_, err = c.runner.Run(ctx, c.cfg.TempDir, "image", "rm", "--no-prune", alias)
	return err
}

// Every existing Core/controller pair, including stopped pairs, must have
// published at least one complete snapshot for its actual start generation.
// A missing/ambiguous peer blocks collection; its old pins remain durable.
type nativeImagePeer struct{ owner, core, controller, coreStarted, controllerStarted, controllerImage string }

func (p nativeImagePeer) enrollment() string {
	return nativeCacheEnrolled + nativeCacheHash(p.owner) + ":" + nativeCacheHash(p.core+"\x00"+p.coreStarted+"\x00"+p.controller+"\x00"+p.controllerStarted)
}

func (c *DockerController) nativeImagePeers(ctx context.Context, owner ...string) (map[string]nativeImagePeer, error) {
	peers := map[string]nativeImagePeer{}
	for _, component := range []string{"core", "service-controller"} {
		args := []string{"container", "ls", "--all", "--no-trunc", "--quiet", "--filter", "label=" + componentLabel + "=" + component}
		if len(owner) == 1 {
			args = append(args, "--filter", "label="+coreInstanceLabel+"="+owner[0])
		}
		raw, err := c.runner.Run(ctx, c.cfg.TempDir, args...)
		if err != nil {
			return nil, err
		}
		ids := strings.Fields(string(raw))
		if len(ids) > 1024 {
			return nil, errors.New("native image peer inventory exceeds bound")
		}
		for _, id := range ids {
			if !containerIDPattern.MatchString(id) {
				return nil, errors.New("invalid peer container identity")
			}
			raw, err = c.runner.Run(ctx, c.cfg.TempDir, "container", "inspect", "--format", "{{.Id}}|{{.Image}}|{{index .Config.Labels \"org.nelvi.instance\"}}|{{index .Config.Labels \"org.nelvi.component\"}}|{{.State.StartedAt}}", id)
			if err != nil {
				return nil, err
			}
			p := strings.Split(strings.TrimSpace(string(raw)), "|")
			if len(p) != 5 || p[0] != id || !validNativeImageID(p[1]) || !contextIDPattern.MatchString(p[2]) || p[3] != component {
				return nil, errors.New("invalid native image peer observation")
			}
			if len(owner) == 1 && p[2] != owner[0] {
				return nil, errors.New("unexpected peer owner")
			}
			start, err := time.Parse(time.RFC3339Nano, p[4])
			if err != nil || start.IsZero() {
				return nil, errors.New("native image peer not started")
			}
			peer := peers[p[2]]
			peer.owner = p[2]
			if component == "core" {
				if peer.core != "" {
					return nil, errors.New("ambiguous Core identity")
				}
				peer.core = id
				peer.coreStarted = p[4]
			} else {
				if peer.controller != "" {
					return nil, errors.New("ambiguous Controller identity")
				}
				peer.controller = id
				peer.controllerStarted = p[4]
				peer.controllerImage = p[1]
			}
			peers[p[2]] = peer
		}
	}
	for _, p := range peers {
		if p.core == "" || p.controller == "" {
			return nil, errors.New("incomplete native image peer inventory")
		}
	}
	return peers, nil
}

func sameNativeImagePeers(a, b map[string]nativeImagePeer) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
func nativePeerEnrollmentComplete(peers map[string]nativeImagePeer, aliases map[string]string) bool {
	if len(peers) == 0 {
		return false
	}
	for _, peer := range peers {
		if aliases[peer.enrollment()] != peer.controllerImage {
			return false
		}
	}
	return true
}

func validNativeClaim(claim NativeImageClaim) bool {
	return (nar.NativeAppSpec{Image: claim.Reference, ImageID: claim.ImageID, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"}).Validate() == nil
}

func (c *DockerController) nativeClaimIdentity(ctx context.Context, claim NativeImageClaim) (string, error) {
	if !validNativeClaim(claim) {
		return "", errors.New("invalid native image claim")
	}
	// Retention never grants execution approval. An exact declared ID remains
	// a reference even after the publisher key or registry becomes unavailable.
	if claim.ImageID != "" {
		return claim.ImageID, nil
	}
	// An older explicit approval without a signed ID must still match the
	// actual registry digest; a changed operator pin cannot release the old ID.
	return c.resolveNativeImage(ctx, nar.NativeAppSpec{Image: claim.Reference, CPUMilli: 1, MemoryMiB: 1, PIDs: 1, Network: "none", Persistence: "none"})
}

// Store intent aliases on the existing controller image, so pending jobs
// retain their exact image ID before the image has even been downloaded.
// These aliases do not approve or pull an app image.
func (c *DockerController) RetainNativeImageClaims(ctx context.Context, claims []NativeImageClaim) error {
	if len(claims) == 0 || len(claims) > 1024 {
		return errors.New("invalid native image retention claims")
	}
	c.nativeImageMu.Lock()
	defer c.nativeImageMu.Unlock()
	release, err := c.nativeReferenceLock(ctx)
	if err != nil {
		return err
	}
	defer release()
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return err
	}
	peers, err := c.nativeImagePeers(ctx, c.cfg.CoreInstanceID)
	if err != nil {
		return err
	}
	own, ok := peers[c.cfg.CoreInstanceID]
	if !ok {
		return errors.New("own native image peer not found")
	}
	aliases, _, err := c.nativeImageAliases(ctx)
	if err != nil {
		return err
	}
	for _, claim := range claims {
		id, err := c.nativeClaimIdentity(ctx, claim)
		if err != nil {
			return err
		}
		// An existing intent on an older controller image is equally durable.
		if _, ok := aliases[c.nativeIntentAlias(id)]; ok {
			continue
		}
		if err = c.nativeTag(ctx, own.controllerImage, c.nativeIntentAlias(id)); err != nil {
			return err
		}
		aliases[c.nativeIntentAlias(id)] = own.controllerImage
	}
	_, err = c.RuntimeReadiness(ctx)
	return err
}

func nativeIntentTargets(aliases map[string]string) map[string]bool {
	ids := map[string]bool{}
	for alias := range aliases {
		if strings.HasPrefix(alias, nativeCacheIntent) {
			parts := strings.Split(strings.TrimPrefix(alias, nativeCacheIntent), ":")
			if len(parts) == 2 {
				ids["sha256:"+parts[1]] = true
			}
		}
	}
	return ids
}

// Core calls this while holding the existing NAR component and native session
// lifecycle locks. A successful prepare also pins before package commit, under
// the same outer-host lock. Only this installation's stale pins can be released.
func (c *DockerController) ReconcileNativeImageReferences(ctx context.Context, snapshot NativeImageReferenceSnapshot) (NativeImageCollection, error) {
	var result NativeImageCollection
	if snapshot.Claims == nil || len(snapshot.Claims) > 1024 || snapshot.CoreStartedAt.IsZero() || snapshot.CoreStartedAt.After(time.Now().Add(time.Second)) {
		return result, errors.New("invalid native image reference snapshot")
	}
	for _, claim := range snapshot.Claims {
		if !validNativeClaim(claim) {
			return result, errors.New("invalid native image claim")
		}
	}
	c.nativeImageMu.Lock()
	defer c.nativeImageMu.Unlock()
	release, err := c.nativeReferenceLock(ctx)
	if err != nil {
		return result, err
	}
	defer release()
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return result, err
	}
	peers, err := c.nativeImagePeers(ctx)
	if err != nil {
		return result, err
	}
	own, ok := peers[c.cfg.CoreInstanceID]
	if !ok {
		return result, errors.New("own native image peer not found")
	}
	started, _ := time.Parse(time.RFC3339Nano, own.coreStarted)
	if snapshot.CoreStartedAt.Before(started) {
		return result, errors.New("stale Core reference snapshot")
	}
	required := map[string]bool{}
	for _, claim := range snapshot.Claims {
		id, err := c.nativeClaimIdentity(ctx, claim)
		if err != nil {
			return result, err
		}
		required[id] = true
	}
	aliases, _, err := c.nativeImageAliases(ctx)
	if err != nil {
		return result, err
	}
	for id := range required {
		if _, ok := aliases[c.nativeIntentAlias(id)]; !ok {
			if err = c.nativeTag(ctx, own.controllerImage, c.nativeIntentAlias(id)); err != nil {
				return result, err
			}
		}
	}
	// New pins are installed before removing any stale ones. Never remove the
	// last independent alias of a pre-existing, non-cache-owned image.
	for alias, id := range aliases {
		target := id
		if strings.HasPrefix(alias, c.nativeIntentPrefix()) {
			target = "sha256:" + strings.TrimPrefix(alias, c.nativeIntentPrefix())
		} else if !strings.HasPrefix(alias, c.nativePinPrefix()) {
			continue
		}
		if required[target] {
			continue
		}
		if err = c.releaseNativeRetentionAlias(ctx, alias, id); err != nil {
			return result, err
		}
	}
	after, err := c.nativeImagePeers(ctx)
	if err != nil || !sameNativeImagePeers(peers, after) {
		return result, errors.New("native image peer inventory changed")
	}
	if _, err = c.RuntimeReadiness(ctx); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if aliases[own.enrollment()] != own.controllerImage {
		if err = c.nativeTag(ctx, own.controllerImage, own.enrollment()); err != nil {
			return result, err
		}
	}
	// Avoid accumulating readiness aliases at every Core restart. This only
	// releases this instance's old aliases; it never removes controller images.
	enrollmentPrefix := nativeCacheEnrolled + nativeCacheHash(own.owner) + ":"
	for alias, id := range aliases {
		if alias != own.enrollment() && strings.HasPrefix(alias, enrollmentPrefix) {
			if err = c.releaseNativeRetentionAlias(ctx, alias, id); err != nil {
				return result, err
			}
		}
	}
	aliases, _, err = c.nativeImageAliases(ctx)
	if err != nil {
		return result, err
	}
	if !nativePeerEnrollmentComplete(peers, aliases) {
		return result, nil
	}
	result.Coordinated = true
	// Only exact, verified cache-owned app images (never pre-existing images,
	// runtime base images, controller images or registry aliases of foreign
	// workloads) are candidates. A single live or stopped container retains it.
	candidates := []string{}
	for tag := range aliases {
		if strings.HasPrefix(tag, nativeCacheOwned) {
			candidates = append(candidates, tag)
		}
	}
	sort.Strings(candidates)
	if len(candidates) > 1024 {
		return result, errors.New("native image collection exceeds bound")
	}
	if len(candidates) == 0 {
		return result, nil
	}
	intentTargets := nativeIntentTargets(aliases)
	counts := map[string]uint64{}
	for _, tag := range candidates {
		counts[aliases[tag]] = 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err = c.nativeImageContainerReferencesLocked(ctx, counts); err != nil {
		return result, err
	}
	for _, tag := range candidates {
		id := aliases[tag]
		if counts[id] > 0 || required[id] || intentTargets[id] {
			continue
		}
		im, err := c.nativeInspectOwned(ctx, id)
		if err != nil {
			return result, err
		}
		// Refuse all pins and additional tags, including foreign repository tags.
		// Only an owned tag plus at most one original immutable registry digest.
		if len(im.RepoTags) != 1 || im.RepoTags[0] != tag || len(im.RepoDigests) > 1 {
			continue
		}
		if len(im.RepoDigests) == 1 && (!validNativeClaim(NativeImageClaim{Reference: im.RepoDigests[0], ImageID: id}) || nativeOwnedAlias(im.RepoDigests[0], id) != tag) {
			continue
		}
		current, err := c.nativeImagePeers(ctx)
		if err != nil || !sameNativeImagePeers(peers, current) {
			return result, errors.New("native image peer inventory changed before collection")
		}
		if _, err = c.RuntimeReadiness(ctx); err != nil {
			return result, err
		}
		// Recheck immediately before the mutation, including stopped workloads.
		fresh, err := c.nativeImageContainerReferencesLocked(ctx, map[string]uint64{id: 0})
		if err != nil {
			return result, err
		}
		if fresh[id] > 0 {
			continue
		}
		currentAliases, _, err := c.nativeImageAliases(ctx)
		if err != nil {
			return result, err
		}
		if currentAliases[tag] != id || nativeIntentTargets(currentAliases)[id] || !nativePeerEnrollmentComplete(peers, currentAliases) {
			continue
		}
		// Remove only the original owned registry reference and our private alias.
		// Never remove an image ID with arbitrary repository aliases. Non-force
		// removal and Docker's own container checks protect a concurrent workload.
		if len(im.RepoDigests) == 1 {
			if _, err = c.runner.Run(ctx, c.cfg.TempDir, "image", "rm", "--no-prune", im.RepoDigests[0]); err != nil {
				continue
			}
		}
		im, err = c.nativeInspectOwned(ctx, id)
		if err != nil {
			return result, err
		}
		if len(im.RepoTags) != 1 || im.RepoTags[0] != tag || len(im.RepoDigests) != 0 {
			continue
		}
		if _, err = c.runner.Run(ctx, c.cfg.TempDir, "image", "rm", "--no-prune", tag); err != nil {
			continue
		}
		_, remaining, err := c.nativeImageAliases(ctx)
		if err != nil {
			return result, err
		}
		if remaining[id] {
			return result, fmt.Errorf("native image removal not confirmed")
		}
		result.Removed++
	}
	return result, nil
}
