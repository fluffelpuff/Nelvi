package postgresstate

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nelvi/internal/lockservice"
	"nelvi/internal/statebackend"
)

// A wire peer drives the actual libpq pool and advisory session lifecycle,
// including replacement of a discarded connection. It is not a real database
// and does not model PostgreSQL's inter-session lock conflict semantics.
func s104Peer(t *testing.T) (string, *atomic.Bool) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var failNext atomic.Bool
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(15 * time.Second))
				_, packet, err := s104Read(c, false)
				if err != nil || len(packet) < 4 || binary.BigEndian.Uint32(packet) == 80877102 {
					return
				}
				if s104Send(c, s104Frame('R', s104U32(0)), s104Frame('S', []byte("server_version\x0015.0\x00")), s104Frame('S', []byte("client_encoding\x00UTF8\x00")), s104Frame('Z', []byte{'I'})) != nil {
					return
				}
				locked := false
				for {
					var sql string
					for {
						kind, packet, err := s104Read(c, true)
						if err != nil || kind == 'X' {
							return
						}
						if kind == 'P' {
							_, tail, ok := bytes.Cut(packet, []byte{0})
							if ok {
								query, _, _ := bytes.Cut(tail, []byte{0})
								sql = string(query)
							}
						}
						if kind == 'S' {
							break
						}
					}
					var value string
					switch {
					case strings.Contains(sql, "pg_advisory_lock("):
						if failNext.Swap(false) {
							return // disconnect during acquisition
						}
						locked, value = true, ""
					case strings.Contains(sql, "pg_advisory_unlock("):
						if !locked {
							value = "f"
						} else {
							locked, value = false, "t"
						}
					case sql == "SELECT 1":
						value = "1"
					default:
						return
					}
					desc := append(s104U16(1), []byte("value\x00")...)
					desc = append(desc, s104U32(0)...)
					desc = append(desc, s104U16(0)...)
					desc = append(desc, s104U32(25)...)
					desc = append(desc, s104U16(65535)...)
					desc = append(desc, s104U32(^uint32(0))...)
					desc = append(desc, s104U16(0)...)
					row := append(s104U16(1), s104U32(uint32(len(value)))...)
					row = append(row, []byte(value)...)
					if s104Send(c, s104Frame('1', nil), s104Frame('2', nil), s104Frame('T', desc), s104Frame('D', row), s104Frame('C', []byte("SELECT 1\x00")), s104Frame('Z', []byte{'I'})) != nil {
						return
					}
				}
			}(c)
		}
	}()
	t.Cleanup(func() { listener.Close(); wg.Wait() })
	return fmt.Sprintf("host=127.0.0.1 port=%d dbname=nelvi user=nelvi sslmode=disable gssencmode=disable", listener.Addr().(*net.TCPAddr).Port), &failNext
}

func s104U32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func s104U16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
func s104Frame(kind byte, payload []byte) []byte {
	return append(append([]byte{kind}, s104U32(uint32(len(payload)+4))...), payload...)
}
func s104Send(c net.Conn, frames ...[]byte) error {
	_, err := c.Write(bytes.Join(frames, nil))
	return err
}
func s104Read(c net.Conn, typed bool) (byte, []byte, error) {
	var kind [1]byte
	if typed {
		if _, err := io.ReadFull(c, kind[:]); err != nil {
			return 0, nil, err
		}
	}
	var size [4]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n < 4 || n > 1<<20 {
		return 0, nil, errors.New("bad test frame")
	}
	raw := make([]byte, n-4)
	_, err := io.ReadFull(c, raw)
	return kind[0], raw, err
}

// Run the same capacity checks against the wire peer and, when explicitly
// configured by the owner, a real PostgreSQL instance. No schema or user data
// is changed; only connection-scoped advisory locks are acquired.
func TestS104PoolCapacity(t *testing.T) {
	dsn, _ := s104Peer(t)
	s104Capacity(t, dsn)
}
func TestS104LivePoolCapacity(t *testing.T) {
	dsn := os.Getenv("NELVI_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("NELVI_TEST_POSTGRES_DSN not configured")
	}
	s104Capacity(t, dsn)
}
func s104Capacity(t *testing.T, dsn string) {
	t.Helper()
	for _, size := range []int{1, 2, 3, 8} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			b, err := openBackendPool(dsn, size)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			want := max(size, minPoolSize) - 2
			guards := make([]lockservice.Guard, 0, want)
			for i := 0; i < want; i++ {
				g, err := b.Acquire(ctx, fmt.Sprintf("nelvi.test.s104.%d.%d.%d", os.Getpid(), size, i))
				if err != nil {
					t.Fatal(err)
				}
				defer g.Release()
				guards = append(guards, g)
			}
			// With every service permit held, a nested acquire must fail before
			// borrowing another connection, even with a long caller deadline.
			for _, parent := range []context.Context{ctx, guards[0].Context()} {
				short, stop := context.WithTimeout(parent, 250*time.Millisecond)
				g, err := b.Acquire(short, "nelvi.test.s104.extra")
				stop()
				if g != nil {
					g.Release()
					t.Fatal("service capacity exceeded")
				}
				if !errors.Is(err, statebackend.ErrLockUnavailable) || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected immediate classified capacity failure, got %v", err)
				}
			}
			// A service operation can still obtain state authority, validate its
			// service guard, and perform an independent ordinary database read.
			state, err := b.AcquireState(guards[0].Context())
			if err != nil {
				t.Fatal(err)
			}
			defer state.Release()
			if err := lockservice.Validate(guards[0].Context()); err != nil {
				t.Fatal(err)
			}
			waitCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
			defer stop()
			waiting := make(chan error, 1)
			go func() {
				other, err := b.AcquireState(waitCtx)
				if other != nil {
					other.Release()
				}
				waiting <- err
			}()
			for i := 0; i < 3; i++ {
				readCtx, stopRead := context.WithTimeout(ctx, time.Second)
				err := b.Health(readCtx)
				stopRead()
				if err != nil {
					t.Fatalf("ordinary query starved: %v", err)
				}
			}
			if err := <-waiting; !errors.Is(err, statebackend.ErrLockUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("state waiter did not observe deadline: %v", err)
			}
			state.Release()
			state.Release()
			state, err = b.AcquireState(ctx)
			if err != nil {
				t.Fatalf("state permit leaked: %v", err)
			}
			state.Release()
			guards[0].Release()
			guards[0].Release()
			g, err := b.Acquire(ctx, "nelvi.test.s104.extra")
			if err != nil {
				t.Fatalf("service permit leaked: %v", err)
			}
			g.Release()
		})
	}
}

func TestS104AcquireFailureReleasesCapacity(t *testing.T) {
	dsn, failNext := s104Peer(t)
	b, err := openBackendPool(dsn, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, key := range []string{stateLockKey, schemaLockKey} {
		if g, err := b.Acquire(ctx, " "+key+" "); g != nil || !errors.Is(err, statebackend.ErrLockUnavailable) {
			t.Fatalf("reserved key accepted: %v", err)
		}
	}
	failNext.Store(true)
	if g, err := b.Acquire(ctx, "test.fail"); g != nil || !errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("failed advisory acquire accepted: %v", err)
	}
	g, err := b.Acquire(ctx, "test.recovery")
	if err != nil {
		t.Fatal(err)
	}
	defer g.Release()
	failNext.Store(true)
	if state, err := b.AcquireState(ctx); state != nil || !errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("failed state acquire accepted: %v", err)
	}
	state, err := b.AcquireState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Release()
	waiting := make(chan error, 1)
	go func() {
		other, err := b.AcquireState(ctx)
		if other != nil {
			other.Release()
		}
		waiting <- err
	}()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waiting:
		if !errors.Is(err, statebackend.ErrLockUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unexpected close error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("backend close did not wake state waiter")
	}
	if _, err := b.Acquire(ctx, "test.closed"); !errors.Is(err, statebackend.ErrLockUnavailable) {
		t.Fatalf("closed backend accepted service lock: %v", err)
	}
}
