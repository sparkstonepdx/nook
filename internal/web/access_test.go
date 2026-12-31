package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sparkstonepdx/nook/internal/rpc"
	"github.com/sparkstonepdx/nook/internal/ws"
)

func addLogin(s *Store, name, password, invitedBy string) (User, error) {
	return s.RedeemInvite(s.MakeInvite(invitedBy), name, password)
}

// changePassword is name changing it from a browser of their own.
func changePassword(s *Store, name, password string) (cookie string, err error) {
	session, _ := s.Session(sessionValue(s, name, s.Users()[name].Gen))
	return s.SetPassword(session, password)
}

func passwordWorks(s *Store, name, password string) bool {
	_, ok := s.CheckPassword(name, password)
	return ok
}

func sessionWorks(s *Store, cookie string) bool {
	session, _ := s.Session(cookie)
	return session.user != ""
}

// holdForever is a helper whose links never end.
func holdForever(req *rpc.Request, send func(any) error) {
	send(map[string]bool{"held": true})
	select {}
}

const (
	early  = "2026-01-01T00:00:00.000000000Z"
	middle = "2026-02-01T00:00:00.000000000Z"
	late   = "2026-03-01T00:00:00.000000000Z"
	future = "2999-01-01T00:00:00.000000000Z"
)

// Every event in every state of a login.
func TestLoginStates(t *testing.T) {
	admin := User{Salt: "00", Hash: "aa", Gen: 7, Created: early, Updated: middle}
	member := User{Salt: "00", Hash: "aa", Gen: 7, Created: early, Updated: middle, Role: Member, Apps: []string{"notes"}}
	states := map[standing]loginRecord{
		noLogin: {}, removedLogin: {removed: middle}, memberLogin: {login: member}, adminLogin: {login: admin},
	}
	newPassword := User{Salt: "11", Hash: "bb"}
	heard := func(role, at string) User { return User{Hash: "cc", Gen: 1, Role: role, Updated: at} }
	for _, row := range []struct {
		event loginEvent
		after map[standing]standing
		fails map[standing]error
	}{
		{loginEvent{name: loginMade, login: User{Hash: "bb", Role: Member}},
			map[standing]standing{noLogin: memberLogin, removedLogin: memberLogin, memberLogin: memberLogin, adminLogin: adminLogin},
			map[standing]error{memberLogin: ErrNameTaken, adminLogin: ErrNameTaken}},
		{loginEvent{name: passwordSet, login: newPassword, by: dashboardSession{generation: 7}, renewed: dashboardSession{generation: 8}},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: adminLogin},
			map[standing]error{noLogin: ErrNoLogin, removedLogin: ErrNoLogin}},
		{loginEvent{name: passwordSet, login: newPassword, by: dashboardSession{generation: 6}, renewed: dashboardSession{generation: 7}},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: adminLogin},
			map[standing]error{noLogin: ErrNoLogin, removedLogin: ErrNoLogin, memberLogin: ErrSessionEnded, adminLogin: ErrSessionEnded}},
		{loginEvent{name: accessSet},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: adminLogin, adminLogin: adminLogin},
			map[standing]error{noLogin: ErrNoLogin, removedLogin: ErrNoLogin}},
		{loginEvent{name: accessSet, login: User{Role: Member}},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: memberLogin},
			map[standing]error{noLogin: ErrNoLogin, removedLogin: ErrNoLogin}},
		{loginEvent{name: loginRemoved},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: removedLogin, adminLogin: removedLogin},
			map[standing]error{noLogin: ErrNoLogin, removedLogin: ErrNoLogin}},
		{loginEvent{name: loginRemovalHeard, at: late},
			map[standing]standing{noLogin: removedLogin, removedLogin: removedLogin, memberLogin: removedLogin, adminLogin: removedLogin}, nil},
		{loginEvent{name: loginRemovalHeard, at: early},
			map[standing]standing{noLogin: removedLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: adminLogin}, nil},
		{loginEvent{name: loginHeard, login: heard("", late)},
			map[standing]standing{noLogin: adminLogin, removedLogin: adminLogin, memberLogin: adminLogin, adminLogin: adminLogin}, nil},
		{loginEvent{name: loginHeard, login: heard("", early)},
			map[standing]standing{noLogin: adminLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: adminLogin}, nil},
		{loginEvent{name: loginHeard, login: heard("", "")},
			map[standing]standing{noLogin: noLogin, removedLogin: removedLogin, memberLogin: memberLogin, adminLogin: adminLogin}, nil},
	} {
		for state, before := range states {
			after, err := before.next(row.event)
			if after.standing() != row.after[state] || !errors.Is(err, row.fails[state]) {
				t.Errorf("%s, %s %+v: %s %v, want %s %v", state, row.event.name, row.event, after.standing(), err, row.after[state], row.fails[state])
			}
		}
	}
}

// A password change that was let in just before the login was removed doesn't make the login again.
func TestPasswordChangeAfterRemoval(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	mo, _ := addLogin(s, "mo", testPassword, "")
	s.SetAccess("mo", Member, []string{"notes"})
	session, _ := s.Session(sessionValue(s, "mo", mo.Gen))
	s.Remove("mo")
	if _, err := s.SetPassword(session, "another long password"); !errors.Is(err, ErrNoLogin) {
		t.Errorf("changing a removed login's password: %v", err)
	}
	if len(s.Users()) != 0 {
		t.Fatalf("the removal was undone: %+v", s.Users())
	}

	// nor does it reach the next person to have the name
	addLogin(s, "mo", testPassword, "")
	if _, err := s.SetPassword(session, "another long password"); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("changing the next login's password: %v", err)
	}
	if !passwordWorks(s, "mo", testPassword) {
		t.Error("someone else's password change was taken")
	}
}

func TestOldSessionsStayDeadWhenANameIsUsedAgain(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	first, _ := addLogin(s, "mo", testPassword, "")
	cookie := sessionValue(s, "mo", first.Gen)
	s.Remove("mo")
	addLogin(s, "mo", "another long password", "")
	if sessionWorks(s, cookie) {
		t.Error("the removed person's session works as the new one's")
	}
}

func TestInvitesEndWithTheirMaker(t *testing.T) {
	for name, lose := range map[string]func(s *Store){
		"removed": func(s *Store) { s.Remove("ada") },
		"demoted": func(s *Store) { s.SetAccess("ada", Member, nil) },
	} {
		s, _ := OpenStore(t.TempDir())
		addLogin(s, "ada", testPassword, "")
		invite := s.MakeInvite("ada")
		if !s.InviteValid(invite) {
			t.Fatal("an admin's invite doesn't work")
		}
		lose(s)
		if _, err := s.RedeemInvite(invite, "ada2", testPassword); !errors.Is(err, ErrInviteSpent) {
			t.Errorf("%s: got back in with an invite made before: %v", name, err)
		}
	}
}

// A linked server whose clock is ahead dates its changes later than now. A removal here still wins over them.
func TestRemovalWinsOverAFastClock(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	ahead := UsersExport{Users: map[string]User{"mo": {Hash: "ee", Gen: 1, Updated: future}}}
	s.Merge(ahead)
	if found, err := s.Remove("mo"); !found || err != nil {
		t.Fatal(found, err)
	}
	s.Merge(ahead)
	if len(s.Users()) != 0 {
		t.Error("the other server's copy undid the removal")
	}
}

func TestUnknownNamesAndRolesAreNeverAdmins(t *testing.T) {
	if (User{}).Admin() || (User{}).CanUse("notes") {
		t.Error("a name nobody has is an admin")
	}
	if u := cleanLogin(User{Hash: "ee", Role: "viewer", Apps: []string{"notes"}}); u.Admin() || !u.CanUse("notes") || u.CanUse("blog") {
		t.Errorf("a role this nook doesn't know: %+v", u)
	}
}

// ---- what's open ----

const liveTick = 5 * time.Millisecond

// liveDashboard is a dashboard whose overview changes with every read, with an admin to remove and one to do it.
func liveDashboard(t *testing.T) (s *Server, web *httptest.Server, reads *atomic.Int32) {
	old := topics["overview"]
	topics["overview"] = topic{op: "overview", every: liveTick}
	t.Cleanup(func() { topics["overview"] = old })
	store, _ := OpenStore(t.TempDir())
	addLogin(store, "ada", testPassword, "")
	addLogin(store, "sam", testPassword, "")
	reads = &atomic.Int32{}
	s = &Server{Store: store}
	s.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		return rpc.Response{OK: true, Data: raw(map[string]any{"read": reads.Add(1)})}
	}, nil)
	web = httptest.NewServer(s)
	t.Cleanup(web.Close)
	return s, web, reads
}

// ends reads until the connection does.
func (tb *tab) ends() bool {
	deadline := time.After(5 * time.Second)
	ended := make(chan bool)
	go func() {
		for {
			if _, err := tb.c.ReadText(); err != nil {
				close(ended)
				return
			}
		}
	}()
	select {
	case <-ended:
		return true
	case <-deadline:
		return false
	}
}

// browserCookie is a session on another browser than any other: nth sets how long it still has.
func browserCookie(s *Server, user string, nth int) string {
	payload := fmt.Sprintf("%s.%d.%d", user, s.Store.Users()[user].Gen, time.Now().Add(time.Duration(nth)*time.Hour).UnixMilli())
	return "sess=" + payload + "." + s.Store.mac(payload)
}

func TestLosingAccessEndsOpenTabs(t *testing.T) {
	post := func(path, body string) func(*Server, string) {
		return func(s *Server, cookie string) {
			if w := postJSON(s, path, body, cookie); w.Code != 200 {
				t.Errorf("%s: %d %s", path, w.Code, w.Body)
			}
		}
	}
	for name, lose := range map[string]func(s *Server, cookie string){
		"removed":                    func(s *Server, _ string) { post("/api/users/sam/remove", `{}`)(s, session(s, "ada")) },
		"one app":                    func(s *Server, _ string) { post("/api/users/sam/access", `{"apps":["notes"]}`)(s, session(s, "ada")) },
		"password changed elsewhere": func(s *Server, _ string) { changePassword(s.Store, "sam", "another long password") },
		"log out":                    post("/api/logout", `{}`),
		"removed on a linked server": func(s *Server, _ string) {
			s.Store.Merge(UsersExport{Removed: map[string]string{"sam": future}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, web, _ := liveDashboard(t)
			ada, cookie := openTab(t, web, s, "ada"), browserCookie(s, "sam", 1)
			sam := openTabWith(t, web, cookie)
			for _, tb := range []*tab{ada, sam} {
				tb.send(liveMsg{T: "sub", ID: "1", Topic: "overview"})
				if m := tb.next(); m.T != "data" {
					t.Fatalf("before: %+v", m)
				}
			}
			lose(s, cookie)
			if !sam.ends() {
				t.Error("their open tab still gets live data")
			}
			if m := ada.next(); m.T != "data" {
				t.Errorf("someone else's tab ended too: %+v", m)
			}
		})
	}
}

func postJSON(s *Server, path, body, cookie string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Origin", "http://"+r.Host)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cookie", cookie)
	return do(s, r)
}

// Changing your password logs you out everywhere else, and only there. Logging out then still ends this browser's tabs.
func TestPasswordChangeKeepsThisBrowser(t *testing.T) {
	s, web, reads := liveDashboard(t)
	here, elsewhere := browserCookie(s, "sam", 1), browserCookie(s, "sam", 2)
	tab, other := openTabWith(t, web, here), openTabWith(t, web, elsewhere)
	tab.send(liveMsg{T: "sub", ID: "1", Topic: "overview"})
	w := postJSON(s, "/api/password", `{"password":"another long password","password2":"another long password"}`, here)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !other.ends() {
		t.Error("a tab on another browser is still open")
	}
	const underWay = 1 // a read that had started before the change
	for after, read := int(reads.Load())+underWay, 0; read <= after; {
		m := tab.next()
		if m.T != "data" {
			t.Fatalf("this browser's own tab: %+v", m)
		}
		var value struct{ Read int }
		json.Unmarshal(m.Data, &value)
		read = value.Read
	}
	if w := postJSON(s, "/api/password", `{"password":"a third long password","password2":"a third long password"}`, elsewhere); w.Code != 401 {
		t.Errorf("the other browser changed the password after: %d", w.Code)
	}
	postJSON(s, "/api/logout", `{}`, strings.SplitN(w.Header().Get("Set-Cookie"), ";", 2)[0])
	if !tab.ends() {
		t.Error("logging out left this browser's tab open")
	}
}

// However a removal and a tab opening fall together, no connection is left open.
func TestTabOpeningDuringRemoval(t *testing.T) {
	const tries = 300
	s, _ := OpenStore(t.TempDir())
	for generation := range tries {
		s.Merge(UsersExport{Users: map[string]User{"mo": {Hash: "ee", Gen: generation, Updated: stamp()}}})
		cookie := sessionValue(s, "mo", generation)
		var ended atomic.Bool
		var both sync.WaitGroup
		both.Add(2)
		held := false
		go func() {
			defer both.Done()
			_, held = s.hold(cookie, User.Admin, func() { ended.Store(true) })
		}()
		go func() { defer both.Done(); s.Remove("mo") }()
		both.Wait()
		if held != ended.Load() {
			t.Fatalf("held %v, ended %v", held, ended.Load())
		}
	}
	if len(s.open) != 0 {
		t.Errorf("%d still held", len(s.open))
	}
}

// A tab that has stopped reading can't hold up the removal that ends it.
func TestRemovalDoesNotWaitForAStuckTab(t *testing.T) {
	s, web, _ := liveDashboard(t)
	big := strings.Repeat("x", 1<<20)
	s.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		return rpc.Response{OK: true, Data: raw(map[string]string{"at": time.Now().String(), "big": big})}
	}, nil)
	sam := openTab(t, web, s, "sam")
	for _, id := range []string{"1", "2", "3", "4"} {
		sam.send(liveMsg{T: "sub", ID: id, Topic: "overview"})
	}
	sam.next()
	time.Sleep(100 * liveTick) // its buffers fill, and a message is stuck half sent
	done := make(chan struct{})
	go func() { s.Store.Remove("sam"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("removing someone waited for their tab")
	}
}

// A linked server's live connection ends when the helper says the link has, and never starts without one.
func TestLinkEndingClosesItsConnection(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	s := &Server{Store: store}
	unlink := make(chan struct{})
	linked := atomic.Bool{}
	linked.Store(true)
	s.Socket = streamHelper(t, func(req *rpc.Request) rpc.Response {
		return rpc.Response{OK: true, Data: raw(map[string]string{"id": "beta", "name": "beta"})}
	}, func(req *rpc.Request, send func(any) error) {
		if req.Op != "linkHold" || req.Params["id"] != "beta" || !linked.Load() {
			send(map[string]string{"error": "not linked"})
			return
		}
		send(map[string]bool{"held": true})
		<-unlink
	})
	web := httptest.NewServer(s)
	defer web.Close()
	open := func() (*ws.Conn, error) {
		return ws.Dial(web.URL+"/api/v1/link/ws", http.Header{"Nook-Link": {"beta"}}, nil)
	}
	c, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	linked.Store(false)
	close(unlink)
	if !(&tab{t, c}).ends() {
		t.Error("a server that isn't linked any more still has its live connection")
	}
	if _, err := open(); err == nil {
		t.Error("a server that isn't linked opened a live connection")
	}
}

// sessionEnding is a cookie for name whose session runs out after left.
func sessionEnding(s *Store, name string, left time.Duration) string {
	payload := fmt.Sprintf("%s.%d.%d", name, s.Users()[name].Gen, time.Now().Add(left).UnixMilli())
	return "sess=" + payload + "." + s.mac(payload)
}

func TestOpenPageEndsWhenItsSessionRunsOut(t *testing.T) {
	s := loginServer(t).Store
	ended := make(chan struct{})
	if _, ok := s.hold(sessionEnding(s, "ada", 300*time.Millisecond), User.Admin, func() { close(ended) }); !ok {
		t.Fatal("a session that hasn't run out was refused")
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("still open after its session ran out")
	}
}

func TestOpenPageOutlivesItsOldSessionAfterAPasswordChange(t *testing.T) {
	s := loginServer(t).Store
	old := dashboardSession{id: "old", user: "ada", expires: time.Now()}
	renewed := dashboardSession{id: "renewed", user: "ada", expires: time.Now().Add(time.Hour)}
	open := &opened{session: old, end: func() { t.Error("closed when the old session ran out, though the browser has a new one") }}
	s.mu.Lock() // the old session runs out while the password is changing
	s.open = map[*opened]bool{open: true}
	s.endAtExpiry(open)
	s.renewLocked(old, renewed)
	s.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open[open] {
		t.Error("no longer held")
	}
}

func TestAdminsAreOnlyThoseNow(t *testing.T) {
	s := loginServer(t).Store
	users := s.Users()
	admins := s.Admins()
	for name, u := range users {
		if _, listed := admins[name]; listed != u.Admin() {
			t.Fatalf("%s: listed %v, admin %v", name, listed, u.Admin())
		}
	}
	if _, err := s.Remove("ada"); err != nil {
		t.Fatal(err)
	}
	if _, listed := s.Admins()["ada"]; listed {
		t.Fatal("a removed admin is still listed")
	}
}

func TestJoiningTellsTheHelperWhoIsAnAdmin(t *testing.T) {
	s := loginServer(t)
	admins := make(chan string, 1)
	s.Socket = fakeHelper(t, func(req *rpc.Request) rpc.Response {
		if req.Op == "linkHello" {
			admins <- req.Set["admins"]
		}
		return rpc.Response{OK: true, Data: raw(map[string]string{})}
	})
	r := httptest.NewRequest("POST", "/api/v1/link/hello", strings.NewReader("{}"))
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 43))
	answer := httptest.NewRecorder()
	s.ServeHTTP(answer, r)
	if len(admins) == 0 {
		t.Fatalf("the helper wasn't asked: %d %s", answer.Code, answer.Body)
	}
	if got, want := <-admins, string(raw(s.Store.Admins())); got != want || !strings.Contains(got, "ada") {
		t.Fatalf("the helper was told %s, want %s", got, want)
	}
}

func TestMembersTabGetsNoValuesAndEndsWithTheirLogin(t *testing.T) {
	s, web, reads := liveDashboard(t)
	if _, err := s.Store.SetAccess("sam", Member, []string{"notes"}); err != nil {
		t.Fatal(err)
	}
	sam := openTab(t, web, s, "sam")
	for topic := range topics {
		sam.send(liveMsg{T: "sub", ID: topic, Topic: topic, Params: map[string]string{"app": "notes", "site": "www"}})
		if m := sam.next(); m.T != "error" || m.Data != nil {
			t.Fatalf("a member's subscription to %s got %+v", topic, m)
		}
		sam.send(liveMsg{T: "poke", ID: topic})
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("a member had the helper read %d values", n)
	}
	s.Store.Remove("sam")
	if !sam.ends() {
		t.Fatal("still open after their login was removed")
	}
}

func TestUsernamesWithDots(t *testing.T) {
	s := loginServer(t)
	for _, name := range []string{"ann.lee", "a.5.9", "..", "5.5"} {
		u, err := addLogin(s.Store, name, testPassword, "")
		if err != nil {
			t.Fatal(err)
		}
		w := postJSON(s, "/api/login", `{"user":"`+name+`","password":"`+testPassword+`"}`, "")
		cookie := strings.SplitN(w.Header().Get("Set-Cookie"), ";", 2)[0]
		if session, login := s.Store.Session(cookie); session.user != name || !login.Admin() {
			t.Errorf("%s logged in as %q", name, session.user)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Cookie", strings.SplitN(s.Store.siteCookie("notes.example.com", name, u.Gen), ";", 2)[0])
		if got, _ := s.Store.siteUser(r, "notes.example.com"); got != name {
			t.Errorf("%s is %q on an app's site", name, got)
		}
		if got, _ := s.Store.siteUser(r, "other.example.com"); got != "" {
			t.Errorf("%s's cookie for one site worked on another", name)
		}
	}
}

func TestBrokenSessionCookies(t *testing.T) {
	s := loginServer(t).Store
	u := s.Users()["ada"]
	good := strings.TrimPrefix(strings.SplitN(s.SessionCookie("ada", u.Gen), ";", 2)[0], "sess=")
	site := strings.TrimPrefix(strings.SplitN(s.siteCookie("notes.example.com", "ada", u.Gen), ";", 2)[0], siteCookie+"=")
	unnamed := fmt.Sprintf("%d.%d", u.Gen, time.Now().Add(time.Hour).UnixMilli())
	for _, value := range []string{"", ".", "...", "ada", good + "x", "x" + good, "x." + good, strings.Replace(good, "ada", "sam", 1), site,
		"card." + s.mac("card"), unnamed + "." + s.mac(unnamed), "." + unnamed + "." + s.mac("."+unnamed)} {
		if session, login := s.Session("sess=" + value); session.user != "" || login.isLogin() {
			t.Errorf("%q logged in as %q", value, session.user)
		}
	}
	if session, _ := s.Session("sess=" + good); session.user != "ada" {
		t.Error("the good one didn't")
	}
}
