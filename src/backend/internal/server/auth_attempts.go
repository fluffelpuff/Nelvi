package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"nelvi/internal/config"
	"nelvi/internal/ratelimit"
	"nelvi/internal/redisclient"
)

// Auth attempts are scoped to credentials and caller addresses, never to a
// WebSocket connection. The production Redis counter is shared by Core nodes.
type authAttemptLimiter struct {
	byPrincipal *ratelimit.Limiter
	byIP        *ratelimit.Limiter
	redis       *redisclient.Pool
	prefix      string
}

func newAuthAttemptLimiter(cfg config.Config) (*authAttemptLimiter, error) {
	l := &authAttemptLimiter{byPrincipal: ratelimit.New(10, 10), byIP: ratelimit.New(60, 60), prefix: cfg.RedisPrefix}
	if cfg.RedisURL != "" {
		pool, err := redisclient.Open(redisclient.Options{URL: cfg.RedisURL, PoolSize: 4, Timeout: 2 * time.Second})
		if err != nil {
			return nil, err
		}
		l.redis = pool
	}
	return l, nil
}

func authAttemptKey(kind, value string) string {
	digest := sha256.Sum256([]byte(kind + "\x00" + strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(digest[:])
}

func (l *authAttemptLimiter) allow(kind, principal, ip string) (bool, error) {
	if l == nil {
		return true, nil
	}
	principalKey := authAttemptKey(kind, principal)
	ipKey := authAttemptKey("ip", ip)
	if l.redis == nil {
		// Check both limits on every attempt, including denied attempts. A new
		// connection cannot refill either bucket.
		byPrincipal := l.byPrincipal.Allow(principalKey)
		byIP := l.byIP.Allow(ipKey)
		return byPrincipal && byIP, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const script = `local p=redis.call('INCR',KEYS[1]); if p==1 then redis.call('EXPIRE',KEYS[1],60) end; local i=redis.call('INCR',KEYS[2]); if i==1 then redis.call('EXPIRE',KEYS[2],60) end; if p<=10 and i<=60 then return 1 else return 0 end`
	v, err := l.redis.Command(ctx, "EVAL", script, "2", l.prefix+":auth:principal:"+principalKey, l.prefix+":auth:ip:"+ipKey)
	if err != nil {
		return false, err // fail closed when the shared authority is unavailable
	}
	if v.Type != redisclient.ReplyInteger {
		return false, errors.New("unexpected auth limiter response")
	}
	return v.Integer == 1, nil
}

func (s *Server) allowAuthAttempt(c *client, kind, principal string) bool {
	allowed, err := s.authAttempts.allow(kind, principal, c.remoteIP)
	if err != nil {
		s.logger.Warn("security.auth_limit_unavailable", map[string]any{"error": err.Error()})
		return false
	}
	return allowed
}
