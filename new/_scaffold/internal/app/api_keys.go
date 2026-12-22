package app

import (
	"errors"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/apikeys"
	"github.com/factorialhq/factor/web"

	"github.com/go-chi/chi/v5"
	. "maragu.dev/gomponents"
)

// The page where members make and revoke the API's keys (api.go) is pkg/auth/apikeys', wired to the app here: any member
// for their own, OWNER_ROLE for every key in the org, which row level security keeps it to
const (
	R_API_KEYS        = "/api-keys"
	R_API_KEYS_REVOKE = "/api-keys/revoke"
)

// mountApiKeys mounts the API keys page, on routes that resolveScope runs on
func (a *App) mountApiKeys(r chi.Router) {
	pages := apikeys.Pages[Session]{
		Path:       R_API_KEYS,
		RevokePath: R_API_KEYS_REVOKE,
		User:       func(s Session) auth.User { return s.User },
		IsOwner:    Session.IsOwner,
		NewKey:     NewApiKey,
		Layout:     func(body ...Node) Node { return signedInPage("API keys", R_API_KEYS, body...) },
	}
	r.Get(R_API_KEYS, a.reads.Read(pages.Page))
	r.Post(R_API_KEYS, a.writeWith(SignedIn, apikeys.FORM_MAX, apiKeysWrite(pages.Create)))
	r.Post(R_API_KEYS_REVOKE, a.writeWith(SignedIn, apikeys.FORM_MAX, apiKeysWrite(pages.Revoke)))
}

// apiKeysWrite is a write of the page's as writeWith takes it
func apiKeysWrite(next func(web.RequestContext[Session]) (apikeys.Output, error)) func(web.RequestContext[Session]) (writeOutput, error) {
	return func(req web.RequestContext[Session]) (writeOutput, error) {
		out, err := next(req)
		if errors.Is(err, auth.ErrApiKeyNotFound) {
			err = errNotFound
		}
		return writeOutput{Redirect: out.Redirect, Status: out.Status, Page: out.Page}, err
	}
}
