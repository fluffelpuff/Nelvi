package pgclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

// A wire-level PostgreSQL peer exercises the real libpq connection/query
// implementation without requiring a database daemon for the unit test.
func pgMessage(kind byte, payload []byte) []byte {
	out := make([]byte, 5, len(payload)+5)
	out[0] = kind
	binary.BigEndian.PutUint32(out[1:], uint32(len(payload)+4))
	return append(out, payload...)
}
func pgInt32(value uint32) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, value)
	return out
}
func pgInt16(value uint16) []byte {
	out := make([]byte, 2)
	binary.BigEndian.PutUint16(out, value)
	return out
}
func pgReadPacket(c net.Conn, typed bool) (byte, []byte, error) {
	var kind byte
	if typed {
		var k [1]byte
		if _, err := io.ReadFull(c, k[:]); err != nil {
			return 0, nil, err
		}
		kind = k[0]
	}
	var size [4]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n < 4 || n > 1<<20 {
		return 0, nil, errors.New("invalid packet")
	}
	raw := make([]byte, n-4)
	_, err := io.ReadFull(c, raw)
	return kind, raw, err
}
func pgSend(c net.Conn, frames ...[]byte) error {
	for _, f := range frames {
		if _, err := c.Write(f); err != nil {
			return err
		}
	}
	return nil
}

func TestQueryDeadlineDiscardsConnectionAndReplenishesPool(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	defer func() { listener.Close(); wg.Wait() }()
	querySeen := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			// Identify cancellation requests by the startup code, not accept order.
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				_, raw, err := pgReadPacket(c, false)
				if err != nil || len(raw) < 4 {
					return
				}
				if binary.BigEndian.Uint32(raw) == 80877102 {
					select {
					case cancelled <- struct{}{}:
					default:
					}
					return
				}
				// The test marks its first query with pg_sleep; no timing race with cancel connections.
				if err := pgSend(c, pgMessage('R', pgInt32(0)), pgMessage('S', []byte("server_version\x0015.0\x00")), pgMessage('S', []byte("client_encoding\x00UTF8\x00")), pgMessage('K', append(pgInt32(123), pgInt32(456)...)), pgMessage('Z', []byte{'I'})); err != nil {
					return
				}
				for {
					sleeping := false
					for {
						k, data, err := pgReadPacket(c, true)
						if err != nil || k == 'X' {
							return
						}
						if k == 'P' && bytes.Contains(data, []byte("SELECT pg_sleep(10)")) {
							sleeping = true
						}
						if k == 'S' {
							break
						}
					}
					if sleeping {
						select {
						case querySeen <- struct{}{}:
						default:
						}
						// A stalled backend never returns a row. The original socket must be closed.
						_, _, _ = pgReadPacket(c, true)
						return
					}
					desc := append(pgInt16(1), []byte("value\x00")...)
					desc = append(desc, pgInt32(0)...)
					desc = append(desc, pgInt16(0)...)
					desc = append(desc, pgInt32(23)...)
					desc = append(desc, pgInt16(4)...)
					desc = append(desc, pgInt32(^uint32(0))...)
					desc = append(desc, pgInt16(0)...)
					row := append(pgInt16(1), pgInt32(1)...)
					row = append(row, '1')
					if err := pgSend(c, pgMessage('1', nil), pgMessage('2', nil), pgMessage('T', desc), pgMessage('D', row), pgMessage('C', []byte("SELECT 1\x00")), pgMessage('Z', []byte{'I'})); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	dsn := fmt.Sprintf("host=127.0.0.1 port=%d dbname=nelvi user=nelvi sslmode=disable gssencmode=disable", listener.Addr().(*net.TCPAddr).Port)
	pool, err := OpenPool(dsn, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = pool.Query(ctx, "SELECT pg_sleep(10)")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("deadline not observed: %v after %v", err, time.Since(start))
	}
	select {
	case <-querySeen:
	default:
		t.Fatal("query did not reach peer")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("database cancellation not sent")
	}
	fresh, cancelFresh := context.WithTimeout(context.Background(), time.Second)
	defer cancelFresh()
	for i := 0; i < 2; i++ {
		result, err := pool.Query(fresh, "SELECT 1")
		if err != nil {
			t.Fatal(err)
		}
		value, ok := result.String(0, 0)
		if !ok || value != "1" {
			t.Fatalf("unexpected result %q", value)
		}
	}
}

// Optional real PostgreSQL integration; this creates only a connection-local
// temporary table and verifies rollback/replacement after cancellation.
func TestPostgresCancellationRollsBackTransaction(t *testing.T) {
	dsn := os.Getenv("NELVI_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("NELVI_TEST_POSTGRES_DSN not configured")
	}
	pool, err := OpenPool(dsn, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	err = pool.Tx(ctx, func(c *Conn) error {
		if err := c.Exec(ctx, "CREATE TEMP TABLE nelvi_cancel_test (value integer)"); err != nil {
			return err
		}
		if err := c.Exec(ctx, "INSERT INTO nelvi_cancel_test VALUES (1)"); err != nil {
			return err
		}
		_, err := c.Query(ctx, "SELECT pg_sleep(10)")
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	fresh, cancelFresh := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelFresh()
	r, err := pool.Query(fresh, "SELECT to_regclass('pg_temp.nelvi_cancel_test') IS NULL")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := r.String(0, 0); !ok || v != "t" {
		t.Fatalf("unusable connection or transaction survived: %q", v)
	}
}
