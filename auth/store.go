package auth

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/null"
	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
)

var (
	// ErrNoUserWithEmail is a login whose email matches no user
	ErrNoUserWithEmail = errors.New("auth: no user with that email")
	// ErrUserInactive is a login whose email belongs to a deactivated user
	ErrUserInactive = errors.New("auth: user is inactive")
	// ErrUserNotFound is a lookup that matched no user
	ErrUserNotFound = errors.New("auth: user not found")
	// ErrLoginSessionNotFound is a session key that is unknown, expired, or whose user is inactive
	ErrLoginSessionNotFound = errors.New("auth: login session not found")
)

// User is a users row. TimeZone is any zone Postgres knows; which ones a person may pick is the app's call.
type User struct {
	Id        uuid.UUID `db:"id"`
	Email     string    `db:"email"`
	Name      string    `db:"name"`
	Active    bool      `db:"active"`
	TimeZone  string    `db:"time_zone"`
	CreatedAt time.Time `db:"created_at"`
	// null until their first login
	LastLoginAt null.Val[time.Time] `db:"last_login_at"`
}

// UserCreate is a user to add. A zero Id is generated, an empty TimeZone is the table's default, UTC.
type UserCreate struct {
	Id       uuid.UUID
	Email    string
	Name     string
	TimeZone string
}

// UserUpdate changes the fields it sets on user Id and leaves the rest
type UserUpdate struct {
	Id       uuid.UUID
	Email    omit.Val[string]
	Name     omit.Val[string]
	Active   omit.Val[bool]
	TimeZone omit.Val[string]
}

// SessionLimits is how long a login session lasts: Timeout past its last refresh, never more than Max after login
type SessionLimits struct {
	Timeout time.Duration
	Max     time.Duration
}

/*
Store is what sign-in needs from users and login sessions. Every operation runs in the caller's session (its
transaction) and never commits. Emails match whatever their case and surrounding spaces, like users_lower_email_key and
sign-in through an IdP, which doesn't keep the case a user was added with.
*/
type Store interface {
	// UsersGet returns the users of ids that exist, in no particular order
	UsersGet(session psql.Session, ids []uuid.UUID) ([]User, error)
	// UserByEmail is the user with email, active or not, or ErrUserNotFound
	UserByEmail(session psql.Session, email string) (User, error)
	// UsersCreate adds users, returned in input order
	UsersCreate(session psql.Session, inputs []UserCreate) ([]User, error)
	// UsersUpdate changes users and returns those that exist. Deactivating a user ends all their login sessions.
	UsersUpdate(session psql.Session, inputs []UserUpdate) ([]User, error)

	// LoginSessionCreate logs in the active user with email under key, expiring after timeout, and stamps their
	// last login. ErrNoUserWithEmail or ErrUserInactive when it can't. Each login gets its own session, so logging in
	// on one device never logs out another.
	LoginSessionCreate(session psql.Session, key string, email string, timeout time.Duration) (User, error)
	// LoginSessionUser is the active user key logs in, or ErrLoginSessionNotFound
	LoginSessionUser(session psql.Session, key string) (User, error)
	// LoginSessionsRefresh returns which of keys still log in an active user and pushes their expiry back out to
	// limits.Timeout, never past limits.Max after login. Expiry only moves once half the timeout has passed, so most
	// calls write nothing. A zero Timeout only checks.
	LoginSessionsRefresh(session psql.Session, keys []string, limits SessionLimits) ([]string, error)
	// LoginSessionDelete ends one session, so its key stops logging in even if the cookie survives
	LoginSessionDelete(session psql.Session, key string) error
	// LoginSessionsDeleteForUsers ends every session of userIds
	LoginSessionsDeleteForUsers(session psql.Session, userIds []uuid.UUID) error
	// LoginSessionsPurgeExpired deletes expired sessions and returns how many. Logins never replace another session,
	// so without it every login ever made would stay.
	LoginSessionsPurgeExpired(session psql.Session) (int64, error)

	// MagicLinkRequest locks the active user with email, so requests for them take turns, and says whether a link may
	// go to them: not when one was issued them within cooldown. False and a zero User for no active user.
	MagicLinkRequest(session psql.Session, email string, cooldown time.Duration) (User, bool, error)
	// MagicLinkIssue stores a link that went out: its token's digest only, expiring after its Lifetime
	MagicLinkIssue(session psql.Session, link MagicLinkIssue) error
	// MagicLinkConsume uses up link id with token, sent to email, unless it expired or was used, and locks its user
	// while they're still active with that email. ErrMagicLinkInvalid when it can't. Call it in the transaction that
	// creates the login session, so a sign-in that fails after can retry.
	MagicLinkConsume(session psql.Session, id uuid.UUID, token string, email string) (User, error)
	// MagicLinksPurgeExpired deletes links past their expiry, used or not, and returns how many
	MagicLinksPurgeExpired(session psql.Session) (int64, error)
}

// Postgres is the Store on the tables of schema/, found through the connection's search_path
type Postgres struct{}

var _ Store = Postgres{}

const (
	usersTable         = "users"
	loginSessionsTable = "login_sessions"
)

var userColumnNames = []string{"id", "email", "name", "active", "time_zone", "created_at", "last_login_at"}

// userColumns are a User's columns under alias
func userColumns(alias string) []psql.Expr {
	cols := make([]psql.Expr, len(userColumnNames))
	for i, name := range userColumnNames {
		cols[i] = psql.QI(alias, name)
	}
	return cols
}

// emailIs matches email whatever its case and surrounding spaces, like users_lower_email_key
func emailIs(alias string, email string) psql.Expr {
	return psql.Func("lower", psql.QI(alias, "email")).EQ(psql.Func("lower", psql.Arg(strings.TrimSpace(email))))
}

func interval(d time.Duration) psql.Expr {
	return psql.Cast(psql.Arg(d), "interval")
}

var now = psql.Raw("now()")

func (Postgres) UsersGet(session psql.Session, ids []uuid.UUID) ([]User, error) {
	if len(ids) == 0 {
		return []User{}, nil
	}
	return psql.Scan[User](session, psql.Select(userColumns("u")...).From(psql.Raw(usersTable)).As("u").
		Where(psql.QI("u", "id").EQ(psql.Any(psql.Arg(ids)))))
}

func (Postgres) UserByEmail(session psql.Session, email string) (User, error) {
	users, err := psql.Scan[User](session, psql.Select(userColumns("u")...).From(psql.Raw(usersTable)).As("u").
		Where(emailIs("u", email)))
	if err != nil {
		return User{}, err
	}
	if len(users) == 0 {
		return User{}, ErrUserNotFound
	}
	return users[0], nil
}

func (Postgres) UsersCreate(session psql.Session, inputs []UserCreate) ([]User, error) {
	if len(inputs) == 0 {
		return []User{}, nil
	}
	rows := make([]psql.Expr, len(inputs))
	for i, input := range inputs {
		id, zone := psql.Expr(psql.Raw("default")), psql.Expr(psql.Raw("default"))
		if input.Id != uuid.Nil {
			id = psql.Arg(input.Id)
		}
		if input.TimeZone != "" {
			zone = psql.Arg(input.TimeZone)
		}
		// sign-in trims the email it's given, so a stored space would never match
		rows[i] = psql.Tuple(id, psql.Arg(strings.TrimSpace(input.Email)), psql.Arg(input.Name), zone)
	}
	cols := make([]psql.Expr, len(userColumnNames))
	for i, name := range userColumnNames {
		cols[i] = psql.Raw(name)
	}
	created, err := psql.Scan[User](session, psql.Insert(usersTable, "id", "email", "name", "time_zone").
		Values(rows...).Returning(cols...))
	if err != nil {
		return nil, err
	}
	// returning lists rows as the values gave them, but an id only the database knew can't be told apart: match by email.
	// Exact match, not Go's ToLower: returning gives back the stored email unchanged, and Postgres lower() under a C locale
	// folds only ASCII, so two emails Go folds together (É, é) can both be stored
	byEmail := make(map[string]User, len(created))
	for _, user := range created {
		byEmail[user.Email] = user
	}
	ordered := make([]User, len(inputs))
	for i, input := range inputs {
		ordered[i] = byEmail[strings.TrimSpace(input.Email)]
	}
	return ordered, nil
}

// presentArg is a column's new value and whether it's set, as two values of an update row
func presentArg[T any](v omit.Val[T], pgType string) []psql.Expr {
	if value, ok := v.Get(); ok {
		return []psql.Expr{psql.Cast(psql.Arg(value), pgType), psql.Raw("true")}
	}
	return []psql.Expr{psql.Cast(psql.Raw("null"), pgType), psql.Raw("false")}
}

func (s Postgres) UsersUpdate(session psql.Session, inputs []UserUpdate) ([]User, error) {
	if len(inputs) == 0 {
		return []User{}, nil
	}
	seen := make(map[uuid.UUID]bool, len(inputs))
	rows := make([]psql.Expr, len(inputs))
	deactivated := []uuid.UUID{}
	for i, input := range inputs {
		if seen[input.Id] {
			return nil, fmt.Errorf("auth: user %s is updated twice", input.Id)
		}
		seen[input.Id] = true
		if email, ok := input.Email.Get(); ok {
			input.Email = omit.From(strings.TrimSpace(email))
		}
		if active, ok := input.Active.Get(); ok && !active {
			deactivated = append(deactivated, input.Id)
		}
		row := []psql.Expr{psql.Cast(psql.Arg(input.Id), "uuid")}
		row = append(row, presentArg(input.Email, "text")...)
		row = append(row, presentArg(input.Name, "text")...)
		row = append(row, presentArg(input.Active, "boolean")...)
		row = append(row, presentArg(input.TimeZone, "text")...)
		rows[i] = psql.Tuple(row...)
	}
	set := func(col string) psql.SetClause {
		return psql.SetAs(psql.Raw(col), psql.Case(psql.When(psql.QI("i", col+"_present"), psql.QI("i", col))).Else(psql.QI("t", col)))
	}
	updated, err := psql.Scan[User](session, psql.Update(usersTable+" t", set("email"), set("name"), set("active"), set("time_zone")).
		From(psql.Values(rows...)).
		AsTable("i", "id", "email", "email_present", "name", "name_present", "active", "active_present", "time_zone", "time_zone_present").
		Where(psql.QI("i", "id").EQ(psql.QI("t", "id"))).
		Returning(userColumns("t")...))
	if err != nil {
		return nil, err
	}
	// hiding a deactivated user's sessions behind the active check isn't enough: reactivating them would bring back
	// every old device's session
	if err := s.LoginSessionsDeleteForUsers(session, deactivated); err != nil {
		return nil, err
	}
	return updated, nil
}

func (Postgres) LoginSessionCreate(session psql.Session, key string, email string, timeout time.Duration) (User, error) {
	if timeout <= 0 {
		return User{}, fmt.Errorf("auth: a login session needs a positive timeout, got %s", timeout)
	}
	// an empty key would log in every request that carries no cookie
	if key == "" {
		return User{}, errors.New("auth: a login session needs a key")
	}
	created, err := psql.Scan[struct {
		UserId uuid.UUID `db:"user_id"`
	}](session, psql.Insert(loginSessionsTable, "session_key", "user_id", "expires_at").
		Select(psql.Arg(key), psql.QI("u", "id"), now.Plus(interval(timeout))).
		From(psql.Raw(usersTable)).As("u").
		Where(emailIs("u", email), psql.QI("u", "active")).
		Returning(psql.Raw("user_id")))
	if err != nil {
		return User{}, err
	}
	if len(created) != 1 {
		exists, err := psql.Scalar[bool](session, psql.SelectExists(psql.Wrap(
			psql.Select(psql.QI("u", "id")).From(psql.Raw(usersTable)).As("u").Where(emailIs("u", email)))))
		if err != nil {
			return User{}, err
		}
		if exists {
			return User{}, ErrUserInactive
		}
		return User{}, ErrNoUserWithEmail
	}
	users, err := psql.Scan[User](session, psql.Update(usersTable+" t", psql.Set("last_login_at", now)).
		Where(psql.QI("t", "id").EQ(psql.Arg(created[0].UserId))).
		Returning(userColumns("t")...))
	if err != nil {
		return User{}, err
	}
	return users[0], nil
}

func (Postgres) LoginSessionUser(session psql.Session, key string) (User, error) {
	if key == "" {
		return User{}, ErrLoginSessionNotFound
	}
	users, err := psql.Scan[User](session, psql.Select(userColumns("u")...).
		From(psql.Raw(loginSessionsTable)).As("ls").
		Join(psql.Raw(usersTable)).As("u").On(psql.QI("u", "id").EQ(psql.QI("ls", "user_id"))).
		Where(psql.QI("ls", "session_key").EQ(psql.Arg(key)), psql.QI("ls", "expires_at").GT(now), psql.QI("u", "active")))
	if err != nil {
		return User{}, err
	}
	if len(users) == 0 {
		return User{}, ErrLoginSessionNotFound
	}
	return users[0], nil
}

func (Postgres) LoginSessionsRefresh(session psql.Session, keys []string, limits SessionLimits) ([]string, error) {
	if limits.Timeout > 0 && limits.Max <= 0 {
		return nil, fmt.Errorf("auth: refreshing login sessions needs a positive max, got %s", limits.Max)
	}
	// an empty key is never a session's, as in LoginSessionUser, even one stored before sessions refused it
	keys = slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return key == "" })
	if len(keys) == 0 {
		return []string{}, nil
	}
	rows, err := psql.Scan[struct {
		SessionKey string `db:"session_key"`
	}](session, psql.Select(psql.QI("ls", "session_key")).
		From(psql.Raw(loginSessionsTable)).As("ls").
		Join(psql.Raw(usersTable)).As("u").On(psql.QI("u", "id").EQ(psql.QI("ls", "user_id"))).
		Where(psql.QI("ls", "session_key").EQ(psql.Any(psql.Arg(keys))), psql.QI("ls", "expires_at").GT(now), psql.QI("u", "active")))
	if err != nil {
		return nil, err
	}
	valid := make([]string, len(rows))
	for i, row := range rows {
		valid[i] = row.SessionKey
	}
	if limits.Timeout <= 0 || len(valid) == 0 {
		return valid, nil
	}
	maxExpiry := psql.QI("ls", "created_at").Plus(interval(limits.Max))
	_, err = psql.Exec(session, psql.Update(loginSessionsTable+" ls",
		psql.Set("expires_at", psql.Func("least", now.Plus(interval(limits.Timeout)), maxExpiry)),
	).Where(
		psql.QI("ls", "session_key").EQ(psql.Any(psql.Arg(valid))),
		psql.QI("ls", "expires_at").LT(now.Plus(interval(limits.Timeout/2))),
		// already capped, rewriting it would change nothing
		psql.QI("ls", "expires_at").LT(maxExpiry),
	))
	return valid, err
}

func (Postgres) LoginSessionDelete(session psql.Session, key string) error {
	_, err := psql.Exec(session, psql.Delete(loginSessionsTable).Where(psql.Raw("session_key").EQ(psql.Arg(key))))
	return err
}

func (Postgres) LoginSessionsDeleteForUsers(session psql.Session, userIds []uuid.UUID) error {
	if len(userIds) == 0 {
		return nil
	}
	_, err := psql.Exec(session, psql.Delete(loginSessionsTable).Where(psql.Raw("user_id").EQ(psql.Any(psql.Arg(userIds)))))
	return err
}

func (Postgres) LoginSessionsPurgeExpired(session psql.Session) (int64, error) {
	return psql.Exec(session, psql.Delete(loginSessionsTable).Where(psql.Raw("expires_at").LTE(now)))
}
