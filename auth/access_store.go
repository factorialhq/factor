package auth

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/null"
	"github.com/aarondl/opt/omit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	// ErrRoleNameTaken is a role created or renamed to a name another role has (roles_name_key)
	ErrRoleNameTaken = errors.New("auth: a role with that name already exists")
	// ErrApiKeyNotFound is a token that matches no key of its kind, or one that expired, was revoked, or whose user
	// is inactive
	ErrApiKeyNotFound = errors.New("auth: API key not found")
)

// API key kinds, api_keys.key_type. A USER key belongs to a user through user_api_keys; an ORG key to the app's own
// table, which references api_keys(id, key_type) the same way.
const (
	ApiKeyTypeUser = "USER"
	ApiKeyTypeOrg  = "ORG"
)

// ApiKeyUseInterval is how stale api_keys.last_used_at gets before a sign-in writes it again, so a busy key doesn't
// write its row on every request
const ApiKeyUseInterval = time.Minute

// Role is a roles row. Nothing here gives the admin role its meaning: the app keeps it from being renamed or losing
// permissions.
type Role struct {
	Id          uuid.UUID `db:"id"`
	Name        string    `db:"name"`
	Active      bool      `db:"active"`
	Description string    `db:"description"`
	// a new user gets it unless whoever adds them picks their roles
	NewUserDefault bool `db:"new_user_default"`
}

// RoleCreate is a role to add. A zero Id is generated, an unset Description is the table's default.
type RoleCreate struct {
	Id          uuid.UUID
	Name        string
	Description omit.Val[string]
}

// RoleUpdate changes the fields it sets on role Id and leaves the rest
type RoleUpdate struct {
	Id             uuid.UUID
	Name           omit.Val[string]
	Description    omit.Val[string]
	Active         omit.Val[bool]
	NewUserDefault omit.Val[bool]
}

// Permission is a permissions row. Its name is the app's: rows for permissions it renamed or removed can linger.
type Permission struct {
	Id   uuid.UUID `db:"id"`
	Name string    `db:"name"`
}

// RolePermission is a permission a role holds
type RolePermission struct {
	RoleId         uuid.UUID `db:"role_id"`
	PermissionId   uuid.UUID `db:"permission_id"`
	PermissionName string    `db:"permission_name"`
}

// ApiKey is an api_keys row. Its token is never stored, only the token's hash.
type ApiKey struct {
	Id          uuid.UUID           `db:"id"`
	KeyType     string              `db:"key_type"`
	Description string              `db:"description"`
	CreatedAt   time.Time           `db:"created_at"`
	ExpiresAt   time.Time           `db:"expires_at"`
	RevokedAt   null.Val[time.Time] `db:"revoked_at"`
	// Only UserApiKeySignIn records it: null is never used, or not tracked, as for every ORG key and for USER keys the
	// app signs in with UserApiKeyByToken
	LastUsedAt null.Val[time.Time] `db:"last_used_at"`
}

// UserApiKey is a user's API key: its user_api_keys row with its api_keys row
type UserApiKey struct {
	Id          uuid.UUID           `db:"id"`
	ApiKeyId    uuid.UUID           `db:"api_key_id"`
	UserId      uuid.UUID           `db:"user_id"`
	Description string              `db:"description"`
	CreatedAt   time.Time           `db:"created_at"`
	ExpiresAt   time.Time           `db:"expires_at"`
	RevokedAt   null.Val[time.Time] `db:"revoked_at"`
	// null is never used, or not tracked: the app signs in with UserApiKeyByToken, not UserApiKeySignIn
	LastUsedAt null.Val[time.Time] `db:"last_used_at"`
}

// UserApiKeysQuery is a page of user keys: the Limit newest ones, of UserId's alone unless it's zero, made before the
// key with api_keys id Before unless it's zero
type UserApiKeysQuery struct {
	UserId uuid.UUID
	Before uuid.UUID
	Limit  int
}

// OrgApiKeyCreate is an ORG key to add under Token (see NewApiKeyToken). A zero Id is generated.
type OrgApiKeyCreate struct {
	Id          uuid.UUID
	Token       string
	Description string
}

// UserApiKeyCreate is a key to add for user UserId under Token (see NewApiKeyToken). A zero Id, the user_api_keys
// row's, is generated.
type UserApiKeyCreate struct {
	Id          uuid.UUID
	UserId      uuid.UUID
	Token       string
	Description string
}

// UserApiKeyHolder is who a valid USER key logs in: what bearer auth needs to act as them
type UserApiKeyHolder struct {
	UserId       uuid.UUID `db:"user_id"`
	TimeZone     string    `db:"time_zone"`
	UserApiKeyId uuid.UUID `db:"user_api_key_id"`
}

/*
AccessStore is what roles and bearer auth need from API keys, roles, role permissions, user roles and permissions,
seeded from the list the app declares (SeedPermissions). Every operation runs in the caller's session (its transaction)
and never commits. Who may call which is the app's call: nothing here checks the actor or keeps an admin, and the
user_roles_view the app lists roles through stays the app's.
*/
type AccessStore interface {
	// OrgApiKeysCreate adds ORG keys, returned in input order. The app links each to its owner in its own table.
	OrgApiKeysCreate(session psql.Session, inputs []OrgApiKeyCreate) ([]ApiKey, error)
	// UserApiKeysCreate adds USER keys and their user_api_keys rows, returned in input order
	UserApiKeysCreate(session psql.Session, inputs []UserApiKeyCreate) ([]UserApiKey, error)
	// ApiKeysGet returns the keys of ids that exist, of either kind, in no particular order
	ApiKeysGet(session psql.Session, ids []uuid.UUID) ([]ApiKey, error)
	// UserApiKeysGet returns the user keys of ids, user_api_keys ids, that exist, in no particular order
	UserApiKeysGet(session psql.Session, ids []uuid.UUID) ([]UserApiKey, error)
	// UserApiKeysList is every user key, revoked and expired ones too, newest first
	UserApiKeysList(session psql.Session) ([]UserApiKey, error)
	// UserApiKeysPage is q's user keys, revoked and expired ones too, newest first
	UserApiKeysPage(session psql.Session, q UserApiKeysQuery) ([]UserApiKey, error)
	// ApiKeysRevoke revokes the keys of ids, api_keys ids, not revoked yet and returns how many
	ApiKeysRevoke(session psql.Session, ids []uuid.UUID) (int64, error)
	// UserApiKeyByToken is the active user a valid USER key token logs in, or ErrApiKeyNotFound
	UserApiKeyByToken(session psql.Session, token string) (UserApiKeyHolder, error)
	// UserApiKeySignIn is UserApiKeyByToken for a request signing in: it also records when the key was last used, at
	// most once per ApiKeyUseInterval, so the caller's transaction must commit
	UserApiKeySignIn(session psql.Session, token string) (UserApiKeyHolder, error)

	// RolesAll is every role, active or not
	RolesAll(session psql.Session) ([]Role, error)
	// RolesGet returns the roles of ids that exist, in no particular order
	RolesGet(session psql.Session, ids []uuid.UUID) ([]Role, error)
	// RolesCreate adds roles, returned in input order, or ErrRoleNameTaken
	RolesCreate(session psql.Session, inputs []RoleCreate) ([]Role, error)
	// RolesUpdate changes roles and returns those that exist, or ErrRoleNameTaken
	RolesUpdate(session psql.Session, inputs []RoleUpdate) ([]Role, error)
	// RolesActive activates or deactivates roles: an inactive one grants nothing
	RolesActive(session psql.Session, ids []uuid.UUID, active bool) ([]Role, error)
	// RolePermissions is the permissions roleIds hold
	RolePermissions(session psql.Session, roleIds []uuid.UUID) ([]RolePermission, error)
	// RolesLinkPermissions gives each of roleIds each permission named, or takes them away, and returns how many
	// links changed. Names with no permission row are skipped.
	RolesLinkPermissions(session psql.Session, roleIds []uuid.UUID, permissions []string, linked bool) (int64, error)
	// PermissionsAll is every permission row, by name
	PermissionsAll(session psql.Session) ([]Permission, error)
	// PermissionsEnsure adds a row for each name that has none
	PermissionsEnsure(session psql.Session, names []string) error
	// SeedPermissions ensures a row for each of the app's permissions and gives the role named role every permission
	// row, so it holds whatever the app adds later. Idempotent; no role by that name is an error.
	SeedPermissions(session psql.Session, permissions []string, role string) error
	// UserRolesAdd gives users[i] role roles[i], pair by pair, and returns how many. A pair that exists is an error.
	UserRolesAdd(session psql.Session, users, roles []uuid.UUID) (int64, error)
	// UserRolesLink gives each of userIds each of roleIds, skipping pairs that exist, or takes them away, and returns
	// how many links changed
	UserRolesLink(session psql.Session, userIds, roleIds []uuid.UUID, linked bool) (int64, error)
	// UserHasPermission is whether the user holds the permission (UserHoldsPermission)
	UserHasPermission(session psql.Session, userId uuid.UUID, permission string) (bool, error)
	// UserPermissions is the names of the permissions the user holds (HeldPermissionsFrom, active users), by name
	UserPermissions(session psql.Session, userId uuid.UUID) ([]string, error)
}

// PostgresAccess is the AccessStore on the tables of schema/, found through the connection's search_path
type PostgresAccess struct{}

var _ AccessStore = PostgresAccess{}

var roleColumnNames = []string{"id", "name", "active", "description", "new_user_default"}

func roleColumns(alias string) []psql.Expr {
	cols := make([]psql.Expr, len(roleColumnNames))
	for i, name := range roleColumnNames {
		cols[i] = psql.QI(alias, name)
	}
	return cols
}

/*
HeldPermissionsFrom selects sel from the one join for "holds a permission through an active role": user_roles ur, its
role r while active, the role's role_permissions rp and their permissions p. With activeUsers, only active users hold
their permissions: joins users u too. Filter on ur.user_id and p.name. Aliases are HeldPermissionsAliases(prefix), so a
subquery's don't clash with its outer query's.
*/
func HeldPermissionsFrom(sel psql.SelectClause, prefix string, activeUsers bool) psql.JoinClause {
	ur, r, rp, p, u := HeldPermissionsAliases(prefix)
	q := sel.From(psql.Raw("user_roles")).As(ur).
		Join(psql.Raw("roles")).As(r).On(psql.QI(r, "id").EQ(psql.QI(ur, "role_id")), psql.QI(r, "active")).
		Join(psql.Raw("role_permissions")).As(rp).On(psql.QI(rp, "role_id").EQ(psql.QI(r, "id"))).
		Join(psql.Raw("permissions")).As(p).On(psql.QI(p, "id").EQ(psql.QI(rp, "permission_id")))
	if activeUsers {
		q = q.Join(psql.Raw("users")).As(u).On(psql.QI(u, "id").EQ(psql.QI(ur, "user_id")), psql.QI(u, "active"))
	}
	return q
}

// HeldPermissionsAliases are HeldPermissionsFrom's aliases for prefix: user_roles ur, roles r, role_permissions rp,
// permissions p and users u, each prefix + its name, for a caller that filters on them
func HeldPermissionsAliases(prefix string) (ur, r, rp, p, u string) {
	return prefix + "ur", prefix + "r", prefix + "rp", prefix + "p", prefix + "u"
}

// UserHoldsPermission is whether the user holds the permission, as an expression a hot path can read in a statement
// it runs anyway: while both the user and a role granting it are active
func UserHoldsPermission(userId uuid.UUID, permission string) psql.Expr {
	return psql.Exists(HeldPermissionsFrom(psql.Select(psql.Raw("1")), "", true).
		Where(psql.QI("ur", "user_id").EQ(psql.Arg(userId)), psql.QI("p", "name").EQ(psql.Arg(permission))))
}

// roleNameTaken is err as ErrRoleNameTaken when it broke roles_name_key, keeping the cause reachable
func roleNameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "roles_name_key" {
		return fmt.Errorf("%w: %w", ErrRoleNameTaken, err)
	}
	return err
}

func (PostgresAccess) RolesAll(session psql.Session) ([]Role, error) {
	return psql.Scan[Role](session, psql.Select(roleColumns("r")...).From(psql.Raw("roles")).As("r"))
}

func (PostgresAccess) RolesGet(session psql.Session, ids []uuid.UUID) ([]Role, error) {
	if len(ids) == 0 {
		return []Role{}, nil
	}
	return psql.Scan[Role](session, psql.Select(roleColumns("r")...).From(psql.Raw("roles")).As("r").
		Where(psql.QI("r", "id").EQ(psql.Any(psql.Arg(ids)))))
}

func (PostgresAccess) RolesCreate(session psql.Session, inputs []RoleCreate) ([]Role, error) {
	if len(inputs) == 0 {
		return []Role{}, nil
	}
	rows := make([]psql.Expr, len(inputs))
	for i, input := range inputs {
		id, description := psql.Expr(psql.Raw("default")), psql.Expr(psql.Raw("default"))
		if input.Id != uuid.Nil {
			id = psql.Arg(input.Id)
		}
		if d, ok := input.Description.Get(); ok {
			description = psql.Arg(d)
		}
		rows[i] = psql.Tuple(id, psql.Arg(input.Name), description)
	}
	created, err := psql.Scan[Role](session, psql.Insert("roles as r", "id", "name", "description").
		Values(rows...).Returning(roleColumns("r")...))
	if err != nil {
		return nil, roleNameTaken(err)
	}
	// names are unique, and tell rows apart even when only the database knew their id
	byName := make(map[string]Role, len(created))
	for _, role := range created {
		byName[role.Name] = role
	}
	ordered := make([]Role, len(inputs))
	for i, input := range inputs {
		ordered[i] = byName[input.Name]
	}
	return ordered, nil
}

// updateArg is a column's new value and whether it's set, as two values of an update row
func updateArg[T any](v omit.Val[T], pgType string) []psql.Expr {
	if value, ok := v.Get(); ok {
		return []psql.Expr{psql.Cast(psql.Arg(value), pgType), psql.Raw("true")}
	}
	return []psql.Expr{psql.Cast(psql.Raw("null"), pgType), psql.Raw("false")}
}

func (PostgresAccess) RolesUpdate(session psql.Session, inputs []RoleUpdate) ([]Role, error) {
	if len(inputs) == 0 {
		return []Role{}, nil
	}
	seen := make(map[uuid.UUID]bool, len(inputs))
	rows := make([]psql.Expr, len(inputs))
	for i, input := range inputs {
		if seen[input.Id] {
			return nil, fmt.Errorf("auth: role %s is updated twice", input.Id)
		}
		seen[input.Id] = true
		row := []psql.Expr{psql.Cast(psql.Arg(input.Id), "uuid")}
		row = append(row, updateArg(input.Name, "text")...)
		row = append(row, updateArg(input.Description, "text")...)
		row = append(row, updateArg(input.Active, "boolean")...)
		row = append(row, updateArg(input.NewUserDefault, "boolean")...)
		rows[i] = psql.Tuple(row...)
	}
	set := func(col string) psql.SetClause {
		return psql.SetAs(psql.Raw(col), psql.Case(psql.When(psql.QI("i", col+"_present"), psql.QI("i", col))).Else(psql.QI("t", col)))
	}
	updated, err := psql.Scan[Role](session, psql.Update("roles t", set("name"), set("description"), set("active"), set("new_user_default")).
		From(psql.Values(rows...)).
		AsTable("i", "id", "name", "name_present", "description", "description_present", "active", "active_present",
			"new_user_default", "new_user_default_present").
		Where(psql.QI("i", "id").EQ(psql.QI("t", "id"))).
		Returning(roleColumns("t")...))
	if err != nil {
		return nil, roleNameTaken(err)
	}
	return updated, nil
}

func (s PostgresAccess) RolesActive(session psql.Session, ids []uuid.UUID, active bool) ([]Role, error) {
	inputs := make([]RoleUpdate, 0, len(ids))
	for _, id := range ids {
		if !slices.ContainsFunc(inputs, func(i RoleUpdate) bool { return i.Id == id }) {
			inputs = append(inputs, RoleUpdate{Id: id, Active: omit.From(active)})
		}
	}
	return s.RolesUpdate(session, inputs)
}

func (PostgresAccess) RolePermissions(session psql.Session, roleIds []uuid.UUID) ([]RolePermission, error) {
	if len(roleIds) == 0 {
		return []RolePermission{}, nil
	}
	return psql.Scan[RolePermission](session, psql.Select(
		psql.QI("rp", "role_id"),
		psql.QI("p", "id").As("permission_id"),
		psql.QI("p", "name").As("permission_name"),
	).From(psql.Raw("role_permissions")).As("rp").
		Join(psql.Raw("permissions")).As("p").On(psql.QI("p", "id").EQ(psql.QI("rp", "permission_id"))).
		Where(psql.QI("rp", "role_id").EQ(psql.Any(psql.Arg(roleIds)))).
		OrderBy(psql.Order{Expr: psql.QI("p", "name")}))
}

func (PostgresAccess) RolesLinkPermissions(session psql.Session, roleIds []uuid.UUID, permissions []string, linked bool) (int64, error) {
	if len(roleIds) == 0 || len(permissions) == 0 {
		return 0, nil
	}
	if linked {
		return psql.Exec(session, psql.Insert("role_permissions", "role_id", "permission_id").
			Select(psql.QI("r", "id"), psql.QI("p", "id")).
			From(psql.Raw("roles")).As("r").
			CrossJoin(psql.Raw("permissions")).As("p").
			Where(psql.QI("r", "id").EQ(psql.Any(psql.Arg(roleIds))), psql.QI("p", "name").EQ(psql.Any(psql.Arg(permissions)))).
			OnConflict("role_id", "permission_id").DoNothing())
	}
	return psql.Exec(session, psql.Delete("role_permissions").As("rp").Where(
		psql.QI("rp", "role_id").EQ(psql.Any(psql.Arg(roleIds))),
		psql.QI("rp", "permission_id").EQ(psql.Any(psql.Select(psql.QI("p", "id")).From(psql.Raw("permissions")).As("p").
			Where(psql.QI("p", "name").EQ(psql.Any(psql.Arg(permissions)))))),
	))
}

func (PostgresAccess) PermissionsAll(session psql.Session) ([]Permission, error) {
	return psql.Scan[Permission](session, psql.Select(psql.QI("p", "id"), psql.QI("p", "name")).
		From(psql.Raw("permissions")).As("p").
		OrderBy(psql.Order{Expr: psql.QI("p", "name")}))
}

func (PostgresAccess) PermissionsEnsure(session psql.Session, names []string) error {
	if len(names) == 0 {
		return nil
	}
	rows := make([]psql.Expr, len(names))
	for i, name := range names {
		rows[i] = psql.Tuple(psql.Arg(name))
	}
	_, err := psql.Exec(session, psql.Insert("permissions", "name").Values(rows...).OnConflict("name").DoNothing())
	return err
}

func (s PostgresAccess) SeedPermissions(session psql.Session, permissions []string, role string) error {
	if err := s.PermissionsEnsure(session, permissions); err != nil {
		return err
	}
	roles, err := psql.Scan[struct {
		Id uuid.UUID `db:"id"`
	}](session, psql.Select(psql.QI("r", "id")).From(psql.Raw("roles")).As("r").Where(psql.QI("r", "name").EQ(psql.Arg(role))))
	if err != nil {
		return err
	}
	if len(roles) == 0 {
		return fmt.Errorf("auth: no role named %q to seed permissions to", role)
	}
	_, err = psql.Exec(session, psql.Insert("role_permissions", "role_id", "permission_id").
		Select(psql.Cast(psql.Arg(roles[0].Id), "uuid"), psql.QI("p", "id")).
		From(psql.Raw("permissions")).As("p").
		OnConflict("role_id", "permission_id").DoNothing())
	return err
}

// unnestPairs selects user_id, role_id pairs users[i], roles[i], as two arrays: any count stays under Postgres'
// parameter limit
func unnestPairs(users, roles []uuid.UUID) psql.FromClause {
	return psql.Select(psql.Raw("*")).From(psql.Func("unnest", psql.Cast(psql.Arg(users), "uuid[]"), psql.Cast(psql.Arg(roles), "uuid[]")))
}

func (PostgresAccess) UserRolesAdd(session psql.Session, users, roles []uuid.UUID) (int64, error) {
	if len(users) != len(roles) {
		return 0, fmt.Errorf("auth: %d users for %d roles", len(users), len(roles))
	}
	if len(users) == 0 {
		return 0, nil
	}
	return psql.Exec(session, psql.Insert("user_roles", "user_id", "role_id").SelectQuery(unnestPairs(users, roles)))
}

func (PostgresAccess) UserRolesLink(session psql.Session, userIds, roleIds []uuid.UUID, linked bool) (int64, error) {
	if len(userIds) == 0 || len(roleIds) == 0 {
		return 0, nil
	}
	if !linked {
		return psql.Exec(session, psql.Delete("user_roles").As("ur").Where(
			psql.QI("ur", "user_id").EQ(psql.Any(psql.Arg(userIds))),
			psql.QI("ur", "role_id").EQ(psql.Any(psql.Arg(roleIds))),
		))
	}
	users := make([]uuid.UUID, 0, len(userIds)*len(roleIds))
	roles := make([]uuid.UUID, 0, len(userIds)*len(roleIds))
	for _, user := range userIds {
		for _, role := range roleIds {
			users, roles = append(users, user), append(roles, role)
		}
	}
	return psql.Exec(session, psql.Insert("user_roles", "user_id", "role_id").SelectQuery(unnestPairs(users, roles).
		OnConflict("user_id", "role_id").DoNothing()))
}

func (PostgresAccess) UserHasPermission(session psql.Session, userId uuid.UUID, permission string) (bool, error) {
	return psql.Scalar[bool](session, psql.Select(UserHoldsPermission(userId, permission)))
}

func (PostgresAccess) UserPermissions(session psql.Session, userId uuid.UUID) ([]string, error) {
	rows, err := psql.Scan[struct {
		Name string `db:"name"`
	}](session, HeldPermissionsFrom(psql.SelectDistinct(psql.QI("p", "name")), "", true).
		Where(psql.QI("ur", "user_id").EQ(psql.Arg(userId))).
		OrderBy(psql.Order{Expr: psql.QI("p", "name")}))
	if err != nil {
		return nil, err
	}
	names := make([]string, len(rows))
	for i, row := range rows {
		names[i] = row.Name
	}
	return names, nil
}
