package login

import (
	"bytes"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/factorialhq/factor/ratelimit"
)

const (
	// LIMIT_FORM_MAX bounds a limited form's body, in bytes. The handler's own bound still applies under it.
	LIMIT_FORM_MAX = 16 << 10
	// LIMIT_NETWORK_FACTOR is how many times a Client or Posts rate a whole IPv6 /48 gets (ratelimit.Clients.Network):
	// one person can hold all of it, or it can be many customers of one provider
	LIMIT_NETWORK_FACTOR = 5
)

/*
LimitRates are the rates one kind of request is held to. A client is an IPv4 address or an IPv6 /64, its /48 getting
LIMIT_NETWORK_FACTOR times the rate, except with ClientEmail, where it's the /48. Keep ClientEmail under half of Email (a
Rate allows up to twice its Max), so that one client can't use up an email's posts and shut its owner out.
*/
type LimitRates struct {
	// Posts is per client and counts every request, whatever came of it
	Posts []ratelimit.Rate
	// Client is per client, ClientEmail per client and email together, Email per email from every client. They don't count
	// a request the app failed (5xx), and where signing in is the point (SignIn, OpenLink) count only one that didn't.
	Client      []ratelimit.Rate
	ClientEmail []ratelimit.Rate
	Email       []ratelimit.Rate
}

func (l LimitRates) lists() [][]ratelimit.Rate {
	return [][]ratelimit.Rate{l.Posts, l.Client, l.ClientEmail, l.Email}
}

// Limits' rates when it's given none. A client is often an office or a school, many people behind one address, which the
// rates per client leave room for.
var (
	DefaultSignUpRates = LimitRates{
		Client:      []ratelimit.Rate{{Max: 20, Per: time.Hour}, {Max: 50, Per: 24 * time.Hour}},
		ClientEmail: []ratelimit.Rate{{Max: 5, Per: time.Hour}},
		Email:       []ratelimit.Rate{{Max: 20, Per: time.Hour}},
	}
	DefaultLinkRates = LimitRates{
		Client:      []ratelimit.Rate{{Max: 60, Per: time.Hour}, {Max: 300, Per: 24 * time.Hour}},
		ClientEmail: []ratelimit.Rate{{Max: 6, Per: time.Hour}, {Max: 20, Per: 24 * time.Hour}},
		Email:       []ratelimit.Rate{{Max: 20, Per: time.Hour}, {Max: 60, Per: 24 * time.Hour}},
	}
	// no Email rate: refusing an email's right password too, whoever sends it, is the account's own decision (one kept
	// in the database outlives a restart), and should take more failures than one client gets here
	DefaultSignInRates = LimitRates{
		Posts:       []ratelimit.Rate{{Max: 100, Per: 5 * time.Minute}},
		Client:      []ratelimit.Rate{{Max: 30, Per: 15 * time.Minute}, {Max: 200, Per: 24 * time.Hour}},
		ClientEmail: []ratelimit.Rate{{Max: 10, Per: 15 * time.Minute}, {Max: 30, Per: 24 * time.Hour}},
	}
	// a link's token can't be guessed, so this only bounds the work
	DefaultOpenLinkRates = LimitRates{
		Posts:  []ratelimit.Rate{{Max: 100, Per: 5 * time.Minute}},
		Client: []ratelimit.Rate{{Max: 60, Per: 15 * time.Minute}},
	}
	DefaultProviderRates = LimitRates{Posts: []ratelimit.Rate{{Max: 200, Per: 5 * time.Minute}}}
)

/*
Limits holds signing up and in to rates per client and per email, so that nobody can have the app mail any number of
addresses, or guess passwords as fast as it answers. SignUp, LinkRequest, SignIn and OpenLink are middleware for the POST
of a form with an "email" field, Provider for an identity provider's routes. Each has counts of its own:

	limits := login.Limits{Limiter: ratelimit.New(), Clients: ratelimit.Clients{Proxies: proxies}, BaseURL: baseURL}
	r.With(limits.SignUp).Post("/signup", signup)
	r.With(limits.LinkRequest).Post("/login", links.Request)
	r.With(limits.OpenLink).Post(login.MAGIC_LINK_PATH, links.Consume)
	r.With(limits.SignIn).Post("/login/password", passwordLogin)
	r.With(limits.Provider).Get("/login/google", google.Start)

A request over a rate gets a 429 and never reaches the handler. The answer is the same whether or not the email has an
account. Counts are in memory, per instance (see ratelimit). Limiter and BaseURL are required.
*/
type Limits struct {
	// Limiter keeps the counts: one for the app
	Limiter *ratelimit.Limiter
	// Clients says which client a request came from. Its zero value trusts no proxy, so behind one every visitor is the
	// same client: set its Proxies there.
	Clients ratelimit.Clients
	// BaseURL is the app's origin. A post from another one is refused uncounted, or any site could use up the rates of
	// the people visiting it.
	BaseURL string
	// Refuse answers a request over a rate, which may be tried again after wait. Status 429 is its job, Retry-After is set
	// already. nil answers in plain text.
	Refuse func(w http.ResponseWriter, r *http.Request, wait time.Duration)

	// These replace the defaults (DefaultSignUpRates, ...), each as a whole
	SignUpRates   LimitRates
	LinkRates     LimitRates
	SignInRates   LimitRates
	OpenLinkRates LimitRates
	ProviderRates LimitRates
}

// SignUp limits the form that makes an account and mails its address
func (l Limits) SignUp(next http.Handler) http.Handler {
	return l.form("sign-up", l.rates(l.SignUpRates, DefaultSignUpRates), false, next)
}

// LinkRequest limits every form that mails a link to an account's address, to sign in, reset a password or activate:
// they share their counts
func (l Limits) LinkRequest(next http.Handler) http.Handler {
	return l.form("link request", l.rates(l.LinkRates, DefaultLinkRates), false, next)
}

// SignIn limits the form that signs in with a password. A try fails unless it sets the session cookie
// (Sessions.SetSessionCookie).
func (l Limits) SignIn(next http.Handler) http.Handler {
	return l.form("sign-in", l.rates(l.SignInRates, DefaultSignInRates), true, next)
}

// OpenLink limits every form that signs in with an emailed link: they share their counts, apart from SignIn's, as a link
// is the way back in after too many wrong passwords
func (l Limits) OpenLink(next http.Handler) http.Handler {
	return l.form("link sign-in", l.rates(l.OpenLinkRates, DefaultOpenLinkRates), true, next)
}

// Provider limits the routes of signing in with an identity provider (OIDC's Start and Callback), by Posts alone: they
// carry no form
func (l Limits) Provider(next http.Handler) http.Handler {
	rates := l.rates(l.ProviderRates, DefaultProviderRates)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, wait, ok := l.Limiter.Take(l.perClient("provider sign-in posts", rates.Posts, r)...); !ok {
			l.refuse(w, r, "provider sign-in", wait)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// rates are rates, or defaults when it has none, checked
func (l Limits) rates(rates LimitRates, defaults LimitRates) LimitRates {
	if l.Limiter == nil || l.BaseURL == "" {
		panic("login.Limits needs a Limiter and a BaseURL")
	}
	given := false
	for _, list := range rates.lists() {
		for _, rate := range list {
			if !rate.Valid() {
				panic("login.Limits: every rate needs a positive Max and Per")
			}
			given = true
		}
	}
	if !given {
		return defaults
	}
	return rates
}

// perClient holds r's client to rates, and its IPv6 /48 to LIMIT_NETWORK_FACTOR times them
func (l Limits) perClient(key string, rates []ratelimit.Rate, r *http.Request) []ratelimit.Check {
	client, network := l.Clients.Key(r), l.Clients.Network(r)
	checks := []ratelimit.Check{{Key: key + " " + client, Rates: rates}}
	if network != client {
		wide := make([]ratelimit.Rate, len(rates))
		for i, rate := range rates {
			wide[i] = ratelimit.Rate{Max: rate.Max * LIMIT_NETWORK_FACTOR, Per: rate.Per}
		}
		checks = append(checks, ratelimit.Check{Key: key + " " + network, Rates: wide})
	}
	return checks
}

/*
form limits the POST of a form. With failures, rates but Posts count only a try that didn't sign in. ClientEmail and Email
are taken before the handler runs and given back after, so parallel guesses can't outrun them. Client is counted after
instead, or an office signing in all at once would be refused with nobody failing: until then, Posts bounds the tries.
*/
func (l Limits) form(kind string, rates LimitRates, failures bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != strings.TrimRight(l.BaseURL, "/") {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Submit the form from the app's own page.", http.StatusForbidden)
			return
		}
		// read here for its email, and handed on unread
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, LIMIT_FORM_MAX))
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "Invalid form.", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		form, _ := url.ParseQuery(string(body)) // what it can't read, the handler refuses

		posts := l.perClient(kind+" posts", rates.Posts, r)
		client := l.perClient(kind+" client", rates.Client, r)
		var refundable []ratelimit.Check
		if email := strings.ToLower(strings.TrimSpace(form.Get("email"))); email != "" {
			refundable = append(refundable,
				ratelimit.Check{Key: kind + " client " + l.Clients.Network(r) + " email " + email, Rates: rates.ClientEmail},
				ratelimit.Check{Key: kind + " email " + email, Rates: rates.Email})
		}
		if !failures {
			refundable = append(refundable, client...)
		} else if wait, ok := l.Limiter.Peek(client...); !ok {
			l.refuse(w, r, kind, wait)
			return
		}
		// refundable first: a post refused by it isn't one the handler works on, so Posts needn't count it
		taken, wait, ok := l.Limiter.Take(refundable...)
		if !ok {
			l.refuse(w, r, kind, wait)
			return
		}
		if _, wait, ok := l.Limiter.Take(posts...); !ok {
			taken.Refund()
			l.refuse(w, r, kind, wait)
			return
		}

		answer := &answerWriter{ResponseWriter: w}
		next.ServeHTTP(answer, r)
		if answer.status >= http.StatusInternalServerError || failures && signedIn(w.Header()) {
			taken.Refund()
		} else if failures {
			l.Limiter.Count(client...)
		}
	})
}

func (l Limits) refuse(w http.ResponseWriter, r *http.Request, kind string, wait time.Duration) {
	// a proxy's address here means Clients.Proxies lacks it, and every visitor shares its rate
	log.Printf("%s limit: refused client %s for %s", kind, l.Clients.Key(r), wait.Round(time.Second))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	if l.Refuse != nil {
		l.Refuse(w, r, wait)
		return
	}
	http.Error(w, "Too many attempts. Try again later.", http.StatusTooManyRequests)
}

// signedIn is whether an answer with header h set a session cookie, rather than cleared one or set none
func signedIn(h http.Header) bool {
	for _, line := range h.Values("Set-Cookie") {
		if cookie, err := http.ParseSetCookie(line); err == nil && cookie.Name == SESSION_COOKIE && cookie.Value != "" {
			return true
		}
	}
	return false
}

// answerWriter keeps the status answered
type answerWriter struct {
	http.ResponseWriter
	status int
}

func (w *answerWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
