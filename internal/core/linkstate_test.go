package core

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/ws"
)

const linkTestWait = 5 * time.Second

func TestLinkStates(t *testing.T) {
	linked := Link{ID: "beta", Name: "beta.example", URL: "https://beta.example", Pub: "key", Kind: LinkManager, Role: RoleOperator, Since: 100, Seen: 1000, Told: "a.example"}
	with := func(change func(*Link)) Link { l := linked; change(&l); return l }
	admin := with(func(l *Link) { l.Role = RoleAdmin })
	newKey := with(func(l *Link) { l.Pub = "other key" })
	remade := with(func(l *Link) { l.Since = 200 })
	moved := with(func(l *Link) { l.Name, l.URL = "b.example", "https://b.example" })
	for _, row := range []struct {
		name   string
		before *Link
		event  linkEvent
		after  *Link
		err    error
	}{
		{"made", nil, linkEvent{name: linkMade, link: linked}, &linked, nil},
		{"made again", &admin, linkEvent{name: linkMade, link: linked}, &linked, nil},
		{"heard from, not linked", nil, linkEvent{name: linkHeardFrom, link: linked, at: 2000}, nil, errNotLinked},
		{"moved, not linked", nil, linkEvent{name: linkMoved, link: moved}, nil, errNotLinked},
		{"told, not linked", nil, linkEvent{name: linkTold, link: linked, told: "b.example"}, nil, errNotLinked},
		{"removed, not linked", nil, linkEvent{name: linkRemoved}, nil, errNotLinked},
		{"heard from", &linked, linkEvent{name: linkHeardFrom, link: linked, at: 2000}, ptr(with(func(l *Link) { l.Seen = 2000 })), nil},
		{"heard from just now", &linked, linkEvent{name: linkHeardFrom, link: linked, at: 1001}, &linked, nil},
		{"moved", &linked, linkEvent{name: linkMoved, link: moved}, &moved, nil},
		{"told", &linked, linkEvent{name: linkTold, link: linked, told: "b.example"}, ptr(with(func(l *Link) { l.Told = "b.example" })), nil},
		{"removed", &linked, linkEvent{name: linkRemoved}, nil, nil},
		// checked under an agreement that has been replaced since
		{"heard from, another role", &linked, linkEvent{name: linkHeardFrom, link: admin, at: 2000}, &linked, errNotLinked},
		{"heard from, another key", &linked, linkEvent{name: linkHeardFrom, link: newKey, at: 2000}, &linked, errNotLinked},
		{"moved, made again since", &remade, linkEvent{name: linkMoved, link: moved}, &remade, errNotLinked},
	} {
		after, err := row.before.next(row.event)
		if !reflect.DeepEqual(after, row.after) || !errors.Is(err, row.err) {
			t.Errorf("%s: %+v %v, want %+v %v", row.name, after, err, row.after, row.err)
		}
	}
}

func ptr(l Link) *Link { return &l }

// signedByItself is a request this server signed, for a link with itself.
func signedByItself(me LinkSelf, path string, body []byte, nonce string) LinkSigned {
	key, _ := linkKey()
	at := strconv.FormatInt(time.Now().Unix(), 10)
	signature := ed25519.Sign(key, linkMessage(me.ID, me.ID, "POST", path, at, body, nonce))
	return LinkSigned{From: me.ID, Time: at, Signature: base64.StdEncoding.EncodeToString(signature), Method: "POST", Path: path, Nonce: nonce, Body: body}
}

// A request or a new address that lands while the link is being removed doesn't bring it back.
func TestUnlinkingIsNotUndone(t *testing.T) {
	const tries = 300
	me := linkTest(t)
	address, _ := json.Marshal(LinkSelf{ID: me.ID, Name: "moved.example", URL: "https://moved.example", Pub: me.Pub})
	for name, request := range map[string]func(nonce string){
		"request":     func(nonce string) { LinkCheck(signedByItself(me, "/api/v1/link/rpc", nil, nonce)) },
		"new address": func(nonce string) { LinkUpdate(signedByItself(me, "/api/v1/link/update", address, nonce)) },
	} {
		cameBack := 0
		for i := range tries {
			saveLink(Link{ID: me.ID, Name: me.Name, URL: me.URL, Pub: me.Pub, Kind: LinkSame})
			var both sync.WaitGroup
			both.Add(2)
			go func() { defer both.Done(); request(name + strconv.Itoa(i)) }()
			go func() { defer both.Done(); New(io.Discard).LinkRemove(me.ID, false) }()
			both.Wait()
			if _, linked := FindLink(me.ID); linked {
				cameBack++
			}
		}
		if cameBack > 0 {
			t.Errorf("%s: the link came back in %d of %d tries", name, cameBack, tries)
		}
	}
}

// The link is gone before the other server hears of it, so one that's slow or hangs can't put it off.
func TestUnlinkingDoesNotWaitForTheOtherServer(t *testing.T) {
	me := linkTest(t)
	saveLink(Link{ID: "beta", Name: "beta.example", Pub: me.Pub, Kind: LinkSame})
	told, stillLinked := false, false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, linked := FindLink("beta")
		told, stillLinked = true, stillLinked || linked
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	linkBase, linkClient = func(string) string { return srv.URL }, srv.Client()
	if err := New(io.Discard).LinkRemove("beta", true); err != nil {
		t.Fatal(err)
	}
	if !told || stillLinked {
		t.Errorf("told %v, still linked while the other server was being told: %v", told, stillLinked)
	}
}

func TestUnlinkingEndsWhatIsOpen(t *testing.T) {
	for name, end := range map[string]func(){
		"here":            func() { New(io.Discard).LinkRemove("beta", false) },
		"with nook-admin": func() { writeLinks(nil); noticeLinks() }, // another process wrote it, then asked the helper to look
		"linked again with less access": func() {
			saveLink(Link{ID: "beta", Pub: "key", Kind: LinkManager, Role: RoleOperator})
		},
	} {
		linkTest(t)
		saveLink(Link{ID: "beta", Name: "beta.example", Pub: "key", Kind: LinkManager, Role: RoleAdmin})
		held, over := make(chan bool, 1), make(chan error, 1)
		go func() {
			over <- HoldLink("beta", func(line any) error {
				if first, ok := line.(LinkHeld); ok {
					held <- first.Held
				}
				return nil
			})
		}()
		<-held
		end()
		select {
		case err := <-over:
			if !errors.Is(err, errNotLinked) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(linkTestWait):
			t.Errorf("%s: what beta had open here is still open", name)
		}
	}
	linkTest(t)
	if err := HoldLink("beta", func(any) error { return nil }); !errors.Is(err, errNotLinked) {
		t.Errorf("held a link there isn't: %v", err)
	}
}

// What this server reads live from the other one ends too.
func TestUnlinkingEndsWhatIsReadThere(t *testing.T) {
	me := linkTest(t)
	saveLink(Link{ID: "beta", Name: "beta.example", Pub: me.Pub, Kind: LinkSame})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := ws.Accept(w, r)
		if err != nil {
			return
		}
		c.WriteText([]byte(`{"t":"data"}`))
		c.ReadText()
		c.ReadText() // until it's closed
	}))
	defer srv.Close()
	linkBase = func(string) string { return srv.URL }
	got, over := make(chan bool, 1), make(chan error, 1)
	go func() { over <- LinkLive("beta", []byte("{}"), func(any) error { got <- true; return nil }) }()
	<-got
	New(io.Discard).LinkRemove("beta", false)
	select {
	case err := <-over:
		if err == nil || !strings.Contains(err.Error(), "isn't linked") {
			t.Error(err)
		}
	case <-time.After(linkTestWait):
		t.Error("still reading from a server that isn't linked any more")
	}
}

func TestDamagedLinksAreNeverWrittenOver(t *testing.T) {
	linkTest(t)
	const damaged = `[{"id":"be`
	os.WriteFile(linksFile, []byte(damaged), 0o600)
	if err := saveLink(Link{ID: "gamma"}); err == nil {
		t.Error("a link was saved over links that couldn't be read")
	}
	if content, _ := os.ReadFile(linksFile); string(content) != damaged {
		t.Errorf("written over: %s", content)
	}
}

// ---- telling linked servers the address ----

// movingServer is this server with two links, at an address the test changes.
type movingServer struct {
	address string
	ready   bool // the address answers with its certificate
	mu      sync.Mutex
	heard   map[string][]string // by each linked server's address: the addresses it was told
	answers map[string]int      // and what it answers with (200 when it isn't here)
}

func newMovingServer(t *testing.T) *movingServer {
	me := linkTest(t)
	server := &movingServer{address: me.Name, heard: map[string][]string{}, answers: map[string]int{}}
	selfAt, ready := linkSelf, linkReady
	linkSelf = func() (LinkSelf, error) {
		self, err := selfAt()
		self.Name, self.URL = server.address, "https://"+server.address
		return self, err
	}
	linkReady = func(string) error {
		if !server.ready {
			return errors.New("no certificate yet")
		}
		return nil
	}
	t.Cleanup(func() { linkReady = ready })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var other LinkSelf
		json.NewDecoder(r.Body).Decode(&other)
		to := strings.Split(r.URL.Path, "/")[1]
		server.mu.Lock()
		defer server.mu.Unlock()
		if status := server.answers[to]; status != 0 {
			w.WriteHeader(status)
			return
		}
		server.heard[to] = append(server.heard[to], other.Name)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	linkBase = func(name string) string { return srv.URL + "/" + name }
	linkClient = srv.Client()
	for _, id := range []string{"beta", "gamma"} {
		saveLink(Link{ID: id, Name: id + ".example", Pub: me.Pub, Kind: LinkSame, Told: me.Name})
	}
	return server
}

func (server *movingServer) told(name string) string {
	server.mu.Lock()
	defer server.mu.Unlock()
	return strings.Join(server.heard[name+".example"], ",")
}

func TestNewAddressIsToldUntilItIsTaken(t *testing.T) {
	server := newMovingServer(t)
	expect := func(when string, want announceState, beta, gamma string) {
		t.Helper()
		if state := announceAddress(); state != want || server.told("beta") != beta || server.told("gamma") != gamma {
			t.Errorf("%s: %s, beta heard %q, gamma heard %q", when, state, server.told("beta"), server.told("gamma"))
		}
	}
	expect("nothing changed", everyoneTold, "", "")
	server.address = "one.example"
	expect("no certificate yet", stillToTell, "", "")
	server.ready, server.answers["gamma.example"] = true, http.StatusBadGateway
	expect("gamma is down", stillToTell, "one.example", "")
	server.answers["gamma.example"] = 0
	expect("gamma is back", everyoneTold, "one.example", "one.example")
	expect("told once", everyoneTold, "one.example", "one.example")
	server.address, server.answers["gamma.example"] = "two.example", http.StatusNotFound
	expect("gamma's nook is too old to take it", refusedIt, "one.example,two.example", "one.example")
}

// The address changes again before the first one has its certificate: nobody is told the first one after the second.
func TestTheOlderAddressIsNeverToldLast(t *testing.T) {
	server := newMovingServer(t)
	server.address = "one.example"
	announceAddress()
	server.address = "two.example"
	server.ready = true
	announceAddress()
	announceAddress()
	if server.told("beta") != "two.example" || server.told("gamma") != "two.example" {
		t.Errorf("beta heard %q, gamma heard %q", server.told("beta"), server.told("gamma"))
	}
}

// Links from a nook that didn't keep what each server was told are told once.
func TestLinksFromAnOlderNookAreTold(t *testing.T) {
	server := newMovingServer(t)
	server.ready = true
	os.WriteFile(linksFile, []byte(`[{"id":"beta","name":"beta.example","url":"https://beta.example","pub":"k","kind":"same","since":1}]`), 0o600)
	if announceAddress(); server.told("beta") != server.address {
		t.Errorf("beta heard %q", server.told("beta"))
	}
	if announceAddress(); server.told("beta") != server.address {
		t.Errorf("told again: %q", server.told("beta"))
	}
}
