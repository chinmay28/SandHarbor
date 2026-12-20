package server

import (
	"sync"
	"time"
)

// mkvQueue is the conversions waiting for their turn, and what became of the
// last few that had it.
//
// One conversion runs at a time (see disc_mkv.go), and they are asked for
// faster than that: a season of episodes arriving over WebDAV, or a row of
// films each given "Convert to MKV" by hand. So an ask that finds a run going
// waits here, in the order it came, and the run that ends takes the next.
//
// What became of each is kept as well, because the watch a run reports
// through holds only the latest: twenty films converted overnight would
// otherwise leave one line to read in the morning.
//
// Memory only, like the watch, and emptied when the vault locks: it is names
// of files, and a run started with keys that have left memory is nobody's.
type mkvQueue struct {
	mu      sync.Mutex
	waiting []mkvWaiting
	recent  []mkvOutcome
}

// mkvWaiting is one file waiting to be converted.
type mkvWaiting struct {
	ID string `json:"id"`
	// File is the file's path, for a page to show.
	File string `json:"file"`
	// Auto is whether the server queued it itself, on its arrival, rather
	// than somebody asking.
	Auto bool `json:"auto,omitempty"`
}

// mkvOutcome is what became of one conversion.
type mkvOutcome struct {
	// File is what was to be converted, and Name the file made from it —
	// empty when none was.
	File string `json:"file"`
	Name string `json:"name,omitempty"`
	// Replaced is whether the file made took the place of the one it was
	// made from.
	Replaced bool `json:"replaced,omitempty"`
	// Kept is why it did not, when it was meant to.
	Kept string `json:"kept,omitempty"`
	// Error is why nothing was made.
	Error string    `json:"error,omitempty"`
	Auto  bool      `json:"auto,omitempty"`
	At    time.Time `json:"at"`
}

// mkvRecentKept is how many outcomes are remembered.
const mkvRecentKept = 30

// add puts a file at the back of the queue. False when it is already waiting.
func (q *mkvQueue) add(item mkvWaiting) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, w := range q.waiting {
		if w.ID == item.ID {
			return false
		}
	}
	q.waiting = append(q.waiting, item)
	return true
}

// next takes the file at the front of the queue.
func (q *mkvQueue) next() (mkvWaiting, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) == 0 {
		return mkvWaiting{}, false
	}
	item := q.waiting[0]
	q.waiting = q.waiting[1:]
	return item, true
}

// putBack returns a file taken with next to the front: its turn came and
// something else was running after all.
func (q *mkvQueue) putBack(item mkvWaiting) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting = append([]mkvWaiting{item}, q.waiting...)
}

// holds reports whether a file is waiting.
func (q *mkvQueue) holds(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, w := range q.waiting {
		if w.ID == id {
			return true
		}
	}
	return false
}

// list is the files waiting, first to go first.
func (q *mkvQueue) list() []mkvWaiting {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]mkvWaiting{}, q.waiting...)
}

// note records what became of a conversion, newest first.
func (q *mkvQueue) note(o mkvOutcome) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.recent = append([]mkvOutcome{o}, q.recent...)
	if len(q.recent) > mkvRecentKept {
		q.recent = q.recent[:mkvRecentKept]
	}
}

// outcomes is what became of the last conversions, newest first.
func (q *mkvQueue) outcomes() []mkvOutcome {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]mkvOutcome{}, q.recent...)
}

// drain empties the queue and keeps the outcomes: "stop converting".
func (q *mkvQueue) drain() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting = nil
}

// clear forgets everything: the vault has locked.
func (q *mkvQueue) clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting, q.recent = nil, nil
}
