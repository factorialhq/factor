package idp

import (
	"encoding/json"
	"errors"

	"golang.org/x/oauth2"
)

// generic is a tenant's own IdP (Okta, Auth0, Keycloak, ...). Its admin decides every user's email anyway, and the
// pinned issuer means no other organization's tokens verify, so a missing email_verified is trusted. Only an explicit
// false is refused. Never use it for a multi-tenant issuer (Entra's common endpoint): any tenant could claim any email.
type generic struct{}

func (generic) Email(raw json.RawMessage) (string, error) {
	parsed, err := parseClaims(raw)
	if err != nil {
		return "", err
	}
	if parsed.EmailVerified != nil && !*parsed.EmailVerified {
		return "", errors.New("email not verified")
	}
	return parsed.Email, nil
}

// AuthOptions adds nothing: prompt=select_account is optional in OIDC, and some (Okta) reject it.
func (generic) AuthOptions() []oauth2.AuthCodeOption { return nil }
