package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDocs(t *testing.T) {
	s := &Server{}
	get := func(path string) (int, string, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "https://admin.example.com"+path, nil)
		if !s.serveDocs(w, r) {
			return 0, "", ""
		}
		return w.Code, w.Header().Get("Content-Type"), w.Body.String()
	}
	code, ct, idx := get("/llms.txt")
	if code != 200 || !strings.HasPrefix(ct, "text/plain") || !strings.Contains(idx, "](https://admin.example.com/docs/deploying.md): Any CI deploys") {
		t.Fatalf("index: %d %s\n%s", code, ct, idx)
	}
	for _, want := range []string{"sites-and-apps", "runtime-environment", "services", "security-model"} {
		if !strings.Contains(idx, "/docs/"+want+".md") {
			t.Errorf("index lacks %s", want)
		}
	}
	code, ct, sec := get("/docs/services.md")
	if code != 200 || !strings.HasPrefix(ct, "text/markdown") || !strings.HasPrefix(sec, "# Services\n") || strings.Contains(sec, "\n## System updates") {
		t.Fatalf("section: %d %s\n%s", code, ct, sec)
	}
	if code, _, _ := get("/docs/nope.md"); code != 404 {
		t.Errorf("unknown section: %d", code)
	}
	_, _, full := get("/llms-full.txt")
	if strings.Contains(full, "![") || strings.Contains(full, "<img") || !strings.Contains(full, "## Security model") {
		t.Errorf("full docs: images left in or sections missing")
	}
	if code, _, _ := get("/docs/"); code != 0 {
		t.Errorf("/docs/ without .md should fall through to the UI")
	}
}
