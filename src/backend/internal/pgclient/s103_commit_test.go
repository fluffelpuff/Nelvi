package pgclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"nelvi/internal/statebackend"
	"net"
	"testing"
	"time"
)

func TestS103CommitOutcomeWireProtocol(t *testing.T) {
	for _, mode := range []string{"commit", "rollback", "rejected", "disconnect", "unknown-sqlstate"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				c, err := listener.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				if _, _, err = pgReadPacket(c, false); err != nil {
					return
				}
				if pgSend(c, pgMessage('R', pgInt32(0)), pgMessage('S', []byte("server_version\x0015.0\x00")), pgMessage('S', []byte("client_encoding\x00UTF8\x00")), pgMessage('Z', []byte{'I'})) != nil {
					return
				}
				for {
					var sql string
					for {
						k, data, err := pgReadPacket(c, true)
						if err != nil || k == 'X' {
							return
						}
						if k == 'P' {
							if i := bytes.IndexByte(data, 0); i >= 0 {
								q := data[i+1:]
								if j := bytes.IndexByte(q, 0); j >= 0 {
									sql = string(q[:j])
								}
							}
						}
						if k == 'S' {
							break
						}
					}
					tag, state := "BEGIN", byte('T')
					if sql == "COMMIT" {
						switch mode {
						case "disconnect":
							return
						case "rollback":
							tag = "ROLLBACK"
						case "rejected", "unknown-sqlstate":
							code := "23514"
							if mode == "unknown-sqlstate" {
								code = "40003"
							}
							if pgSend(c, pgMessage('1', nil), pgMessage('2', nil), pgMessage('n', nil), pgMessage('E', []byte("SERROR\x00C"+code+"\x00Mcommit test\x00\x00")), pgMessage('Z', []byte{'I'})) != nil {
								return
							}
							continue
						default:
							tag = "COMMIT"
						}
						state = 'I'
					} else if sql == "ROLLBACK" {
						tag = "ROLLBACK"
						state = 'I'
					}
					if pgSend(c, pgMessage('1', nil), pgMessage('2', nil), pgMessage('n', nil), pgMessage('C', []byte(tag+"\x00")), pgMessage('Z', []byte{state})) != nil {
						return
					}
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			dsn := fmt.Sprintf("host=127.0.0.1 port=%d dbname=nelvi user=nelvi sslmode=disable gssencmode=disable", listener.Addr().(*net.TCPAddr).Port)
			conn, err := OpenDedicatedContext(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			err = conn.Tx(ctx, func(*Conn) error { return nil })
			switch mode {
			case "commit":
				if err != nil {
					t.Fatal(err)
				}
			case "rollback", "rejected":
				if !errors.Is(err, statebackend.ErrCommitRejected) || errors.Is(err, statebackend.ErrCommitUnknown) {
					t.Fatalf("expected confirmed rejection: %v", err)
				}
			default:
				if !errors.Is(err, statebackend.ErrCommitUnknown) || errors.Is(err, statebackend.ErrCommitRejected) {
					t.Fatalf("expected uncertain commit: %v", err)
				}
			}
			conn.Close()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("wire peer did not stop")
			}
		})
	}
}
