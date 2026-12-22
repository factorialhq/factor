package login

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factorialhq/factor/ratelimit"
)

const limitsBase = "https://app.example"

// limitedPost posts a form with email from client through handler
func limitedPost(handler http.Handler, client string, email string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(url.Values{"email": {email}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", limitsBase)
	r.RemoteAddr = net.JoinHostPort(client, "1234")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// posts posts n times and returns how many got through
func posts(handler http.Handler, n int, client func(int) string, email func(int) string) int {
	through := 0
	for i := range n {
		if limitedPost(handler, client(i), email(i)).Code != http.StatusTooManyRequests {
			through++
		}
	}
	return through
}

func same(s string) func(int) string { return func(int) string { return s } }

func numberedEmail(i int) string { return fmt.Sprintf("user%d@example.com", i) }

func numberedClient(i int) string { return fmt.Sprintf("198.51.100.%d", i) }

func testLimits() Limits {
	hour := func(max int) []ratelimit.Rate { return []ratelimit.Rate{{Max: max, Per: time.Hour}} }
	rates := LimitRates{Client: hour(6), ClientEmail: hour(2), Email: hour(5)}
	return Limits{Limiter: ratelimit.New(), BaseURL: limitsBase + "/", SignUpRates: rates, LinkRates: rates, SignInRates: rates}
}

// each rate holds on its own, an email is the same whatever its case, and the kinds don't share counts
func TestLimitsRates(t *testing.T) {
	t.Parallel()
	limits := testLimits()
	seen := ""
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		seen = r.PostForm.Get("email")
	})
	signUp, link := limits.SignUp(inner), limits.LinkRequest(inner)

	if n := posts(signUp, 10, same("192.0.2.1"), numberedEmail); n != 6 {
		t.Fatalf("want one client held to 6 whatever the email, got %d", n)
	}
	if seen != "user5@example.com" {
		t.Fatalf("want the handler to read the form, got %q", seen)
	}
	if n := posts(link, 10, same("192.0.2.1"), func(i int) string { return []string{"a@example.com", " A@Example.com "}[i%2] }); n != 2 {
		t.Fatalf("want one client held to 2 for one email, sign-ups not counted, got %d", n)
	}
	if n := posts(link, 10, numberedClient, same("b@example.com")); n != 5 {
		t.Fatalf("want one email held to 5 whatever the client, got %d", n)
	}
	if w := limitedPost(limits.LinkRequest(inner), "192.0.2.9", "b@example.com"); w.Code != http.StatusTooManyRequests ||
		w.Header().Get("Retry-After") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("want a 429 saying when to retry, counts shared between forms of a kind, got %d %v", w.Code, w.Header())
	}
}

// a sign-in counts only when it fails: signing in, and an error of the app's own, give the try back
func TestLimitsSignIn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		inner   http.HandlerFunc
		through int
	}{
		"failed":     {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/login", http.StatusSeeOther) }, 2},
		"signed in":  {func(w http.ResponseWriter, r *http.Request) { Sessions{}.SetSessionCookie(w, "key") }, 10},
		"signed out": {func(w http.ResponseWriter, r *http.Request) { Sessions{}.clearCookie(w, SESSION_COOKIE, "/") }, 2},
		"error":      {func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) }, 10},
	} {
		if n := posts(testLimits().SignIn(c.inner), 10, same("192.0.2.1"), same("a@example.com")); n != c.through {
			t.Errorf("%s: want %d through, got %d", name, c.through, n)
		}
	}
}

// a sign-up or link request the app failed gives the try back too
func TestLimitsErrorUncounted(t *testing.T) {
	t.Parallel()
	limits := testLimits()
	busy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", http.StatusServiceUnavailable) })
	for name, handler := range map[string]http.Handler{"sign-up": limits.SignUp(busy), "link": limits.LinkRequest(busy)} {
		if n := posts(handler, 20, same("192.0.2.1"), same("a@example.com")); n != 20 {
			t.Errorf("%s: want every try through, got %d", name, n)
		}
	}
}

// many people behind one address signing in at the same moment all get in, though more than Client allows failing
func TestLimitsSignInTogether(t *testing.T) {
	t.Parallel()
	limits := Limits{Limiter: ratelimit.New(), BaseURL: limitsBase}
	const people = 40
	var arrived, done sync.WaitGroup
	arrived.Add(people)
	handler := limits.SignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived.Done()
		arrived.Wait() // all under way at once
		Sessions{}.SetSessionCookie(w, "key")
	}))
	refused := make(chan int, people)
	for i := range people {
		done.Go(func() {
			if code := limitedPost(handler, "192.0.2.1", numberedEmail(i)).Code; code == http.StatusTooManyRequests {
				refused <- i
				arrived.Done()
			}
		})
	}
	done.Wait()
	if len(refused) != 0 {
		t.Fatalf("want everyone in, got %d refused", len(refused))
	}
}

// signing in over and over is bounded by Posts, and so are a provider's routes
func TestLimitsPosts(t *testing.T) {
	t.Parallel()
	limits := testLimits()
	limits.SignInRates.Posts = []ratelimit.Rate{{Max: 7, Per: time.Hour}}
	limits.ProviderRates.Posts = []ratelimit.Rate{{Max: 3, Per: time.Hour}}
	signIn := limits.SignIn(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { Sessions{}.SetSessionCookie(w, "key") }))
	if n := posts(signIn, 10, same("192.0.2.1"), same("a@example.com")); n != 7 {
		t.Fatalf("want 7 sign-ins through, got %d", n)
	}
	provider := limits.Provider(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	if n := posts(provider, 10, same("192.0.2.1"), same("")); n != 3 {
		t.Fatalf("want 3 provider requests through, got %d", n)
	}
}

// moving around a /48 gets an IPv6 client no more tries at one email, and LIMIT_NETWORK_FACTOR times the rate overall
func TestLimitsIPv6(t *testing.T) {
	t.Parallel()
	limits := testLimits()
	inner := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	address := func(i int) string { return fmt.Sprintf("2001:db8:1:%x::1", i) }
	if n := posts(limits.LinkRequest(inner), 20, address, same("a@example.com")); n != 2 {
		t.Fatalf("want 2 through for one email, got %d", n)
	}
	if n := posts(limits.SignUp(inner), 100, address, numberedEmail); n != 6*LIMIT_NETWORK_FACTOR {
		t.Fatalf("want %d through, got %d", 6*LIMIT_NETWORK_FACTOR, n)
	}
}

// another site's post, and one too big, are refused without counting
func TestLimitsUncounted(t *testing.T) {
	t.Parallel()
	handler := testLimits().SignUp(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for range 10 {
		for body, origin := range map[string]string{"email=a@example.com": "https://elsewhere.example", "email=" + strings.Repeat("a", LIMIT_FORM_MAX): limitsBase} {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("Origin", origin)
			r.RemoteAddr = "192.0.2.1:1234"
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
				t.Fatalf("want it refused, got %d", w.Code)
			}
		}
	}
	if w := limitedPost(handler, "192.0.2.1", "a@example.com"); w.Code != http.StatusOK {
		t.Fatalf("want the client's own post through, got %d", w.Code)
	}
}

// at the defaults, one client can't use up an email's rate, which would shut its owner out
func TestLimitsDefaultsLeaveOwnerIn(t *testing.T) {
	t.Parallel()
	for name, rates := range map[string]LimitRates{"sign-up": DefaultSignUpRates, "link": DefaultLinkRates} {
		for _, email := range rates.Email {
			ok := false
			for _, own := range rates.ClientEmail {
				ok = ok || own.Per == email.Per && 2*own.Max < email.Max
			}
			if !ok {
				t.Errorf("%s: one client can use up %+v", name, email)
			}
		}
	}
}
