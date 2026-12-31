package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// TestDevLive serves the built dashboard against a fake helper, for looking at live updates in a browser:
// NOOK_DEVLIVE=:8099 go test ./internal/web -run TestDevLive -timeout 0
func TestDevLive(t *testing.T) {
	addr := os.Getenv("NOOK_DEVLIVE")
	if addr == "" {
		t.Skip()
	}
	st, _ := OpenStore(t.TempDir())
	addLogin(st, "adam", "correct horse battery", "")
	addLogin(st, "mo", "correct horse battery", "adam")
	st.SetAccess("mo", Member, []string{"web"})
	start := time.Now()
	calls := map[string]int{}
	var instead sync.Map // op: what it answers, as posted to /dev/answer?op=OP
	s := &Server{Store: st, UI: os.DirFS("../../dashboard/public")}
	s.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		calls[req.Op]++
		if answer, ok := instead.Load(req.Op); ok {
			return rpc.Response{OK: true, Data: answer.(json.RawMessage)}
		}
		el := int(time.Since(start).Seconds())
		switch req.Op {
		case "overview":
			site := map[string]any{"name": "www", "host": "web.example.com", "running": true, "live": true, "port": "9101", "ActiveState": "active", "SubState": "running", "kind": "web"}
			app := map[string]any{"name": "web", "changed": start.Unix(), "memory": fmt.Sprintf("%d MB", 80+el/4%20), "memoryMax": "512M", "cpu": "1s", "watcher": "active", "sites": []any{site}, "redirects": []any{}, "grants": []any{}, "ports": []any{}, "portsAsk": []any{}}
			return rpc.Response{OK: true, Data: raw(map[string]any{"baseDomain": "example.com", "apps": []any{app}, "system": map[string]string{"caddy": "active"}, "defaults": map[string]any{}})}
		case "siteLogs":
			return rpc.Response{OK: true, Data: raw(map[string]string{"host": "web.example.com", "status": "● nook-site-web--www.service - web.example.com\n     Active: active (running)", "log": "2026-11-28T16:00:00Z INFO web: listening on :9101\n"})}
		case "appDocs":
			docs, err := os.ReadFile("testdata/docs.md")
			if err != nil {
				return rpc.Response{Error: err.Error()}
			}
			site := map[string]string{"site": "www", "url": "https://web.example.com", "text": string(docs)}
			return rpc.Response{OK: true, Data: raw(map[string]any{"docs": []any{site}, "urls": []string{"https://web.example.com", "https://api.web.example.com"}})}
		case "links":
			return rpc.Response{OK: true, Data: raw(map[string]any{"self": map[string]string{"id": "dev-1", "name": "127.0.0.1:8099"}, "links": []any{}})}
		case "headroom":
			return rpc.Response{OK: true, Data: raw(map[string]any{"status": "ok", "summary": "Plenty of room", "resources": []any{}, "advice": []any{}, "series": []any{}, "samples": 20, "apps": []any{}})}
		case "calls":
		}
		return rpc.Response{OK: true, Data: raw(map[string]any{})}
	}, func(req *rpc.Request, send func(any) error) {
		for i := 1; ; i++ {
			if send(map[string]string{"append": fmt.Sprintf("%s INFO web: GET /api/items 200 %dms\n", time.Now().UTC().Format("2006-01-02T15:04:05Z"), 3+i%9)}) != nil {
				return
			}
			time.Sleep(700 * time.Millisecond)
		}
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/dev/invite", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(st.MakeInvite(""))) })
	mux.HandleFunc("/dev/calls", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, calls) })
	mux.HandleFunc("/dev/answer", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		instead.Store(r.URL.Query().Get("op"), json.RawMessage(body))
	})
	mux.Handle("/", s)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener.Close()
	srv.Listener = ln
	srv.StartTLS() // session cookies are Secure
	select {}
}
