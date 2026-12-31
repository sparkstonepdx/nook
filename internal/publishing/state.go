// Package publishing is the one state machine a change to an app's files goes through on its way to being live:
// noticed, prepared, accepted and loaded by the web server. Each site has one Status, and Status.Next is the only
// function that moves it. nook-admin sync writes the states as root; a deploy, the Store and the dashboard read them.
package publishing

type State string

const (
	Waiting    State = "waiting"    // the files are there, and nook hasn't got to them yet
	Preparing  State = "preparing"  // copying files, writing and restarting services
	Loading    State = "loading"    // the config passed its check; the web server hasn't confirmed it
	Live       State = "live"       // being served, or for a site with no address, set up
	Refused    State = "refused"    // it may not use its address
	Failed     State = "failed"     // something went wrong before the web server was asked
	LoadFailed State = "loadFailed" // the web server didn't load it; its next load will
)

var States = []State{Waiting, Preparing, Loading, Live, Refused, Failed, LoadFailed}

type EventName string

const (
	SyncStarted    EventName = "sync started"         // with the folder's version
	AddressRefused EventName = "address refused"      // with why
	StepFailed     EventName = "step failed"          // with why
	SetUp          EventName = "set up"               // a site with no address: its service or schedule is in place
	ConfigAccepted EventName = "config accepted"      // the web server's own check passed
	ConfigRejected EventName = "config rejected"      // with why
	CaddyLoaded    EventName = "web server loaded it" // a reload worked, or the web server started and read the files
	CaddyFailed    EventName = "web server didn't load it"
	SyncEnded      EventName = "sync ended" // finished, or its process died
)

var EventNames = []EventName{SyncStarted, AddressRefused, StepFailed, SetUp, ConfigAccepted, ConfigRejected, CaddyLoaded, CaddyFailed, SyncEnded}

type Event struct {
	Name    EventName
	Version string
	Why     string
}

// Status is where one version of one site is.
type Status struct {
	State   State  `json:"state"`
	Version string `json:"version"` // FolderVersion of the files this is about
	Host    string `json:"host,omitempty"`
	Why     string `json:"why,omitempty"` // for Refused, Failed and LoadFailed
}

func (s Status) to(state State, why string) Status {
	s.State, s.Why = state, why
	return s
}

// Next is where event takes a site. An event that means nothing in a state leaves it as it is.
func (s Status) Next(event Event) Status {
	if event.Name == SyncStarted {
		if s.State == Live && s.Version == event.Version {
			return s
		}
		s.Version = event.Version
		return s.to(Preparing, "")
	}
	switch s.State {
	case Preparing:
		switch event.Name {
		case AddressRefused:
			return s.to(Refused, event.Why)
		case StepFailed, ConfigRejected, SyncEnded:
			return s.to(Failed, event.Why)
		case SetUp:
			return s.to(Live, "")
		case ConfigAccepted:
			return s.to(Loading, "")
		}
	case Loading:
		switch event.Name {
		case CaddyLoaded:
			return s.to(Live, "")
		case CaddyFailed, SyncEnded:
			return s.to(LoadFailed, event.Why)
		}
	case LoadFailed:
		if event.Name == CaddyLoaded {
			return s.to(Live, "")
		}
	case Live: // looked at again, and something changed around it
		switch event.Name {
		case AddressRefused:
			return s.to(Refused, event.Why)
		case StepFailed:
			return s.to(Failed, event.Why)
		}
	case Waiting, Refused, Failed: // only the next sync moves these
	}
	return s
}

// Answer is what a state means to whoever sent the files.
type Answer string

const (
	AnswerLive    Answer = "live"
	AnswerWaiting Answer = "waiting" // not yet: nothing went wrong, and nothing should be undone
	AnswerRefused Answer = "refused"
	AnswerFailed  Answer = "failed"
)

func (s State) Answer() Answer {
	switch s {
	case Live:
		return AnswerLive
	case Refused:
		return AnswerRefused
	case Failed, LoadFailed:
		return AnswerFailed
	default:
		return AnswerWaiting
	}
}

// `nook site deploy` exits with these. Before 3 and 4 existed, 2 meant "not live" for any reason, so a deploy
// action that gets a 2 can't take it for waiting.
const (
	exitLive    = 0
	exitRefused = 2
	exitWaiting = 3
	exitFailed  = 4
)

// ExitReplaced is how `nook internal-swap` says that someone deployed other files in the meantime.
const ExitReplaced = 5

func (a Answer) ExitCode() int {
	switch a {
	case AnswerLive:
		return exitLive
	case AnswerRefused:
		return exitRefused
	case AnswerWaiting:
		return exitWaiting
	default:
		return exitFailed
	}
}

// AnswerFrom reads an exit code of `nook site deploy`; false when the deploy itself didn't work.
func AnswerFrom(exitCode int) (Answer, bool) {
	for _, answer := range []Answer{AnswerLive, AnswerRefused, AnswerWaiting, AnswerFailed} {
		if answer.ExitCode() == exitCode {
			return answer, true
		}
	}
	return "", false
}

const seeHistory = "If they don't, the app's deploy history on the dashboard says why"

// Reason says why a site isn't live, and what happens next or what to do. Empty when it is live.
func (s Status) Reason() string {
	switch s.State {
	case Live:
		return ""
	case Refused, Failed, LoadFailed:
		return s.Why
	case Preparing, Loading:
		return "nook is publishing your files now. They go live when it's done. " + seeHistory
	default:
		return "nook is still working on earlier changes. Your files arrived and go live after those. " + seeHistory
	}
}
