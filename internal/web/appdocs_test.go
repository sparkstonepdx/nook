package web

import (
	"net/http/httptest"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

func TestAppDocsAccess(t *testing.T) {
	server := loginServer(t) // ada is an admin; mo may use notes
	server.Socket = fakeHelper(t, func(*rpc.Request) rpc.Response {
		return rpc.Response{OK: true, Data: raw(map[string]any{"docs": []any{}, "urls": []any{}})}
	})
	for _, test := range []struct {
		user, app, linked string
		code              int
	}{
		{"ada", "files", "", 200},
		{"mo", "notes", "", 200},
		{"mo", "files", "", 403},
		{"mo", "notes", "other", 403},
	} {
		request := httptest.NewRequest("GET", "/api/apps/"+test.app+"/docs", nil)
		request.Header.Set("Cookie", session(server, test.user))
		if test.linked != "" {
			request.Header.Set("X-Nook-Server", test.linked)
		}
		if code := do(server, request).Code; code != test.code {
			t.Errorf("%+v: %d", test, code)
		}
	}
}
