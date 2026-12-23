package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" // APK v2 RSA and Q1 wire format, not a new identity hash.
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Read-only APK v2 snapshot preflight. It neither executes package scripts nor
// replaces apk-tools' independent signature, solver and archive checks during
// isolated installation. The authority must be supplied independently of the
// plan, by the trusted resolver (not by an app or a downloaded index).
type apkTrust struct {
	artifact, base, app, arch, distribution string
	keys                                    map[string][]APKKey
}

func (t apkTrust) check(p APKRevisionPlan) error {
	if t.artifact != p.ArtifactDigest || t.base != p.RuntimeBaseDigest || t.app != p.App || t.arch != p.Architecture || t.distribution != p.Distribution {
		return errors.New("P4_RESOLUTION_AUTHORITY_MISMATCH")
	}
	for _, r := range p.Repositories {
		approved := t.keys[r.ID]
		if len(approved) == 0 || len(approved) != len(r.Keys) {
			return errors.New("P4_REPOSITORY_NOT_APPROVED")
		}
		for _, k := range r.Keys {
			found := false
			for _, a := range approved {
				if k == a {
					found = true
				}
			}
			if !found {
				return errors.New("P4_REPOSITORY_KEY_NOT_APPROVED")
			}
		}
	}
	return nil
}

// Use explicit compressed-byte and expanded metadata limits. Read from the
// verified manager-owned cache, never an app-selected filesystem location.
func verifiedAPKBytes(ctx context.Context, dir, id string, remaining *int64) ([]byte, error) {
	f, e := readAPKBlob(dir, id)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if st.Size() > *remaining || st.Size() <= 0 {
		return nil, errors.New("P4_VERIFY_BUDGET")
	}
	var b bytes.Buffer
	if e = copyAPKBlob(ctx, &b, f, id, st.Size()); e != nil {
		return nil, e
	}
	*remaining -= st.Size()
	return b.Bytes(), nil
}

func apkPublicKey(raw []byte) (*rsa.PublicKey, error) {
	b, rest := pem.Decode(raw)
	if b == nil || len(bytes.TrimSpace(rest)) != 0 || len(b.Headers) != 0 {
		return nil, errors.New("P4_INVALID_RSA_KEY")
	}
	var key *rsa.PublicKey
	switch b.Type {
	case "PUBLIC KEY":
		v, e := x509.ParsePKIXPublicKey(b.Bytes)
		if e != nil {
			return nil, e
		}
		key, _ = v.(*rsa.PublicKey)
	case "RSA PUBLIC KEY":
		var e error
		key, e = x509.ParsePKCS1PublicKey(b.Bytes)
		if e != nil {
			return nil, e
		}
	}
	if key == nil || key.N.BitLen() < 2048 {
		return nil, errors.New("P4_INVALID_RSA_KEY")
	}
	return key, nil
}

// Verify at least one approved per-repository signature. Unsupported formats
// are not treated as trusted. SHA-1 is confined to the existing APK v2 format;
// the independent artifact, snapshot and cache identities remain SHA-256.
func apkSignedMember(raw []byte, keys map[string]*rsa.PublicKey, limit int64) (metadata, signed, tail []byte, err error) {
	sig, _, rest, e := apkMember(raw, 64<<10)
	if e != nil {
		return nil, nil, nil, e
	}
	metadata, signed, tail, e = apkMember(rest, limit)
	if e != nil {
		return nil, nil, nil, e
	}
	valid := false
	seen := map[string]bool{}
	e = apkTar(sig, func(name string, b []byte) error {
		if seen[name] || !strings.HasPrefix(name, ".SIGN.") {
			return errors.New("P4_INVALID_SIGNATURE_ENTRY")
		}
		seen[name] = true
		alg, keyName, ok := strings.Cut(strings.TrimPrefix(name, ".SIGN."), ".")
		if !ok {
			return errors.New("P4_INVALID_SIGNATURE_ENTRY")
		}
		key := keys[keyName]
		if key == nil {
			return nil
		}
		var h crypto.Hash
		var sum []byte
		switch alg {
		case "RSA":
			v := sha1.Sum(signed)
			h = crypto.SHA1
			sum = v[:]
		case "RSA256":
			v := sha256.Sum256(signed)
			h = crypto.SHA256
			sum = v[:]
		case "RSA512":
			v := sha512.Sum512(signed)
			h = crypto.SHA512
			sum = v[:]
		default:
			return nil
		}
		if rsa.VerifyPKCS1v15(key, h, sum, b) == nil {
			valid = true
		}
		return nil
	})
	if e != nil {
		return nil, nil, nil, e
	}
	if !valid {
		return nil, nil, nil, errors.New("P4_UNTRUSTED_SIGNATURE")
	}
	return metadata, signed, tail, nil
}

type apkIndexEntry struct {
	name, version, arch, checksum string
	size                          int64
	installedSize                 uint64
	hasInstalledSize              bool
	// Set only after signature, membership and payload verification. The
	// installed DB may retain either the repository or archive architecture.
	archiveArch string
}

// Parse the exact fields used for membership. The native APK solver remains
// authoritative for dependency/version/provider semantics.
func apkIndexEntries(raw []byte) (map[string]apkIndexEntry, error) {
	entries := map[string]apkIndexEntry{}
	fields := map[string]string{}
	flush := func() error {
		if len(fields) == 0 {
			return nil
		}
		size, e := strconv.ParseInt(fields["S"], 10, 64)
		v := apkIndexEntry{name: fields["P"], version: fields["V"], arch: fields["A"], checksum: fields["C"], size: size}
		if installed, ok := fields["I"]; ok {
			n, err := strconv.ParseUint(installed, 10, 63)
			if err != nil {
				return errors.New("P4_INVALID_INDEX_RECORD")
			}
			v.installedSize, v.hasInstalledSize = n, true
		}
		check, e2 := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.checksum, "Q1"))
		if e != nil || e2 != nil || size <= 0 || !strings.HasPrefix(v.checksum, "Q1") || len(check) != sha1.Size || v.name == "" || v.version == "" || v.arch == "" {
			return errors.New("P4_INVALID_INDEX_RECORD")
		}
		k := v.name + "\x00" + v.version + "\x00" + v.arch
		if _, ok := entries[k]; ok {
			return errors.New("P4_DUPLICATE_INDEX_RECORD")
		}
		entries[k] = v
		fields = map[string]string{}
		return nil
	}
	s := bufio.NewScanner(bytes.NewReader(raw))
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		line := s.Text()
		if line == "" {
			if e := flush(); e != nil {
				return nil, e
			}
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || len(k) != 1 {
			return nil, errors.New("P4_INVALID_INDEX_LINE")
		}
		switch k {
		case "P", "V", "A", "C", "S", "I":
			if _, ok := fields[k]; ok {
				return nil, errors.New("P4_DUPLICATE_INDEX_FIELD")
			}
			fields[k] = v
		}
	}
	if e := s.Err(); e != nil {
		return nil, e
	}
	if e := flush(); e != nil {
		return nil, e
	}
	if len(entries) == 0 {
		return nil, errors.New("P4_EMPTY_INDEX")
	}
	return entries, nil
}
func apkVerifiedIndex(raw []byte, keys map[string]*rsa.PublicKey) (map[string]apkIndexEntry, error) {
	meta, _, tail, e := apkSignedMember(raw, keys, 64<<20)
	if e != nil {
		return nil, e
	}
	if len(tail) != 0 {
		return nil, errors.New("P4_INDEX_TRAILING_MEMBER")
	}
	var index []byte
	e = apkTar(meta, func(name string, b []byte) error {
		switch name {
		case "APKINDEX":
			if index != nil {
				return errors.New("P4_DUPLICATE_INDEX")
			}
			index = b
		case "DESCRIPTION":
		default:
			return errors.New("P4_INVALID_INDEX_ENTRY")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return apkIndexEntries(index)
}
func apkVerifyPackage(raw []byte, keys map[string]*rsa.PublicKey, entries map[string]apkIndexEntry, pkg APKPackage, arch string, collect func(apkIndexEntry)) error {
	meta, signed, tail, e := apkSignedMember(raw, keys, 8<<20)
	if e != nil {
		return e
	}
	if len(tail) == 0 {
		return errors.New("P4_PACKAGE_DATA_MISSING")
	}
	fields, e := apkPackageFields(meta)
	if e != nil {
		return e
	}
	a := fields["arch"]
	if fields["pkgname"] != pkg.Name || fields["pkgver"] != pkg.Version || (a != arch && a != "noarch") {
		return errors.New("P4_PACKAGE_IDENTITY_MISMATCH")
	}
	// The resolver's local archive path contains the target architecture,
	// not the architecture declared in .PKGINFO. Require the same unique
	// applicable signed record that the resolver could select at that path.
	prefix := pkg.Name + "\x00" + pkg.Version + "\x00"
	entry, targetOK := entries[prefix+arch]
	independent, independentOK := entries[prefix+"noarch"]
	if targetOK && independentOK {
		return apkIndexMembershipError(ErrAPKIndexRecordMissing)
	}
	if !targetOK {
		entry = independent
	}
	if (!targetOK && !independentOK) || entry.name != pkg.Name || entry.version != pkg.Version || (entry.arch != arch && entry.arch != "noarch") || !apkArchiveMatchesIndexArch(a, entry.arch) {
		return apkIndexMembershipError(ErrAPKIndexRecordMissing)
	}
	if e := apkCheckIndexMembership(signed, int64(len(raw)), entry.checksum, entry.size); e != nil {
		return e
	}
	if fmt.Sprintf("%x", sha256.Sum256(tail)) != fields["datahash"] {
		return errors.New("P4_PACKAGE_DATA_DIGEST")
	}
	if collect != nil {
		entry.archiveArch = a
		collect(entry)
	}
	return nil
}

// verifyAPKSnapshot checks an already acquired, pinned resolution. It does not
// resolve missing dependencies, fetch from the network, or authorize a root.
// The manager must hold its acquisition lock. Budget bounds compressed bytes;
// the caller also needs to enforce job memory/disk/time limits.
func verifyAPKSnapshot(ctx context.Context, root string, p APKRevisionPlan, trust apkTrust, maxBytes int64) error {
	return collectAPKSnapshot(ctx, root, p, trust, maxBytes, nil)
}

func collectAPKSnapshot(ctx context.Context, root string, p APKRevisionPlan, trust apkTrust, maxBytes int64, collect func(apkIndexEntry)) error {
	c, e := p.canonical()
	if e != nil {
		return e
	}
	if e = trust.check(c); e != nil {
		return e
	}
	if maxBytes <= 0 {
		return errors.New("P4_VERIFY_BUDGET")
	}
	dir, e := apkCacheDir(root)
	if e != nil {
		return e
	}
	for _, r := range c.Repositories {
		if e = ctx.Err(); e != nil {
			return e
		}
		keys, entries, e := verifiedAPKRepository(ctx, dir, r, &maxBytes)
		if e != nil {
			return e
		}
		for _, pkg := range c.Packages {
			if pkg.Repository != r.ID {
				continue
			}
			raw, e := verifiedAPKBytes(ctx, dir, pkg.Digest, &maxBytes)
			if e != nil {
				return e
			}
			if e = apkVerifyPackage(raw, keys, entries, pkg, c.Architecture, collect); e != nil {
				return e
			}
		}
	}
	return ctx.Err()
}

// verifyAndStageAPKInputs keeps the existing staging layout and refuses to
// create a job for failed signature or membership evidence. No root is
// published; native apk-tools validation in the isolated installer is still
// mandatory. The same manager lock covers cache verification and staging.
func verifyAndStageAPKInputs(ctx context.Context, root, job string, p APKRevisionPlan, trust apkTrust, maxBytes int64) (string, error) {
	prepared, err := prepareAPKInstall(ctx, root, job, p, trust, maxBytes)
	return prepared.directory, err
}

// Local manager entry point for P4's future trusted acquisition caller. Not
// exposed to any app, transport or Core API; it grants no execution authority.
func (m *Manager) stageVerifiedAPK(ctx context.Context, job string, p APKRevisionPlan, trust apkTrust, maxBytes int64) (apkInstallPreparation, error) {
	if m == nil || m.create == nil {
		return apkInstallPreparation{}, errors.New("P4_TRUSTED_MANAGER_REQUIRED")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return prepareAPKInstall(ctx, managedRoot, job, p, trust, maxBytes)
}

// Verify the same pinned key and repository bytes for pre-resolution and final
// installation. The caller has already checked independent key authority.
func verifiedAPKRepository(ctx context.Context, dir string, r APKRepository, remaining *int64) (map[string]*rsa.PublicKey, map[string]apkIndexEntry, error) {
	keys := map[string]*rsa.PublicKey{}
	for _, k := range r.Keys {
		b, e := verifiedAPKBytes(ctx, dir, k.Digest, remaining)
		if e != nil {
			return nil, nil, e
		}
		key, e := apkPublicKey(b)
		if e != nil {
			return nil, nil, e
		}
		keys[k.Name] = key
	}
	b, e := verifiedAPKBytes(ctx, dir, r.IndexDigest, remaining)
	if e != nil {
		return nil, nil, e
	}
	entries, e := apkVerifiedIndex(b, keys)
	if e != nil {
		return nil, nil, e
	}
	return keys, entries, nil
}
