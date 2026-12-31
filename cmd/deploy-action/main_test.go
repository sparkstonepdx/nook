package main

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sparkstonepdx/nook/internal/token"
)

const (
	runAsAction = "RUN_AS_DEPLOY_ACTION"
	tokenLength = 43
)

// The action ends its process when a deploy fails, so each test runs it as one.
func TestMain(m *testing.M) {
	if os.Getenv(runAsAction) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runAction(t *testing.T, env ...string) (said, outputs string, worked bool) {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("hi"), 0o644)
	output := filepath.Join(t.TempDir(), "output")
	command := exec.Command(os.Args[0])
	command.Env = append(os.Environ(), append([]string{runAsAction + "=1", "INPUT_SITE=blog", "INPUT_DIR=" + dir,
		"GITHUB_OUTPUT=" + output, "GITHUB_EVENT_NAME=push", "GITHUB_EVENT_PATH=", "GITHUB_STEP_SUMMARY=", "NO_PROXY=127.0.0.1"}, env...)...)
	out, err := command.CombinedOutput()
	written, _ := os.ReadFile(output)
	return string(out), string(written), err == nil
}

func TestAnswersOverTheAPI(t *testing.T) {
	for name, row := range map[string]struct {
		answer map[string]any
		works  bool
		says   string
	}{
		"waiting":                    {map[string]any{"state": "waiting", "problem": "your files go live later"}, true, "::warning::blog.example.com isn't live yet: your files go live later"},
		"refused":                    {map[string]any{"state": "refused", "problem": "another app has it"}, false, "didn't go live: another app has it"},
		"failed":                     {map[string]any{"state": "failed", "problem": "no room"}, false, "didn't go live: no room"},
		"a nook without states":      {map[string]any{"problem": "still working on earlier changes"}, false, "didn't go live: still working"},
		"a nook that said even less": {map[string]any{}, false, "deploy history"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/whoami" {
					json.NewEncoder(w).Encode(map[string]string{"app": "wren", "domain": "example.com"})
					return
				}
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(row.answer)
			}))
			defer server.Close()
			authority := filepath.Join(t.TempDir(), "ca.pem")
			os.WriteFile(authority, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600)
			said, outputs, worked := runAction(t, "INPUT_TOKEN=nook_"+strings.Repeat("a", tokenLength), "INPUT_URL="+server.URL, "SSL_CERT_FILE="+authority)
			if worked != row.works || !strings.Contains(said, row.says) {
				t.Fatalf("worked: %v\n%s", worked, said)
			}
			if strings.Contains(said, "Live at") {
				t.Errorf("said it's live:\n%s", said)
			}
			if row.works != strings.Contains(outputs, "url=https://blog.example.com") {
				t.Errorf("outputs: %q", outputs)
			}
		})
	}
}

func TestAnswersOverSSH(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "rsync"), []byte("#!/bin/sh\n"), 0o755)
	secret := token.Token{Host: "192.0.2.1", Port: 22, User: "nook-wren", Domain: "example.com", KnownHosts: "192.0.2.1 ssh-ed25519 AAAA", Key: "key"}.Encode()
	for code, row := range map[string]struct {
		works bool
		says  string
	}{
		"2": {false, "didn't go live"}, // refused, or from an older nook, not live for any reason
		"3": {true, "::warning::blog.example.com isn't live yet"},
		"4": {false, "didn't go live"},
		"1": {false, "deploy failed (exit 1)"},
	} {
		os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nexit "+code+"\n"), 0o755)
		said, _, worked := runAction(t, "INPUT_TOKEN="+secret, "PATH="+bin+":"+os.Getenv("PATH"))
		if worked != row.works || !strings.Contains(said, row.says) {
			t.Errorf("exit %s, worked: %v\n%s", code, worked, said)
		}
	}
}
