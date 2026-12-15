package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

// ErrMagicLinkInvalid is a magic link that can't sign in: unknown, wrong token or email, expired, used, or its user
// deactivated or their email changed since it was sent
var ErrMagicLinkInvalid = errors.New("auth: magic link can't sign in")

const magicLinksTable = "magic_links"

// MagicLinkIssue is a link that went out to user UserId at Email, Id and Token being what the link carries
type MagicLinkIssue struct {
	Id       uuid.UUID
	UserId   uuid.UUID
	Email    string
	Token    string
	Lifetime time.Duration
}

// magicLinkDigest is what's stored of a token: SHA-256, hex. Tokens are random and long, so no salt or stretching.
func magicLinkDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// activeUserLocked is the active user with email, locked against a concurrent deactivation, or none
func activeUserLocked(session psql.Session, where ...psql.Expr) ([]User, error) {
	return psql.Scan[User](session, psql.Select(userColumns("u")...).From(psql.Raw(usersTable)).As("u").
		Where(append(where, psql.QI("u", "active"))...).ForNoKeyUpdate())
}

func (Postgres) MagicLinkRequest(session psql.Session, email string, cooldown time.Duration) (User, bool, error) {
	users, err := activeUserLocked(session, emailIs("u", email))
	if err != nil || len(users) == 0 {
		return User{}, false, err
	}
	// one probe of magic_links_user_id_idx
	recent, err := psql.Scalar[bool](session, psql.SelectExists(psql.Wrap(
		psql.Select(psql.QI("ml", "id")).From(psql.Raw(magicLinksTable)).As("ml").
			Where(psql.QI("ml", "user_id").EQ(psql.Arg(users[0].Id)), psql.QI("ml", "created_at").GT(now.Plus(interval(-cooldown)))))))
	if err != nil {
		return User{}, false, err
	}
	return users[0], !recent, nil
}

func (Postgres) MagicLinkIssue(session psql.Session, link MagicLinkIssue) error {
	if link.Lifetime <= 0 {
		return fmt.Errorf("auth: a magic link needs a positive lifetime, got %s", link.Lifetime)
	}
	if link.Token == "" || link.Id == uuid.Nil {
		return errors.New("auth: a magic link needs an id and a token")
	}
	_, err := psql.Exec(session, psql.Insert(magicLinksTable, "id", "user_id", "email", "digest", "expires_at").
		Values(psql.Tuple(psql.Arg(link.Id), psql.Arg(link.UserId), psql.Arg(link.Email), psql.Arg(magicLinkDigest(link.Token)),
			now.Plus(interval(link.Lifetime)))))
	return err
}

func (Postgres) MagicLinkConsume(session psql.Session, id uuid.UUID, token string, email string) (User, error) {
	if token == "" {
		return User{}, ErrMagicLinkInvalid
	}
	// a concurrent consume waits on the row, then finds it used
	consumed, err := psql.Scan[struct {
		UserId uuid.UUID `db:"user_id"`
	}](session, psql.Update(magicLinksTable+" ml", psql.Set("consumed_at", now)).
		Where(psql.QI("ml", "id").EQ(psql.Arg(id)), psql.QI("ml", "digest").EQ(psql.Arg(magicLinkDigest(token))),
			psql.QI("ml", "consumed_at").IsNull(), psql.QI("ml", "expires_at").GT(now), emailIs("ml", email)).
		Returning(psql.QI("ml", "user_id")))
	if err != nil {
		return User{}, err
	}
	if len(consumed) == 0 {
		return User{}, ErrMagicLinkInvalid
	}
	users, err := activeUserLocked(session, psql.QI("u", "id").EQ(psql.Arg(consumed[0].UserId)), emailIs("u", email))
	if err != nil {
		return User{}, err
	}
	if len(users) == 0 {
		return User{}, ErrMagicLinkInvalid
	}
	return users[0], nil
}

func (Postgres) MagicLinksPurgeExpired(session psql.Session) (int64, error) {
	return psql.Exec(session, psql.Delete(magicLinksTable).Where(psql.Raw("expires_at").LTE(now)))
}
