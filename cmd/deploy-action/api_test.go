package main

import (
	"slices"
	"testing"
	"time"
)

func TestUntilUpdated(t *testing.T) {
	askAgainEvery = time.Millisecond
	answers := []int{502, 503, 200, 500}
	ask := func() (int, []byte) {
		code := answers[0]
		answers = answers[1:]
		return code, nil
	}
	if code, _ := untilUpdated(ask); code != 200 || !slices.Equal(answers, []int{500}) {
		t.Fatalf("got %d, left %v", code, answers)
	}
	if code, _ := untilUpdated(ask); code != 500 {
		t.Fatalf("a real failure waits: %d", code)
	}
	updateMayTake = 0
	if code, _ := untilUpdated(func() (int, []byte) { return 503, nil }); code != 503 {
		t.Fatalf("got %d", code)
	}
}
