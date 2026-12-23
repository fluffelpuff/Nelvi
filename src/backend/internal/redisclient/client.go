package redisclient

/*
#cgo LDFLAGS: -Wl,-Bstatic -lhiredis -Wl,-Bdynamic
#include <hiredis/hiredis.h>
#include <stdlib.h>
#include <sys/time.h>

static redisContext* nelvi_redis_connect(const char* host, int port, int timeout_ms) {
    struct timeval tv;
    tv.tv_sec = timeout_ms / 1000;
    tv.tv_usec = (timeout_ms % 1000) * 1000;
    redisContext* c = redisConnectWithTimeout(host, port, tv);
    if (c != NULL && c->err == 0) {
        redisSetTimeout(c, tv);
    }
    return c;
}
static int nelvi_redis_timeout(redisContext* c, int timeout_ms) {
    struct timeval tv;
    tv.tv_sec = timeout_ms / 1000;
    tv.tv_usec = (timeout_ms % 1000) * 1000;
    return redisSetTimeout(c, tv);
}
static int nelvi_redis_err(redisContext* c) { return c == NULL ? 1 : c->err; }
static const char* nelvi_redis_errstr(redisContext* c) { return c == NULL ? "nil redis context" : c->errstr; }
static redisReply* nelvi_redis_command_argv(redisContext* c, int argc, const char** argv, const size_t* argvlen) {
    return (redisReply*)redisCommandArgv(c, argc, argv, argvlen);
}
static int nelvi_reply_type(redisReply* r) { return r == NULL ? REDIS_REPLY_NIL : r->type; }
static long long nelvi_reply_integer(redisReply* r) { return r == NULL ? 0 : r->integer; }
static size_t nelvi_reply_len(redisReply* r) { return r == NULL ? 0 : r->len; }
static const char* nelvi_reply_str(redisReply* r) { return r == NULL ? NULL : r->str; }
static size_t nelvi_reply_elements(redisReply* r) { return r == NULL ? 0 : r->elements; }
static redisReply* nelvi_reply_element(redisReply* r, size_t i) { return (r == NULL || i >= r->elements) ? NULL : r->element[i]; }
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const (
	ReplyString  = int(C.REDIS_REPLY_STRING)
	ReplyArray   = int(C.REDIS_REPLY_ARRAY)
	ReplyInteger = int(C.REDIS_REPLY_INTEGER)
	ReplyNil     = int(C.REDIS_REPLY_NIL)
	ReplyStatus  = int(C.REDIS_REPLY_STATUS)
	ReplyError   = int(C.REDIS_REPLY_ERROR)
)

type Value struct {
	Type    int
	String  string
	Integer int64
	Array   []Value
}

func (v Value) IsNil() bool { return v.Type == ReplyNil }
func (v Value) Text() (string, bool) {
	switch v.Type {
	case ReplyString, ReplyStatus, ReplyError:
		return v.String, true
	case ReplyInteger:
		return strconv.FormatInt(v.Integer, 10), true
	default:
		return "", false
	}
}
func (v Value) Err() error {
	if v.Type == ReplyError {
		return errors.New(v.String)
	}
	return nil
}

type Options struct {
	URL      string
	PoolSize int
	Timeout  time.Duration
}

type Conn struct {
	ptr     *C.redisContext
	timeout time.Duration
}

type Pool struct {
	conns   chan *Conn
	mu      sync.Mutex
	closed  bool
	opts    parsedURL
	timeout time.Duration
}

type parsedURL struct {
	host     string
	port     int
	username string
	password string
	db       int
}

func ParseURL(raw string) (host string, port int, username, password string, db int, err error) {
	p, err := parseURL(raw)
	if err != nil {
		return "", 0, "", "", 0, err
	}
	return p.host, p.port, p.username, p.password, p.db, nil
}

func parseURL(raw string) (parsedURL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedURL{}, errors.New("redis URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return parsedURL{}, fmt.Errorf("redis URL: %w", err)
	}
	if u.Scheme != "redis" {
		return parsedURL{}, fmt.Errorf("unsupported redis URL scheme %q (use redis://)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return parsedURL{}, errors.New("redis host is required")
	}
	port := 6379
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return parsedURL{}, errors.New("invalid redis port")
		}
		port = n
	}
	username, password := "", ""
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
	}
	db := 0
	if path := strings.TrimPrefix(u.EscapedPath(), "/"); path != "" {
		decoded, err := url.PathUnescape(path)
		if err != nil {
			return parsedURL{}, err
		}
		n, err := strconv.Atoi(decoded)
		if err != nil || n < 0 {
			return parsedURL{}, errors.New("invalid redis database")
		}
		db = n
	}
	return parsedURL{host: host, port: port, username: username, password: password, db: db}, nil
}

func Open(opts Options) (*Pool, error) {
	parsed, err := parseURL(opts.URL)
	if err != nil {
		return nil, err
	}
	if opts.PoolSize <= 0 {
		opts.PoolSize = 8
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	p := &Pool{conns: make(chan *Conn, opts.PoolSize), opts: parsed, timeout: opts.Timeout}
	for i := 0; i < opts.PoolSize; i++ {
		c, err := openConn(parsed, opts.Timeout)
		if err != nil {
			_ = p.Close()
			return nil, err
		}
		p.conns <- c
	}
	return p, nil
}

func openConn(opts parsedURL, timeout time.Duration) (*Conn, error) {
	chost := C.CString(opts.host)
	defer C.free(unsafe.Pointer(chost))
	c := C.nelvi_redis_connect(chost, C.int(opts.port), C.int(timeout.Milliseconds()))
	if c == nil {
		return nil, errors.New("redis connect returned nil")
	}
	if C.nelvi_redis_err(c) != 0 {
		msg := C.GoString(C.nelvi_redis_errstr(c))
		C.redisFree(c)
		return nil, fmt.Errorf("redis connect %s:%d: %s", opts.host, opts.port, msg)
	}
	conn := &Conn{ptr: c, timeout: timeout}
	if opts.password != "" {
		args := []string{"AUTH", opts.password}
		if opts.username != "" {
			args = []string{"AUTH", opts.username, opts.password}
		}
		if _, err := conn.Command(context.Background(), args...); err != nil {
			conn.Close()
			return nil, fmt.Errorf("redis auth: %w", err)
		}
	}
	if opts.db != 0 {
		if _, err := conn.Command(context.Background(), "SELECT", strconv.Itoa(opts.db)); err != nil {
			conn.Close()
			return nil, fmt.Errorf("redis select: %w", err)
		}
	}
	return conn, nil
}

func (c *Conn) Close() {
	if c != nil && c.ptr != nil {
		C.redisFree(c.ptr)
		c.ptr = nil
	}
}

func (c *Conn) Command(ctx context.Context, args ...string) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if c == nil || c.ptr == nil {
		return Value{}, errors.New("redis connection is closed")
	}
	timeout := c.timeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	if timeout <= 0 {
		return Value{}, context.DeadlineExceeded
	}
	ms := timeout.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	if ms > 2147483647 {
		ms = 2147483647
	}
	if C.nelvi_redis_timeout(c.ptr, C.int(ms)) != 0 {
		c.Close()
		return Value{}, errors.New("redis command timeout configuration failed")
	}
	if len(args) == 0 {
		return Value{}, errors.New("redis command is empty")
	}
	cargs := make([]*C.char, len(args))
	lens := make([]C.size_t, len(args))
	for i, a := range args {
		cargs[i] = C.CString(a)
		lens[i] = C.size_t(len(a))
		defer C.free(unsafe.Pointer(cargs[i]))
	}
	argv := (**C.char)(unsafe.Pointer(&cargs[0]))
	argvlen := (*C.size_t)(unsafe.Pointer(&lens[0]))
	reply := C.nelvi_redis_command_argv(c.ptr, C.int(len(args)), argv, argvlen)
	if reply == nil {
		if C.nelvi_redis_err(c.ptr) != 0 {
			return Value{}, fmt.Errorf("redis command: %s", C.GoString(C.nelvi_redis_errstr(c.ptr)))
		}
		return Value{}, errors.New("redis command returned nil")
	}
	defer C.freeReplyObject(unsafe.Pointer(reply))
	v := decodeReply(reply)
	if err := v.Err(); err != nil {
		return v, err
	}
	return v, nil
}

func decodeReply(r *C.redisReply) Value {
	typ := int(C.nelvi_reply_type(r))
	v := Value{Type: typ, Integer: int64(C.nelvi_reply_integer(r))}
	if p := C.nelvi_reply_str(r); p != nil {
		v.String = C.GoStringN(p, C.int(C.nelvi_reply_len(r)))
	}
	n := int(C.nelvi_reply_elements(r))
	if n > 0 {
		v.Array = make([]Value, n)
		for i := 0; i < n; i++ {
			v.Array[i] = decodeReply(C.nelvi_reply_element(r, C.size_t(i)))
		}
	}
	return v
}

func (p *Pool) Acquire(ctx context.Context) (*Conn, error) {
	if p == nil {
		return nil, errors.New("redis pool is nil")
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case c, ok := <-p.conns:
		if !ok {
			return nil, errors.New("redis pool is closed")
		}
		if c.ptr == nil {
			if err := ctx.Err(); err != nil {
				p.Release(c)
				return nil, err
			}
			timeout := p.timeout
			if deadline, ok := ctx.Deadline(); ok {
				if remaining := time.Until(deadline); remaining < timeout {
					timeout = remaining
				}
			}
			if timeout <= 0 {
				p.Release(c)
				return nil, context.DeadlineExceeded
			}
			fresh, err := openConn(p.opts, timeout)
			if err != nil {
				p.Release(c)
				return nil, err
			}
			c = fresh
			c.timeout = p.timeout
		}
		if err := ctx.Err(); err != nil {
			p.Release(c)
			return nil, err
		}
		return c, nil
	}
}
func (p *Pool) Release(c *Conn) {
	if c == nil {
		return
	}
	if c.ptr != nil && C.nelvi_redis_err(c.ptr) != 0 {
		c.Close()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		c.Close()
		return
	}
	p.conns <- c
}
func (p *Pool) Command(ctx context.Context, args ...string) (Value, error) {
	c, err := p.Acquire(ctx)
	if err != nil {
		return Value{}, err
	}
	defer p.Release(c)
	return c.Command(ctx, args...)
}
func (p *Pool) Health(ctx context.Context) error {
	v, err := p.Command(ctx, "PING")
	if err != nil {
		return err
	}
	s, _ := v.Text()
	if strings.ToUpper(s) != "PONG" {
		return fmt.Errorf("redis ping returned %q", s)
	}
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
	for c := range p.conns {
		c.Close()
	}
	return nil
}

func HostPort(raw string) (string, error) {
	h, p, _, _, _, err := ParseURL(raw)
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(h, strconv.Itoa(p)), nil
}
