package vault

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/chinmay28/SandHarbor/internal/crypto"
)

// The activity log: what the vault was asked to do, how it came out, and how
// long it took.
//
// A delete that sits at "0 done" for ten minutes and then finishes has
// nothing to say for itself afterwards: the run is forgotten a while after it
// ends, and what made it slow — one account out of five taking a minute an
// object — was never written anywhere. This is where it is written. One entry
// per act, with the time it took and, for the acts that talk to accounts, how
// long each account took to answer.
//
// It is a sidecar beside the vault, sealed under a key derived from the data
// key, for the reason the read history is (readhistory.go): the names of what
// was deleted and when are not to be left lying about. It is only ever on
// disk — read, changed and written back per entry, the way the list of kept
// files is — because an entry is written a few times a day, not a few times a
// second, and a copy in memory would be one more thing to lose on a lock.
//
// Entries are kept for ActivityKeep and then dropped, on the next write and
// from every read before that. Losing the file is survivable by design.

const (
	activityVersion = 1
	activityPurpose = "sand-activity-log-v1"

	// ActivityKeep is how long an entry is kept.
	ActivityKeep = 30 * 24 * time.Hour

	// maxActivityEntries bounds the file whatever is done to the vault inside
	// the keeping time: a script deleting one file at a time for a month is
	// not a reason for a sidecar of a hundred megabytes. The oldest go first.
	maxActivityEntries = 5000

	// maxActivityNotes is how many warnings one entry carries; the count of
	// the rest is kept in their place.
	maxActivityNotes = 20

	// MaxActivityPage is the most entries one page may carry.
	MaxActivityPage = 200
)

// Activity outcomes.
const (
	ActivityDone    = "done"
	ActivityStopped = "stopped"
	ActivityFailed  = "failed"
)

// Activity is one act the vault carried out.
type Activity struct {
	ID string `json:"id"`

	// Kind is what sort of act it was: "delete".
	Kind string `json:"kind"`

	// What names what it was done to: a path, or "46 items".
	What string `json:"what"`

	// Outcome is one of the Activity* constants.
	Outcome string `json:"outcome"`

	StartedAt time.Time `json:"started_at"`
	// TookMS is how long the act itself took, in milliseconds — not counting
	// any wait for a turn before it began.
	TookMS int64 `json:"took_ms"`

	// Files and Folders count what was done: for a delete, the files and
	// folders that left the index. Of is how many files it set out to do.
	Files   int `json:"files"`
	Folders int `json:"folders,omitempty"`
	Of      int `json:"of,omitempty"`

	// Error is why a failed act failed.
	Error string `json:"error,omitempty"`

	// Notes are the warnings it ended with, one line each, and NotesLeftOut
	// how many more there were than are kept.
	Notes        []string `json:"notes,omitempty"`
	NotesLeftOut int      `json:"notes_left_out,omitempty"`

	// Accounts is how long each account took to answer, slowest first.
	Accounts []AccountTiming `json:"accounts,omitempty"`
}

// AccountTiming is how one account answered over the course of an act.
type AccountTiming struct {
	Name string `json:"name"`

	// Parts is how many stored parts it was asked about, and Failed how many
	// of those it refused or did not answer for.
	Parts  int `json:"parts"`
	Failed int `json:"failed,omitempty"`

	// TotalMS is the time spent waiting on it, added up across parts that
	// were asked for at once, so it can exceed the act's own time. SlowestMS
	// is the longest single wait.
	TotalMS   int64 `json:"total_ms"`
	SlowestMS int64 `json:"slowest_ms"`
}

// AccountTimer adds up how long each account takes to answer during one act.
// A nil timer records nothing, so the code being timed need not ask whether
// anybody is.
type AccountTimer struct {
	mu sync.Mutex
	by map[string]*AccountTiming
}

type accountTimerKey struct{}

// WithAccountTimer returns a context that has the vault time each account's
// answers into the timer returned with it.
func WithAccountTimer(ctx context.Context) (context.Context, *AccountTimer) {
	t := &AccountTimer{by: map[string]*AccountTiming{}}
	return context.WithValue(ctx, accountTimerKey{}, t), t
}

func accountTimerFrom(ctx context.Context) *AccountTimer {
	t, _ := ctx.Value(accountTimerKey{}).(*AccountTimer)
	return t
}

// note records one answer from the account named.
func (t *AccountTimer) note(name string, took time.Duration, err error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	a := t.by[name]
	if a == nil {
		a = &AccountTiming{Name: name}
		t.by[name] = a
	}
	ms := took.Milliseconds()
	a.Parts++
	a.TotalMS += ms
	a.SlowestMS = max(a.SlowestMS, ms)
	if err != nil {
		a.Failed++
	}
}

// Timings is what was recorded, the account that cost the most time first.
func (t *AccountTimer) Timings() []AccountTiming {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	out := make([]AccountTiming, 0, len(t.by))
	for _, a := range t.by {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalMS != out[j].TotalMS {
			return out[i].TotalMS > out[j].TotalMS
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ActivityPage is one page of the log, newest first.
type ActivityPage struct {
	Entries []Activity `json:"entries"`
	Total   int        `json:"total"`
	Offset  int        `json:"offset"`
	Limit   int        `json:"limit"`
	// KeepDays is how long an entry is kept, for the page to say so.
	KeepDays int `json:"keep_days"`
}

type activityFile struct {
	Version int `json:"version"`
	// Entries are oldest first: the order they were written in.
	Entries []Activity `json:"entries"`
}

// keptActivity is the entries still inside the keeping time and the ceiling,
// in the order given.
func keptActivity(entries []Activity, now time.Time) []Activity {
	horizon := now.Add(-ActivityKeep)
	kept := make([]Activity, 0, len(entries))
	for _, e := range entries {
		if !e.StartedAt.Before(horizon) {
			kept = append(kept, e)
		}
	}
	if len(kept) > maxActivityEntries {
		kept = kept[len(kept)-maxActivityEntries:]
	}
	return kept
}

// pageOfActivity cuts a page out of entries kept oldest first, newest first.
func pageOfActivity(entries []Activity, offset, limit int) ActivityPage {
	if limit <= 0 || limit > MaxActivityPage {
		limit = MaxActivityPage
	}
	offset = max(offset, 0)
	page := ActivityPage{
		Entries: []Activity{}, Total: len(entries), Offset: offset, Limit: limit,
		KeepDays: int(ActivityKeep / (24 * time.Hour)),
	}
	for i := len(entries) - 1 - offset; i >= 0 && len(page.Entries) < limit; i-- {
		page.Entries = append(page.Entries, entries[i])
	}
	return page
}

func activityPath(vaultPath string) string { return vaultPath + ".activity" }

// readActivity opens the sidecar. One that is not there, or will not open, is
// an empty log: see the note on losing it above.
func readActivity(vaultPath string, dataKey []byte) *activityFile {
	file := &activityFile{Version: activityVersion}
	sealed, err := os.ReadFile(activityPath(vaultPath))
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("could not read the activity log: %v", err)
		}
		return file
	}
	plain, err := openPurpose(dataKey, activityPurpose, sealed)
	if err != nil {
		log.Printf("the activity log does not open under this vault's key; starting again")
		return file
	}
	defer crypto.ZeroBytes(plain)
	if err := json.Unmarshal(plain, file); err != nil || file.Version > activityVersion {
		log.Printf("the activity log could not be read; starting again")
		return &activityFile{Version: activityVersion}
	}
	return file
}

func writeActivity(vaultPath string, dataKey []byte, file *activityFile) error {
	file.Version = activityVersion
	plain, err := json.Marshal(file)
	if err != nil {
		return err
	}
	defer crypto.ZeroBytes(plain)
	sealed, err := sealPurpose(dataKey, activityPurpose, plain)
	if err != nil {
		return err
	}
	return writeFileAtomically(activityPath(vaultPath), sealed)
}

// resealActivityLocked moves the sidecar from one data key to another, for a
// password change. The file is the only copy, so it is always re-sealed.
func (v *Vault) resealActivityLocked(oldKey, newKey []byte) {
	if _, err := os.Stat(activityPath(v.path)); err != nil || oldKey == nil {
		return
	}
	file := readActivity(v.path, oldKey)
	if err := writeActivity(v.path, newKey, file); err != nil {
		log.Printf("could not re-seal the activity log: %v", err)
	}
}

// RecordActivity writes one entry to the log, dropping the ones that have
// aged out as it does. An entry with no ID is given one, and one with no
// start is taken to have just happened. The error is ErrLocked for a locked
// vault; a log that cannot be written is nothing the act being logged should
// fail over, so callers report it and carry on.
func (v *Vault) RecordActivity(a Activity) error {
	now := time.Now()
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.StartedAt.IsZero() {
		a.StartedAt = now
	}
	if extra := len(a.Notes) - maxActivityNotes; extra > 0 {
		a.Notes = append([]string(nil), a.Notes[:maxActivityNotes]...)
		a.NotesLeftOut += extra
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	file := readActivity(v.path, v.dataKey)
	file.Entries = keptActivity(append(file.Entries, a), now)
	if err := writeActivity(v.path, v.dataKey, file); err != nil {
		return fmt.Errorf("saving the activity log: %w", err)
	}
	return nil
}

// ActivityLog answers with a page of the log, newest first: limit entries
// starting offset from the newest. A limit of zero or less, or more than
// MaxActivityPage, is MaxActivityPage.
func (v *Vault) ActivityLog(offset, limit int) (ActivityPage, error) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.dataKey == nil {
		return ActivityPage{}, ErrLocked
	}
	file := readActivity(v.path, v.dataKey)
	return pageOfActivity(keptActivity(file.Entries, time.Now()), offset, limit), nil
}

// ClearActivity forgets the log.
func (v *Vault) ClearActivity() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.dataKey == nil {
		return ErrLocked
	}
	if err := os.Remove(activityPath(v.path)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clearing the activity log: %w", err)
	}
	return nil
}
