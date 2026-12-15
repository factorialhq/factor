package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/factorialhq/factor/auth/idp"
	"github.com/factorialhq/factor/server"
	"log"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OAUTH_STATE_COOKIE holds an OIDC sign-in's state through the trip to the provider.
const OAUTH_STATE_COOKIE = "oauth_state"

// OAUTH_STATE_TTL covers one trip through the provider's sign-in; the callback clears it sooner.
const OAUTH_STATE_TTL = 10 * time.Minute

// OIDC signs browsers in with one OIDC provider: Start sends them to it, Callback starts their login session for the
// email its ID token vouches for (see idp), or sends them back to the sign-in page saying why not.
type OIDC struct {
	sessions     Sessions
	failures     Failures
	oauth2Config oauth2.Config
	verifier     *oidc.IDTokenVerifier
	idp          idp.Provider
}

// NewOIDC discovers p's endpoints at its issuer. record keeps each failed sign-in, nil none (see Failures.Record).
func NewOIDC(ctx context.Context, p server.OidcProvider, sessions Sessions, record func(ctx context.Context, f Failure)) (*OIDC, error) {
	// keep the issuer check: a multi-tenant issuer (Entra's common endpoint) lets any tenant claim any email
	provider, err := oidc.NewProvider(ctx, p.ProviderUrl)
	if err != nil {
		return nil, err
	}
	return &OIDC{
		sessions: sessions,
		failures: Failures{Sessions: sessions, Provider: p.ProviderName, Next: PostLoginTarget, Record: record},
		oauth2Config: oauth2.Config{
			ClientID:     p.ClientId,
			ClientSecret: p.ClientSecret,
			RedirectURL:  p.RedirectUrl,
			Endpoint:     provider.Endpoint(),
			Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: p.ClientId}),
		idp:      idp.New(p.ProviderUrl),
	}, nil
}

// Start sends the browser to the provider to sign in, remembering where it was headed (Next).
func (o *OIDC) Start(w http.ResponseWriter, r *http.Request) {
	state, err := NewKey()
	if err != nil {
		log.Println("error creating random state for token")
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	c := o.sessions.cookie(OAUTH_STATE_COOKIE, state, "/")
	c.Expires = time.Now().Add(OAUTH_STATE_TTL)
	http.SetCookie(w, c)
	o.sessions.setPostLoginTarget(w, Next(r))
	http.Redirect(w, r, o.oauth2Config.AuthCodeURL(state, o.idp.AuthOptions()...), http.StatusFound)
}

// Callback is where the provider sends the browser back.
func (o *OIDC) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := o.failures.Fail

	cookie, err := r.Cookie(OAUTH_STATE_COOKIE)
	// single use: a state that leaks (logs, history) can't be replayed for login CSRF
	o.sessions.clearCookie(w, OAUTH_STATE_COOKIE, "/")
	if err != nil || cookie.Value != r.URL.Query().Get("state") {
		// a bookmarked or reloaded callback, or a sign-in that outlived OAUTH_STATE_TTL
		fail(w, r, "", REASON_STATE_MISMATCH, errors.New("state mismatch"), ERROR_EXPIRED)
		return
	}
	if denied := r.URL.Query().Get("error"); denied != "" {
		// the user cancelled at the provider, or it refused them
		fail(w, r, "", REASON_PROVIDER_ERROR, fmt.Errorf("provider said %s: %s", denied, r.URL.Query().Get("error_description")), ERROR_FAILED)
		return
	}

	oauth2Token, err := o.oauth2Config.Exchange(ctx, r.URL.Query().Get("code"))
	if err != nil {
		fail(w, r, "", REASON_INTERNAL, fmt.Errorf("exchange: %w", err), ERROR_FAILED)
		return
	}

	rawIDToken, ok := oauth2Token.Extra("id_token").(string)
	if !ok {
		fail(w, r, "", REASON_INTERNAL, errors.New("no id_token"), ERROR_FAILED)
		return
	}

	idToken, err := o.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		fail(w, r, "", REASON_VERIFY_FAILED, fmt.Errorf("verify: %w", err), ERROR_FAILED)
		return
	}

	var claims json.RawMessage
	if err := idToken.Claims(&claims); err != nil {
		fail(w, r, "", REASON_INTERNAL, fmt.Errorf("claims: %w", err), ERROR_FAILED)
		return
	}
	// sign-in matches users by email, so only one the provider's rules trust
	email, err := o.idp.Email(claims)
	if err != nil {
		o.failures.Refused(w, r, idp.ClaimedEmail(claims), REASON_UNTRUSTED_EMAIL, err)
		return
	}

	key, err := NewKey()
	if err != nil {
		fail(w, r, email, REASON_INTERNAL, err, ERROR_FAILED)
		return
	}

	if err := o.sessions.Start(ctx, r, key, email); err != nil {
		o.failures.SessionFailed(w, r, email, err)
		return
	}
	o.sessions.SetSessionCookie(w, key)
	target := "/"
	if next := PostLoginTarget(r); next != "" {
		target = next
	}
	if _, err := r.Cookie(POST_LOGIN_REDIRECT_COOKIE); err == nil {
		o.sessions.clearCookie(w, POST_LOGIN_REDIRECT_COOKIE, "/")
	}
	http.Redirect(w, r, target, http.StatusFound)
}
