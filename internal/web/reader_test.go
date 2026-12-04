package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// An install token reads its own app's sites (GET and HEAD), as X-Nook-Reader, and nothing else.
func TestInstallToken(t *testing.T) {
	s := loginServer(t)
	const deployTok, readTok = "nook:admin.example.com/" + "dddddddddddddddddddddddddddddddddddddddddd1", "nook:admin.example.com/" + "rrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrrr1"
	var ops []string
	s.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		ops = append(ops, req.Op)
		switch req.Secret {
		case deployTok:
			return rpc.Response{OK: true, Data: raw(map[string]any{"app": "blog", "maxBytes": 1 << 20})}
		case readTok:
			return rpc.Response{OK: true, Data: raw(map[string]any{"app": "registry", "read": true, "reader": "laptop"})}
		}
		return rpc.Response{Error: "unknown deploy token", Status: 401}
	})
	tokenCheck := func(path, method, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Forwarded-Method", method)
		r.Header.Set("Authorization", "Bearer "+tok)
		return do(s, r)
	}
	// a token site of the registry
	w := tokenCheck("/api/v1/token-check?app=registry", "GET", readTok)
	if w.Code != 204 || w.Header().Get("X-Nook-Reader") != "laptop" || len(w.Header()["X-Nook-App"]) != 1 || w.Header().Get("X-Nook-App") != "" {
		t.Fatalf("reading: %d %v", w.Code, w.Header())
	}
	if w := tokenCheck("/api/v1/token-check?app=registry", "HEAD", readTok); w.Code != 204 {
		t.Errorf("HEAD: %d", w.Code)
	}
	for _, m := range []string{"PUT", "POST", "DELETE", "PATCH"} {
		if w := tokenCheck("/api/v1/token-check?app=registry", m, readTok); w.Code != 403 {
			t.Errorf("%s with an install token: %d", m, w.Code)
		}
	}
	if w := tokenCheck("/api/v1/token-check?app=blog", "GET", readTok); w.Code != 401 {
		t.Errorf("another app's site: %d", w.Code)
	}
	if w := tokenCheck("/api/v1/token-check", "GET", readTok); w.Code != 401 {
		t.Errorf("a site whose config doesn't name its app yet: %d", w.Code)
	}
	// a deploy token still gets X-Nook-App, with X-Nook-Reader there and empty
	w = tokenCheck("/api/v1/token-check?app=registry", "PUT", deployTok)
	if w.Code != 204 || w.Header().Get("X-Nook-App") != "blog" || len(w.Header()["X-Nook-Reader"]) != 1 || w.Header().Get("X-Nook-Reader") != "" {
		t.Fatalf("deploy token: %d %v", w.Code, w.Header())
	}
	// it deploys nothing
	r := httptest.NewRequest("POST", "/api/v1/sites/blog", strings.NewReader("x"))
	r.Header.Set("Authorization", "Bearer "+readTok)
	if w := do(s, r); w.Code != 403 || !strings.Contains(w.Body.String(), "install token") {
		t.Errorf("deploying with an install token: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRequest("GET", "/api/v1/whoami", nil)
	r.Header.Set("Authorization", "Bearer "+readTok)
	if w := do(s, r); w.Code != 403 {
		t.Errorf("whoami: %d", w.Code)
	}
	// a login site of the registry
	r = check("registry", "npm.example.com", "", false)
	r.Header.Set("Authorization", "Bearer "+readTok)
	w = do(s, r)
	if w.Code != 204 || w.Header().Get("X-Nook-Reader") != "laptop" || w.Header().Get("X-Nook-User") != "" || len(w.Header()["X-Nook-User"]) != 1 {
		t.Fatalf("login site: %d %v", w.Code, w.Header())
	}
	r = check("notes", notes, "", false)
	r.Header.Set("Authorization", "Bearer "+readTok)
	if w := do(s, r); w.Code != 401 {
		t.Errorf("another app's login site: %d", w.Code)
	}
	// a logged-in user's answer carries an empty X-Nook-Reader
	if w := do(s, check("notes", notes, login(t, s, "ada", "notes", notes), true)); len(w.Header()["X-Nook-Reader"]) != 1 || w.Header().Get("X-Nook-Reader") != "" {
		t.Errorf("user: %v", w.Header())
	}
}
