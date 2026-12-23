package pgclient

/*
#cgo CFLAGS: -I/usr/include/postgresql
#cgo LDFLAGS: -lpq
#include <libpq-fe.h>
#include <stdlib.h>
#include <poll.h>
#include <errno.h>

static int nelvi_send_params(PGconn* conn, const char* query, int nParams, const char* const* values) {
    return PQsendQueryParams(conn, query, nParams, NULL, values, NULL, NULL, 0);
}
static int nelvi_wait_socket(PGconn* conn, int writing) {
    struct pollfd fd = { .fd = PQsocket(conn), .events = writing ? POLLOUT : POLLIN };
    if (fd.fd < 0) return -1;
    int n = poll(&fd, 1, 20);
    return n < 0 && errno == EINTR ? 0 : n;
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"nelvi/internal/lockservice"
	"nelvi/internal/statebackend"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type Result struct {
	command string
	rows    [][][]byte
}

func (r Result) Rows() int { return len(r.rows) }
func (r Result) Cols() int {
	if len(r.rows) == 0 {
		return 0
	}
	return len(r.rows[0])
}
func (r Result) Bytes(row, col int) ([]byte, bool) {
	if row < 0 || row >= len(r.rows) || col < 0 || col >= len(r.rows[row]) || r.rows[row][col] == nil {
		return nil, false
	}
	return append([]byte(nil), r.rows[row][col]...), true
}
func (r Result) String(row, col int) (string, bool) {
	b, ok := r.Bytes(row, col)
	return string(b), ok
}

// QueryError retains the SQLSTATE for server-confirmed failures.
type QueryError struct {
	SQLState string
	Message  string
}

func (e *QueryError) Error() string { return "postgres query: " + e.Message }

// confirmedRejection excludes connection/shutdown errors and SQLSTATE 40003
// (statement completion unknown), for which the commit result is not known.
func confirmedRejection(err error) bool {
	var failure *QueryError
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.SQLState
	return len(code) == 5 && !strings.HasPrefix(code, "08") && !strings.HasPrefix(code, "57") && code != "40003"
}

type Conn struct{ ptr *C.PGconn }

func OpenDedicated(dsn string) (*Conn, error) { return openConn(dsn) }
func OpenDedicatedContext(ctx context.Context, dsn string) (*Conn, error) {
	return openConnContext(ctx, dsn)
}
func openConn(dsn string) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return openConnContext(ctx, dsn)
}
func openConnContext(ctx context.Context, dsn string) (*Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cDSN := C.CString(dsn)
	defer C.free(unsafe.Pointer(cDSN))
	ptr := C.PQconnectStart(cDSN)
	if ptr == nil {
		return nil, errors.New("postgres: PQconnectStart returned nil")
	}
	c := &Conn{ptr: ptr}
	for {
		if err := ctx.Err(); err != nil {
			c.Close()
			return nil, err
		}
		switch C.PQconnectPoll(ptr) {
		case C.PGRES_POLLING_OK:
			if C.PQsetnonblocking(ptr, 1) != 0 {
				c.Close()
				return nil, errors.New("postgres nonblocking mode unavailable")
			}
			return c, nil
		case C.PGRES_POLLING_READING:
			if err := c.waitSocket(ctx, false); err != nil {
				c.Close()
				return nil, err
			}
		case C.PGRES_POLLING_WRITING:
			if err := c.waitSocket(ctx, true); err != nil {
				c.Close()
				return nil, err
			}
		case C.PGRES_POLLING_ACTIVE:
			continue
		default:
			err := fmt.Errorf("postgres connect: %s", C.GoString(C.PQerrorMessage(ptr)))
			c.Close()
			return nil, err
		}
	}
}

// A cancelled connection is not reused. The short socket poll observes the
// request context without depending on the blocking libpq PQexecParams path.
func (c *Conn) waitSocket(ctx context.Context, writing bool) error {
	flag := C.int(0)
	if writing {
		flag = 1
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result := C.nelvi_wait_socket(c.ptr, flag)
		if result > 0 {
			return ctx.Err()
		}
		if result < 0 {
			return errors.New("postgres socket poll failed")
		}
	}
}

// Older libpq has only blocking PQcancel. Use an independent cancellation
// object, bound concurrent best-effort cancellation requests, and always
// discard the original connection even if cancellation cannot be delivered.
var cancelSlots = make(chan struct{}, 16)

func (c *Conn) abandon() {
	if c.ptr == nil {
		return
	}
	select {
	case cancelSlots <- struct{}{}:
		token := C.PQgetCancel(c.ptr)
		if token != nil {
			go func() {
				defer func() { <-cancelSlots }()
				defer C.PQfreeCancel(token)
				var message [256]C.char
				C.PQcancel(token, &message[0], C.int(len(message)))
			}()
		} else {
			<-cancelSlots
		}
	default:
	}
	c.Close()
}

// Drain the complete result stream before allowing connection reuse.
func (c *Conn) execute(ctx context.Context, query *C.char, count C.int, values **C.char) (*C.PGresult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if C.nelvi_send_params(c.ptr, query, count, values) != 1 {
		err := fmt.Errorf("postgres send: %s", C.GoString(C.PQerrorMessage(c.ptr)))
		c.Close()
		return nil, err
	}
	var result *C.PGresult
	fail := func(err error) (*C.PGresult, error) {
		if result != nil {
			C.PQclear(result)
		}
		c.abandon()
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		n := C.PQflush(c.ptr)
		if n == 0 {
			break
		}
		if n < 0 {
			return fail(errors.New("postgres send failed"))
		}
		if err := c.waitSocket(ctx, true); err != nil {
			return fail(err)
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if C.PQconsumeInput(c.ptr) != 1 {
			return fail(errors.New("postgres receive failed"))
		}
		if C.PQisBusy(c.ptr) != 0 {
			if err := c.waitSocket(ctx, false); err != nil {
				return fail(err)
			}
			continue
		}
		next := C.PQgetResult(c.ptr)
		if next == nil {
			break
		}
		status := C.PQresultStatus(next)
		if status == C.PGRES_COPY_IN || status == C.PGRES_COPY_OUT || status == C.PGRES_COPY_BOTH {
			C.PQclear(next)
			return fail(errors.New("postgres COPY unsupported"))
		}
		if result != nil {
			C.PQclear(result)
		}
		result = next
	}
	if result == nil {
		return fail(errors.New("postgres empty result"))
	}
	return result, nil
}

func (c *Conn) Close() {
	if c != nil && c.ptr != nil {
		C.PQfinish(c.ptr)
		c.ptr = nil
	}
}

func (c *Conn) Exec(ctx context.Context, query string, args ...any) error {
	_, err := c.query(ctx, query, args...)
	return err
}
func (c *Conn) Query(ctx context.Context, query string, args ...any) (Result, error) {
	return c.query(ctx, query, args...)
}

func (c *Conn) query(ctx context.Context, query string, args ...any) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, statebackend.Unavailable(err)
	}
	if c == nil || c.ptr == nil {
		return Result{}, statebackend.Unavailable(errors.New("postgres connection is closed"))
	}
	cQuery := C.CString(query)
	defer C.free(unsafe.Pointer(cQuery))

	var values **C.char
	var allocated []*C.char
	if len(args) > 0 {
		mem := C.malloc(C.size_t(len(args)) * C.size_t(unsafe.Sizeof(uintptr(0))))
		if mem == nil {
			return Result{}, statebackend.Unavailable(errors.New("postgres parameter allocation failed"))
		}
		defer C.free(mem)
		slice := unsafe.Slice((**C.char)(mem), len(args))
		allocated = make([]*C.char, len(args))
		for i, arg := range args {
			if arg == nil {
				slice[i] = nil
				continue
			}
			v := C.CString(formatArg(arg))
			allocated[i] = v
			slice[i] = v
		}
		for _, v := range allocated {
			if v != nil {
				defer C.free(unsafe.Pointer(v))
			}
		}
		values = (**C.char)(mem)
	}
	res, err := c.execute(ctx, cQuery, C.int(len(args)), values)
	if err != nil {
		return Result{}, statebackend.Unavailable(err)
	}
	defer C.PQclear(res)
	status := C.PQresultStatus(res)
	if status != C.PGRES_TUPLES_OK && status != C.PGRES_COMMAND_OK {
		msg := C.GoString(C.PQresultErrorMessage(res))
		if msg == "" {
			msg = C.GoString(C.PQerrorMessage(c.ptr))
		}
		return Result{}, &QueryError{SQLState: C.GoString(C.PQresultErrorField(res, C.PG_DIAG_SQLSTATE)), Message: msg}
	}
	rows := int(C.PQntuples(res))
	cols := int(C.PQnfields(res))
	out := Result{command: C.GoString(C.PQcmdStatus(res)), rows: make([][][]byte, rows)}
	for i := 0; i < rows; i++ {
		if err := ctx.Err(); err != nil {
			return Result{}, statebackend.Unavailable(err)
		}
		out.rows[i] = make([][]byte, cols)
		for j := 0; j < cols; j++ {
			if C.PQgetisnull(res, C.int(i), C.int(j)) != 0 {
				continue
			}
			ptr := C.PQgetvalue(res, C.int(i), C.int(j))
			length := C.PQgetlength(res, C.int(i), C.int(j))
			out.rows[i][j] = C.GoBytes(unsafe.Pointer(ptr), length)
		}
	}
	return out, nil
}

func formatArg(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano)
	case fmt.Stringer:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

type Pool struct {
	dsn    string
	conns  chan *Conn
	mu     sync.Mutex
	closed bool
}

func OpenPool(dsn string, size int) (*Pool, error) {
	if size < 1 {
		size = 4
	}
	p := &Pool{conns: make(chan *Conn, size), dsn: dsn}
	for i := 0; i < size; i++ {
		conn, err := openConn(dsn)
		if err != nil {
			p.Close()
			return nil, err
		}
		p.conns <- conn
	}
	return p, nil
}

func (p *Pool) Acquire(ctx context.Context) (*Conn, error) {
	if p == nil {
		return nil, errors.New("postgres pool is nil")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case conn, ok := <-p.conns:
		if !ok {
			return nil, errors.New("postgres pool is closed")
		}
		if conn.ptr == nil {
			fresh, err := openConnContext(ctx, p.dsn)
			if err != nil {
				p.Release(conn)
				return nil, err
			}
			conn = fresh
		}
		if err := ctx.Err(); err != nil {
			p.Release(conn)
			return nil, err
		}
		return conn, nil
	}
}
func (p *Pool) Release(conn *Conn) {
	if conn == nil {
		return
	}
	if conn.ptr != nil && (C.PQstatus(conn.ptr) != C.CONNECTION_OK || C.PQtransactionStatus(conn.ptr) != C.PQTRANS_IDLE) {
		conn.Close()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		conn.Close()
		return
	}
	p.conns <- conn
}
func (p *Pool) WithConn(ctx context.Context, fn func(*Conn) error) error {
	conn, err := p.Acquire(ctx)
	if err != nil {
		return statebackend.Unavailable(err)
	}
	defer p.Release(conn)
	return fn(conn)
}
func (p *Pool) Exec(ctx context.Context, query string, args ...any) error {
	return p.WithConn(ctx, func(c *Conn) error { return c.Exec(ctx, query, args...) })
}
func (p *Pool) Query(ctx context.Context, query string, args ...any) (Result, error) {
	var result Result
	err := p.WithConn(ctx, func(c *Conn) error { var err error; result, err = c.Query(ctx, query, args...); return err })
	return result, err
}
func (c *Conn) Rollback() {
	if c.ptr == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Exec(ctx, "ROLLBACK"); err != nil {
		c.Close()
	}
}
func (p *Pool) Tx(ctx context.Context, fn func(*Conn) error) error {
	return p.WithConn(ctx, func(conn *Conn) error { return conn.Tx(ctx, fn) })
}

func (conn *Conn) Tx(ctx context.Context, fn func(*Conn) error) error {
	if err := conn.Exec(ctx, "BEGIN"); err != nil {
		if cause := lockservice.ContextError(ctx); cause != nil {
			err = errors.Join(err, cause)
		}
		return statebackend.Unavailable(err)
	}
	committed := false
	defer func() {
		if !committed {
			conn.Rollback()
		}
	}()
	if err := fn(conn); err != nil {
		if errors.Is(err, statebackend.ErrCommitUnknown) || errors.Is(err, statebackend.ErrCommitRejected) || errors.Is(err, statebackend.ErrLockLost) {
			return err
		}
		var failure *QueryError
		if errors.As(err, &failure) {
			if confirmedRejection(err) {
				return fmt.Errorf("%w: %w", statebackend.ErrCommitRejected, err)
			}
			return statebackend.Unavailable(err)
		}
		if cause := lockservice.ContextError(ctx); cause != nil {
			return statebackend.Unavailable(errors.Join(err, cause))
		}
		return err
	}
	if err := lockservice.ContextError(ctx); err != nil {
		return statebackend.Unavailable(err)
	}
	result, err := conn.Query(ctx, "COMMIT")
	if err != nil {
		if confirmedRejection(err) {
			return fmt.Errorf("%w: %w", statebackend.ErrCommitRejected, err)
		}
		conn.Close()
		return fmt.Errorf("%w: %w", statebackend.ErrCommitUnknown, err)
	}
	if result.command == "ROLLBACK" {
		return statebackend.ErrCommitRejected
	}
	if result.command != "COMMIT" {
		conn.Close()
		return statebackend.ErrCommitUnknown
	}
	committed = true
	return nil
}
func (p *Pool) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	close(p.conns)
	p.mu.Unlock()
	for conn := range p.conns {
		conn.Close()
	}
	return nil
}
