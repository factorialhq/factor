package idp_test

import (
	"encoding/json"
	"testing"

	"github.com/factorialhq/factor/auth/idp"
)

// Sign-in matches users by email, so each provider type decides which emails its ID tokens vouch for.
func TestIdpEmail(t *testing.T) {
	t.Parallel()
	google := idp.New(idp.GOOGLE_ISSUER + "/")
	generic := idp.New(OKTA_ISSUER)
	cases := []struct {
		name            string
		claims          string
		google, generic bool
	}{
		// a personal Google account made with a work email: Google checked it once, its owner may have left since
		{"verified, not workspace or gmail", `{"email":"a@b.com","email_verified":true}`, false, true},
		{"verified workspace", `{"email":"a@b.com","email_verified":true,"hd":"b.com"}`, true, true},
		{"verified gmail", `{"email":"a@Gmail.com","email_verified":true}`, true, true},
		{"verified googlemail", `{"email":"a@googlemail.com","email_verified":true}`, true, true},
		{"gmail lookalike", `{"email":"a@gmail.com.evil","email_verified":true}`, false, true},
		{"verified string", `{"email":"a@b.com","email_verified":"true","hd":"b.com"}`, true, true},
		{"unverified", `{"email":"a@b.com","email_verified":false,"hd":"b.com"}`, false, false},
		{"unverified gmail", `{"email":"a@gmail.com","email_verified":false}`, false, false},
		{"unverified string", `{"email":"a@b.com","email_verified":"false"}`, false, false},
		{"missing", `{"email":"a@b.com","hd":"b.com"}`, false, true},
		{"garbage", `{"email":"a@b.com","email_verified":"yes"}`, false, false},
		{"no email", `{"email_verified":true,"hd":"b.com"}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for name, want := range map[string]struct {
				rules idp.Provider
				ok    bool
			}{"google": {google, c.google}, "generic": {generic, c.generic}} {
				email, err := want.rules.Email(json.RawMessage(c.claims))
				if (err == nil) != want.ok {
					t.Errorf("%s: err %v", name, err)
				}
				if want.ok && email != idp.ClaimedEmail(json.RawMessage(c.claims)) {
					t.Errorf("%s: email %q, claimed %q", name, email, idp.ClaimedEmail(json.RawMessage(c.claims)))
				}
			}
		})
	}
}

const OKTA_ISSUER = "https://integrator-7158281.okta.com"

// The verified issuer picks the rules: Google's issuer always gets Google's, any other the generic ones.
func TestIdpNew(t *testing.T) {
	t.Parallel()
	if _, err := idp.New(idp.GOOGLE_ISSUER).Email(json.RawMessage(`{"email":"a@b.com"}`)); err == nil {
		t.Error("google's issuer should need email_verified")
	}
	if _, err := idp.New(OKTA_ISSUER).Email(json.RawMessage(`{"email":"a@b.com"}`)); err != nil {
		t.Errorf("generic issuer: %v", err)
	}
}
