package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/token"
)

func TestAppTokenCheck(t *testing.T) {
	server := loginServer(t)
	good := token.AppPrefix + strings.Repeat("g", 43)
	wrong := token.AppPrefix + strings.Repeat("w", 43)
	server.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		if req.Op == "appTokenCheck" && req.Secret == good && req.Params["app"] == "files" && req.Params["site"] == "files" {
			return rpc.Response{OK: true, Data: raw(map[string]any{"for": "app:almanac", "scopes": []string{"read", "write"}})}
		}
		return rpc.Response{Error: "unknown token", Status: 401}
	})
	ask := func(path, authorization string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("GET", path, nil)
		request.Header.Set("Authorization", authorization)
		request.Header.Set("X-Forwarded-Method", "GET")
		return do(server, request)
	}
	for _, path := range []string{"/api/v1/token-check?own=1&issuer=files/files", "/api/v1/login-check?app=files&host=files.example.com&dash=" + dash + "&own=1&issuer=files/files"} {
		answer := ask(path, "Bearer "+good)
		if answer.Code != 204 || answer.Header().Get("X-Nook-Token-For") != "app:almanac" || answer.Header().Get("X-Nook-Token-Scopes") != "read write" {
			t.Errorf("%s: %d %v", path, answer.Code, answer.Header())
		}
		for _, header := range []string{"X-Nook-App", "X-Nook-User", "X-Nook-Pass"} {
			if values := answer.Header()[header]; len(values) != 1 || values[0] != "" {
				t.Errorf("%s: %s should be there and empty: %v", path, header, values)
			}
		}
		if answer := ask(path, "Bearer "+wrong); answer.Code != 401 || answer.Header().Get("X-Nook-Token-For") != "" {
			t.Errorf("%s, a wrong one: %d %v", path, answer.Code, answer.Header())
		}
		// the app's own from before still goes on to it, with both headers empty
		answer = ask(path, "Bearer files_abc")
		if values := answer.Header()["X-Nook-Token-For"]; answer.Code != 204 || answer.Header().Get("X-Nook-Pass") != "Bearer files_abc" || len(values) != 1 || values[0] != "" {
			t.Errorf("%s, the app's own: %d %v", path, answer.Code, answer.Header())
		}
	}
	if answer := ask("/api/v1/token-check", "Bearer "+good); answer.Code != 401 {
		t.Errorf("a site that takes none: %d", answer.Code)
	}
}

func TestAppTokensForMembers(t *testing.T) {
	server := loginServer(t)
	var seen rpc.Request
	server.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		seen = *req
		return rpc.Response{OK: true, Data: raw(map[string]any{})}
	})
	ask := func(user, method, path, body, linked string) int {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Cookie", session(server, user))
		request.Header.Set("Origin", "http://"+request.Host)
		request.Header.Set("Content-Type", "application/json")
		if linked != "" {
			request.Header.Set("X-Nook-Server", linked)
		}
		return do(server, request).Code
	}
	const wanted = `{"app": "notes", "for": "all", "member": "false", "memberApps": "files"}`
	if code := ask("mo", "POST", "/api/app-tokens", wanted, ""); code != 200 || seen.Params["member"] != "true" || seen.Params["memberApps"] != "notes" {
		t.Errorf("a member: %d %v", code, seen.Params)
	}
	if code := ask("ada", "POST", "/api/app-tokens", wanted, ""); code != 200 || seen.Params["member"] != "" || seen.Params["app"] != "notes" {
		t.Errorf("an admin: %d %v", code, seen.Params)
	}
	if code := ask("mo", "GET", "/api/app-tokens", "", "other"); code != 403 {
		t.Errorf("a member on a linked server: %d", code)
	}
	if code := ask("mo", "POST", "/api/names/trellis/release", "{}", ""); code != 403 {
		t.Errorf("a member releasing a name: %d", code)
	}
}
