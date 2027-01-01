package publishing

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/sparkstonepdx/nook/internal/config"
)

const recordExtension = ".json"

// Record is one app's sites, and what the web server has loaded for it.
type Record struct {
	Sites   map[string]Status `json:"sites"`
	Loaded  string            `json:"loaded,omitempty"`  // digest of the app's config the web server has
	Serving []string          `json:"serving,omitempty"` // the addresses in that config

	// Unfinished is there from when a sync begins until it's done, with what systemd still has to do for each unit.
	Unfinished map[string]UnitWork `json:"unfinished,omitzero"`
}

type UnitWork string

const (
	Restart UnitWork = "restart" // and start it with the server
	Run     UnitWork = "run"     // a cron job, once, now
	Removed UnitWork = "removed" // it's stopped and its file goes, which systemd has to notice
)

// Begin says that a sync is on its way.
func (r *Record) Begin() {
	if r.Unfinished == nil {
		r.Unfinished = map[string]UnitWork{}
	}
}

// End says that the sync is done, unless something is left for the next one.
func (r *Record) End() {
	if len(r.Unfinished) == 0 {
		r.Unfinished = nil
	}
}

// Need adds work for units, and says whether that was news.
func (r *Record) Need(work UnitWork, units ...string) bool {
	r.Begin()
	news := false
	for _, unit := range units {
		news = news || r.Unfinished[unit] != work
		r.Unfinished[unit] = work
	}
	return news
}

func recordPath(app string) string { return filepath.Join(config.PublishDir, app+recordExtension) }

// Read is app's record; false when nook hasn't published it since records began.
func Read(app string) (Record, bool) {
	record := Record{Sites: map[string]Status{}}
	content, err := os.ReadFile(recordPath(app))
	if err != nil || json.Unmarshal(content, &record) != nil {
		return Record{Sites: map[string]Status{}}, false
	}
	if record.Sites == nil {
		record.Sites = map[string]Status{}
	}
	return record, true
}

// Of is where version of a site is: Waiting until a sync has started on it.
func (r Record) Of(site, version string) Status {
	if status := r.Sites[site]; status.Version == version && status.State != "" {
		return status
	}
	return Status{State: Waiting, Version: version}
}

// Move sends one site an event.
func (r Record) Move(site string, event Event) { r.Sites[site] = r.Sites[site].Next(event) }

// MoveAll sends every site an event.
func (r Record) MoveAll(event Event) {
	for site := range r.Sites {
		r.Move(site, event)
	}
}

// Write saves app's record when it changed. Its reasons can quote the app's own files, so only root and the app's
// group can read it.
func Write(app string, gid int, record Record) error {
	content, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(recordPath(app)); err == nil && bytes.Equal(old, content) {
		return nil
	}
	if err := os.MkdirAll(config.PublishDir, 0o755); err != nil {
		return err
	}
	staged, err := os.CreateTemp(config.PublishDir, "."+app+"-")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	_, err = staged.Write(content)
	for _, step := range []func() error{
		func() error { return staged.Chown(-1, gid) },
		func() error { return staged.Chmod(0o640) },
		staged.Close,
	} {
		if err == nil {
			err = step()
		}
	}
	if err != nil {
		staged.Close()
		return err
	}
	return os.Rename(staged.Name(), recordPath(app))
}

// Forget drops a deleted app's record.
func Forget(app string) { os.Remove(recordPath(app)) }

// Apps are the apps with a record.
func Apps() []string {
	entries, _ := os.ReadDir(config.PublishDir)
	var apps []string
	for _, entry := range entries {
		if app, ok := strings.CutSuffix(entry.Name(), recordExtension); ok && !strings.HasPrefix(app, ".") {
			apps = append(apps, app)
		}
	}
	return apps
}
