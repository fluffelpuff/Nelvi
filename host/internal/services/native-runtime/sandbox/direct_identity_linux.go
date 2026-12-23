package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The APK root is independent of Native Runtime's own account database.
// Supply the account for the actual unprivileged process in the private
// session overlay, before the application starts. Preserve package accounts;
// do not modify the published root, profiles or the host account database.
func prepareNativeAppIdentity(root, home string) error {
	id := strconv.Itoa(directGuestUID)
	for _, account := range []struct {
		path, entry string
	}{
		{"/etc/group", "nelvi:x:" + id + ":"},
		{"/etc/passwd", "nelvi:x:" + id + ":" + id + ":Nelvi:" + home + ":/sbin/nologin"},
	} {
		if err := directEnsureTarget(root, account.path, false); err != nil {
			return err
		}
		path := filepath.Join(root, account.path)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found, nameConflict := false, false
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Split(line, ":")
			if len(fields) < 3 {
				continue
			}
			if fields[2] == id {
				// An existing valid account with the execution ID is sufficient.
				if account.path == "/etc/passwd" && (len(fields) != 7 || fields[3] != id) || account.path == "/etc/group" && len(fields) != 4 {
					return fmt.Errorf("invalid Native App Container account in %s", account.path)
				}
				found = true
			} else if fields[0] == "nelvi" {
				nameConflict = true
			}
		}
		if found {
			// The mapped process must be able to read the existing database.
			if _, err = guestAccessPath(root, account.path, 0004); err != nil {
				return err
			}
			continue
		}
		if nameConflict {
			return fmt.Errorf("conflicting Native App Container account in %s", account.path)
		}
		if _, err = guestAccessPath(root, account.path, 0004); err != nil {
			return err
		}
		// Published files are read-only. Atomically replace only the overlay
		// entry; never chmod or edit the shared lower file in place.
		content := string(raw)
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		f, err := os.CreateTemp(filepath.Dir(path), ".nelvi-account-")
		if err != nil {
			return err
		}
		name := f.Name()
		if _, err = f.WriteString(content + account.entry + "\n"); err == nil {
			err = f.Chmod(0444)
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(name, path)
		}
		if err != nil {
			_ = os.Remove(name)
			return err
		}
	}
	return nil
}
