package compose

import "nelvi/internal/store"

// locatePublishedAppSlot finds an app slot in a server-sourced published page,
// never a client-supplied app ID. It is a location check, not a permission.
func locatePublishedAppSlot(page store.ComposePublicPage, slot string) (string, bool) {
	return store.ComposeAppNode(page.Document.Nodes, slot)
}
