package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A deployment authority signs the exact inventory bytes outside Nelvi. The
// root-owned public key is provisioned out of band by the infrastructure owner.
// This is an inventory format only: it does not change the private SOCKS wire
// protocol or constitute a physical-host proof.
const authoritySchema = "nelvi.native-egress-inventory/v1"
const authorityLimit = 256 << 10

var authorityDaemon = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_-]{4,249}$`)

type authorityInventory struct {
	Schema      string    `json:"schema"`
	OuterDaemon string    `json:"outerDaemon"`
	IssuedAt    time.Time `json:"issuedAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
	Complete    bool      `json:"complete"`
	Arguments   []string  `json:"arguments"`
}

func trustedAuthorityFile(path string, owner uint32, limit int64) ([]byte, error) {
	// Pin the opened file and require all parents to be root/operator-owned,
	// non-writable by other users, and non-symlinks.
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		raw, ok := st.Sys().(*syscall.Stat_t)
		if !ok || raw.Uid != owner || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
			return nil, errors.New("untrusted authority directory")
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !ok || raw.Uid != owner || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() <= 0 || st.Size() > limit {
		return nil, errors.New("untrusted authority file")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, errors.New("authority file changed")
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, after) || st.Mode() != after.Mode() || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("authority file changed")
	}
	return b, nil
}

func validateAuthority(key, payload, signature []byte, daemon string, now time.Time) (authorityInventory, error) {
	var inv authorityInventory
	public, err := hex.DecodeString(strings.TrimSpace(string(key)))
	if err != nil || len(public) != ed25519.PublicKeySize {
		return inv, errors.New("invalid authority key")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(sig) != ed25519.SignatureSize || len(payload) > authorityLimit || !ed25519.Verify(public, payload, sig) {
		return inv, errors.New("invalid authority signature")
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&inv); err != nil {
		return inv, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return inv, errors.New("trailing authority data")
	}
	if inv.Schema != authoritySchema || !authorityDaemon.MatchString(daemon) || inv.OuterDaemon != daemon || !inv.Complete || inv.IssuedAt.IsZero() || inv.ExpiresAt.IsZero() || inv.IssuedAt.After(now) || !now.Before(inv.ExpiresAt) || !inv.ExpiresAt.After(inv.IssuedAt) || inv.ExpiresAt.Sub(inv.IssuedAt) > 24*time.Hour {
		return inv, errors.New("authority scope or validity invalid")
	}
	args := inv.Arguments
	if len(args) < 4 || len(args) > 4099 {
		return inv, errors.New("authority inventory missing")
	}
	for _, a := range args {
		if a == "" || len(a) > 255 || strings.TrimSpace(a) != a || strings.ContainsAny(a, "\x00\r\n\t ") {
			return inv, errors.New("invalid authority argument")
		}
	}
	gid, err := strconv.ParseUint(args[2], 10, 32)
	if err != nil || gid == 0 || gid > 999999999 || strconv.FormatUint(gid, 10) != args[2] {
		return inv, errors.New("invalid controller group")
	}
	// Reuse the canonical rule validator, including DNS and masked IPv4 prefixes.
	ruleArgs := append([]string{"nelvi-egress0", args[0], "10.253.253.2", args[1]}, args[3:]...)
	if err := renderHostRules(io.Discard, ruleArgs); err != nil {
		return inv, err
	}
	return inv, nil
}

func authorityCommand(w io.Writer, args []string) error {
	if len(args) < 2 || len(args) > 4 || (len(args) == 4 && args[3] != "--snapshot") {
		return errors.New("invalid authority command")
	}
	if os.Geteuid() != 0 || args[0] != "/etc/nelvi/native-egress.authority" {
		return errors.New("outer root authority required")
	}
	dir, daemon := args[0], args[1]
	key, err := trustedAuthorityFile(filepath.Join(dir, "public-key"), 0, 256)
	if err != nil {
		return err
	}
	payload, err := trustedAuthorityFile(filepath.Join(dir, "inventory.json"), 0, authorityLimit)
	if err != nil {
		return err
	}
	signature, err := trustedAuthorityFile(filepath.Join(dir, "inventory.sig"), 0, 256)
	if err != nil {
		return err
	}
	inv, err := validateAuthority(key, payload, signature, daemon, time.Now())
	if err != nil {
		return err
	}
	canonical := strings.Join(inv.Arguments, "\n") + "\n"
	if len(args) >= 3 {
		expected, err := trustedAuthorityFile(args[2], 0, authorityLimit)
		installed := strings.Split(strings.TrimSuffix(string(expected), "\n"), "\n")
		if err != nil || len(installed) < 4 || installed[2] != inv.Arguments[2] {
			return errors.New("authority controller group changed")
		}
		// Pin the exact authority generation, including key and expiry, not just arguments.
		h := sha256.New()
		h.Write(key)
		h.Write([]byte{0})
		h.Write(payload)
		h.Write([]byte{0})
		h.Write(signature)
		if _, err = fmt.Fprintln(w, hex.EncodeToString(h.Sum(nil))); err != nil {
			return err
		}
		if len(args) == 4 {
			_, err = io.WriteString(w, canonical)
		}
		return err
	}
	_, err = io.WriteString(w, canonical)
	return err
}
