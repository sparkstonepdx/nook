package web

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/ws"
)

// streamHelper is fakeHelper that can also stream: stream gets the connection's encoder for stream ops.
func streamHelper(t *testing.T, fn func(req *rpc.Request) rpc.Response, stream func(req *rpc.Request, send func(any) error)) string {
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
				enc := json.NewEncoder(c)
				if rpc.Streams[req.Op] {
					stream(req, func(v any) error { return enc.Encode(v) })
					return
				}
				enc.Encode(fn(req))
			}()
		}
	}()
	return sock
}

type tab struct {
	t *testing.T
	c *ws.Conn
}

func openTab(t *testing.T, srv *httptest.Server, s *Server, user string) *tab {
	t.Helper()
	return openTabWith(t, srv, session(s, user))
}

func openTabWith(t *testing.T, srv *httptest.Server, cookie string) *tab {
	t.Helper()
	h := http.Header{"Cookie": {cookie}, "Origin": {srv.URL}}
	c, err := ws.Dial(strings.Replace(srv.URL, "http", "http", 1)+"/api/ws", h, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return &tab{t, c}
}

func (tb *tab) send(m liveMsg) { b, _ := json.Marshal(m); tb.c.WriteText(b) }

func (tb *tab) next() liveMsg {
	tb.t.Helper()
	got := make(chan liveMsg, 1)
	go func() {
		b, err := tb.c.ReadText()
		var m liveMsg
		if err == nil {
			json.Unmarshal(b, &m)
		} else {
			m.T, m.Error = "read", err.Error()
		}
		got <- m
	}()
	select {
	case m := <-got:
		return m
	case <-time.After(5 * time.Second):
		tb.t.Fatal("nothing came")
		return liveMsg{}
	}
}

func TestLive(t *testing.T) {
	old := topics["overview"]
	topics["overview"] = topic{op: "overview", every: 20 * time.Millisecond}
	t.Cleanup(func() { topics["overview"] = old })

	// beta: a linked server
	var betaPolicy atomic.Int32
	betaStore, _ := OpenStore(t.TempDir())
	beta := &Server{Store: betaStore}
	betaHTTP := httptest.NewServer(beta)
	defer betaHTTP.Close()
	beta.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		switch req.Op {
		case "linkCheck":
			if req.Params["from"] != "alpha" || req.Params["path"] != "/api/v1/link/ws" {
				return rpc.Response{Error: "bad signature", Status: 401}
			}
			return rpc.Response{OK: true, Data: raw(map[string]string{"id": "alpha", "name": "alpha"})}
		case "linkPolicy":
			betaPolicy.Add(1)
			if req.Params["op"] != "overview" || req.Params["by"] != "adam" {
				return rpc.Response{Error: "not allowed", Status: 403}
			}
			return rpc.Response{OK: true, Data: raw(map[string]string{})}
		case "overview":
			return rpc.Response{OK: true, Data: raw(map[string]any{"apps": []string{"kinlog"}})}
		}
		return rpc.Response{Error: "unexpected " + req.Op, Status: 500}
	}, holdForever)

	// alpha: the dashboard in the browser
	var n atomic.Int32
	alphaStore, _ := OpenStore(t.TempDir())
	addLogin(alphaStore, "adam", "correct horse battery", "")
	alpha := &Server{Store: alphaStore}
	alphaHTTP := httptest.NewServer(alpha)
	defer alphaHTTP.Close()
	alpha.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		switch req.Op {
		case "links":
			return rpc.Response{OK: true, Data: raw(map[string]any{"self": map[string]string{"id": "alpha"}})}
		case "overview":
			// changes on the 3rd read, then stays
			v := min(n.Add(1), 3)
			return rpc.Response{OK: true, Data: raw(map[string]any{"v": v / 3})}
		case "siteLogs":
			return rpc.Response{OK: true, Data: raw(map[string]string{"log": "old line\n"})}
		case "linkSign":
			return rpc.Response{OK: true, Data: raw(map[string]any{"url": betaHTTP.URL + "/api/v1/link/ws", "headers": map[string]string{"Nook-Link": "alpha", "Nook-Time": "1", "Nook-Signature": "s"}})}
		}
		return rpc.Response{Error: "unexpected " + req.Op, Status: 500}
	}, func(req *rpc.Request, send func(any) error) {
		if req.Op == "linkLive" { // as core.LinkLive: the helper holds the signed websocket and relays it
			c, err := ws.Dial(betaHTTP.URL+"/api/v1/link/ws", http.Header{"Nook-Link": {"alpha"}, "Nook-Time": {"1"}, "Nook-Signature": {"s"}}, nil)
			if err != nil {
				send(map[string]string{"error": err.Error()})
				return
			}
			defer c.Close()
			c.WriteText([]byte(req.Params["sub"]))
			for {
				b, err := c.ReadText()
				if err != nil || send(json.RawMessage(b)) != nil {
					return
				}
			}
		}
		send(map[string]string{"append": "new line\n"})
		time.Sleep(time.Second)
	})

	// no session, or another site's page: refused
	if _, err := ws.Dial(alphaHTTP.URL+"/api/ws", http.Header{"Origin": {alphaHTTP.URL}}, nil); err == nil {
		t.Fatal("a websocket without a login")
	}
	if _, err := ws.Dial(alphaHTTP.URL+"/api/ws", http.Header{"Cookie": {session(alpha, "adam")}, "Origin": {"https://evil.example"}}, nil); err == nil {
		t.Fatal("a websocket from another site")
	}

	tb := openTab(t, alphaHTTP, alpha, "adam")
	tb.send(liveMsg{T: "sub", ID: "1", Topic: "overview"})
	if m := tb.next(); m.T != "data" || m.ID != "1" || string(m.Data) != `{"v":0}` {
		t.Fatalf("first: %+v", m)
	}
	// only the change comes, not each read
	if m := tb.next(); string(m.Data) != `{"v":1}` {
		t.Fatalf("change: %+v %s", m, m.Data)
	}
	// a second tab gets the current value at once, from the same watcher
	tb2 := openTab(t, alphaHTTP, alpha, "adam")
	tb2.send(liveMsg{T: "sub", ID: "a", Topic: "overview"})
	if m := tb2.next(); m.ID != "a" || string(m.Data) != `{"v":1}` {
		t.Fatalf("second tab: %+v", m)
	}
	alpha.hub().mu.Lock()
	watchers := len(alpha.hub().watchers)
	alpha.hub().mu.Unlock()
	if watchers != 1 {
		t.Fatalf("%d watchers for one topic", watchers)
	}

	// a site's log: the snapshot, then what's appended
	tb.send(liveMsg{T: "sub", ID: "2", Topic: "siteLogs", Params: map[string]string{"app": "web", "site": "www"}})
	if m := tb.next(); m.ID != "2" || !strings.Contains(string(m.Data), "old line") {
		t.Fatalf("log snapshot: %+v", m)
	}
	if m := tb.next(); m.T != "append" || m.Text != "new line\n" {
		t.Fatalf("log append: %+v", m)
	}

	// a linked server's overview, through a signed websocket there
	tb.send(liveMsg{T: "unsub", ID: "1"})
	tb.send(liveMsg{T: "sub", ID: "3", Topic: "overview", Server: "beta"})
	var m liveMsg
	for m = tb.next(); m.ID != "3"; m = tb.next() {
	}
	if m.T != "data" || !strings.Contains(string(m.Data), "kinlog") || betaPolicy.Load() != 1 {
		t.Fatalf("beta: %+v %s (policy asked %d)", m, m.Data, betaPolicy.Load())
	}
	// and refused there when its policy says no
	tb.send(liveMsg{T: "sub", ID: "4", Topic: "siteLogs", Server: "beta", Params: map[string]string{"app": "x", "site": "y"}})
	for m = tb.next(); m.ID != "4"; m = tb.next() {
	}
	if m.T != "error" || !m.Closed || !strings.Contains(m.Error, "not allowed") {
		t.Fatalf("refused: %+v", m)
	}
}
