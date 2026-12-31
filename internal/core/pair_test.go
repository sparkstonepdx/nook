package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairCode(t *testing.T) {
	old := pairFile
	pairFile = filepath.Join(t.TempDir(), "pair.json")
	t.Cleanup(func() { pairFile = old })
	if err := pairCheck("x"); err == nil {
		t.Fatal("no code made, but one was accepted")
	}
	p := pairState{Hash: pairHash("right"), Expires: time.Now().Add(time.Hour).Unix()}
	writePair(p)
	if pairCheck("right") != nil || pairCheck("wrong") == nil {
		t.Fatal("pairCheck")
	}
	p.Expires = time.Now().Add(-time.Minute).Unix()
	writePair(p)
	if pairCheck("right") == nil {
		t.Fatal("an expired code was accepted")
	}
	st, _ := os.Stat(pairFile)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("pair.json is %v", st.Mode())
	}
	b, _ := os.ReadFile(pairFile)
	if strings.Contains(string(b), "right") {
		t.Fatal("the secret itself is stored")
	}
}

func TestMoveFrom(t *testing.T) {
	fakeRestic(t)
	secret := strings.Repeat("s", 43)
	var steps []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Method != "POST" {
			w.WriteHeader(403)
			json.NewEncoder(w).Encode(map[string]string{"error": "that pairing code isn't this server's"})
			return
		}
		step := strings.TrimPrefix(r.URL.Path, "/api/v1/pair/")
		steps = append(steps, step)
		switch step {
		case "hello":
			json.NewEncoder(w).Encode(PairHello{ServerID: "old-1", Repo: "s3:https://r2.example/b/nook", KeyID: "K", Secret: "S", Password: "pw", Apps: 3})
		case "stop":
			json.NewEncoder(w).Encode(map[string]any{"serverId": "old-1"})
		}
	}))
	defer srv.Close()
	oldClient, oldBase, oldApps, oldRestore := pairClient, pairBase, listApps, moveRestore
	pairClient = srv.Client()
	pairBase = func(string) string { return srv.URL }
	listApps = func() []string { return nil }
	var restored ServerRestore
	moveRestore = func(h *Host, r ServerRestore) error { restored = r; return nil }
	t.Cleanup(func() { pairClient, pairBase, listApps, moveRestore = oldClient, oldBase, oldApps, oldRestore })

	h := New(&strings.Builder{})
	if err := h.MoveFrom("not a code"); err == nil {
		t.Fatal("accepted a malformed code")
	}
	if err := h.MoveFrom("nookpair_admin.example.com/" + strings.Repeat("x", 43)); err == nil || !strings.Contains(err.Error(), "isn't this server's") {
		t.Fatalf("wrong secret: %v", err)
	}
	steps = nil
	if err := h.MoveFrom("nookpair_admin.example.com/" + secret); err != nil {
		t.Fatal(err)
	}
	if strings.Join(steps, ",") != "hello,stop" || restored.From != "old-1" || restored.NewID {
		t.Fatalf("steps %v, restore %+v", steps, restored)
	}
	env, _ := os.ReadFile(backupEnv)
	if !strings.Contains(string(env), "RESTIC_PASSWORD=pw") || !strings.Contains(string(env), "BACKUP_REPO=s3:https://r2.example/b/nook") {
		t.Fatalf("backup.env: %s", env)
	}
	listApps = func() []string { return []string{"blog"} }
	if err := h.MoveFrom("nookpair_admin.example.com/" + secret); err == nil {
		t.Fatal("moved onto a server that has apps")
	}
}

// oldServer answers a move's steps, and moveRestore asks to start as the real one does.
func oldServer(t *testing.T, answer func(step string, w http.ResponseWriter)) (steps *[]string, code string) {
	t.Helper()
	fakeRestic(t)
	steps = &[]string{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := strings.TrimPrefix(r.URL.Path, "/api/v1/pair/")
		*steps = append(*steps, step)
		answer(step, w)
	}))
	oldClient, oldBase, oldApps, oldRestore := pairClient, pairBase, listApps, moveRestore
	pairClient = srv.Client()
	pairBase = func(string) string { return srv.URL }
	listApps = func() []string { return nil }
	moveRestore = func(h *Host, r ServerRestore) error { return r.BeforeStart() }
	t.Cleanup(func() {
		srv.Close()
		pairClient, pairBase, listApps, moveRestore = oldClient, oldBase, oldApps, oldRestore
	})
	return steps, "nookpair_admin.example.com/" + strings.Repeat("s", 43)
}

func sayHello(w http.ResponseWriter, asksFirst bool) {
	json.NewEncoder(w).Encode(PairHello{ServerID: "old-1", Repo: "s3:https://r2.example/b/nook", KeyID: "K", Secret: "S", Password: "pw", AsksFirst: asksFirst})
}

func TestNewServerAsksBeforeItStarts(t *testing.T) {
	mayStart := true
	steps, code := oldServer(t, func(step string, w http.ResponseWriter) {
		switch {
		case step == "hello":
			sayHello(w, true)
		case step == "start" && !mayStart:
			w.WriteHeader(http.StatusForbidden)
			json.NewEncoder(w).Encode(map[string]string{"error": errCalledOff.Error()})
		default:
			json.NewEncoder(w).Encode(PairAnswer{ServerID: "old-1"})
		}
	})
	h := New(&strings.Builder{})
	if err := h.MoveFrom(code); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*steps, ","); got != "hello,prepare,start" {
		t.Errorf("steps: %s", got)
	}
	mayStart = false
	if err := h.MoveFrom(code); err == nil || !strings.Contains(err.Error(), "called off") || !strings.Contains(err.Error(), "Nothing has started here") {
		t.Errorf("started without a yes: %v", err)
	}
}

// G8: the answer to a long last backup got lost, and the message didn't say how to get the apps back.
func TestConnectionBreaksDuringTheLastBackup(t *testing.T) {
	_, code := oldServer(t, func(step string, w http.ResponseWriter) {
		if step == "hello" {
			sayHello(w, false)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "EOF"})
	})
	moveRestore = func(*Host, ServerRestore) error { t.Error("restored without an answer"); return nil }
	err := New(&strings.Builder{}).MoveFrom(code)
	if err == nil {
		t.Fatal("went on without an answer")
	}
	for _, want := range []string{"nook-admin move resume there", "same nook-admin move from command", "Nothing has started here"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("doesn't say %q: %v", want, err)
		}
	}
}

func TestMoveOntoAServerThatMovedAway(t *testing.T) {
	steps, code := oldServer(t, func(_ string, w http.ResponseWriter) { sayHello(w, true) })
	if err := saveMoveState(moveMoved); err != nil {
		t.Fatal(err)
	}
	if err := New(&strings.Builder{}).MoveFrom(code); err == nil || len(*steps) > 0 {
		t.Errorf("asked the other server before refusing: %v %v", err, *steps)
	}
}
