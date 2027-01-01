package main

import "testing"

func TestRunsDuringUpdate(t *testing.T) {
	for _, command := range [][]string{{"install", "--upgrade"}, {"helper"}, {"web"}, {"version"}, {"update", "finish"}, {"firewall"}, {"firewall", "--if-changed"}} {
		if !runsDuringUpdate(command[0], command[1:]) {
			t.Errorf("%q waits for the update, which waits for it", command)
		}
	}
	for _, command := range [][]string{{"sync", "blog"}, {"update"}, {"update", "--check"}, {"store", "check"}, {"env", "set", "blog", "A=b"}} {
		if runsDuringUpdate(command[0], command[1:]) {
			t.Errorf("%q could be undone", command)
		}
	}
}
