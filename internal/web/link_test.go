package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// fakeHelper answers helper requests on a unix socket with fn.
func fakeHelper(t *testing.T, fn func(req *rpc.Request) rpc.Response) string {
	t.Helper()
	dir, _ := os.MkdirTemp("", "h")
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				req, err := rpc.ReadRequest(c)
				if err != nil {
					return
				}
				json.NewEncoder(c).Encode(fn(req))
			}()
		}
	}()
	return sock
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// Two dashboards: alpha's request for beta's overview goes to beta, which runs it through its own helper.
func TestLinkForward(t *testing.T) {
	var betaSaw *rpc.Request
	betaStore, _ := OpenStore(t.TempDir())
	beta := &Server{Store: betaStore}
	betaHTTP := httptest.NewServer(beta)
	defer betaHTTP.Close()
	beta.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		switch req.Op {
		case "linkServe":
			var inner rpc.Request
			json.Unmarshal([]byte(req.Set["body"]), &inner)
			if req.Params["from"] != "alpha" || req.Params["signature"] != "sig" || req.Params["path"] != "/api/v1/link/rpc" {
				return rpc.Response{OK: true, Data: raw(rpc.Response{Error: "bad signature", Status: 401})}
			}
			inner.By += "@alpha"
			betaSaw = &inner
			return rpc.Response{OK: true, Data: raw(rpc.Response{OK: true, Data: raw(map[string]any{"apps": []string{"kinlog"}})})}
		case "linkCheck":
			return rpc.Response{OK: true, Data: raw(map[string]string{"id": "alpha", "kind": "same"})}
		}
		return rpc.Response{Error: "unexpected " + req.Op, Status: 500}
	})

	alphaStore, _ := OpenStore(t.TempDir())
	addLogin(alphaStore, "adam", "correct horse battery", "")
	alpha := &Server{Store: alphaStore}
	var local []string
	alpha.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		switch req.Op {
		case "links":
			return rpc.Response{OK: true, Data: raw(map[string]any{"self": map[string]string{"id": "alpha"}, "links": []map[string]string{{"id": "beta", "name": "beta", "kind": "same"}}})}
		case "linkSend": // the real helper signs; here it sends as is
			r, _ := http.NewRequest("POST", betaHTTP.URL+req.Params["path"], strings.NewReader(req.Set["body"]))
			r.Header.Set("Nook-Link", "alpha")
			r.Header.Set("Nook-Signature", "sig")
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				return rpc.Response{Error: err.Error(), Status: 502}
			}
			b, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != 200 {
				return rpc.Response{Error: string(b), Status: resp.StatusCode}
			}
			return rpc.Response{OK: true, Data: b}
		default:
			local = append(local, req.Op)
			return rpc.Response{OK: true, Data: raw(map[string]any{"apps": []string{"wordbag"}})}
		}
	})

	get := func(server string) string {
		r := httptest.NewRequest("GET", "/api/overview", nil)
		r.Header.Set("Cookie", session(alpha, "adam"))
		if server != "" {
			r.Header.Set("X-Nook-Server", server)
		}
		w := do(alpha, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", server, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if b := get(""); !strings.Contains(b, "wordbag") {
		t.Fatalf("here: %s", b)
	}
	if b := get("alpha"); !strings.Contains(b, "wordbag") {
		t.Fatalf("this server by its id: %s", b)
	}
	if b := get("beta"); !strings.Contains(b, "kinlog") {
		t.Fatalf("beta: %s", b)
	}
	if betaSaw == nil || betaSaw.Op != "overview" || betaSaw.By != "adam@alpha" {
		t.Fatalf("beta ran %+v", betaSaw)
	}
	if len(local) != 2 {
		t.Fatalf("alpha's own helper ran %v", local)
	}

	// logins cross both ways in one exchange
	addLogin(betaStore, "sam", "correct horse battery 2", "")
	alpha.SyncUsers()
	if !passwordWorks(alphaStore, "sam", "correct horse battery 2") || !passwordWorks(betaStore, "adam", "correct horse battery") {
		t.Fatal("logins didn't cross")
	}

	// a bad signature is refused before anything runs
	r := httptest.NewRequest("POST", "/api/v1/link/rpc", bytes.NewReader(raw(rpc.Request{Op: "overview"})))
	r.Header.Set("Nook-Link", "mallory")
	w := do(beta, r)
	var resp rpc.Response
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Error == "" {
		t.Fatalf("a bad signature ran: %s", w.Body)
	}
}

// A server reached at its IP hands out its certificate authority (it's public: a joining server checks it
// against the code); one with a domain has none to hand out. And address updates go to the helper, signed.
func TestLinkCAAndUpdate(t *testing.T) {
	ca := ""
	var saw *rpc.Request
	store, _ := OpenStore(t.TempDir())
	s := &Server{Store: store}
	s.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		saw = req
		if req.Op == "linkCA" {
			return rpc.Response{OK: true, Data: raw(map[string]string{"ca": ca})}
		}
		return rpc.Response{OK: true, Data: raw(map[string]string{})}
	})
	srv := httptest.NewServer(s)
	defer srv.Close()
	resp, _ := http.Get(srv.URL + "/api/v1/link/ca")
	if resp.StatusCode != 404 {
		t.Fatalf("no CA: %d", resp.StatusCode)
	}
	ca = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	resp, _ = http.Get(srv.URL + "/api/v1/link/ca")
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(b) != ca {
		t.Fatalf("%d %q", resp.StatusCode, b)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/link/update", strings.NewReader(`{"id":"beta"}`))
	req.Header.Set("Nook-Link", "beta")
	req.Header.Set("Nook-Signature", "sig")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 200 || saw.Op != "linkUpdate" || saw.Params["from"] != "beta" || saw.Params["signature"] != "sig" || saw.Set["body"] != `{"id":"beta"}` {
		t.Fatalf("%d %+v", resp.StatusCode, saw)
	}
}

// A move is asked of this dashboard's own helper, whichever server the app is on, and it answers when the move has begun.
func TestMoveAppAsksThisServer(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	store.SetPassword("adam", "correct horse battery", "")
	var asked []*rpc.Request
	s := &Server{Store: store, Socket: fakeHelper(t, func(req *rpc.Request) rpc.Response {
		asked = append(asked, req)
		if req.Params["id"] == "gone" {
			return rpc.Response{Error: "there's no such move", Status: 400}
		}
		return rpc.Response{OK: true, Data: raw(map[string]string{"id": "one"})}
	})}
	post := func(path, body string) int {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Cookie", session(s, "adam"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("X-Nook-Server", "beta")
		return do(s, r).Code
	}
	if code := post("/api/apps/blog/move", `{"to": "gamma"}`); code != http.StatusOK {
		t.Fatal(code)
	}
	if req := asked[0]; req.Op != "appMoveStart" || req.By != "adam" || req.Params["app"] != "blog" || req.Params["from"] != "beta" || req.Params["to"] != "gamma" {
		t.Errorf("asked %+v", req)
	}
	for path, op := range map[string]string{"/api/moves/one/call-off": "appMoveCallOff", "/api/moves/one/put-away": "appMovePutAway"} {
		if code := post(path, "{}"); code != http.StatusOK || asked[len(asked)-1].Op != op || asked[len(asked)-1].Params["id"] != "one" {
			t.Errorf("%s: %d %+v", path, code, asked[len(asked)-1])
		}
	}
	if code := post("/api/moves/gone/call-off", "{}"); code != http.StatusBadRequest {
		t.Errorf("a move that isn't there: %d", code)
	}
}
