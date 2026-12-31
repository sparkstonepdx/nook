package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
)

// G8: the page server ended every answer after its write limit, so a longer last backup never got its answer through.
func TestMoveStepOutlastsTheWriteLimit(t *testing.T) {
	const writeLimit = 100 * time.Millisecond
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: store}
	s.Socket = streamHelper(t, func(*rpc.Request) rpc.Response {
		time.Sleep(3 * writeLimit) // the last backup
		return rpc.Response{OK: true, Data: raw(map[string]string{"serverId": "old-1"})}
	}, nil)
	srv := httptest.NewUnstartedServer(s)
	srv.Config.WriteTimeout = writeLimit
	srv.Start()
	defer srv.Close()
	for _, step := range []string{"prepare", "stop"} {
		req, _ := http.NewRequest("POST", srv.URL+"/api/v1/pair/"+step, nil)
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("s", 43))
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "old-1") {
			t.Errorf("%s: %d %s %v", step, resp.StatusCode, body, err)
		}
	}
}
