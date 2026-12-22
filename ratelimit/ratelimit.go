/*
Package ratelimit limits how often something happens per key: a Limiter counts in memory, and Clients says which client a
request came from, behind proxies too, for a key a client can't change at will.

The counts are one process's: several instances each allow the whole rate, and a restart forgets them. That suits slowing
down abuse. A limit that must hold exactly belongs in the database.
*/
package ratelimit

import (
	"crypto/sha256"
	"fmt"
	"sync"
	"time"
)

const (
	// maxEntries bounds a Limiter's memory, at around 100 bytes each
	maxEntries = 200_000
	// sweepInterval is how often a Limiter drops entries that no longer hold anything back
	sweepInterval = time.Minute
)

// Rate allows Max at once, then one more each Per/Max: at most twice Max in any Per. Both must be positive.
type Rate struct {
	Max int
	Per time.Duration
}

// Valid is whether r is a rate Take accepts
func (r Rate) Valid() bool { return r.Max > 0 && r.Per/time.Duration(max(r.Max, 1)) > 0 }

// Check is one key and every rate it's held to
type Check struct {
	Key   string
	Rates []Rate
}

type entryKey [sha256.Size]byte

// Limiter counts per key and rate, and is safe for concurrent use. Make one with New.
type Limiter struct {
	now func() time.Time

	mu sync.Mutex
	// when each key's rate is back to all of its Max (GCRA's theoretical arrival time). Keys are hashed, so an entry is
	// one size whatever a client sends, and holds no email address.
	full  map[entryKey]time.Time
	swept time.Time
}

func New() *Limiter {
	return &Limiter{now: time.Now, full: map[entryKey]time.Time{}}
}

// Taken is what one allowed Take counted
type Taken struct {
	limiter *Limiter
	steps   map[entryKey]time.Duration
}

// claim is what one try takes of a rate: step of the time it has until full, per
type claim struct {
	step, per time.Duration
}

// claimsOf is every rate of checks by its entry. It panics on a Rate that isn't Valid.
func claimsOf(checks []Check) map[entryKey]claim {
	claims := map[entryKey]claim{}
	for _, check := range checks {
		for _, rate := range check.Rates {
			if !rate.Valid() {
				panic(fmt.Sprintf("ratelimit: invalid rate %+v", rate))
			}
			key := entryKey(sha256.Sum256(fmt.Appendf(nil, "%d/%d %s", rate.Max, rate.Per, check.Key)))
			claims[key] = claim{rate.Per / time.Duration(rate.Max), rate.Per}
		}
	}
	return claims
}

// next is each claim's entry once one more is counted, and how long until all of them would allow it, 0 for now
func (l *Limiter) next(claims map[entryKey]claim) (next map[entryKey]time.Time, wait time.Duration) {
	now := l.now()
	l.sweep(now)
	next = make(map[entryKey]time.Time, len(claims))
	for key, c := range claims {
		from := l.full[key]
		if from.Before(now) {
			from = now
		}
		next[key] = from.Add(c.step)
		wait = max(wait, next[key].Sub(now)-c.per)
	}
	return next, wait
}

/*
Take counts one against every rate of every check and returns ok, or, when any of them is used up, counts nothing and
returns how long until all of them would allow it. So a client over its own rate doesn't use up a rate it shares with
others. It panics on a Rate that isn't Valid.
*/
func (l *Limiter) Take(checks ...Check) (taken Taken, wait time.Duration, ok bool) {
	claims := claimsOf(checks)
	l.mu.Lock()
	defer l.mu.Unlock()
	next, wait := l.next(claims)
	if wait > 0 {
		return Taken{}, wait, false
	}
	taken = Taken{limiter: l, steps: make(map[entryKey]time.Duration, len(claims))}
	for key, at := range next {
		l.set(key, at)
		taken.steps[key] = claims[key].step
	}
	return taken, 0, true
}

// Peek is what Take would answer, counting nothing. With Count it limits what's known to count only once it's done:
// everything under way at once gets past Peek, so something else must bound that.
func (l *Limiter) Peek(checks ...Check) (wait time.Duration, ok bool) {
	claims := claimsOf(checks)
	l.mu.Lock()
	defer l.mu.Unlock()
	_, wait = l.next(claims)
	return wait, wait <= 0
}

// Count counts one against every rate of every check, used up or not
func (l *Limiter) Count(checks ...Check) {
	claims := claimsOf(checks)
	l.mu.Lock()
	defer l.mu.Unlock()
	next, _ := l.next(claims)
	for key, at := range next {
		l.set(key, at)
	}
}

// Refund gives back what t counted, for something that turned out not to count. Call it once at most.
func (t Taken) Refund() {
	if t.limiter == nil {
		return
	}
	t.limiter.mu.Lock()
	defer t.limiter.mu.Unlock()
	for key, step := range t.steps {
		if at, ok := t.limiter.full[key]; ok {
			t.limiter.full[key] = at.Add(-step)
		}
	}
}

// set stores key's entry, dropping an arbitrary other one when full: under a flood from that many clients, forgetting
// one's count beats growing without bound or refusing everyone
func (l *Limiter) set(key entryKey, at time.Time) {
	if _, ok := l.full[key]; !ok && len(l.full) >= maxEntries {
		for other := range l.full {
			delete(l.full, other)
			break
		}
	}
	l.full[key] = at
}

func (l *Limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < sweepInterval {
		return
	}
	l.swept = now
	for key, at := range l.full {
		if !at.After(now) {
			delete(l.full, key)
		}
	}
}
