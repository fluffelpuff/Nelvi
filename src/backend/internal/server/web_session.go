package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"nelvi/internal/redisclient"
	"nelvi/internal/store"
)

const webSessionCookie = "__Host-nelvi-web-session"
const localWebSessionCookie = "nelvi_web_session"

func clientKindAllowedForOrigin(kind, origin string) bool {
	if kind == "web" {
		return true
	}
	if origin == "null" {
		return false
	}
	if kind == "desktop" && origin == "" {
		return false
	}
	return !(strings.HasPrefix(origin, "http://") || strings.HasPrefix(origin, "https://"))
}

type webSessionTicket struct {
	Token string    `json:"token"`
	Host  string    `json:"host"`
	Until time.Time `json:"until"`
}

type webSessionTickets struct {
	mu     sync.Mutex
	items  map[string]webSessionTicket
	redis  *redisclient.Pool
	prefix string
}

func (t *webSessionTickets) issue(token, host string) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(raw[:])
	item := webSessionTicket{Token: token, Host: host, Until: time.Now().Add(30 * time.Second)}
	if t.redis != nil {
		value, _ := json.Marshal(item)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		result, err := t.redis.Command(ctx, "SET", t.prefix+":web-ticket:"+id, string(value), "NX", "EX", "30")
		if err != nil {
			return "", err
		}
		if result.Type != redisclient.ReplyStatus || result.String != "OK" {
			return "", errors.New("web session ticket was not stored")
		}
		return id, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.items == nil {
		t.items = map[string]webSessionTicket{}
	}
	for key, old := range t.items {
		if time.Now().After(old.Until) {
			delete(t.items, key)
		}
	}
	if len(t.items) >= 4096 {
		return "", errors.New("web session ticket capacity reached")
	}
	t.items[id] = item
	return id, nil
}

func (t *webSessionTickets) consume(id, host string) (string, bool) {
	if len(id) != 64 {
		return "", false
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", false
	}
	var item webSessionTicket
	if t.redis != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		value, err := t.redis.Command(ctx, "GETDEL", t.prefix+":web-ticket:"+id)
		if err != nil {
			return "", false
		}
		raw, ok := value.Text()
		if !ok || json.Unmarshal([]byte(raw), &item) != nil {
			return "", false
		}
	} else {
		t.mu.Lock()
		var ok bool
		item, ok = t.items[id]
		delete(t.items, id)
		t.mu.Unlock()
		if !ok {
			return "", false
		}
	}
	return item.Token, item.Host == host && time.Now().Before(item.Until)
}

func (s *Server) sessionCredential(c *client, token string) (map[string]string, error) {
	if c.clientInfo.Kind != "web" {
		return map[string]string{"token": token}, nil
	}
	ticket, err := s.webTickets.issue(token, workspaceTicketHost(c.workspaceHost, c.adminWorkspace))
	if err != nil {
		return nil, err
	}
	return map[string]string{"webSessionTicket": ticket}, nil
}

func (s *Server) addSessionCredential(c *client, token string, result map[string]any) error {
	credentials, err := s.sessionCredential(c, token)
	if err != nil {
		return err
	}
	for key, value := range credentials {
		result[key] = value
	}
	return nil
}

func (s *Server) webSessionSecure(r *http.Request) bool {
	if s.isConsumerWorkspace(r.Context()) {
		return true
	}
	if r.TLS != nil {
		return true
	}
	if s.cfg.Edition == store.EditionBasic || isAdminWorkspace(r.Context()) {
		if origin, err := url.Parse(r.Header.Get("Origin")); err == nil && origin.Host == r.Host {
			if origin.Scheme == "https" {
				return true
			}
			if origin.Scheme == "http" {
				return false
			}
		}
	}
	return strings.HasPrefix(s.cfg.WorkspacePublicOrigin, "https://")
}

func (s *Server) webSessionCookieName(r *http.Request) string {
	if s.webSessionSecure(r) {
		return webSessionCookie
	}
	return localWebSessionCookie
}

func (s *Server) webSessionToken(r *http.Request) string {
	cookie, err := r.Cookie(s.webSessionCookieName(r))
	// Same-origin GET requests can omit Origin. Prefer an existing secure
	// cookie; Basic also supports a separately named HTTP cookie.
	if (s.cfg.Edition == store.EditionBasic || isAdminWorkspace(r.Context())) && r.Header.Get("Origin") == "" && r.TLS == nil {
		if secure, secureErr := r.Cookie(webSessionCookie); secureErr == nil {
			cookie, err = secure, nil
		} else if local, localErr := r.Cookie(localWebSessionCookie); localErr == nil {
			cookie, err = local, nil
		}
	}
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func (s *Server) webSessionOriginAllowed(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || origin.Host != r.Host {
		return false
	}
	if s.isConsumerWorkspace(r.Context()) {
		return origin.Scheme == "https"
	}
	if s.cfg.Edition == store.EditionBasic || isAdminWorkspace(r.Context()) {
		return (origin.Scheme == "https" || (origin.Scheme == "http" && r.TLS == nil))
	}
	if strings.HasPrefix(s.cfg.WorkspacePublicOrigin, "https://") {
		return origin.Scheme == "https"
	}
	return origin.Scheme == "http" && (r.Host == "localhost" || strings.HasPrefix(r.Host, "localhost:") || strings.HasPrefix(r.Host, "127.0.0.1:"))
}

func (s *Server) handleWebSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", 405)
		return
	}
	if !s.webSessionOriginAllowed(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method == http.MethodDelete {
		http.SetCookie(w, &http.Cookie{Name: s.webSessionCookieName(r), Value: "", Path: "/", HttpOnly: true, Secure: s.webSessionSecure(r), SameSite: http.SameSiteStrictMode, MaxAge: -1})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var input struct {
		Ticket string `json:"ticket"`
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 256))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid ticket", 400)
		return
	}
	token, ok := s.webTickets.consume(input.Ticket, workspaceTicketHost(r.Host, isAdminWorkspace(r.Context())))
	if !ok {
		http.Error(w, "invalid ticket", 401)
		return
	}
	_, session, valid, err := s.resumeSession(r.Context(), token)
	if err != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !valid {
		http.Error(w, "invalid session", 401)
		return
	}
	allowed, err := s.workspaceHostAllows(r.Context(), r.Host, session.OrganizationID)
	if err != nil {
		http.Error(w, "state unavailable", http.StatusServiceUnavailable)
		return
	}
	if !allowed {
		http.Error(w, "invalid session", 401)
		return
	}
	maxAge := int(time.Until(session.ExpiresAt).Seconds())
	if maxAge <= 0 {
		http.Error(w, "expired session", 401)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: s.webSessionCookieName(r), Value: token, Path: "/", HttpOnly: true, Secure: s.webSessionSecure(r), SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
	w.WriteHeader(http.StatusNoContent)
}

func workspaceTicketHost(host string, admin bool) string {
	if admin {
		return "\x00admin:" + host
	}
	return host
}
