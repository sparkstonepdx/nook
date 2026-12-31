package core

// G3: an install or update that's only waiting its turn is kept, and one that went wrong isn't tried every night.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/publishing"
	"github.com/sparkstonepdx/nook/internal/update"
)

const programBody = "#!/bin/sh\n"

// offer puts one app in the official catalog's copy on this server.
func (s *testServer) offer(version string) {
	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(programBody)) }))
	s.t.Cleanup(files.Close)
	s.write(config.UpdateEnv, "UPDATE_API="+files.URL+"\n")
	sum := sha256.Sum256([]byte(programBody))
	catalog, _ := json.Marshal(Catalog{FetchedAt: time.Now().Format(time.RFC3339), ReadBy: update.Version, Apps: []CatalogApp{{
		ID: "kettle", Name: "Kettle", Version: version, Kind: "cron", Binary: "kettle", Schedule: "0 3 * * *",
		Files:     map[string]string{"run": programBody},
		Artifacts: map[string]Artifact{runtime.GOARCH: {URL: files.URL + "/kettle", SHA256: hex.EncodeToString(sum[:]), Format: "raw"}},
	}}})
	s.write(filepath.Join(catalogCacheDir(), OfficialCatalog+".json"), string(catalog))
}

// deploysAnswer makes `nook site deploy` exit with each code in turn, then keep to the last one.
func (s *testServer) deploysAnswer(codes ...int) {
	var list []string
	for _, code := range codes {
		list = append(list, strconv.Itoa(code))
	}
	s.set("answers", strings.Join(list, "\n")+"\n")
	s.write(config.AppBin, `#!/bin/sh
[ "$1 $2" = "site deploy" ] || exit 0
answer=$(head -n 1 `+s.dir+`/answers)
[ "$(wc -l < `+s.dir+`/answers)" -gt 1 ] && sed -i 1d `+s.dir+`/answers
echo "deployed kettle (static)"
exit "$answer"
`)
	os.Chmod(config.AppBin, 0o755)
}

func (s *testServer) installed(version string) {
	s.app("kettle")
	s.deploy("kettle", "kettle", "run", programBody)
	writeInstalled(map[string]Installed{"kettle": {App: "kettle", Catalog: OfficialCatalog, ID: "kettle", Version: version, Site: "kettle", Policy: "all"}})
	s.write(filepath.Join(storeDir("kettle"), version+".tgz"), "the package before")
}

func TestStoreKeepsAnInstallThatWaits(t *testing.T) {
	server := newTestServer(t)
	server.offer("1.0.0")
	server.script("useradd", `for last; do :; done; mkdir -p `+config.AppsDir+`/kettle/sites/kettle`)
	server.deploysAnswer(publishing.AnswerWaiting.ExitCode())
	var out strings.Builder
	if err := New(&out).StoreInstall(InstallOpts{ID: "kettle"}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if _, err := LookupApp("kettle"); err != nil || readInstalled()["kettle"].Version != "1.0.0" {
		t.Fatalf("the app went away: %v %+v", err, readInstalled())
	}
	if !strings.Contains(out.String(), uncheckedWhileWaiting) || strings.Contains(out.String(), "is up") {
		t.Fatalf("it isn't up yet, and nobody checked:\n%s", out.String())
	}
}

func TestStoreKeepsAnUpdateThatWaits(t *testing.T) {
	server := newTestServer(t)
	server.offer("2.0.0")
	server.installed("1.0.0")
	server.deploysAnswer(publishing.AnswerWaiting.ExitCode(), publishing.AnswerLive.ExitCode())
	var out strings.Builder
	if err := New(&out).StoreUpdate("kettle", false); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if rec := readInstalled()["kettle"]; rec.Version != "2.0.0" || rec.Failed != "" {
		t.Fatalf("%+v", rec)
	}
}

func TestStoreNotesEveryFailedUpdate(t *testing.T) {
	live, waiting, refused, failed := publishing.AnswerLive.ExitCode(), publishing.AnswerWaiting.ExitCode(), publishing.AnswerRefused.ExitCode(), publishing.AnswerFailed.ExitCode()
	for name, answers := range map[string][]int{
		"rolled back":               {failed, live},
		"refused, then rolled back": {refused, live},
		"rollback waits":            {failed, waiting},
		"rollback fails too":        {failed, failed},
	} {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t)
			server.offer("2.0.0")
			server.installed("1.0.0")
			server.deploysAnswer(answers...)
			var out strings.Builder
			if err := New(&out).StoreUpdate("kettle", false); err == nil {
				t.Fatalf("said it worked:\n%s", out.String())
			}
			rec := readInstalled()["kettle"]
			if rec.Version != "1.0.0" || rec.Failed != "2.0.0" || rec.LastError == "" {
				t.Fatalf("the nightly check would try it again: %+v", rec)
			}
		})
	}
}
