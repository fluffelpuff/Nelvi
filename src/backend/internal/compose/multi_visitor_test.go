package compose

import (
	"nelvi/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Even two instances of the SAME signed app on a single published page page
// receive separate, HttpOnly site/page/slot credentials. Logging out one
// browser mount must not delete the other mount's cookie.
func TestComposeVisitorMultipleMountCookieIsolation(t *testing.T) {
	nodes := []store.ComposeNode{
		{Type: "app", Template: "app.inline", Display: "inline"},
		{Type: "container", Template: "container.default", Children: []store.ComposeNode{{Type: "app", Template: "app.inline", Display: "inline"}}},
	}
	page := store.ComposePublicPage{Path: "/", Document: store.ComposeDocument{Version: 3, Nodes: nodes}}
	fixture := routingFixture{hosts: map[string]bool{"visitor.example.test": true}, pages: map[string]store.ComposePublicPage{"/": page}}
	backend := &fakeVisitorBackend{}
	h := RoutedPublicHandler(t.TempDir(), "test", func() bool { return true }, fixture, backend)
	post := func(action, slot, cookies string) (int, *httptest.ResponseRecorder) {
		body := `{"path":"/","slot":"` + slot + `"`
		if action == "login" {
			body += `,"username":"user","password":"secret"`
		} else if action == "call" {
			body += `,"method":"entities.query","params":{}`
		}
		body += `}`
		req := httptest.NewRequest(http.MethodPost, "https://visitor.example.test/_nelvi/compose/visitor/"+action, strings.NewReader(body))
		req.Host = "visitor.example.test"
		req.Header.Set("Origin", "https://visitor.example.test")
		req.Header.Set("X-Nelvi-Compose-Visitor", "1")
		if cookies != "" {
			req.Header.Set("Cookie", cookies)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w
	}
	var cookies []string
	for _, slot := range []string{"0", "1/children/0"} {
		if code, rr := post("login", slot, ""); code != 200 {
			t.Fatalf("mount %s login %d %s", slot, code, rr.Body.String())
		} else {
			cookie := rr.Header().Get("Set-Cookie")
			if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") {
				t.Fatal("insecure cookie", cookie)
			}
			cookies = append(cookies, strings.Split(cookie, ";")[0])
		}
	}
	if strings.SplitN(cookies[0], "=", 2)[0] == strings.SplitN(cookies[1], "=", 2)[0] {
		t.Fatal("two app mounts share a cookie")
	}
	jar := strings.Join(cookies, "; ")
	for _, slot := range []string{"0", "1/children/0"} {
		if code, _ := post("call", slot, jar); code != 200 {
			t.Fatalf("authorized mount %s denied: %d", slot, code)
		}
	}
	if code, _ := post("call", "0", cookies[1]); code != 401 {
		t.Fatalf("cross-slot cookie accepted: %d", code)
	}
	if code, rr := post("logout", "0", jar); code != 204 || !strings.HasPrefix(rr.Header().Get("Set-Cookie"), strings.SplitN(cookies[0], "=", 2)[0]+"=") {
		t.Fatalf("logout cleared wrong slot cookie: %d %s", code, rr.Header().Get("Set-Cookie"))
	}
	if code, _ := post("call", "1/children/0", cookies[1]); code != 200 {
		t.Fatalf("logout of peer invalidated other mount: %d", code)
	}
}
