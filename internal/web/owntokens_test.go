package web

import (
	"net/http/httptest"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// On a site that checks its own tokens, a token that isn't nook's goes on as X-Nook-Pass; nook's own never does.
func TestOwnTokens(t *testing.T) {
	s := loginServer(t)
	const nookTok = "nook:admin.example.com/" + "dddddddddddddddddddddddddddddddddddddddddd1"
	s.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		if req.Secret == nookTok {
			return rpc.Response{OK: true, Data: raw(map[string]any{"app": "blog"})}
		}
		return rpc.Response{Error: "unknown deploy token", Status: 401}
	})
	ask := func(path, authz string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Forwarded-Method", "GET")
		if authz != "" {
			r.Header.Set("Authorization", authz)
		}
		return do(s, r)
	}
	pass := func(w *httptest.ResponseRecorder) (string, bool) {
		v, ok := w.Header()["X-Nook-Pass"]
		if !ok || len(v) != 1 {
			return "", false
		}
		return v[0], true
	}
	for _, path := range []string{"/api/v1/token-check?own=1", "/api/v1/login-check?app=registry&host=npm.example.com&dash=" + dash + "&own=1"} {
		w := ask(path, "Bearer reg_abc")
		if p, _ := pass(w); w.Code != 204 || p != "Bearer reg_abc" || w.Header().Get("X-Nook-App") != "" {
			t.Errorf("%s, the app's own token: %d %v", path, w.Code, w.Header())
		}
		w = ask(path, "Basic bWU6cmVnX2FiYw==")
		if p, _ := pass(w); w.Code != 204 || p != "Basic bWU6cmVnX2FiYw==" {
			t.Errorf("%s, as docker sends it: %d %v", path, w.Code, w.Header())
		}
		w = ask(path, "Bearer "+nookTok)
		if p, ok := pass(w); w.Code != 204 || !ok || p != "" || w.Header().Get("X-Nook-App") != "blog" {
			t.Errorf("%s, nook's token: %d %v", path, w.Code, w.Header())
		}
		if w := ask(path, ""); w.Code != 401 {
			t.Errorf("%s, nothing: %d", path, w.Code)
		}
	}
	// a site that didn't ask: as before
	if w := ask("/api/v1/token-check", "Bearer reg_abc"); w.Code != 401 {
		t.Errorf("token site without ownTokens: %d", w.Code)
	}
	if w := ask("/api/v1/login-check?app=registry&host=npm.example.com&dash="+dash, "Bearer reg_abc"); w.Code != 401 {
		t.Errorf("login site without ownTokens: %d", w.Code)
	}
}
