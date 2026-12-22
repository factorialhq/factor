package ratelimit

import (
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newLimiter is a Limiter on a clock the test moves
func newLimiter() (*Limiter, *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := New()
	l.now = func() time.Time { return now }
	return l, &now
}

func take(l *Limiter, key string, rates ...Rate) (time.Duration, bool) {
	_, wait, ok := l.Take(Check{Key: key, Rates: rates})
	return wait, ok
}

// Max at once, then one each Per/Max, and all of Max again after Per; other keys are untouched
func TestTake(t *testing.T) {
	t.Parallel()
	l, now := newLimiter()
	rate := Rate{Max: 3, Per: 30 * time.Second}
	for i := range 3 {
		if _, ok := take(l, "a", rate); !ok {
			t.Fatalf("want take %d allowed", i)
		}
	}
	if wait, ok := take(l, "a", rate); ok || wait != 10*time.Second {
		t.Fatalf("want 10s to wait, got %s %v", wait, ok)
	}
	if _, ok := take(l, "b", rate); !ok {
		t.Fatal("want another key allowed")
	}
	*now = now.Add(10*time.Second - 1)
	if _, ok := take(l, "a", rate); ok {
		t.Fatal("want it refused until the wait is over")
	}
	*now = now.Add(1)
	if _, ok := take(l, "a", rate); !ok {
		t.Fatal("want one allowed after the wait, refusals not counted")
	}
	if _, ok := take(l, "a", rate); ok {
		t.Fatal("want only one allowed after the wait")
	}
	*now = now.Add(30 * time.Second)
	for i := range 3 {
		if _, ok := take(l, "a", rate); !ok {
			t.Fatalf("want take %d allowed after Per", i)
		}
	}
}

// a refusal by one rate counts against none, and says the longest wait
func TestTakeAllOrNothing(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter()
	own, shared := Rate{Max: 1, Per: time.Hour}, Rate{Max: 2, Per: time.Minute}
	both := func(client string) (time.Duration, bool) {
		_, wait, ok := l.Take(Check{client, []Rate{own}}, Check{"shared", []Rate{shared}})
		return wait, ok
	}
	if _, ok := both("a"); !ok {
		t.Fatal("want the first allowed")
	}
	for range 5 {
		if wait, ok := both("a"); ok || wait != time.Hour {
			t.Fatalf("want an hour to wait, got %s %v", wait, ok)
		}
	}
	if _, ok := both("b"); !ok {
		t.Fatal("want a's refusals not to use up the shared rate")
	}
	if wait, ok := both("c"); ok || wait != 30*time.Second {
		t.Fatalf("want the shared rate used up, got %s %v", wait, ok)
	}
}

func TestRefund(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter()
	rate := Rate{Max: 2, Per: time.Minute}
	for range 10 {
		taken, _, ok := l.Take(Check{"a", []Rate{rate}})
		if !ok {
			t.Fatal("want refunded takes not to count")
		}
		taken.Refund()
	}
	take(l, "a", rate)
	take(l, "a", rate)
	taken, _, ok := l.Take(Check{"a", []Rate{rate}})
	if ok {
		t.Fatal("want the rate used up")
	}
	taken.Refund()
	if _, ok := take(l, "a", rate); ok {
		t.Fatal("want refunding a refusal to give nothing back")
	}
}

// Peek counts nothing, and Count counts past the rate
func TestPeekAndCount(t *testing.T) {
	t.Parallel()
	l, _ := newLimiter()
	check := Check{"a", []Rate{{Max: 2, Per: time.Minute}}}
	for range 5 {
		if _, ok := l.Peek(check); !ok {
			t.Fatal("want peeking not to count")
		}
	}
	for range 3 {
		l.Count(check)
	}
	if wait, ok := l.Peek(check); ok || wait != time.Minute {
		t.Fatalf("want a minute to wait after one too many, got %s %v", wait, ok)
	}
}

// memory stays bounded: finished entries go, and a flood of keys replaces entries rather than adding to them
func TestEntriesBounded(t *testing.T) {
	t.Parallel()
	l, now := newLimiter()
	rate := Rate{Max: 1, Per: time.Hour}
	for i := range maxEntries + 100 {
		take(l, strconv.Itoa(i), rate)
	}
	if len(l.full) != maxEntries {
		t.Fatalf("want %d entries, got %d", maxEntries, len(l.full))
	}
	*now = now.Add(2 * time.Hour)
	take(l, "a", rate)
	if len(l.full) != 1 {
		t.Fatalf("want finished entries swept, got %d", len(l.full))
	}
}

func TestTakeConcurrent(t *testing.T) {
	t.Parallel()
	l := New()
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if _, ok := take(l, "a", Rate{Max: 20, Per: time.Hour}); ok {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := allowed.Load(); n != 20 {
		t.Fatalf("want 20 allowed, got %d", n)
	}
}

// the client is the last address in X-Forwarded-For that isn't a trusted proxy, and only when a trusted proxy connected
func TestClients(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		proxies   string
		remote    string
		forwarded []string
		want      string
	}{
		{"direct", "private", "203.0.113.7:1234", nil, "203.0.113.7"},
		{"direct, forged header", "private", "203.0.113.7:1234", []string{"198.51.100.1"}, "203.0.113.7"},
		{"no proxy trusted", "none", "10.0.0.2:1234", []string{"198.51.100.1"}, "10.0.0.2"},
		{"behind a proxy", "private", "10.0.0.2:1234", []string{"198.51.100.1"}, "198.51.100.1"},
		{"behind a proxy, forged start", "private", "10.0.0.2:1234", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"forged private start", "private", "10.0.0.2:1234", []string{"10.9.9.9, 198.51.100.1"}, "198.51.100.1"},
		{"forged in a line of its own", "private", "10.0.0.2:1234", []string{"1.2.3.4", "198.51.100.1"}, "198.51.100.1"},
		{"two proxies", "private", "127.0.0.1:1234", []string{"1.2.3.4, 198.51.100.1, 10.0.0.3"}, "198.51.100.1"},
		{"a CDN not trusted", "private", "127.0.0.1:1234", []string{"198.51.100.1, 192.0.2.5"}, "192.0.2.5"},
		{"a CDN trusted", "private, 192.0.2.0/24", "127.0.0.1:1234", []string{"1.2.3.4, 198.51.100.1, 192.0.2.5"}, "198.51.100.1"},
		{"a proxy without the header", "private", "10.0.0.2:1234", nil, "10.0.0.2"},
		{"garbage", "private", "10.0.0.2:1234", []string{"198.51.100.1, unknown"}, "10.0.0.2"},
		{"with ports", "private", "[::1]:1234", []string{"198.51.100.1:5678"}, "198.51.100.1"},
		{"IPv4 in IPv6 form", "10.0.0.2", "[::ffff:10.0.0.2]:1234", []string{"::ffff:198.51.100.1"}, "198.51.100.1"},
		{"IPv6 by /64", "private", "[2001:db8:1:2:3:4:5:6]:1234", nil, "2001:db8:1:2::/64"},
		{"IPv6 behind a proxy", "private", "10.0.0.2:1234", []string{"[2001:db8:1:2::9]:80"}, "2001:db8:1:2::/64"},
		{"Unix socket", "private", "@", []string{"198.51.100.1"}, "invalid IP"},
	} {
		proxies, err := ParseProxies(c.proxies)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		for _, line := range c.forwarded {
			r.Header.Add("X-Forwarded-For", line)
		}
		if got := (Clients{proxies}).Key(r); got != c.want {
			t.Errorf("%s: want %s, got %s", c.name, c.want, got)
		}
	}
}

// an IPv6 client's Network is its /48; an IPv4 one's is its address, as Key
func TestClientsNetwork(t *testing.T) {
	t.Parallel()
	for remote, want := range map[string]string{"[2001:db8:1:2::9]:80": "2001:db8:1::/48", "192.0.2.1:80": "192.0.2.1"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if got := (Clients{}).Network(r); got != want {
			t.Errorf("%s: want %s, got %s", remote, want, got)
		}
	}
}

func TestParseProxies(t *testing.T) {
	t.Parallel()
	for setting, n := range map[string]int{
		"": len(PrivateNetworks), "private": len(PrivateNetworks), " none ": 0, "192.0.2.1": 1, "192.0.2.0/24,2001:db8::/32": 2,
		"private, 192.0.2.7/24": len(PrivateNetworks) + 1,
	} {
		if proxies, err := ParseProxies(setting); err != nil || len(proxies) != n {
			t.Errorf("%q: want %d ranges, got %v %v", setting, n, proxies, err)
		}
	}
	for _, setting := range []string{"proxy.example.com", "none,192.0.2.1", "192.0.2.1,", "192.0.2.0/33", "::ffff:10.0.0.0/104", "fe80::1%eth0"} {
		if proxies, err := ParseProxies(setting); err == nil {
			t.Errorf("%q: want an error, got %v", setting, proxies)
		}
	}
}
