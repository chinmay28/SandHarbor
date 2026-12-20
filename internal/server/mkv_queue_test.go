package server

import (
	"fmt"
	"testing"
)

func TestMkvQueueIsFirstComeFirstServed(t *testing.T) {
	var q mkvQueue
	for _, id := range []string{"a", "b", "c"} {
		if !q.add(mkvWaiting{ID: id, File: "/" + id + ".ts"}) {
			t.Fatalf("%s was not queued", id)
		}
	}
	// Asked for twice, a file waits once.
	if q.add(mkvWaiting{ID: "b"}) {
		t.Error("b was queued a second time")
	}
	if !q.holds("c") || q.holds("z") {
		t.Error("holds does not say what is waiting")
	}

	first, ok := q.next()
	if !ok || first.ID != "a" {
		t.Fatalf("next = %+v, %v; want a", first, ok)
	}
	// Its turn came and something else was running: it keeps its place.
	q.putBack(first)
	var order string
	for _, w := range q.list() {
		order += w.ID
	}
	if order != "abc" {
		t.Errorf("the queue is %q, want abc", order)
	}

	// The list is a copy: changing it changes nothing.
	q.list()[0].ID = "changed"
	for _, want := range []string{"a", "b", "c"} {
		if got, ok := q.next(); !ok || got.ID != want {
			t.Errorf("next = %+v, %v; want %s", got, ok, want)
		}
	}
	if _, ok := q.next(); ok {
		t.Error("an empty queue gave something up")
	}
}

func TestMkvQueueRemembersTheLastOutcomes(t *testing.T) {
	var q mkvQueue
	for i := 0; i < mkvRecentKept+5; i++ {
		q.note(mkvOutcome{File: fmt.Sprintf("/film %d.ts", i)})
	}
	got := q.outcomes()
	if len(got) != mkvRecentKept || got[0].File != fmt.Sprintf("/film %d.ts", mkvRecentKept+4) {
		t.Errorf("%d outcomes kept, newest %q; want the last %d, newest first", len(got), got[0].File, mkvRecentKept)
	}

	// Stopping empties the queue and keeps what is known; a lock forgets
	// the lot.
	q.add(mkvWaiting{ID: "a"})
	q.drain()
	if len(q.list()) != 0 || len(q.outcomes()) != mkvRecentKept {
		t.Error("drain did not leave an empty queue with its outcomes")
	}
	q.add(mkvWaiting{ID: "a"})
	q.clear()
	if len(q.list()) != 0 || len(q.outcomes()) != 0 {
		t.Error("clear left something behind")
	}
}
