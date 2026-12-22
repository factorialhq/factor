/*
Package apikeys is the page where a signed-in user makes API keys, sees when each was last used, and revokes them. An
owner sees and revokes everyone's. The app mounts Pages' handlers behind its own sign-in, in transactions it commits
for the writes, and says who the user is, whether they're an owner, how a key's token is made and what surrounds the page.

The keys are the user_api_keys the session's transaction sees. An app that shares a database between orgs must keep
that to the session's org, as with row level security, or an owner would see every org's.

When a key was last used is what auth.PostgresAccess.UserApiKeySignIn records: sign API requests in with it.
*/
package apikeys

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/psql"
	"github.com/factorialhq/factor/ui"
	"github.com/factorialhq/factor/web"

	"github.com/google/uuid"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

const (
	// KEYS_SHOWN is how many keys the page lists, with a link to the older ones
	KEYS_SHOWN = 100
	// DESCRIPTION_MAX_LENGTH bounds a key's description, in characters
	DESCRIPTION_MAX_LENGTH = 200
	// FORM_MAX is a bound for the page's forms, in bytes, for the app to hold them to: room for a description
	// percent-encoded
	FORM_MAX = 8 << 10
)

// Pages is the page and its two forms, on the app's session S
type Pages[S psql.Session] struct {
	// Path serves the page (Page) and takes its form making a key (Create)
	Path string
	// RevokePath takes the form revoking one (Revoke)
	RevokePath string
	// User is who s is signed in as: never the zero User
	User func(s S) auth.User
	// IsOwner is whether s's user sees and revokes everyone's keys, not only their own
	IsOwner func(s S) (bool, error)
	// NewKey adds s's user a key and returns its token (auth.NewApiKeyToken, UserApiKeysCreate). An
	// errs.ValidationError is shown on the page.
	NewKey func(s S, description string) (string, error)
	// Layout is the app's page around body
	Layout func(body ...Node) Node
}

// Output is how a write answers once its transaction has committed: a redirect (303) to Redirect, or else Page with
// Status
type Output struct {
	Redirect string
	Status   int
	Page     Node
}

// view is what the page says besides its keys
type view struct {
	token       string // a key just made: the one time it's shown
	description string // what the form is filled in with
	problem     string // what was wrong with it
	before      uuid.UUID
}

// Page lists the keys, newest first, those made before the key the before parameter names when there is one
func (p Pages[S]) Page(req web.RequestContext[S]) web.ReadHandlerOutput {
	var v view
	if before := req.Request.URL.Query().Get("before"); before != "" {
		id, err := uuid.Parse(before)
		errs.AssertErrExternal(err, "before isn't a key's id")
		v.before = id
	}
	page, err := p.render(req.Session, v)
	errs.AssertErrInternal(err, "reading API keys")
	var b strings.Builder
	errs.AssertErrInternalNoMsg(page.Render(&b))
	return web.ReadHandlerOutput{HTML: b.String()}
}

// Create makes a key from the posted form's description, and answers with the page showing its token. It's a page, not a
// redirect to one, as the token is stored nowhere to show it from: don't let the browser cache it.
func (p Pages[S]) Create(req web.RequestContext[S]) (Output, error) {
	v := view{description: strings.TrimSpace(req.Request.PostFormValue("description"))}
	status := http.StatusOK
	token, err := "", descriptionProblem(v.description)
	if err == nil {
		token, err = p.NewKey(req.Session, v.description)
	}
	var invalid *errs.ValidationError
	switch {
	case errors.As(err, &invalid):
		v.problem, status = invalid.Message, http.StatusUnprocessableEntity
	case err != nil:
		return Output{}, err
	default:
		v = view{token: token}
	}
	page, err := p.render(req.Session, v)
	return Output{Status: status, Page: page}, err
}

func descriptionProblem(description string) error {
	switch {
	// Postgres text takes neither
	case !utf8.ValidString(description) || strings.ContainsRune(description, 0):
		return errs.NewValidationError("Use only text: the description has characters that aren't.")
	case description == "":
		return errs.NewValidationError("Say what the key is for.")
	case utf8.RuneCountInString(description) > DESCRIPTION_MAX_LENGTH:
		return errs.NewValidationError(fmt.Sprintf("Use a description of at most %d characters.", DESCRIPTION_MAX_LENGTH))
	}
	return nil
}

// Revoke revokes the key the posted form's id names: the user's own, or anyone's for an owner. Any other, or none, is
// auth.ErrApiKeyNotFound, which the app answers 404. One already revoked stays as it was.
func (p Pages[S]) Revoke(req web.RequestContext[S]) (Output, error) {
	id, err := uuid.Parse(req.Request.PostFormValue("id"))
	if err != nil {
		return Output{}, auth.ErrApiKeyNotFound
	}
	store := auth.PostgresAccess{}
	keys, err := store.UserApiKeysGet(req.Session, []uuid.UUID{id})
	if err != nil {
		return Output{}, err
	}
	if len(keys) == 0 {
		return Output{}, auth.ErrApiKeyNotFound
	}
	if keys[0].UserId != p.User(req.Session).Id {
		owner, err := p.IsOwner(req.Session)
		if err != nil {
			return Output{}, err
		}
		if !owner {
			return Output{}, auth.ErrApiKeyNotFound
		}
	}
	_, err = store.ApiKeysRevoke(req.Session, []uuid.UUID{keys[0].ApiKeyId})
	return Output{Redirect: p.Path}, err
}

// render is the page: the keys s's user may see, and v
func (p Pages[S]) render(s S, v view) (Node, error) {
	owner, err := p.IsOwner(s)
	if err != nil {
		return nil, err
	}
	user := p.User(s)
	// one more than shown, to know whether there are older ones
	q := auth.UserApiKeysQuery{UserId: user.Id, Before: v.before, Limit: KEYS_SHOWN + 1}
	if owner {
		q.UserId = uuid.Nil
	}
	keys, err := auth.PostgresAccess{}.UserApiKeysPage(s, q)
	if err != nil {
		return nil, err
	}
	var older Node
	if len(keys) > KEYS_SHOWN {
		keys = keys[:KEYS_SHOWN]
		query := url.Values{"before": {keys[KEYS_SHOWN-1].ApiKeyId.String()}}
		older = P(A(Href(p.Path+"?"+query.Encode()), Text("Older keys")))
	}
	// whose each key is, for an owner
	emails := map[uuid.UUID]string{}
	if owner {
		ids := make([]uuid.UUID, len(keys))
		for i, key := range keys {
			ids[i] = key.UserId
		}
		users, err := auth.Postgres{}.UsersGet(s, ids)
		if err != nil {
			return nil, err
		}
		for _, u := range users {
			emails[u.Id] = u.Email
		}
	}

	zone, err := time.LoadLocation(user.TimeZone)
	if err != nil {
		zone = time.UTC // one Postgres knows and Go doesn't
	}
	items := make([]Node, len(keys))
	for i, key := range keys {
		items[i] = p.keyItem(key, emails[key.UserId], zone)
	}
	list := Ul(items...)
	if len(keys) == 0 {
		list = P(Text("No API keys."))
	}
	intro := "Programs sign in to the API with a key, as you. You can revoke your keys."
	if owner {
		intro = "Programs sign in to the API with a key, as the member who made it. As an owner, you see every member's keys and can revoke any."
	}
	return p.Layout(
		H1(Text("API keys")),
		P(Text(intro)),
		newToken(v.token),
		If(v.problem != "", P(Role("alert"), Text(v.problem))),
		FormEl(Method("post"), Action(p.Path),
			Label(For("description"), Text("What the key is for")),
			Input(ID("description"), Name("description"), Value(v.description), MaxLength(fmt.Sprint(DESCRIPTION_MAX_LENGTH)), Required()),
			Button(Type("submit"), Text("Create key"))),
		list,
		older,
	), nil
}

// newToken shows a new key's token, nothing for ""
func newToken(token string) Node {
	if token == "" {
		return nil
	}
	return Div(Role("status"),
		P(Label(For("token"), Text("Your new key. Copy it now: it won't be shown again."))),
		Input(ID("token"), Value(token), ReadOnly(), AutoComplete("off"), AutoFocus(), Attr("onfocus", "this.select()")),
	)
}

// keyItem is key in the list, email's unless "", with its times in zone
func (p Pages[S]) keyItem(key auth.UserApiKey, email string, zone *time.Location) Node {
	at := func(t time.Time) string { return t.In(zone).Format("Jan 2, 2006 3:04 PM MST") }
	facts := []string{"Created " + at(key.CreatedAt)}
	if email != "" {
		facts[0] += " by " + email
	}
	used := "Never used"
	if t, ok := key.LastUsedAt.Get(); ok {
		used = "Last used " + at(t)
	}
	facts = append(facts, used)

	var revoke Node
	if t, ok := key.RevokedAt.Get(); ok {
		facts = append(facts, "Revoked "+at(t))
	} else if key.ExpiresAt.Before(time.Now()) {
		facts = append(facts, "Expired "+at(key.ExpiresAt))
	} else {
		facts = append(facts, "Expires "+at(key.ExpiresAt))
		revoke = p.revokeForm(key)
	}
	return Li(
		H2(Text(key.Description)),
		P(Text(strings.Join(facts, " · "))),
		revoke,
	)
}

// revokeForm asks before it posts: a revoked key can't be brought back
func (p Pages[S]) revokeForm(key auth.UserApiKey) Node {
	// also the dialog's name in a script, so no dashes
	name := "revoke_" + strings.ReplaceAll(key.Id.String(), "-", "")
	return FormEl(ID(name+"_form"), Method("post"), Action(p.RevokePath),
		Input(Type("hidden"), Name("id"), Value(key.Id.String())),
		ui.ConfirmButton(ui.ConfirmButtonProps{
			ModalId:          name,
			Label:            "Revoke",
			TriggerAriaLabel: "Revoke " + key.Description,
			Header:           Text("Revoke this key?"),
			Subtitle:         "Programs using " + key.Description + " can no longer sign in. This can't be undone.",
			ConfirmLabel:     "Revoke key",
			Action:           fmt.Sprintf("document.getElementById('%s_form').requestSubmit()", name),
			Destructive:      true,
		}),
	)
}
