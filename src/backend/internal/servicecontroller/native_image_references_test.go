package servicecontroller

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

type imageReferencesRunner struct {
	*installedRunner
	listCalls        int
	changed, invalid bool
}

func (r *imageReferencesRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, error) {
	if len(args) == 5 && strings.Join(args, " ") == "container ls --all --no-trunc --quiet" {
		r.listCalls++
		if r.changed && r.listCalls == 2 {
			return []byte(strings.Repeat("1", 64)), nil
		}
		return []byte(strings.Repeat("1", 64) + "\n" + strings.Repeat("2", 64) + "\n" + strings.Repeat("3", 64)), nil
	}
	if len(args) == 5 && strings.Join(args[:4], " ") == "container inspect --format {{.Id}}|{{.Image}}" {
		if r.invalid {
			return []byte("not-an-inspection"), nil
		}
		id := args[4]
		image := fixtureImage
		if id == strings.Repeat("3", 64) {
			image = "sha256:" + strings.Repeat("e", 64)
		}
		return []byte(id + "|" + image + "\n"), nil
	}
	if len(args) > 0 && (args[0] == "rm" || args[0] == "rmi" || args[0] == "image") {
		return nil, errors.New("unexpected image mutation")
	}
	return r.installedRunner.Run(ctx, dir, args...)
}

func TestNativeImageDaemonContainerReferences(t *testing.T) {
	for _, mode := range []string{"observed", "changed", "invalid", "wrong-daemon"} {
		t.Run(mode, func(t *testing.T) {
			c, r := installedTestController(t)
			c.cfg.ManagedNativeEgress = true
			f := &imageReferencesRunner{installedRunner: r, changed: mode == "changed", invalid: mode == "invalid"}
			c.runner = f
			if mode == "wrong-daemon" {
				c.cfg.ExpectedDaemonID = "wrong"
			}
			token := strings.Repeat("p", 32)
			h, err := NewHTTPHandler(c, HTTPConfig{Token: token})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			defer srv.Close()
			unauthorized, _ := NewClient(srv.URL, strings.Repeat("x", 32), srv.Client())
			if _, err := unauthorized.NativeImageContainerReferences(context.Background(), []string{fixtureImage}); err == nil || f.listCalls != 0 {
				t.Fatal("unauthorized observation")
			}
			client, _ := NewClient(srv.URL, token, srv.Client())
			absent := "sha256:" + strings.Repeat("f", 64)
			got, err := client.NativeImageContainerReferences(context.Background(), []string{fixtureImage, absent})
			if mode == "observed" {
				if err != nil || got[fixtureImage] != 2 || got[absent] != 0 || len(got) != 2 {
					t.Fatal(got, err)
				}
			} else if err == nil || got != nil {
				t.Fatal("incomplete inventory treated as authoritative", got, err)
			}
		})
	}
}
