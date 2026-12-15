package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
)

// a link signs in once, before it expires, for the email it went to while its user is still active with that email;
// requests within the cooldown of one going out send none
func TestMagicLinks(t *testing.T) {
	t.Parallel()
	s, store := session(t), Postgres{}
	users := must(store.UsersCreate(s, []UserCreate{{Email: "link@example.com", Name: "Link"}, {Email: "off@example.com", Name: "Off"}}))(t)
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[1].Id, Active: omit.From(false)}}))(t)

	for _, email := range []string{"nobody@example.com", "off@example.com"} {
		if _, ok := must3(store.MagicLinkRequest(s, email, time.Minute))(t); ok {
			t.Fatalf("%s: want no link for a missing or inactive user", email)
		}
	}
	user, ok := must3(store.MagicLinkRequest(s, " LINK@example.com", time.Minute))(t)
	if !ok || user.Id != users[0].Id {
		t.Fatalf("want a link allowed for the active user, got %v %+v", ok, user)
	}

	issue := func(token string) uuid.UUID {
		t.Helper()
		id := uuid.Must(uuid.NewV7())
		if err := store.MagicLinkIssue(s, MagicLinkIssue{Id: id, UserId: users[0].Id, Email: "link@example.com", Token: token, Lifetime: 15 * time.Minute}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := issue("token")
	var digest string
	if err := s.tx.QueryRow(s.ctx, "select digest from magic_links where id = $1", id).Scan(&digest); err != nil || digest == "token" || digest != magicLinkDigest("token") {
		t.Fatalf("want only the token's digest stored, got %q %v", digest, err)
	}
	if _, ok := must3(store.MagicLinkRequest(s, "link@example.com", time.Minute))(t); ok {
		t.Fatal("want no link within the cooldown")
	}
	if _, ok := must3(store.MagicLinkRequest(s, "link@example.com", 0))(t); !ok {
		t.Fatal("want a link past the cooldown")
	}
	if err := store.MagicLinkIssue(s, MagicLinkIssue{Id: uuid.New(), UserId: users[0].Id, Email: "x", Token: "t"}); err == nil {
		t.Fatal("want a link without a lifetime refused")
	}

	invalid := func(what string, id uuid.UUID, token, email string) {
		t.Helper()
		if _, err := store.MagicLinkConsume(s, id, token, email); !errors.Is(err, ErrMagicLinkInvalid) {
			t.Fatalf("%s: want ErrMagicLinkInvalid, got %v", what, err)
		}
	}
	invalid("wrong token", id, "other", "link@example.com")
	invalid("no token", id, "", "link@example.com")
	invalid("wrong email", id, "token", "other@example.com")
	invalid("unknown id", uuid.New(), "token", "link@example.com")
	if got := must(store.MagicLinkConsume(s, id, "token", " Link@example.com"))(t); got.Id != users[0].Id {
		t.Fatalf("want the link's user, got %+v", got)
	}
	invalid("used", id, "token", "link@example.com")

	expired := issue("expired")
	if _, err := s.tx.Exec(s.ctx, "update magic_links set created_at = now() - interval '1 hour', expires_at = now() - interval '1 second' where id = $1", expired); err != nil {
		t.Fatal(err)
	}
	invalid("expired", expired, "expired", "link@example.com")

	renamed := issue("renamed")
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[0].Id, Email: omit.From("new@example.com")}}))(t)
	invalid("new email", renamed, "renamed", "new@example.com")
	invalid("email changed", renamed, "renamed", "link@example.com")
	must(store.UsersUpdate(s, []UserUpdate{{Id: users[0].Id, Email: omit.From("link@example.com"), Active: omit.From(false)}}))(t)
	off := issue("off")
	invalid("user deactivated", off, "off", "link@example.com")

	if purged := must(store.MagicLinksPurgeExpired(s))(t); purged != 1 {
		t.Fatalf("want the expired link purged, got %d", purged)
	}
}

// must3(f())(t) is f's two values, failing the test on its error
func must3[T, U any](v T, u U, err error) func(t *testing.T) (T, U) {
	return func(t *testing.T) (T, U) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v, u
	}
}
