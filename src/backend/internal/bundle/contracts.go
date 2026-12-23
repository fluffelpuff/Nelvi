package bundle

import (
	"context"
	"io"
	"os"
	"time"
)

type Asset interface {
	io.Reader
	io.Seeker
	io.Closer
	Stat() (os.FileInfo, error)
}

// Store is the bundle artifact/installation port used by the core. Manager is
// the current local implementation. Keeping the contract here preserves the
// existing installer/validator as the authority while allowing installation
// metadata and artifacts to move to PostgreSQL/BlobStore later.
type Store interface {
	Health(context.Context) error
	Cleanup(uploadMaxAge, stageMaxAge time.Duration)
	List() ([]Installation, error)
	ActiveManifests() (LoadResult, error)
	CandidateManifests(installationID, stageID string) (LoadResult, error)
	CandidateSetEnabled(id string, enabled bool) (LoadResult, error)
	CandidateRollback(id string) (LoadResult, error)
	CandidateUninstall(id string) (LoadResult, error)
	PrepareFile(filename string, r io.Reader, declaredSize int64, expectedSHA string) (Review, error)
	Install(ctx context.Context, stageID, installationID string) (Installation, error)
	SetEnabled(ctx context.Context, id string, enabled bool) (Installation, error)
	Rollback(ctx context.Context, id string) (Installation, error)
	Uninstall(ctx context.Context, id string, deleteData bool) (Installation, error)
	BlobReferenced(key string) bool
	ExportBackup(context.Context, io.Writer) error
	RestoreBackup(context.Context, io.Reader) error
}
