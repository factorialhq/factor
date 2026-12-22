package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/idp"
	"github.com/factorialhq/factor/auth/login"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/server"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

/*
Sign-in and signup with Google, through pkg/auth's OIDC flow with Google's rules for which emails it vouches for
(idp: Gmail and Workspace addresses, verified). Mounted only when config.GoogleConfigured. The first Google sign-in for
an email without a user signs up: in its one transaction it adds the user, active, as Google vouched for the email, a
personal org and their owner membership there (createPersonalOrg, as Signup), and starts the login session. A later one
signs in to the same user. An email that already has a user, from a password signup or otherwise, signs in to it while
it's active, and is refused while it isn't: a password signup proves nothing about the email, and activating it must
replace its password first (Signup), so Google signing in to it would hand the email's owner an account whose password
someone else may know. resolveScope then works in the user's org, as after a password sign-in.
*/

const (
	R_GOOGLE_LOGIN    = "/login/google"
	R_GOOGLE_CALLBACK = "/login/google/callback"

	// GOOGLE_PROVIDER names Google sign-in in the failure log and the sign-in page's error (login.Error.Provider)
	GOOGLE_PROVIDER = "Google"
	// GOOGLE_DISCOVERY_TIMEOUT bounds finding Google's endpoints, on the first Google sign-in since the app started
	GOOGLE_DISCOVERY_TIMEOUT = 10 * time.Second

	MESSAGE_GOOGLE_UNAVAILABLE = "Signing in with Google isn't available right now. Try again in a moment, or sign in another way."
)

// googleRefused is what the sign-in page says to a Google sign-in refused for email, "" when Google sent none
func googleRefused(email string) string {
	if email == "" {
		return "Google didn't send an email address, so it can't sign you in."
	}
	return fmt.Sprintf("Google can't sign you in as %s: either an account with that email exists but isn't active yet, "+
		"so activate it first, or it isn't a Gmail or Google Workspace address, the only ones Google can vouch for.", email)
}

/*
GoogleStore is pkg/auth's Postgres store whose LoginSessionCreate, for an email without a user, first adds that user,
active, with their personal org (createPersonalOrg), in the same transaction. Only for an email an identity provider
vouched for: the Sessions Google sign-in uses, never magic links' or passwords'.
*/
type GoogleStore struct {
	auth.Postgres
}

func (g GoogleStore) LoginSessionCreate(session psql.Session, key string, email string, timeout time.Duration) (auth.User, error) {
	user, err := g.Postgres.LoginSessionCreate(session, key, email, timeout)
	if !errors.Is(err, auth.ErrNoUserWithEmail) {
		// signed in, or refused: auth.ErrUserInactive for an inactive user with that email
		return user, err
	}
	tx, ok := session.Querier().(pgx.Tx)
	if !ok {
		return auth.User{}, errors.New("google signup outside a transaction")
	}
	// users start active: Google vouched for the email. In a savepoint, as another sign-in or signup may be adding the same
	// email: the insert waits for it, then fails when it commits, and the user it added is the one to sign in to
	users, err := func() ([]auth.User, error) {
		savepoint, err := tx.Begin(session.Context())
		if err != nil {
			return nil, err
		}
		users, err := g.Postgres.UsersCreate(Session{ctx: session.Context(), tx: savepoint}, []auth.UserCreate{{Email: email}})
		if err != nil {
			return nil, errors.Join(err, savepoint.Rollback(session.Context()))
		}
		return users, savepoint.Commit(session.Context())
	}()
	if err != nil && !emailTaken(err) {
		return auth.User{}, err
	}
	if err == nil {
		if _, err := createPersonalOrg(Session{ctx: session.Context(), tx: tx}, users[0]); err != nil {
			return auth.User{}, err
		}
	}
	return g.Postgres.LoginSessionCreate(session, key, email, timeout)
}

// googleProvider is Google as pkg/auth's OIDC flow takes it
func (a *App) googleProvider() server.OidcProvider {
	issuer := a.Cfg.GoogleIssuer
	if issuer == "" {
		issuer = idp.GOOGLE_ISSUER
	}
	return server.OidcProvider{
		ProviderName: GOOGLE_PROVIDER, ProviderUrl: issuer, ClientId: a.Cfg.GoogleClientId, ClientSecret: a.Cfg.GoogleClientSecret,
		RedirectUrl: a.Cfg.BaseUrl + R_GOOGLE_CALLBACK, LoginUrlPath: R_GOOGLE_LOGIN, RedirectUrlPath: R_GOOGLE_CALLBACK,
	}
}

// loginProviders are the OIDC providers mounted, for login.Error.Message
func (a *App) loginProviders() server.Config {
	if !a.Cfg.GoogleConfigured() {
		return server.Config{}
	}
	return server.Config{Oidc: []server.OidcProvider{a.googleProvider()}}
}

// googleLogin is Google's OIDC flow, built on the first request that needs it: finding Google's endpoints takes the
// network, which starting the app shouldn't wait for or fail on. Requests arriving meanwhile share that try, so a slow
// provider holds each for GOOGLE_DISCOVERY_TIMEOUT at most, not one after another. The request after a failed try starts
// another.
type googleLogin struct {
	app *App
	// mu guards the rest, never held over the network
	mu   sync.Mutex
	oidc *login.OIDC
	// try is the one under way, nil for none
	try *googleTry
}

// googleTry is one try at finding Google's endpoints: oidc or err is set once done is closed
type googleTry struct {
	done chan struct{}
	oidc *login.OIDC
	err  error
}

// mountGoogleLogin mounts sign-in and signup with Google, when it's configured
func (a *App) mountGoogleLogin(r chi.Router, limits login.Limits) {
	if !a.Cfg.GoogleConfigured() {
		return
	}
	g := &googleLogin{app: a}
	r.With(limits.Provider).Get(R_GOOGLE_LOGIN, g.handle((*login.OIDC).Start))
	r.With(limits.Provider).Get(R_GOOGLE_CALLBACK, g.handle((*login.OIDC).Callback))
}

// handle runs step of the flow, or answers 503 while Google's endpoints can't be found
func (g *googleLogin) handle(step func(*login.OIDC, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		o, err := g.get(r.Context())
		if err != nil {
			log.Printf("%s login: finding the provider: %v", GOOGLE_PROVIDER, err)
			w.Header().Set("Cache-Control", "no-store")
			g.app.writeError(w, r, false, http.StatusServiceUnavailable, MESSAGE_GOOGLE_UNAVAILABLE)
			return
		}
		step(o, w, r)
	}
}

// get is the flow, waiting for the try under way, or a new one, until ctx is done
func (g *googleLogin) get(ctx context.Context) (*login.OIDC, error) {
	g.mu.Lock()
	if g.oidc != nil {
		defer g.mu.Unlock()
		return g.oidc, nil
	}
	try := g.try
	if try == nil {
		try = &googleTry{done: make(chan struct{})}
		g.try = try
		// not this request's: others wait for it too
		go g.discover(try)
	}
	g.mu.Unlock()
	select {
	case <-try.done:
		return try.oidc, try.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (g *googleLogin) discover(try *googleTry) {
	ctx, cancel := context.WithTimeout(context.Background(), GOOGLE_DISCOVERY_TIMEOUT)
	defer cancel()
	sessions := g.app.sessions
	sessions.Store = GoogleStore{}
	try.oidc, try.err = login.NewOIDC(ctx, g.app.googleProvider(), sessions, nil)
	g.mu.Lock()
	g.try = nil
	if try.err == nil {
		g.oidc = try.oidc
	}
	g.mu.Unlock()
	close(try.done)
}

// googleButton starts signing in, or up, with Google, going on to next after: label on its button. Nothing when Google
// isn't configured.
func (a *App) googleButton(next string, label string) Node {
	if !a.Cfg.GoogleConfigured() {
		return nil
	}
	var nextInput Node
	if next != "" {
		nextInput = Input(Type("hidden"), Name("next"), Value(next))
	}
	return FormEl(Method("get"), Action(R_GOOGLE_LOGIN), nextInput, Button(Type("submit"), Text(label)))
}
