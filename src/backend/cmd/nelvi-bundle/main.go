package main

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type checksumDocument struct {
	Algorithm string            `json:"algorithm"`
	Files     map[string]string `json:"files"`
}
type signatureDocument struct {
	Algorithm string `json:"algorithm"`
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
}

func main() {
	source := flag.String("source", "", "bundle source directory")
	output := flag.String("output", "", "output .nelvi file")
	signKey := flag.String("sign-key", "", "optional file containing base64 Ed25519 private key")
	flag.Parse()
	if *source == "" || *output == "" {
		flag.Usage()
		os.Exit(2)
	}
	if !strings.HasSuffix(strings.ToLower(*output), ".nelvi") {
		log.Fatal("output must end in .nelvi")
	}
	root, err := filepath.Abs(*source)
	if err != nil {
		log.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "nelvi-bundle.json")); err != nil || !info.Mode().IsRegular() {
		log.Fatal("source must contain nelvi-bundle.json")
	}
	names := []string{}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("non-regular file not allowed: %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "nelvi-checksums.json" || rel == "nelvi-signature.json" {
			return nil
		}
		names = append(names, rel)
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	sort.Strings(names)
	checks := checksumDocument{Algorithm: "sha256", Files: map[string]string{}}
	payload := map[string][]byte{}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			log.Fatal(err)
		}
		payload[name] = data
		sum := sha256.Sum256(data)
		checks.Files[name] = hex.EncodeToString(sum[:])
	}
	checkRaw, err := json.MarshalIndent(checks, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	checkRaw = append(checkRaw, '\n')
	var sigRaw []byte
	if strings.TrimSpace(*signKey) != "" {
		encoded, err := os.ReadFile(*signKey)
		if err != nil {
			log.Fatal(err)
		}
		keyRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
		if err != nil {
			log.Fatal("invalid base64 signing key")
		}
		if len(keyRaw) != ed25519.PrivateKeySize {
			log.Fatalf("signing key must be %d bytes", ed25519.PrivateKeySize)
		}
		private := ed25519.PrivateKey(keyRaw)
		doc := signatureDocument{Algorithm: "ed25519", PublicKey: base64.StdEncoding.EncodeToString(private.Public().(ed25519.PublicKey)), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(private, checkRaw))}
		sigRaw, err = json.MarshalIndent(doc, "", "  ")
		if err != nil {
			log.Fatal(err)
		}
		sigRaw = append(sigRaw, '\n')
	}
	if err := os.MkdirAll(filepath.Dir(*output), 0o755); err != nil {
		log.Fatal(err)
	}
	f, err := os.OpenFile(*output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		log.Fatal(err)
	}
	zw := zip.NewWriter(f)
	write := func(name string, data []byte) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o600)
		w, err := zw.CreateHeader(h)
		if err != nil {
			log.Fatal(err)
		}
		if _, err := io.Copy(w, strings.NewReader(string(data))); err != nil {
			log.Fatal(err)
		}
	}
	for _, name := range names {
		write(name, payload[name])
	}
	write("nelvi-checksums.json", checkRaw)
	if len(sigRaw) > 0 {
		write("nelvi-signature.json", sigRaw)
	}
	if err := zw.Close(); err != nil {
		log.Fatal(err)
	}
	if err := f.Sync(); err != nil {
		log.Fatal(err)
	}
	if err := f.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s (%d payload files, signed=%t)\n", *output, len(names), len(sigRaw) > 0)
}
