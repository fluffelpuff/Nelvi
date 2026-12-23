package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

// APK v2 uses concatenated gzip members. bytes.Reader implements ReadByte,
// so Multistream(false) preserves the exact boundary of the signed bytes.
func apkMember(raw []byte, max int64) (expanded, compressed, tail []byte, err error) {
	r := bytes.NewReader(raw)
	z, e := gzip.NewReader(r)
	if e != nil {
		return nil, nil, nil, e
	}
	defer z.Close()
	z.Multistream(false)
	b, e := io.ReadAll(io.LimitReader(z, max+1))
	if e != nil {
		return nil, nil, nil, e
	}
	if int64(len(b)) > max {
		return nil, nil, nil, errors.New("P4_METADATA_LIMIT")
	}
	n := len(raw) - r.Len()
	if n <= 0 {
		return nil, nil, nil, errors.New("P4_INVALID_GZIP_MEMBER")
	}
	return b, raw[:n], raw[n:], nil
}

// Visit only bounded metadata, never extract paths. Require exact regular
// entries and reject hidden non-zero content after the tar end marker.
func apkTar(raw []byte, visit func(string, []byte) error) error {
	r := bytes.NewReader(raw)
	tr := tar.NewReader(r)
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			return errors.New("P4_INVALID_METADATA_ENTRY")
		}
		if h.Size < 0 || h.Size > int64(len(raw)) {
			return errors.New("P4_METADATA_ENTRY_LIMIT")
		}
		b, e := io.ReadAll(tr)
		if e != nil {
			return e
		}
		if e = visit(h.Name, b); e != nil {
			return e
		}
	}
	rest, e := io.ReadAll(r)
	if e != nil {
		return e
	}
	for _, v := range rest {
		if v != 0 {
			return errors.New("P4_TRAILING_METADATA")
		}
	}
	return nil
}

// Package metadata is parsed once by the same code in the manager and DEV Lab.
func apkPackageFields(meta []byte) (map[string]string, error) {
	var info []byte
	err := apkTar(meta, func(name string, b []byte) error {
		if name == ".PKGINFO" {
			if info != nil {
				return errors.New("P4_DUPLICATE_PKGINFO")
			}
			info = b
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(info), "\n") {
		k, v, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		switch k {
		case "pkgname", "pkgver", "arch", "datahash":
			if _, ok := fields[k]; ok {
				return nil, errors.New("P4_DUPLICATE_PACKAGE_FIELD")
			}
			fields[k] = v
		}
	}
	return fields, nil
}

var (
	ErrAPKIndexRecordMissing = errors.New("P4_PACKAGE_INDEX_RECORD_MISSING")
	ErrAPKIndexChecksum      = errors.New("P4_PACKAGE_INDEX_CHECKSUM_MISMATCH")
	ErrAPKIndexSize          = errors.New("P4_PACKAGE_INDEX_SIZE_MISMATCH")
)

func apkIndexMembershipError(cause error) error {
	return fmt.Errorf("P4_PACKAGE_NOT_IN_SIGNED_INDEX: %w", cause)
}

func apkCheckIndexMembership(signed []byte, rawSize int64, checksum string, size int64) error {
	h := sha1.Sum(signed)
	if checksum != "Q1"+base64.StdEncoding.EncodeToString(h[:]) {
		return apkIndexMembershipError(ErrAPKIndexChecksum)
	}
	if size != rawSize {
		return apkIndexMembershipError(ErrAPKIndexSize)
	}
	return nil
}

// Alpine may rewrite the index architecture to the repository architecture
// while the signed control member of an architecture-independent package
// remains noarch. Never accept the inverse or another CPU architecture.
func apkArchiveMatchesIndexArch(archive, index string) bool {
	switch index {
	case "noarch":
		return archive == "noarch"
	case "aarch64", "x86_64":
		return archive == index || archive == "noarch"
	default:
		return false
	}
}

// CheckAPKArchiveSelection compares acquired bytes with the exact selected
// signed-index record. This is a cache admission check, NOT signature or
// publication authority: the manager independently verifies repository keys,
// index and archive signatures, membership and payload before installation.
// The caller must enforce the archive byte budget before reading raw.
func CheckAPKArchiveSelection(raw []byte, pkg APKPackage, indexArch, checksum string, size int64) error {
	if int64(len(raw)) != size {
		return apkIndexMembershipError(ErrAPKIndexSize)
	}
	_, _, rest, err := apkMember(raw, 64<<10)
	if err != nil {
		return err
	}
	meta, signed, tail, err := apkMember(rest, 8<<20)
	if err != nil {
		return err
	}
	if len(tail) == 0 {
		return errors.New("P4_PACKAGE_DATA_MISSING")
	}
	fields, err := apkPackageFields(meta)
	if err != nil {
		return err
	}
	if fields["pkgname"] != pkg.Name || fields["pkgver"] != pkg.Version || !apkArchiveMatchesIndexArch(fields["arch"], indexArch) {
		return apkIndexMembershipError(ErrAPKIndexRecordMissing)
	}
	if err := apkCheckIndexMembership(signed, int64(len(raw)), checksum, size); err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(tail)) != fields["datahash"] {
		return errors.New("P4_PACKAGE_DATA_DIGEST")
	}
	return nil
}
