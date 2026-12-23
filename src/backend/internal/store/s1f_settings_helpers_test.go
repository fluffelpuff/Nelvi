package store

import (
	"context"
	"testing"
)

func mustS1fSetting(t testing.TB, db interface {
	Setting(context.Context, string, string, string, string) (SettingRecord, bool, error)
}, scope, owner, ns, key string) (SettingRecord, bool) {
	t.Helper()
	v, ok, e := db.Setting(context.Background(), scope, owner, ns, key)
	if e != nil {
		t.Fatal(e)
	}
	return v, ok
}
func mustS1fSettings(t testing.TB, db *Store, id string) UserSettings {
	t.Helper()
	v, e := db.Settings(context.Background(), id)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustS1fListSettings(t testing.TB, db *Store, scope, owner, ns string) []SettingRecord {
	t.Helper()
	v, e := db.ListSettings(context.Background(), scope, owner, ns)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
