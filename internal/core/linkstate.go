package core

// A link is one state per server: not linked, or linked under one agreement (its key, and what each side may do).
// next is the only thing that moves it. A request that was checked just before the link ended can't bring it back,
// and whatever is open over a link (hold) ends with it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/sparkstonepdx/nook/internal/config"
	"github.com/sparkstonepdx/nook/internal/rpc"
)

const (
	linkSeenEvery     = 60 // seconds: "last heard from" isn't written on every request
	linkHoldKeepAlive = 25 * time.Second
	helperKickTimeout = 5 * time.Second
)

type linkEventName string

const (
	linkMade      linkEventName = "made"       // a code was taken, here or there
	linkHeardFrom linkEventName = "heard from" // a request from it checked out
	linkMoved     linkEventName = "moved"      // it said it has a new address
	linkTold      linkEventName = "told"       // it took this server's address
	linkRemoved   linkEventName = "removed"
)

type linkEvent struct {
	name linkEventName
	link Link   // made: the new link. moved: with its new address. heard from, told: the link as it was when asked
	told string // told: the address it took (addressMark)
	at   int64  // heard from: when
}

// sameAgreement is false for a link that was removed and made again since: what was allowed under the old one ends.
func (l Link) sameAgreement(other Link) bool {
	return l.Pub == other.Pub && l.Kind == other.Kind && l.Role == other.Role && l.Since == other.Since
}

// next is the link after event; nil is not linked.
func (l *Link) next(event linkEvent) (*Link, error) {
	if event.name == linkMade {
		return &event.link, nil
	}
	if l == nil {
		return nil, errNotLinked
	}
	if event.name == linkRemoved {
		return nil, nil
	}
	if !l.sameAgreement(event.link) {
		return l, errNotLinked
	}
	after := *l
	switch event.name {
	case linkHeardFrom:
		if event.at-l.Seen > linkSeenEvery {
			after.Seen = event.at
		}
	case linkMoved:
		after.Name, after.URL, after.CA = event.link.Name, event.link.URL, event.link.CA
	case linkTold:
		after.Told = event.told
	}
	return &after, nil
}

// moveLink applies event to the link with id, and returns it before and after.
func moveLink(id string, event linkEvent) (before, after *Link, err error) {
	unlock, err := lockLinks()
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	links, err := readLinksFile()
	if err != nil {
		return nil, nil, err // never written over
	}
	place := slices.IndexFunc(links, func(l Link) bool { return l.ID == id })
	if place >= 0 {
		found := links[place]
		before = &found
	}
	after, err = before.next(event)
	if err != nil || (before != nil && after != nil && *before == *after) {
		return before, after, err
	}
	switch {
	case after == nil:
		links = slices.Delete(links, place, place+1)
	case before == nil:
		links = append(links, *after)
	default:
		links[place] = *after
	}
	if err := writeLinks(links); err != nil {
		if event.name == linkHeardFrom { // only the time is lost
			log.Printf("links: noting that %s was heard from: %v", before.Name, err)
			return before, before, nil
		}
		return before, before, err
	}
	endLostHolds(links)
	return before, after, nil
}

// lockLinks keeps the helper and nook-admin from writing links.json over each other.
func lockLinks() (unlock func(), err error) {
	linkMu.Lock()
	os.MkdirAll(linkDir, 0o700)
	file, err := os.OpenFile(filepath.Join(linkDir, "links.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		linkMu.Unlock()
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		linkMu.Unlock()
		return nil, err
	}
	return func() { file.Close(); linkMu.Unlock() }, nil
}

func readLinksFile() ([]Link, error) {
	content, err := os.ReadFile(linksFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var links []Link
	if err := json.Unmarshal(content, &links); err != nil {
		return nil, fmt.Errorf("%s: %w", linksFile, err)
	}
	return links, nil
}

// ---- what's open over a link ----

// linkHold is a live connection to or from a linked server. ended closes when the link does.
type linkHold struct {
	link  Link
	ended chan struct{}
}

var linkHolds = map[*linkHold]bool{} // under linkMu

// holdLink checks that this server is linked with id, and holds the link, in one step.
func holdLink(id string) (*linkHold, error) {
	unlock, err := lockLinks()
	if err != nil {
		return nil, err
	}
	defer unlock()
	links, err := readLinksFile()
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		if l.ID == id {
			hold := &linkHold{link: l, ended: make(chan struct{})}
			linkHolds[hold] = true
			return hold, nil
		}
	}
	return nil, errNotLinked
}

func (hold *linkHold) release() {
	linkMu.Lock()
	defer linkMu.Unlock()
	delete(linkHolds, hold)
}

// endLostHolds ends what's open over links that aren't in links any more. Call it holding linkMu.
func endLostHolds(links []Link) {
	for hold := range linkHolds {
		if !slices.ContainsFunc(links, func(l Link) bool { return l.ID == hold.link.ID && l.sameAgreement(hold.link) }) {
			delete(linkHolds, hold)
			close(hold.ended)
		}
	}
}

// LinkHeld is the first line of a held link's stream.
type LinkHeld struct {
	Held bool `json:"held"`
}

// HoldLink answers the dashboard's process, which has a connection from server id open, and returns when this
// server is no longer linked with it. An empty line now and then finds out when the dashboard has hung up.
func HoldLink(id string, send func(any) error) error {
	hold, err := holdLink(id)
	if err != nil {
		return err
	}
	defer hold.release()
	if err := send(LinkHeld{Held: true}); err != nil {
		return nil
	}
	for {
		select {
		case <-hold.ended:
			return errNotLinked
		case <-time.After(linkHoldKeepAlive):
			if send(struct{}{}) != nil {
				return nil
			}
		}
	}
}

// linksChanged has the helper act on a change to the links or to this server's address. The helper does it here;
// nook-admin asks the helper, which holds what's open.
func linksChanged() error {
	if !inHelper {
		return helperLinksChanged()
	}
	noticeLinks()
	return nil
}

// noticeLinks is the helper's side of linksChanged.
func noticeLinks() {
	if unlock, err := lockLinks(); err != nil {
		log.Printf("links: %v", err)
	} else {
		if links, err := readLinksFile(); err != nil {
			log.Printf("links: %v", err)
		} else {
			endLostHolds(links)
		}
		unlock()
	}
	select {
	case linkAnnounceKick <- struct{}{}:
	default:
	}
}

// helperLinksChanged asks the helper to look (a var for tests).
var helperLinksChanged = func() error {
	resp, err := rpc.Call(config.HelperSocket, rpc.Request{Op: "linksChanged", By: "nook-admin"}, helperKickTimeout)
	if err == nil && resp.Error != "" {
		err = errors.New(resp.Error)
	}
	return err
}
