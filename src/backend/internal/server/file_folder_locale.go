package server

import (
	"context"
	"fmt"
	"strings"

	"nelvi/internal/store"
)

// The existing protected root folders have stable storage names and IDs.
// Only their presentation changes; ordinary names are never translated.
var standardUserFolders = []struct{ key, storage, english string }{
	{"documents", "Dokumente", "Documents"},
	{"pictures", "Bilder", "Pictures"},
	{"videos", "Videos", "Videos"},
	{"downloads", "Downloads", "Downloads"},
	{"music", "Musik", "Music"},
}

type userFolderNames map[string]string // canonical storage name -> visible name

func localizedUserFolderNames(items []store.FileRecord, locale string) userFolderNames {
	names := userFolderNames{}
	occupied := map[string]bool{}
	for _, item := range items {
		occupied[item.Name] = true
	}
	for _, folder := range standardUserFolders {
		for _, item := range items {
			if item.Name != folder.storage || !isDefaultUserFolder(item) {
				continue
			}
			label := folder.storage
			if locale != "de-DE" {
				label = folder.english
			}
			if label != item.Name && occupied[label] {
				// Never shadow an ordinary file or folder, even if it uses a translation.
				base := label + " (Nelvi)"
				label = base
				for n := 2; occupied[label]; n++ {
					label = fmt.Sprintf("%s %d", base, n)
				}
			}
			names[item.Name] = label
			occupied[label] = true
			break
		}
	}
	return names
}

func (s *Server) userFolderNames(ctx context.Context, user store.PublicUser, locale string) (userFolderNames, error) {
	root := "/organizations/" + user.OrganizationID + "/users/" + user.ID
	items, err := s.store.ListFiles(ctx, root)
	if err != nil {
		return nil, err
	}
	return localizedUserFolderNames(items, locale), nil
}

func (names userFolderNames) display(name string) string {
	if label, ok := names[name]; ok {
		return label
	}
	return name
}

func (names userFolderNames) displayPath(relative string) string {
	first, rest, found := strings.Cut(strings.TrimPrefix(relative, "/"), "/")
	if found {
		rest = "/" + rest
	}
	return "/" + names.display(first) + rest
}

func (names userFolderNames) canonicalPath(relative string) string {
	first, rest, found := strings.Cut(strings.TrimPrefix(relative, "/"), "/")
	if found {
		rest = "/" + rest
	}
	for storage, label := range names {
		if first == label {
			return "/" + storage + rest
		}
	}
	return relative
}
