package web

// Live updates over one websocket per dashboard tab (/api/ws), in place of the tab asking again on a timer.
//
// The tab subscribes to topics: {"t":"sub","id":"1","topic":"overview","server":""}, and gets {"t":"data",...}
// whenever the value changes (and at once, with the last one), until it unsubscribes or goes. Values come from the
// helper: this process reads them on the topic's interval, once for every tab watching (a watcher per topic and
// parameters), and sends only changes. A site's log is followed as it's written ({"t":"append"}), not re-read.
//
// A subscription naming a linked server goes there: this server opens a signed websocket to that server's
// /api/v1/link/ws, which checks the link (and a manager's role, auditing it) before serving it the same way.

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/ws"
)

type topic struct {
	op     string        // the helper op, and what a linked server's role is checked against
	params []string      // which params it takes
	every  time.Duration // how often a watcher reads it
	follow bool          // a site's log: a snapshot, then what's appended
}

var topics = map[string]topic{
	"overview":  {op: "overview", every: 3 * time.Second},
	"headroom":  {op: "headroom", params: []string{"range"}, every: 30 * time.Second},
	"backup":    {op: "backupStatus", every: time.Second},
	"storeJobs": {op: "storeJobs", every: time.Second},
	"setup":     {op: "serverSetupStatus", every: time.Second},
	"syncLog":   {op: "syncLog", params: []string{"app"}, every: 2 * time.Second},
	"siteLogs":  {op: "siteLogs", params: []string{"app", "site"}, follow: true},
}

// liveMsg is every message either way.
type liveMsg struct {
	T      string            `json:"t"` // sub, unsub, poke (read it now); data, append, error
	ID     string            `json:"id,omitempty"`
	Topic  string            `json:"topic,omitempty"`
	Params map[string]string `json:"params,omitempty"`
	Server string            `json:"server,omitempty"`
	By     string            `json:"by,omitempty"` // between servers: who at the other one asked
	Data   json.RawMessage   `json:"data,omitempty"`
	Text   string            `json:"text,omitempty"`
	Error  string            `json:"error,omitempty"`
	Closed bool              `json:"closed,omitempty"` // with an error: the subscription is over (subscribe again)
}

// ---- watchers: one per topic and parameters, shared by every tab ----

type watcher struct {
	key    string
	t      topic
	params map[string]string
	subs   map[*liveSub]bool
	last   *liveMsg
	poke   chan struct{}
	stop   chan struct{}
}

type liveSub struct {
	id   string
	send func(liveMsg)
}

type hub struct {
	mu       sync.Mutex
	watchers map[string]*watcher
}

var hubsMu sync.Mutex

// hub is this server's watchers.
func (s *Server) hub() *hub {
	hubsMu.Lock()
	defer hubsMu.Unlock()
	if s.live == nil {
		s.live = &hub{watchers: map[string]*watcher{}}
	}
	return s.live
}

func watchKey(name string, p map[string]string) string {
	b, _ := json.Marshal(p) // maps marshal with sorted keys
	return name + " " + string(b)
}

// watch adds sub to the topic's watcher, starting it if it's the first; the returned func takes it off again.
func (s *Server) watch(name string, t topic, params map[string]string, sub *liveSub) (unwatch func(), poke func()) {
	key := watchKey(name, params)
	liveHub := s.hub()
	liveHub.mu.Lock()
	w := liveHub.watchers[key]
	if w == nil {
		w = &watcher{key: key, t: t, params: params, subs: map[*liveSub]bool{}, poke: make(chan struct{}, 1), stop: make(chan struct{})}
		liveHub.watchers[key] = w
		go s.runWatcher(w)
	}
	w.subs[sub] = true
	last := w.last
	liveHub.mu.Unlock()
	if last != nil {
		m := *last
		m.ID = sub.id
		sub.send(m)
	}
	return func() {
			liveHub.mu.Lock()
			delete(w.subs, sub)
			if len(w.subs) == 0 && liveHub.watchers[key] == w {
				delete(liveHub.watchers, key)
				close(w.stop)
			}
			liveHub.mu.Unlock()
		}, func() {
			select {
			case w.poke <- struct{}{}:
			default:
			}
		}
}

func (s *Server) runWatcher(w *watcher) {
	liveHub := s.hub()
	tick := time.NewTicker(w.t.every)
	defer tick.Stop()
	for {
		var m liveMsg
		resp, err := rpc.Call(s.Socket, rpc.Request{Op: w.t.op, By: "live", Params: w.params}, time.Minute)
		switch {
		case err != nil:
			m = liveMsg{T: "error", Error: err.Error()}
		case resp.Error != "":
			m = liveMsg{T: "error", Error: resp.Error}
		default:
			m = liveMsg{T: "data", Data: resp.Data}
		}
		liveHub.mu.Lock()
		changed := w.last == nil || w.last.T != m.T || w.last.Error != m.Error || !bytes.Equal(w.last.Data, m.Data)
		var subs []*liveSub
		if changed {
			w.last = &m
			subs = make([]*liveSub, 0, len(w.subs))
			for sub := range w.subs {
				subs = append(subs, sub)
			}
		}
		liveHub.mu.Unlock()
		for _, sub := range subs {
			out := m
			out.ID = sub.id
			sub.send(out)
		}
		select {
		case <-w.stop:
			return
		case <-tick.C:
		case <-w.poke:
		}
	}
}

// follow sends a site's log: a snapshot, then what's appended, until stop closes.
func (s *Server) follow(params map[string]string, sub *liveSub, stop chan struct{}) {
	resp, err := rpc.Call(s.Socket, rpc.Request{Op: "siteLogs", By: "live", Params: params}, time.Minute)
	if err != nil || resp.Error != "" {
		sub.send(liveMsg{T: "error", ID: sub.id, Error: cmpErr(err, resp), Closed: true})
		return
	}
	sub.send(liveMsg{T: "data", ID: sub.id, Data: resp.Data})
	r, err := rpc.Stream(s.Socket, rpc.Request{Op: "siteLogsFollow", By: "live", Params: params})
	if err != nil {
		sub.send(liveMsg{T: "error", ID: sub.id, Error: err.Error(), Closed: true})
		return
	}
	go func() { <-stop; r.Close() }()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 128<<10), 1<<20)
	for sc.Scan() {
		var ev struct {
			Append string `json:"append"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			sub.send(liveMsg{T: "error", ID: sub.id, Error: ev.Error, Closed: true})
			return
		}
		if ev.Append != "" {
			sub.send(liveMsg{T: "append", ID: sub.id, Text: ev.Append})
		}
	}
	select {
	case <-stop:
	default:
		sub.send(liveMsg{T: "error", ID: sub.id, Error: "the log stopped", Closed: true})
	}
}

func cmpErr(err error, resp *rpc.Response) string {
	if err != nil {
		return err.Error()
	}
	return resp.Error
}

// ---- a connection: a tab's, or a linked server's ----

type liveConn struct {
	s     *Server
	c     *ws.Conn
	me    string            // who's asking: a dashboard user, or user@server from a linked one
	link  string            // the linked server's id, when it's one
	subs  map[string]func() // id: stop it
	pokes map[string]func() // id: read it now
	mu    sync.Mutex
}

func (lc *liveConn) send(m liveMsg) {
	b, _ := json.Marshal(m)
	lc.c.WriteText(b)
}

func (lc *liveConn) run() {
	defer lc.c.Close()
	pinger := time.NewTicker(25 * time.Second)
	defer pinger.Stop()
	go func() {
		for range pinger.C {
			if lc.c.Ping() != nil {
				return
			}
		}
	}()
	defer func() {
		lc.mu.Lock()
		for _, stop := range lc.subs {
			stop()
		}
		lc.subs = nil
		lc.mu.Unlock()
	}()
	for {
		b, err := lc.c.ReadText()
		if err != nil {
			return
		}
		var m liveMsg
		if json.Unmarshal(b, &m) != nil || m.ID == "" || len(m.ID) > 64 {
			continue
		}
		switch m.T {
		case "sub":
			lc.subscribe(m)
		case "unsub":
			lc.mu.Lock()
			if stop := lc.subs[m.ID]; stop != nil {
				stop()
				delete(lc.subs, m.ID)
				delete(lc.pokes, m.ID)
			}
			lc.mu.Unlock()
		case "poke":
			lc.mu.Lock()
			poke := lc.pokes[m.ID]
			lc.mu.Unlock()
			if poke != nil {
				poke()
			}
		}
	}
}

func (lc *liveConn) subscribe(m liveMsg) {
	t, ok := topics[m.Topic]
	fail := func(e string) { lc.send(liveMsg{T: "error", ID: m.ID, Error: e, Closed: true}) }
	if !ok {
		fail("no such topic " + m.Topic)
		return
	}
	params := map[string]string{}
	for _, k := range t.params {
		if v := m.Params[k]; v != "" {
			params[k] = v
		}
	}
	lc.mu.Lock()
	if old := lc.subs[m.ID]; old != nil { // the same id again: the new one replaces it
		old()
	}
	lc.mu.Unlock()
	sub := &liveSub{id: m.ID, send: lc.send}

	// another server's
	if m.Server != "" && lc.link == "" {
		if self := lc.s.links().Self; self == nil || m.Server != self.ID {
			stop := make(chan struct{})
			pokes := make(chan struct{}, 1)
			lc.keep(m.ID, func() { close(stop) }, func() {
				select {
				case pokes <- struct{}{}:
				default:
				}
			})
			go lc.s.remote(m, lc.me, sub, stop, pokes)
			return
		}
	}
	// a linked server asking: its role decides, and a manager's asking is audited
	if lc.link != "" {
		detail := ""
		for _, k := range t.params {
			if params[k] != "" {
				detail += k + "=" + params[k] + " "
			}
		}
		resp, err := rpc.Call(lc.s.Socket, rpc.Request{Op: "linkPolicy", By: "link", Params: map[string]string{
			"from": lc.link, "by": m.By, "op": t.op, "detail": "live " + strings.TrimSpace(detail)}}, 30*time.Second)
		if err != nil || resp.Error != "" {
			fail(cmpErr(err, resp))
			return
		}
	}
	if t.follow {
		stop := make(chan struct{})
		lc.keep(m.ID, func() { close(stop) }, nil)
		go lc.s.follow(params, sub, stop)
		return
	}
	unwatch, poke := lc.s.watch(m.Topic, t, params, sub)
	lc.keep(m.ID, unwatch, poke)
}

func (lc *liveConn) keep(id string, stop, poke func()) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.subs == nil { // the connection is gone
		stop()
		return
	}
	lc.subs[id] = sync.OnceFunc(stop)
	if poke != nil {
		lc.pokes[id] = poke
	}
}

// remote serves a subscription from a linked server: a signed websocket of its own there, its messages relayed.
func (s *Server) remote(m liveMsg, me string, sub *liveSub, stop, pokes chan struct{}) {
	resp, err := rpc.Call(s.Socket, rpc.Request{Op: "linkSign", By: me, Params: map[string]string{"server": m.Server, "method": "GET", "path": "/api/v1/link/ws"}}, 30*time.Second)
	if err != nil || resp.Error != "" {
		sub.send(liveMsg{T: "error", ID: sub.id, Error: cmpErr(err, resp), Closed: true})
		return
	}
	var signed struct {
		URL     string            `json:"url"`
		CA      string            `json:"ca"`
		Headers map[string]string `json:"headers"`
	}
	json.Unmarshal(resp.Data, &signed)
	h := http.Header{}
	for k, v := range signed.Headers {
		h.Set(k, v)
	}
	c, err := linkDial(signed.URL, h, signed.CA)
	if err != nil {
		sub.send(liveMsg{T: "error", ID: sub.id, Error: "couldn't reach " + m.Server + ": " + err.Error(), Closed: true})
		return
	}
	defer c.Close()
	go func() {
		for {
			select {
			case <-stop:
				c.Close()
				return
			case <-pokes:
				b, _ := json.Marshal(liveMsg{T: "poke", ID: "r"})
				c.WriteText(b)
			case <-time.After(25 * time.Second):
				c.Ping()
			}
		}
	}()
	b, _ := json.Marshal(liveMsg{T: "sub", ID: "r", Topic: m.Topic, Params: m.Params, By: me})
	if err := c.WriteText(b); err != nil {
		sub.send(liveMsg{T: "error", ID: sub.id, Error: err.Error(), Closed: true})
		return
	}
	for {
		b, err := c.ReadText()
		if err != nil {
			select {
			case <-stop:
			default:
				sub.send(liveMsg{T: "error", ID: sub.id, Error: "lost the connection to " + m.Server, Closed: true})
			}
			return
		}
		var in liveMsg
		if json.Unmarshal(b, &in) != nil {
			continue
		}
		in.ID = sub.id
		sub.send(in)
		if in.Closed {
			return
		}
	}
}

// linkDial opens a websocket to a linked server, trusting only its certificate authority when it's reached at its
// IP (a var for tests).
var linkDial = func(u string, h http.Header, ca string) (*ws.Conn, error) {
	if ca == "" {
		return ws.Dial(u, h, nil)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(ca)) {
		return nil, errors.New("its certificate authority isn't readable")
	}
	return ws.Dial(u, h, &tls.Config{RootCAs: pool})
}

// liveAPI is a tab's websocket: a logged-in admin's, from this dashboard's own pages.
func (s *Server) liveAPI(w http.ResponseWriter, r *http.Request) {
	me := s.Store.SessionUser(r.Header.Get("Cookie"))
	if me == "" || !s.Store.Users()[me].Admin() {
		http.Error(w, "logged out", 401)
		return
	}
	if o, err := url.Parse(r.Header.Get("Origin")); err != nil || o.Host != r.Host {
		http.Error(w, "bad origin", 403)
		return
	}
	c, err := ws.Accept(w, r)
	if err != nil {
		return
	}
	(&liveConn{s: s, c: c, me: me, subs: map[string]func(){}, pokes: map[string]func(){}}).run()
}

// linkLive is a linked server's websocket: its handshake is signed like any other request to /api/v1/link/.
func (s *Server) linkLive(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if err := s.throttled(ip); err != nil {
		he := err.(httpError)
		apiError(w, he.status, "%s", he.msg)
		return
	}
	resp, err := rpc.Call(s.Socket, rpc.Request{Op: "linkCheck", By: "link", Params: map[string]string{
		"from": r.Header.Get("Nook-Link"), "time": r.Header.Get("Nook-Time"), "signature": r.Header.Get("Nook-Signature"),
		"method": r.Method, "path": r.URL.Path,
	}, Set: map[string]string{"body": ""}}, 30*time.Second)
	if err != nil || resp.Error != "" {
		s.failed(ip)
		apiError(w, 401, "%s", cmpErr(err, resp))
		return
	}
	var l struct {
		ID, Name string
	}
	json.Unmarshal(resp.Data, &l)
	c, err := ws.Accept(w, r)
	if err != nil {
		return
	}
	log.Printf("live: %s connected", l.Name)
	(&liveConn{s: s, c: c, me: "link", link: l.ID, subs: map[string]func(){}, pokes: map[string]func(){}}).run()
}
