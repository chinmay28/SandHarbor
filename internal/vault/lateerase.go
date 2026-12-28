package vault

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chinmay28/SandHarbor/internal/provider"
)

// Erasing that a delete does not wait for.
//
// A delete erases a file's parts and then stops listing it, in that order,
// and a file's round of erasing used to be over only when the slowest of its
// accounts had answered. One account that had stopped talking — most often
// the one holding the replica, which nothing reads and so nothing notices —
// held every file for objectEraseTimeout: two minutes of a picture that had
// been deleted and was still on the screen, then a warning, for each of them.
//
// So a round gives its accounts eraseGrace to answer and no longer. What is
// still out then is left running — the request is already with the account
// and still has its own deadline — and the file leaves the index without it.
// The account is remembered as slow, and while it is, a delete does not wait
// on it at all: its erases are queued behind a small window and go at the
// pace the account answers, behind the delete rather than in front of it.
// One that stops answering altogether is remembered as silent, and what is
// queued for it is given up at once rather than a deadline apiece.
//
// The rule this keeps is the one a delete always had: a part that could not
// be erased does not keep a file in the listing. All that changes is how
// long "could not" takes to decide. A part that is left in the end is a
// stray part, which the stray-parts scan finds, and it is written to the
// activity log when the last of the late erases is in — nobody is waiting
// on a request by then to be told.
//
// It holds nothing a lock or a restart needs back: the accounts were opened
// before the erase was left, and a server that stops with erases still out
// leaves strays, the same as an account that never answered.

// eraseGrace is how long a deleted file waits on its accounts. Far past an
// erase that is going well, which is answered in a second or two, and short
// enough that a delete with one bad account still reads as a delete. A
// variable so tests need not wait through it.
var eraseGrace = 5 * time.Second

const (
	// slowAccountMemory is how long an account that overran the grace is
	// not waited on. An answer inside the grace ends it early.
	slowAccountMemory = 10 * time.Minute

	// silentAccountMemory is how long an account that did not answer an
	// erase at all is not asked again. Short, because the only way to learn
	// that it is back is to ask.
	silentAccountMemory = 5 * time.Minute

	// maxLateErases is how many erases may be queued for one slow account.
	// Past it a delete waits for room: fifty thousand files are not fifty
	// thousand goroutines parked on one cloud.
	maxLateErases = 512

	// ActivityErase is the activity log's kind for erases a delete left
	// running, written once they are all in.
	ActivityErase = "erase"
)

// errAccountSilent is an erase that was not sent: the account stopped
// answering a little while ago and is not being asked.
var errAccountSilent = errors.New("the account has stopped answering")

// lateErases is the vault's hold on the erases deletes have left running:
// which accounts are slow, and what the ones still out have come to.
type lateErases struct {
	mu       sync.Mutex
	accounts map[string]*lateAccount
	pending  int
	tally    *lateTally

	// wg is every erase still out, for tests to wait on.
	wg sync.WaitGroup
}

// lateAccount is one account as the late erases know it. An account's parts
// folder and its replica folder are the same cloud and answer alike, so they
// are one of these.
type lateAccount struct {
	// name is the account's name as it was last seen, under lateErases.mu.
	name string

	// slowUntil and silentUntil are read and written under lateErases.mu.
	slowUntil   time.Time
	silentUntil time.Time

	// slots bounds what is queued for the account and gate how much of that
	// is with the account at once.
	slots chan struct{}
	gate  chan struct{}
}

// lateTally is what the late erases have come to since the last time there
// were none out.
type lateTally struct {
	started time.Time
	parts   int
	left    int
	notes   []string
	timer   *AccountTimer
}

// account finds the record for an account, making it on first sight.
func (l *lateErases) account(id, name string, window int) *lateAccount {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accounts == nil {
		l.accounts = map[string]*lateAccount{}
	}
	a := l.accounts[id]
	if a == nil {
		a = &lateAccount{
			slots: make(chan struct{}, maxLateErases),
			gate:  make(chan struct{}, max(window, 1)),
		}
		l.accounts[id] = a
	}
	a.name = name
	return a
}

// slow reports whether a delete should not wait on the account.
func (l *lateErases) slow(a *lateAccount) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(a.slowUntil)
}

// silent reports whether the account is not to be asked at all for now.
func (l *lateErases) silent(a *lateAccount) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(a.silentUntil)
}

// heard takes in how an account answered one erase: inside the grace it is
// an account to wait on again, past it one that is slow, and not at all one
// that is silent. An erase that was never sent says nothing.
func (l *lateErases) heard(a *lateAccount, took time.Duration, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	switch {
	case errors.Is(err, errAccountSilent):
	case errors.Is(err, errEraseUnanswered):
		a.silentUntil = now.Add(silentAccountMemory)
		a.slowUntil = now.Add(slowAccountMemory)
	case took > eraseGrace:
		a.slowUntil = now.Add(slowAccountMemory)
	default:
		a.slowUntil, a.silentUntil = time.Time{}, time.Time{}
	}
}

// leave counts one erase as left running on an account that is, from now,
// slow.
func (l *lateErases) leave(a *lateAccount) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until := time.Now().Add(slowAccountMemory); until.After(a.slowUntil) {
		a.slowUntil = until
	}
	if l.tally == nil {
		l.tally = &lateTally{started: time.Now(), timer: &AccountTimer{by: map[string]*AccountTiming{}}}
	}
	l.tally.parts++
	l.pending++
	l.wg.Add(1)
}

// arrived takes in the end of an erase that was left running. When it was
// the last one out it answers with what they all came to, for the caller to
// write down; otherwise nil. The caller says l.wg.Done() when it has.
func (l *lateErases) arrived(a *lateAccount, label string, took time.Duration, err error) *lateTally {
	l.heard(a, took, err)

	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.tally
	t.timer.note(a.name, took, err)
	if err != nil && !errors.Is(err, provider.ErrNotFound) {
		t.left++
		t.notes = append(t.notes, fmt.Sprintf("%s: %v", label, err))
	}
	if l.pending--; l.pending > 0 {
		return nil
	}
	l.tally = nil
	return t
}

// eraseRound is one deleted file's erasing: every part of it on every
// account, and how long the file waits for them.
type eraseRound struct {
	v     *Vault
	timer *AccountTimer

	mu       sync.Mutex
	gaveUp   bool
	waited   []*eraseTask
	warnings []string
	// behind is how many parts each account, by name, was left erasing.
	behind map[string]int

	wg sync.WaitGroup
}

type eraseTask struct {
	account *lateAccount
	name    string
	in      bool
}

// eraseDoomed erases every object a file being deleted occupies — its parts
// and its replica — and returns when each account has answered or eraseGrace
// has passed, whichever is first. warnings are the parts that could not be
// erased; behind is how many each account, by name, was left erasing.
//
// It is not stopped by its caller: a file whose erasing has begun is a file
// that is leaving the index, and what was asked of the accounts stands.
func (v *Vault) eraseDoomed(ctx context.Context, e *Entry) (warnings []string, behind map[string]int) {
	r := &eraseRound{v: v, timer: accountTimerFrom(ctx), behind: map[string]int{}}
	ctx = context.WithoutCancel(ctx)

	r.start(ctx, provider.Parts, e.ArchiveID, e.ChunkCount, e.Shards)
	if e.Replica != nil {
		r.start(ctx, provider.Replicas, e.Replica.ArchiveID, e.Replica.ChunkCount, e.Replica.Shards)
	}
	r.wait()

	r.mu.Lock()
	defer r.mu.Unlock()
	return r.warnings, r.behind
}

// start sets off the erasing of one placement's shards.
func (r *eraseRound) start(ctx context.Context, role provider.Role, archiveID string, chunkCount int, shards []Shard) {
	if len(shards) == 0 {
		return
	}
	v := r.v
	what := "part"
	if role == provider.Replicas {
		what = "replica part"
	}

	v.mu.RLock()
	locked := v.dataKey == nil
	configs := v.configsAtLocked(role, shards)
	v.mu.RUnlock()
	if locked {
		r.warn("vault locked before parts could be erased")
		return
	}
	window := v.Tuning().UploadWindow

	for _, shard := range shards {
		cfg, ok := configs[shard.ProviderID]
		if !ok {
			r.warn(fmt.Sprintf("%s %d left behind: account %q is no longer connected", what, shard.Part, shard.ProviderName))
			continue
		}
		label := fmt.Sprintf("%s %d on %s", what, shard.Part, cfg.Name)
		p, err := v.buildProvider(cfg)
		if err != nil {
			r.warn(fmt.Sprintf("%s: %v", label, err))
			continue
		}
		erase := func() error { return deleteShardObjects(ctx, p, archiveID, chunkCount, shard, window) }
		account := v.late.account(accountIDOf(shard.ProviderID), cfg.Name, v.Tuning().EraseWindow)

		if v.late.slow(account) {
			r.mu.Lock()
			r.behind[cfg.Name]++
			r.mu.Unlock()
			v.eraseLate(account, label, erase)
			continue
		}
		r.eraseNow(account, cfg.Name, label, erase)
	}
}

func (r *eraseRound) warn(text string) {
	r.mu.Lock()
	r.warnings = append(r.warnings, text)
	r.mu.Unlock()
}

// eraseNow runs an erase the round waits for. One that outlives the wait
// reports to the late erases instead of to a round that has gone.
func (r *eraseRound) eraseNow(account *lateAccount, name, label string, erase func() error) {
	task := &eraseTask{account: account, name: name}
	r.mu.Lock()
	r.waited = append(r.waited, task)
	r.mu.Unlock()

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		started := time.Now()
		err := erase()
		took := time.Since(started)

		r.mu.Lock()
		task.in = true
		late := r.gaveUp
		if !late {
			r.timer.note(name, took, err)
			if err != nil {
				r.warnings = append(r.warnings, fmt.Sprintf("%s: %v", label, err))
			}
		}
		r.mu.Unlock()

		if late {
			r.v.lateErased(account, label, took, err)
			return
		}
		r.v.late.heard(account, took, err)
	}()
}

// wait is the file's wait on its accounts: until every one has answered, or
// for eraseGrace. What is still out then is left to finish on its own.
func (r *eraseRound) wait() {
	r.mu.Lock()
	none := len(r.waited) == 0
	r.mu.Unlock()
	if none {
		return
	}

	all := make(chan struct{})
	go func() { r.wg.Wait(); close(all) }()
	grace := time.NewTimer(eraseGrace)
	defer grace.Stop()

	select {
	case <-all:
		return
	case <-grace.C:
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.gaveUp = true
	for _, task := range r.waited {
		if task.in {
			continue
		}
		r.behind[task.name]++
		// The wait is what the delete spent on the account; how long the
		// erase really took goes in the late erases' own entry.
		r.timer.note(task.name, eraseGrace, nil)
		r.v.late.leave(task.account)
	}
}

// eraseLate runs an erase nothing waits for, on an account already known to
// be slow: queued behind the account's window, and given up unsent if the
// account has gone silent by the time its turn comes. It blocks only while
// the account's queue is full.
func (v *Vault) eraseLate(account *lateAccount, label string, erase func() error) {
	v.late.leave(account)
	account.slots <- struct{}{}
	go func() {
		account.gate <- struct{}{}
		var took time.Duration
		err := errAccountSilent
		if !v.late.silent(account) {
			started := time.Now()
			err = erase()
			took = time.Since(started)
		}
		<-account.gate
		<-account.slots
		v.lateErased(account, label, took, err)
	}()
}

// lateErased is the end of one erase that was left running.
func (v *Vault) lateErased(account *lateAccount, label string, took time.Duration, err error) {
	defer v.late.wg.Done()
	if tally := v.late.arrived(account, label, took, err); tally != nil {
		v.recordLateErases(tally)
	}
}

// recordLateErases writes what a spell of late erases came to into the
// activity log, or into the server's log if the vault has locked since.
func (v *Vault) recordLateErases(t *lateTally) {
	accounts := t.timer.Timings()
	names := make([]string, len(accounts))
	for i, a := range accounts {
		names[i] = a.Name
	}
	sort.Strings(names)

	entry := Activity{
		Kind:      ActivityErase,
		What:      fmt.Sprintf("%s left with %s", partsText(t.parts), strings.Join(names, ", ")),
		Outcome:   ActivityDone,
		StartedAt: t.started,
		TookMS:    time.Since(t.started).Milliseconds(),
		Files:     t.parts - t.left,
		Of:        t.parts,
		Notes:     t.notes,
		Accounts:  accounts,
	}
	if t.left == t.parts {
		entry.Outcome = ActivityFailed
		entry.Error = "none of them could be erased; they are stray parts now, which Vault settings → Stray parts finds"
	}
	if err := v.RecordActivity(entry); err != nil {
		log.Printf("erasing in the background: %d of %s erased (%v)", entry.Files, entry.What, err)
	}
}

// lateNotes says, a line an account, what a delete left erasing behind it.
func lateNotes(behind map[string]int) []string {
	names := make([]string, 0, len(behind))
	for name := range behind {
		names = append(names, name)
	}
	sort.Strings(names)
	notes := make([]string, 0, len(names))
	for _, name := range names {
		verb := "are"
		if behind[name] == 1 {
			verb = "is"
		}
		notes = append(notes, fmt.Sprintf(
			"%s is slow to answer: %s there %s still being erased, in the background. The activity log says how it ends",
			name, partsText(behind[name]), verb))
	}
	return notes
}

func partsText(n int) string {
	if n == 1 {
		return "1 part"
	}
	return fmt.Sprintf("%d parts", n)
}
