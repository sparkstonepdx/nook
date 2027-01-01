package web

import (
	"net/http/httptest"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// A browser asks before it sends a token to another site, and can't put the token on the question.
func TestTokenCheckPreflight(t *testing.T) {
	s := loginServer(t)
	s.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		return rpc.Response{Error: "unknown deploy token", Status: 401}
	})
	ask := func(method string, headers map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/token-check?issuer=push/push", nil)
		r.Header.Set("X-Forwarded-Method", method)
		for name, value := range headers {
			r.Header.Set(name, value)
		}
		return do(s, r)
	}
	preflight := map[string]string{"Origin": "https://example.com", "Access-Control-Request-Method": "POST"}

	answer := ask("OPTIONS", preflight)
	if answer.Code != 204 {
		t.Fatalf("a preflight: %d %s", answer.Code, answer.Body)
	}
	for _, name := range []string{"X-Nook-App", "X-Nook-Token-For", "X-Nook-Token-Scopes"} {
		if value, sent := answer.Header()[name]; !sent || value[0] != "" {
			t.Errorf("%s should arrive empty: %v", name, value)
		}
	}
	if answer := ask("POST", preflight); answer.Code != 401 {
		t.Errorf("a POST with a preflight's headers: %d", answer.Code)
	}
	if answer := ask("OPTIONS", nil); answer.Code != 401 {
		t.Errorf("an OPTIONS no browser asked: %d", answer.Code)
	}
	if answer := ask("OPTIONS", map[string]string{"Origin": "https://example.com"}); answer.Code != 401 {
		t.Errorf("an OPTIONS that isn't a preflight: %d", answer.Code)
	}
}

// The same question to a site behind nook's login reaches the app only when the app takes tokens of its own.
func TestLoginCheckPreflight(t *testing.T) {
	s := loginServer(t)
	ask := func(method, takes string, preflight bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/v1/login-check?app=files&host=files.example.com&dash=nook.example.com"+takes, nil)
		r.Header.Set("X-Forwarded-Method", method)
		if preflight {
			r.Header.Set("Origin", "https://example.com")
			r.Header.Set("Access-Control-Request-Method", "PUT")
			r.Header.Set("Access-Control-Request-Headers", "authorization")
		}
		return do(s, r)
	}
	for _, takes := range []string{"&own=1", "&issuer=files/files", "&own=1&issuer=files/files"} {
		answer := ask("OPTIONS", takes, true)
		if answer.Code != 204 {
			t.Fatalf("a preflight with %s: %d %s", takes, answer.Code, answer.Body)
		}
		for _, name := range []string{"X-Nook-App", "X-Nook-User", "X-Nook-Pass", "X-Nook-Token-For", "X-Nook-Token-Scopes"} {
			if value, sent := answer.Header()[name]; !sent || value[0] != "" {
				t.Errorf("%s should arrive empty: %v", name, value)
			}
		}
		if answer := ask("PUT", takes, true); answer.Code != 401 {
			t.Errorf("a PUT with a preflight's headers and %s: %d", takes, answer.Code)
		}
		if answer := ask("OPTIONS", takes, false); answer.Code != 401 {
			t.Errorf("an OPTIONS that isn't a preflight with %s: %d", takes, answer.Code)
		}
	}
	if answer := ask("OPTIONS", "", true); answer.Code != 401 {
		t.Errorf("a preflight to a site that takes no tokens of its own: %d", answer.Code)
	}
}
