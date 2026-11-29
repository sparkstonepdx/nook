package core

// Following a site's log as it's written, for the dashboard's live Logs page: what's appended, a chunk at a
// time, from the end of the file as it is now. A log that's truncated or replaced (rotated) is followed from its
// start again.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/names"
)

// followEvery is how often the file is looked at (a var for tests).
var followEvery = 400 * time.Millisecond

// FollowSiteLog sends {"append": text} as the site's log grows, and {} every 15 seconds so a dashboard that
// went away is noticed. It returns when send fails.
func FollowSiteLog(app, site string, send func(any) error) error {
	if _, err := LookupApp(app); err != nil {
		return err
	}
	if !names.Site(site) {
		return fmt.Errorf("invalid site name")
	}
	return followFile(filepath.Join(config.LogDir, app, site+".log"), send)
}

func followFile(path string, send func(any) error) error {
	var f *os.File
	var ino uint64
	var pos int64
	open := func(fromEnd bool) {
		if f != nil {
			f.Close()
			f = nil
		}
		nf, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return
		}
		st, _ := nf.Stat()
		f, ino, pos = nf, st.Sys().(*syscall.Stat_t).Ino, 0
		if fromEnd {
			pos = st.Size()
		}
	}
	open(true)
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	quiet := time.Now()
	buf := make([]byte, 64<<10)
	for {
		if st, err := os.Lstat(path); err == nil {
			switch {
			case f == nil, st.Sys().(*syscall.Stat_t).Ino != ino:
				open(false) // a new file: all of it is new
			case st.Size() < pos:
				pos = 0 // truncated
			}
		}
		if f != nil {
			for {
				n, err := f.ReadAt(buf, pos)
				if n > 0 {
					pos += int64(n)
					if err := send(map[string]string{"append": string(buf[:n])}); err != nil {
						return nil
					}
					quiet = time.Now()
				}
				if err == io.EOF || n == 0 || err != nil {
					break
				}
			}
		}
		if time.Since(quiet) > 15*time.Second {
			if err := send(struct{}{}); err != nil {
				return nil
			}
			quiet = time.Now()
		}
		time.Sleep(followEvery)
	}
}
