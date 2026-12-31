package publishing

import (
	"path/filepath"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/inotify"
)

// Await follows what's in the site's folder until nook is done with it, for at most limit: after that the caller
// gets "waiting", and the site still goes live by itself. It wakes when the record changes, not on a timer.
func Await(app, folder string, limit time.Duration) Status {
	site := filepath.Base(folder)
	changes, watchErr := inotify.Open()
	if watchErr == nil {
		defer changes.Close()
		changes.SetDeadline(time.Now().Add(limit))
		_, watchErr = changes.AddFolder(config.PublishDir, syscall.IN_MOVED_TO)
	}
	for {
		// read each time: a later deploy of the same site replaces this one, and its outcome is the one that counts
		version, err := FolderVersion(CurrentFolder, folder)
		record, _ := Read(app)
		status := record.Of(site, version)
		if err == nil && status.State.Answer() != AnswerWaiting {
			return status
		}
		if watchErr == nil {
			watchErr = nextRecord(changes, app)
		}
		if watchErr != nil {
			if err != nil {
				return Status{State: Failed, Why: "the site was removed before nook could publish it. Deploy it again if you still want it"}
			}
			return status
		}
	}
}

func nextRecord(changes *inotify.Watcher, app string) error {
	for {
		event, err := changes.Next()
		if err != nil || event.Name == app+recordExtension || event.Mask&syscall.IN_Q_OVERFLOW != 0 {
			return err
		}
	}
}
