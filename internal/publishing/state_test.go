package publishing

import "testing"

// Every state against every event. A state missing from a row stays as it is.
func TestEveryStateAndEvent(t *testing.T) {
	moves := map[EventName]map[State]State{
		SyncStarted:    {Waiting: Preparing, Preparing: Preparing, Loading: Preparing, Live: Preparing, Refused: Preparing, Failed: Preparing, LoadFailed: Preparing},
		AddressRefused: {Preparing: Refused, Live: Refused},
		StepFailed:     {Preparing: Failed, Live: Failed},
		SetUp:          {Preparing: Live},
		ConfigAccepted: {Preparing: Loading},
		ConfigRejected: {Preparing: Failed},
		CaddyLoaded:    {Loading: Live, LoadFailed: Live},
		CaddyFailed:    {Loading: LoadFailed},
		SyncEnded:      {Preparing: Failed, Loading: LoadFailed},
	}
	if len(moves) != len(EventNames) {
		t.Fatalf("the table has %d events of %d", len(moves), len(EventNames))
	}
	for _, event := range EventNames {
		for _, from := range States {
			want, listed := moves[event][from]
			if !listed {
				want = from
			}
			before := Status{State: from, Version: "1", Host: "blog.example.com", Why: "before"}
			after := before.Next(Event{Name: event, Version: "2", Why: "because"})
			if after.State != want {
				t.Errorf("%s in %s: %s, want %s", event, from, after.State, want)
			}
			if after.State == from && event != SyncStarted && after != before {
				t.Errorf("%s in %s changed %+v to %+v", event, from, before, after)
			}
			if after.State != from && (after.State == Failed || after.State == Refused || after.State == LoadFailed) && after.Why != "because" {
				t.Errorf("%s in %s lost why: %+v", event, from, after)
			}
		}
	}
	live := Status{State: Live, Version: "2"}
	if live.Next(Event{Name: SyncStarted, Version: "2"}) != live {
		t.Error("looking again at what's live already made it not live")
	}
}

func TestAnswers(t *testing.T) {
	want := map[State]Answer{Waiting: AnswerWaiting, Preparing: AnswerWaiting, Loading: AnswerWaiting, Live: AnswerLive, Refused: AnswerRefused, Failed: AnswerFailed, LoadFailed: AnswerFailed}
	codes := map[int]bool{}
	for _, state := range States {
		if state.Answer() != want[state] {
			t.Errorf("%s: %s", state, state.Answer())
		}
		back, ok := AnswerFrom(state.Answer().ExitCode())
		if !ok || back != state.Answer() {
			t.Errorf("%s doesn't survive its exit code: %s", state, back)
		}
		codes[state.Answer().ExitCode()] = true
		if status := (Status{State: state, Why: "why"}); (status.Reason() == "") != (state == Live) {
			t.Errorf("%s: %q", state, status.Reason())
		}
	}
	if len(codes) != 4 || AnswerWaiting.ExitCode() == exitRefused {
		t.Errorf("waiting, refused and failed need codes of their own, and 2 can't mean waiting: %v", codes)
	}
	if _, ok := AnswerFrom(1); ok {
		t.Error("1 is a deploy that didn't work at all")
	}
}
