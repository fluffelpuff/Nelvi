package update

import (
	"crypto/sha1" // Angular SW's specified content digest; release inventory remains SHA-256.
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func verifyFrontendSW(raw []byte, meta Manifest, read func(string) ([]byte, error)) error {
	var sw struct {
		Index     string
		AppData   struct{ Nelvi struct{ Version string } }
		HashTable map[string]string
	}
	if json.Unmarshal(raw, &sw) != nil || sw.Index != "/index.html" || sw.AppData.Nelvi.Version != meta.Version || sw.HashTable[sw.Index] == "" {
		return errors.New("FRONTEND_WORKER_VERSION_OR_INDEX_MISMATCH")
	}
	for path, digest := range sw.HashTable {
		rel := strings.TrimPrefix(path, "/")
		if !strings.HasPrefix(path, "/") || !safeReleaseRelativePath(rel) || !releaseFileDigest.MatchString(meta.Files["frontend/"+rel]) {
			return errors.New("FRONTEND_WORKER_ASSET_NOT_IN_RELEASE")
		}
		b, e := read(rel)
		if e != nil {
			return e
		}
		sum := sha1.Sum(b)
		if hex.EncodeToString(sum[:]) != digest {
			return fmt.Errorf("FRONTEND_WORKER_ASSET_HASH_MISMATCH: %s", rel)
		}
	}
	return nil
}
