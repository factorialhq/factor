package idp

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"golang.org/x/oauth2"
)

// google takes any Google account, so only an email Google is authoritative for: a Workspace account (hd set), whose
// organization's admin controls it, or a Gmail address. A personal Google account made with someone else's email
// (bob@acme.com) is verified only once, and outlives bob leaving acme. Google always sends email_verified with the
// email scope.
type google struct{}

// GMAIL_DOMAINS are the domains Google owns outright, so a verified email on them is Google's to vouch for.
var GMAIL_DOMAINS = []string{"gmail.com", "googlemail.com"}

func (google) Email(raw json.RawMessage) (string, error) {
	parsed, err := parseClaims(raw)
	if err != nil {
		return "", err
	}
	if parsed.EmailVerified == nil || !*parsed.EmailVerified {
		return "", errors.New("email not verified")
	}
	if parsed.HostedDomain == "" && !slices.Contains(GMAIL_DOMAINS, emailDomain(parsed.Email)) {
		return "", errors.New("neither a Workspace nor a Gmail account, so Google isn't authoritative for its email")
	}
	return parsed.Email, nil
}

// AuthOptions always shows Google's account chooser: with one signed-in account Google otherwise picks it silently, so
// whoever was just refused (or just logged out) would get that account again with no way to pick another.
func (google) AuthOptions() []oauth2.AuthCodeOption {
	return []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("prompt", "select_account")}
}

func emailDomain(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return ""
	}
	return strings.ToLower(email[at+1:])
}
