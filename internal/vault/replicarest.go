package vault

import (
	"sort"
	"time"
)

// Replication clouds that are not taking writes.
//
// A replica cut k-of-n is readable on k, so one cloud refusing is no reason
// to stop making replicas: the others take their shards, the replica is kept
// a shard short, and the shard is put on later (replicatopup.go). What that
// needs is somewhere to remember that a cloud is refusing — otherwise every
// file sends it a shard to find out, and every file waits out its failure.
//
// accountRests is that memory, and nothing more: a count of writes refused in
// a row per account, and, once the count reaches replicaRestStrikes, a time
// before which the account is left out. The contract:
//
//   - failed counts one refused write. The strike that reaches the limit, and
//     every one after it, starts a rest of replicaRestFor from that moment.
//   - succeeded forgets the account entirely: one write taken is a cloud that
//     is back.
//   - resting names the accounts being left out at a given moment, each with
//     the reason it last gave. An account whose rest has run out is not in
//     it, and its strikes are kept — so the next write is the probe, and one
//     more refusal rests it again at once rather than after three.
//
// It holds no lock of its own; the worker keeps it under replicateMu. It is
// never persisted: a restart is as good a moment as any to ask again.
type accountRests struct {
	accounts map[string]*accountRest
}

type accountRest struct {
	strikes int
	until   time.Time
	reason  string
}

const (
	// replicaRestStrikes is how many writes in a row an account refuses
	// before it is rested. More than one, because a single upload failing is
	// ordinary on a cloud that is otherwise fine, and resting on it would
	// send every file past that cloud for the sake of one.
	replicaRestStrikes = 3

	// replicaRestFor is how long a rested account is left out before a write
	// is tried on it again.
	replicaRestFor = 10 * time.Minute
)

// failed records one write the account refused, at now, and why.
func (r *accountRests) failed(id, reason string, now time.Time) {
	if r.accounts == nil {
		r.accounts = map[string]*accountRest{}
	}
	a := r.accounts[id]
	if a == nil {
		a = &accountRest{}
		r.accounts[id] = a
	}
	a.strikes++
	a.reason = reason
	if a.strikes >= replicaRestStrikes {
		a.until = now.Add(replicaRestFor)
	}
}

// succeeded records a write the account took.
func (r *accountRests) succeeded(id string) {
	delete(r.accounts, id)
}

// resting is the accounts being left out at now, by ID, with the reason each
// last gave. Nil when there are none.
func (r *accountRests) resting(now time.Time) map[string]string {
	var out map[string]string
	for id, a := range r.accounts {
		if now.Before(a.until) {
			if out == nil {
				out = map[string]string{}
			}
			out[id] = a.reason
		}
	}
	return out
}

// wakes is when the first rest in force at now runs out, and false when no
// account is resting.
func (r *accountRests) wakes(now time.Time) (time.Time, bool) {
	var first time.Time
	for _, a := range r.accounts {
		if now.Before(a.until) && (first.IsZero() || a.until.Before(first)) {
			first = a.until
		}
	}
	return first, !first.IsZero()
}

// ReplicaRest is one replication cloud being left out for now, as a status
// reports it.
type ReplicaRest struct {
	AccountID string    `json:"account_id"`
	Reason    string    `json:"reason"`
	Until     time.Time `json:"until"`
}

// list is resting as a status carries it, in account order so two calls
// read the same.
func (r *accountRests) list(now time.Time) []ReplicaRest {
	var out []ReplicaRest
	for id, a := range r.accounts {
		if now.Before(a.until) {
			out = append(out, ReplicaRest{AccountID: id, Reason: a.reason, Until: a.until})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AccountID < out[j].AccountID })
	return out
}

// reset forgets everything, for a policy that has just been set again.
func (r *accountRests) reset() { r.accounts = nil }
