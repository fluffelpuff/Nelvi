package filetransfer

import (
	"context"
	"testing"
	"time"
)

func TestLocalUploadSingleUseAndDownloadReusable(t *testing.T) {
	r := NewLocal()
	ctx := context.Background()
	u := Ticket{Kind: "upload", ExpiresAt: time.Now().UTC().Add(time.Minute)}
	token, err := r.Put(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := r.TakeUpload(ctx, token); err != nil || !ok {
		t.Fatalf("take ok=%v err=%v", ok, err)
	}
	if _, ok, _ := r.TakeUpload(ctx, token); ok {
		t.Fatal("upload token reused")
	}
	d := Ticket{Kind: "download", ExpiresAt: time.Now().UTC().Add(time.Minute)}
	token, err = r.Put(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := r.GetDownload(ctx, token); !ok {
		t.Fatal("download missing")
	}
	if _, ok, _ := r.GetDownload(ctx, token); !ok {
		t.Fatal("download should be reusable until expiry")
	}
}
