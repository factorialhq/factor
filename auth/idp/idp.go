// Package idp decides which email an OIDC provider's ID token vouches for. Sign-in matches users by email, so each
// provider type's rules for trusting it live in its own file here, never inline in the login handlers.
package idp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/oauth2"
)

// Provider is one configured provider's rules.
type Provider interface {
	// Email returns the email the ID token's claims vouch for, or why the login is refused.
	Email(claims json.RawMessage) (string, error)
	// AuthOptions are extra parameters for the provider's authorization URL.
	AuthOptions() []oauth2.AuthCodeOption
}

// GOOGLE_ISSUER is Google's OIDC issuer. The verifier pins each provider's issuer, so it says for certain whose
// tokens these are.
const GOOGLE_ISSUER = "https://accounts.google.com"

// New returns the rules for a provider's issuer: Google's for Google, generic for any other (a tenant's own IdP).
func New(issuer string) Provider {
	if strings.TrimSuffix(issuer, "/") == GOOGLE_ISSUER {
		return google{}
	}
	return generic{}
}

// ClaimedEmail is the email claims name, trusted or not, for logging why Email refused it.
func ClaimedEmail(raw json.RawMessage) string {
	var parsed struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(raw, &parsed)
	return parsed.Email
}

// claims are the ID token claims the provider types read.
type claims struct {
	Email string `json:"email"`
	// nil when the token leaves it out
	EmailVerified *verified `json:"email_verified"`
	// Google only: the account's Workspace domain, empty for a personal account
	HostedDomain string `json:"hd"`
}

func parseClaims(raw json.RawMessage) (claims, error) {
	var parsed claims
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return claims{}, fmt.Errorf("parsing claims: %w", err)
	}
	if parsed.Email == "" {
		return claims{}, errors.New("no email claim")
	}
	return parsed, nil
}

// verified is email_verified: a bool, or "true"/"false" from some providers (Apple).
type verified bool

func (v *verified) UnmarshalJSON(b []byte) error {
	switch strings.ToLower(string(b)) {
	case `true`, `"true"`:
		*v = true
	case `false`, `"false"`:
		*v = false
	default:
		return fmt.Errorf("email_verified is %s", b)
	}
	return nil
}
