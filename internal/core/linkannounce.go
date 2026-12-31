package core

// Telling linked servers where this one is, after its dashboard's address changes. Each link keeps the address its
// server last took (Told), so who still has to hear is always known, across failures and restarts. One goroutine
// tells them, one address at a time and always the current one, so an older address never lands last.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	announceFirstRetry   = 5 * time.Second
	announceLongestRetry = 30 * time.Minute
	linkNoteTimeout      = time.Minute // a short message to a linked server, so one that hangs doesn't hold up the rest
)

var linkAnnounceKick = make(chan struct{}, 1)

// addressMark names an address a link can have been told: the certificate authority is part of it at an IP.
func addressMark(me LinkSelf) string {
	if me.CA == "" {
		return me.Name
	}
	sum, _ := caSum(me.CA)
	return me.Name + "/" + sum
}

type announceState string

const (
	everyoneTold announceState = "everyone told"
	stillToTell  announceState = "still to tell" // tried again after a while
	refusedIt    announceState = "refused it"    // it answered no: tried again when something changes here
)

// WatchLinkAddress tells linked servers this one's address: when the helper starts, when the address changes
// (linksChanged), and again after a while for as long as one couldn't be reached.
func WatchLinkAddress() {
	wait := announceFirstRetry
	for {
		var retry <-chan time.Time
		if announceAddress() == stillToTell {
			retry = time.After(wait)
			wait = min(wait*2, announceLongestRetry)
		}
		select {
		case <-linkAnnounceKick:
			wait = announceFirstRetry
		case <-retry: // nil, and never ready, when nobody's waiting to hear
		}
	}
}

// announceAddress tells every linked server that hasn't taken this one's current address. A new address is
// announced once it answers with its certificate, so they don't switch to it before it works.
func announceAddress() announceState {
	links := Links()
	if len(links) == 0 {
		return everyoneTold
	}
	me, err := linkSelf()
	if err != nil {
		log.Printf("links: %v", err)
		return stillToTell
	}
	mark, atIP := addressMark(me), strings.Contains(me.Name, ":")
	state := everyoneTold
	ready := atIP
	for _, l := range links {
		if l.Told == mark {
			continue
		}
		if !ready {
			if err := linkReady(me.Name); err != nil {
				log.Printf("links: %s doesn't answer with a certificate yet, so linked servers keep the old address until it does: %v", me.Name, err)
				return stillToTell
			}
			ready = true
		}
		err := tellAddress(l, me, mark)
		if err == nil {
			continue
		}
		log.Printf("links: telling %s this server's address: %v", l.Name, err)
		if !refused(err) {
			state = stillToTell
		} else if state == everyoneTold {
			state = refusedIt
		}
	}
	return state
}

func tellAddress(l Link, me LinkSelf, mark string) error {
	body, _ := json.Marshal(me)
	ctx, cancel := context.WithTimeout(context.Background(), linkNoteTimeout)
	defer cancel()
	if _, err := linkSendTo(ctx, l, "POST", "/api/v1/link/update", body); err != nil {
		return err
	}
	_, _, err := moveLink(l.ID, linkEvent{name: linkTold, link: l, told: mark})
	if errors.Is(err, errNotLinked) { // unlinked while it was being told
		return nil
	}
	return err
}

// refused is an answer that trying again won't change: not one that means "later".
func refused(err error) bool {
	var answer linkError
	return errors.As(err, &answer) && answer.status >= http.StatusBadRequest && answer.status < http.StatusInternalServerError &&
		answer.status != http.StatusTooManyRequests
}
