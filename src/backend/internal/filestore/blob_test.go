package filestore

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
	"time"
)

func TestLocalBlobStoreDeduplicatesBySHA256(t *testing.T) {
	store, err := NewLocalBlobStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Put(bytes.NewBufferString("hello nelvi"), 1024)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put(bytes.NewBufferString("hello nelvi"), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if first.BlobKey != second.BlobKey || first.SHA256 != second.SHA256 {
		t.Fatalf("content address differs: %#v %#v", first, second)
	}
	f, err := store.Open(first.BlobKey)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw, _ := io.ReadAll(f)
	if string(raw) != "hello nelvi" {
		t.Fatalf("blob=%q", raw)
	}
}

func TestLocalBlobStoreRejectsOversize(t *testing.T) {
	store, err := NewLocalBlobStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(bytes.NewBufferString("123456"), 5); err == nil {
		t.Fatal("expected size error")
	}
}

func TestLocalBlobStoreGarbageCollectPreservesReferenced(t *testing.T) {
	store, err := NewLocalBlobStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keep, _ := store.Put(bytes.NewBufferString("keep"), 1024)
	drop, _ := store.Put(bytes.NewBufferString("drop"), 1024)
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(store.pathFor(keep.BlobKey), old, old)
	_ = os.Chtimes(store.pathFor(drop.BlobKey), old, old)
	result, err := store.GarbageCollect(context.Background(), func(key string, remove func() error) (bool, error) {
		if key == keep.BlobKey {
			return false, nil
		}
		err := remove()
		return err == nil, err
	}, GCOptions{Before: time.Now().Add(-24 * time.Hour), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if result.Deleted != 1 {
		t.Fatalf("gc=%+v", result)
	}
	if _, err := store.Open(keep.BlobKey); err != nil {
		t.Fatalf("referenced blob removed: %v", err)
	}
	if _, err := store.Open(drop.BlobKey); !os.IsNotExist(err) {
		t.Fatalf("orphan still present: %v", err)
	}
}
