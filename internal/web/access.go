package web

// What a login may do is one state per name: never here, removed, a member, or an admin. next is the only thing
// that moves it, and every save ends what's open for a login that lost it (hold), so losing access never waits for
// the next request.
//
// users.json and removed.json hold the states, in the shape older nooks and linked servers read.

import (
	"errors"
	"time"

	"github.com/sparkstonepdx/nook/internal/names"
)

type standing string

const (
	noLogin      standing = "none"
	removedLogin standing = "removed"
	memberLogin  standing = "member"
	adminLogin   standing = "admin"
)

var (
	ErrNoLogin      = errors.New("no such login")
	ErrSessionEnded = errors.New("this session has ended")
)

// standing is noLogin for a User that isn't one (a name looked up and not found), so that never counts as an admin.
// A role this nook doesn't know is held to its apps, like a member.
func (u User) standing() standing {
	switch {
	case u.Hash == "":
		return noLogin
	case u.Role == "":
		return adminLogin
	default:
		return memberLogin
	}
}

func (u User) isLogin() bool { return u.standing() != noLogin }

// loginRecord is everything kept about one name.
type loginRecord struct {
	login   User   // the zero User unless someone has the name now
	removed string // when the name's last login was removed; kept for good, so an older copy never brings it back
}

func (r loginRecord) standing() standing {
	if current := r.login.standing(); current != noLogin || r.removed == "" {
		return current
	}
	return removedLogin
}

type loginEventName string

const (
	loginMade         loginEventName = "made"          // an invite was taken
	passwordSet       loginEventName = "password set"  // by its owner
	accessSet         loginEventName = "access set"    // by an admin
	loginRemoved      loginEventName = "removed"       // by an admin
	loginHeard        loginEventName = "login heard"   // a linked server's copy
	loginRemovalHeard loginEventName = "removal heard" // a linked server's removal
)

type loginEvent struct {
	name    loginEventName
	login   User             // made, heard: the login. access set: its role and apps. password set: its salt and hash
	by      dashboardSession // password set: the session that asked
	renewed dashboardSession // password set: the one that browser goes on in
	at      string           // removal heard: when
}

// next is the record after event. An event that comes too late (the login is gone, or its session ended) is an
// error and changes nothing.
func (r loginRecord) next(event loginEvent) (loginRecord, error) {
	hasLogin := r.standing() == memberLogin || r.standing() == adminLogin
	switch event.name {
	case loginMade:
		if hasLogin {
			return r, ErrNameTaken
		}
		r.login = event.login
		r.login.Gen = firstGeneration()
		r.login.Updated = stampAfter(r.removed)
	case passwordSet:
		if !hasLogin {
			return r, ErrNoLogin
		}
		if r.login.Gen != event.by.generation {
			return r, ErrSessionEnded
		}
		r.login.Salt, r.login.Hash = event.login.Salt, event.login.Hash
		r.login.Gen = event.renewed.generation
		r.login.Updated = stampAfter(r.login.Updated)
	case accessSet:
		if !hasLogin {
			return r, ErrNoLogin
		}
		r.login.Role, r.login.Apps = event.login.Role, event.login.Apps
		r.login.Updated = stampAfter(r.login.Updated)
	case loginRemoved:
		if !hasLogin {
			return r, ErrNoLogin
		}
		r.removed = stampAfter(max(r.removed, r.login.Updated))
		r.login = User{}
	case loginRemovalHeard:
		if hasLogin && event.at > r.login.Updated {
			r.login = User{}
		}
		r.removed = max(r.removed, event.at)
	case loginHeard:
		heard := event.login
		if heard.Updated == "" || heard.Updated <= r.removed || (hasLogin && heard.Updated <= r.login.Updated) || heard.standing() == noLogin {
			return r, nil
		}
		if hasLogin && heard.Hash != r.login.Hash {
			heard.Gen = max(heard.Gen, r.login.Gen+1) // a new password ends sessions here, whatever the other server counted
		}
		r.login = heard
	}
	return r, nil
}

// stamp is now, for Updated and tombstones: RFC 3339 with nanoseconds, which sort as strings.
func stamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00") }

// stampAfter is now, or just after previous when that's later (a linked server's clock can be ahead), so a change
// made here always wins over the one it replaces.
func stampAfter(previous string) string {
	if now := stamp(); now > previous {
		return now
	}
	return previous + "0"
}

// firstGeneration starts a login's session count where no earlier login of the same name got to, so that one's
// cookies stay dead when the name is used again.
func firstGeneration() int { return int(time.Now().UnixMilli()) }

// Admins is every admin now, and when their login was made. Empty when logins can't be read, so nothing is let in.
func (s *Store) Admins() map[string]string {
	admins := map[string]string{}
	for name, u := range s.Users() {
		if u.Admin() {
			admins[name] = u.Created
		}
	}
	return admins
}

func cleanLogin(u User) User {
	if u.Role == "" {
		u.Apps = nil
		return u
	}
	u.Role, u.Apps = Member, cleanApps(u.Apps)
	return u
}

// logins is every record, as read from the two files.
type logins struct {
	users   map[string]User
	removed map[string]string
}

func (s *Store) readLogins() (logins, error) {
	users, err := s.users()
	if err != nil {
		return logins{}, err
	}
	removed, err := s.removed()
	return logins{users: users, removed: removed}, err
}

func (all logins) record(name string) loginRecord {
	return loginRecord{login: all.users[name], removed: all.removed[name]}
}

func (all logins) set(name string, record loginRecord) {
	delete(all.users, name)
	if record.login.standing() != noLogin {
		all.users[name] = record.login
	}
	if record.removed != "" {
		all.removed[name] = record.removed
	}
}

// moveLogin applies event to one name and saves it.
func (s *Store) moveLogin(name string, event loginEvent) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moveLoginLocked(name, event)
}

func (s *Store) moveLoginLocked(name string, event loginEvent) (User, error) {
	all, err := s.readLogins()
	if err != nil {
		return User{}, err
	}
	record, err := all.record(name).next(event)
	if err != nil {
		return User{}, err
	}
	all.set(name, record)
	if err := s.saveLogins(all); err != nil {
		return User{}, err
	}
	if event.name == passwordSet {
		s.renewLocked(event.by, event.renewed)
	}
	s.endLostLocked(all.users)
	s.changed()
	return record.login, nil
}

// saveLogins writes removals before logins, so a failure never leaves a removal that linked servers can undo.
func (s *Store) saveLogins(all logins) error {
	before, err := s.removed()
	if err != nil {
		return err
	}
	if err := s.saveRemoved(all.removed); err != nil {
		return err
	}
	if err := s.saveUsers(all.users); err != nil {
		s.saveRemoved(before)
		return err
	}
	return nil
}

// Merge takes a linked server's logins: for each name the newest change wins, whether it's the login or its
// removal. A login neither side has dated (from before linking) is left as each side has it. True if anything
// here changed.
func (s *Store) Merge(in UsersExport) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.readLogins()
	if err != nil {
		return false, err
	}
	loginsChanged, removalsChanged := false, false
	hear := func(name string, event loginEvent) {
		before := all.record(name)
		after, _ := before.next(event) // what's heard is taken or ignored, never an error
		loginsChanged = loginsChanged || after.login.Updated != before.login.Updated || after.standing() != before.standing()
		removalsChanged = removalsChanged || after.removed != before.removed
		all.set(name, after)
	}
	for name, at := range in.Removed {
		if names.DashboardUser(name) {
			hear(name, loginEvent{name: loginRemovalHeard, at: at})
		}
	}
	for name, u := range in.Users {
		if names.DashboardUser(name) {
			hear(name, loginEvent{name: loginHeard, login: cleanLogin(u)})
		}
	}
	if !loginsChanged && !removalsChanged {
		return false, nil
	}
	if err := s.saveLogins(all); err != nil {
		return false, err
	}
	s.endLostLocked(all.users)
	return loginsChanged, nil
}

// ---- sessions, and what's open in them ----

// dashboardSession is a login's cookie on one browser.
type dashboardSession struct {
	id         string // the cookie's signed part
	user       string
	generation int
	expires    time.Time
}

func (session dashboardSession) current(users map[string]User) (User, bool) {
	u := users[session.user]
	return u, u.standing() != noLogin && u.Gen == session.generation && time.Now().Before(session.expires)
}

// opened is something that outlives the request that opened it: a tab's live connection.
type opened struct {
	session dashboardSession
	needs   func(User) bool
	end     func() // called with the store locked: it must not wait, or call the store
}

func (open *opened) allowed(users map[string]User) bool {
	u, current := open.session.current(users)
	return current && open.needs(u)
}

// hold keeps something open for as long as the cookie's login passes needs, and calls end when it stops: the login
// is removed or loses access, its password changes, its session runs out, or this browser logs out. The check and the hold are one step,
// so nothing can be removed in between. release is for when it closes by itself.
func (s *Store) hold(cookie string, needs func(User) bool, end func()) (release func(), ok bool) {
	session, signed := s.readSession(cookie)
	if !signed {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	users, err := s.users()
	open := &opened{session: session, needs: needs, end: end}
	if err != nil || !open.allowed(users) {
		return nil, false
	}
	if s.open == nil {
		s.open = map[*opened]bool{}
	}
	s.open[open] = true
	s.endAtExpiry(open)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.open, open)
	}, true
}

// endAtExpiry ends open when its session runs out. A password change moves that later, so it looks again then.
func (s *Store) endAtExpiry(open *opened) {
	time.AfterFunc(time.Until(open.session.expires), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.open[open] {
			return
		}
		if time.Now().Before(open.session.expires) {
			s.endAtExpiry(open)
			return
		}
		s.endLocked(open)
	})
}

// endLostLocked ends what's open for anyone who may no longer have it. It runs after every save.
func (s *Store) endLostLocked(users map[string]User) {
	for open := range s.open {
		if !open.allowed(users) {
			s.endLocked(open)
		}
	}
}

// renewLocked keeps what's open in session after its login's password changed there: that browser stays logged in.
func (s *Store) renewLocked(session, renewed dashboardSession) {
	for open := range s.open {
		if open.session.id == session.id {
			open.session = renewed
		}
	}
}

// endSession ends what's open in the cookie's session: this browser logged out.
func (s *Store) endSession(cookie string) {
	session, signed := s.readSession(cookie)
	if !signed {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for open := range s.open {
		if open.session.id == session.id {
			s.endLocked(open)
		}
	}
}

func (s *Store) endLocked(open *opened) {
	delete(s.open, open)
	open.end()
}
