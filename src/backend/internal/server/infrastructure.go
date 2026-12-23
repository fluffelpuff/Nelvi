package server

import (
	"nelvi/internal/bundle"
	"nelvi/internal/cluster"
	"nelvi/internal/eventbus"
	"nelvi/internal/filestore"
	"nelvi/internal/filetransfer"
	"nelvi/internal/jobqueue"
	"nelvi/internal/lockservice"
	"nelvi/internal/narstore"
	"nelvi/internal/persistence"
	"nelvi/internal/runtimeprovider"
	"nelvi/internal/workspace"
)

// Infrastructure is the set of backend-neutral ports required by the Nelvi
// core. The composition root (cmd/nelvi) selects concrete implementations.
type Infrastructure struct {
	Persistence persistence.Repository
	Workspace   workspace.Store
	Blobs       filestore.BlobStore
	Bundles     bundle.Store
	NAR         *narstore.Store
	Events      eventbus.Bus
	Locks       lockservice.Service
	Jobs        jobqueue.Queue
	Cluster     cluster.Registry
	Node        cluster.Node
	Transfers   filetransfer.Registry
	Runtime     runtimeprovider.Registry
}
