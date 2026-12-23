package store

// enqueueFileChangeLocked captures the actual committed old/new metadata under
// the existing state guard. Blob locators and retained versions are internal
// storage data, not event payload. The Core projects these records through its
// canonical public file representation before event publication.
func (s *Store) enqueueFileChangeLocked(change string, item, before *FileRecord) error {
	organizationID := ""
	data := map[string]any{"change": change}
	safe := func(f FileRecord) FileRecord {
		f.BlobKey = ""
		f.Versions = nil
		return f
	}
	topic := "nelvi.file.updated"
	if item != nil {
		organizationID = item.OrganizationID
		data["item"] = safe(*item)
		data["itemId"] = item.ID
		data["scope"] = item.Scope
		data["directoryPath"] = item.ParentPath
	}
	if before != nil {
		if organizationID == "" {
			organizationID = before.OrganizationID
		}
		data["before"] = safe(*before)
		if _, ok := data["itemId"]; !ok {
			data["itemId"] = before.ID
		}
		if _, ok := data["scope"]; !ok {
			data["scope"] = before.Scope
		}
		data["previousDirectoryPath"] = before.ParentPath
	}
	if before == nil {
		topic = "nelvi.file.created"
	}
	if item == nil {
		topic = "nelvi.file.deleted"
	}
	return s.enqueueOutboxScopedLocked(organizationID, topic, data)
}
