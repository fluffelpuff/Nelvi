package postgresstate

import (
	"context"
	"time"

	"nelvi/internal/pgclient"
	"nelvi/internal/workspace"
)

var _ workspace.BackupStore = (*Backend)(nil)

func (b *Backend) ExportWorkspaceBackup(ctx context.Context) ([]byte, error) {
	doc := workspace.BackupDocument{Version: workspace.BackupVersion}
	err := b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		// Hold a shared lock on all workspace session rows while reading provider
		// heads. Recovery/lease mutations take FOR UPDATE on the same row, so the
		// exported session revision and provider payloads form one coherent view.
		result, err := conn.Query(ctx, workspaceSessionSelect+` ORDER BY id FOR SHARE`)
		if err != nil {
			return err
		}
		doc.Sessions = make([]workspace.BackupSession, 0, result.Rows())
		for row := 0; row < result.Rows(); row++ {
			session, lastGeneration, err := scanWorkspaceSession(result, row)
			if err != nil {
				return err
			}
			item := workspace.BackupSession{Session: session, LastLeaseGeneration: lastGeneration}
			if session.Lease != nil && session.Lease.Generation > item.LastLeaseGeneration {
				item.LastLeaseGeneration = session.Lease.Generation
			}
			item.Session.Lease = nil
			if item.Session.Status != workspace.StatusEnded {
				item.Session.Status = workspace.StatusSuspended
			}
			providers, err := conn.Query(ctx, `SELECT provider_id,provider_kind,schema_version::text,revision::text,payload::text,updated_at::text FROM nelvi_workspace_recovery WHERE session_id=$1 ORDER BY provider_id`, session.ID)
			if err != nil {
				return err
			}
			for providerRow := 0; providerRow < providers.Rows(); providerRow++ {
				provider, err := scanProvider(providers, providerRow)
				if err != nil {
					return err
				}
				item.Providers = append(item.Providers, provider)
			}
			doc.Sessions = append(doc.Sessions, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return workspace.EncodeBackupDocument(doc)
}

func (b *Backend) RestoreWorkspaceBackup(ctx context.Context, raw []byte) error {
	doc, err := workspace.DecodeBackupDocument(raw)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return b.pool.Tx(ctx, func(conn *pgclient.Conn) error {
		// Workspace tables are dedicated RC7 persistence; replacing them cannot
		// rewrite the legacy nelvi_state snapshot. Recovery/mutation rows cascade.
		if err := conn.Exec(ctx, `DELETE FROM nelvi_workspace_sessions`); err != nil {
			return err
		}
		for _, original := range doc.Sessions {
			item := workspace.NormalizeBackupSessionForRestore(original, now)
			var endedAt any
			if item.Session.EndedAt != nil {
				endedAt = item.Session.EndedAt.UTC()
			}
			if err := conn.Exec(ctx, `INSERT INTO nelvi_workspace_sessions(id,user_id,organization_id,status,revision,checkpoint_revision,lease_client_instance_id,lease_connection_id,lease_generation,lease_expires_at,created_at,updated_at,ended_at,access_scope) VALUES($1,$2,$3,$4,$5,$6,'','',$7,NULL,$8,$9,$10,$11)`,
				item.Session.ID,
				item.Session.UserID,
				item.Session.OrganizationID,
				string(item.Session.Status),
				item.Session.Revision,
				item.Session.CheckpointRevision,
				item.LastLeaseGeneration,
				item.Session.CreatedAt.UTC(),
				item.Session.UpdatedAt.UTC(),
				endedAt,
				item.Session.AccessScope,
			); err != nil {
				return err
			}
			for _, provider := range item.Providers {
				if err := conn.Exec(ctx, `INSERT INTO nelvi_workspace_recovery(session_id,provider_id,provider_kind,schema_version,revision,payload,updated_at) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7)`,
					item.Session.ID,
					provider.ProviderID,
					provider.ProviderKind,
					provider.SchemaVersion,
					provider.Revision,
					[]byte(provider.Payload),
					provider.UpdatedAt.UTC(),
				); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
