package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
)

// NewApiKeyToken is a new key's token: prefix, which tells the app what kind of key a bearer sends, then 32 random
// bytes. Shown once: only its hash is stored.
func NewApiKeyToken(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// ApiKeyHash is what api_keys.key_hash stores for token
func ApiKeyHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

var apiKeyColumnNames = []string{"id", "key_type", "description", "created_at", "expires_at", "revoked_at", "last_used_at"}

// ApiKeyColumns selects an ApiKey's columns from api_keys alias, for an app query that joins the keys its own table
// owns, to scan into a struct that embeds ApiKey
func ApiKeyColumns(alias string) []psql.Expr {
	cols := make([]psql.Expr, len(apiKeyColumnNames))
	for i, name := range apiKeyColumnNames {
		cols[i] = psql.QI(alias, name)
	}
	return cols
}

// apiKeyValid is whether key alias works today: not expired, and not revoked, or revoked only from a later time
func apiKeyValid(alias string) []psql.Expr {
	return []psql.Expr{
		psql.QI(alias, "expires_at").GT(psql.Raw("now()")),
		psql.Coalesce(psql.QI(alias, "revoked_at").GT(psql.Raw("now()")), psql.Raw("true")),
	}
}

// ApiKeyMatches is whether api_keys alias is the valid key of keyType that token is, as filters, so the app can find the
// owner of an ORG key in the same statement. The one way an ORG key authenticates.
func ApiKeyMatches(alias, token, keyType string) []psql.Expr {
	// an empty token matches no key, even one stored before keys refused it
	if token == "" {
		return []psql.Expr{psql.Raw("false")}
	}
	return append(apiKeyValid(alias),
		psql.QI(alias, "key_hash").EQ(psql.Arg(ApiKeyHash(token))),
		psql.QI(alias, "key_type").EQ(psql.Arg(keyType)),
	)
}

// userApiKeysFrom selects a UserApiKey's columns from user_api_keys ua joined with api_keys a
func userApiKeysFrom() psql.JoinClause {
	return psql.Select(
		psql.QI("ua", "id"),
		psql.QI("ua", "api_key_id"),
		psql.QI("ua", "user_id"),
		psql.QI("a", "description"),
		psql.QI("a", "created_at"),
		psql.QI("a", "expires_at"),
		psql.QI("a", "revoked_at"),
		psql.QI("a", "last_used_at"),
	).From(psql.Raw("user_api_keys")).As("ua").
		Join(psql.Raw("api_keys")).As("a").On(psql.QI("a", "id").EQ(psql.QI("ua", "api_key_id")))
}

// insertApiKeys adds api_keys rows of keyType under ids, one per token, and returns them in input order
func insertApiKeys(session psql.Session, keyType string, ids []uuid.UUID, tokens []string, descriptions []string) ([]ApiKey, error) {
	rows := make([]psql.Expr, len(ids))
	for i := range ids {
		// the hash of an empty token would authenticate an empty bearer
		if tokens[i] == "" {
			return nil, errors.New("auth: an API key needs a token")
		}
		rows[i] = psql.Tuple(psql.Arg(ids[i]), psql.Arg(ApiKeyHash(tokens[i])), psql.Arg(keyType), psql.Arg(descriptions[i]))
	}
	created, err := psql.Scan[ApiKey](session, psql.Insert("api_keys as a", "id", "key_hash", "key_type", "description").
		Values(rows...).Returning(ApiKeyColumns("a")...))
	if err != nil {
		return nil, err
	}
	byId := make(map[uuid.UUID]ApiKey, len(created))
	for _, key := range created {
		byId[key.Id] = key
	}
	ordered := make([]ApiKey, len(ids))
	for i, id := range ids {
		ordered[i] = byId[id]
	}
	return ordered, nil
}

// orNewId is id, or a new uuidv7 when it's zero
func orNewId(id uuid.UUID) (uuid.UUID, error) {
	if id != uuid.Nil {
		return id, nil
	}
	return uuid.NewV7()
}

func (PostgresAccess) OrgApiKeysCreate(session psql.Session, inputs []OrgApiKeyCreate) ([]ApiKey, error) {
	if len(inputs) == 0 {
		return []ApiKey{}, nil
	}
	ids, tokens, descriptions := make([]uuid.UUID, len(inputs)), make([]string, len(inputs)), make([]string, len(inputs))
	for i, input := range inputs {
		id, err := orNewId(input.Id)
		if err != nil {
			return nil, err
		}
		ids[i], tokens[i], descriptions[i] = id, input.Token, input.Description
	}
	return insertApiKeys(session, ApiKeyTypeOrg, ids, tokens, descriptions)
}

func (s PostgresAccess) UserApiKeysCreate(session psql.Session, inputs []UserApiKeyCreate) ([]UserApiKey, error) {
	if len(inputs) == 0 {
		return []UserApiKey{}, nil
	}
	ids, apiKeyIds := make([]uuid.UUID, len(inputs)), make([]uuid.UUID, len(inputs))
	tokens, descriptions := make([]string, len(inputs)), make([]string, len(inputs))
	links := make([]psql.Expr, len(inputs))
	for i, input := range inputs {
		apiKeyId, err := uuid.NewV7()
		if err != nil {
			return nil, err
		}
		id, err := orNewId(input.Id)
		if err != nil {
			return nil, err
		}
		ids[i], apiKeyIds[i], tokens[i], descriptions[i] = id, apiKeyId, input.Token, input.Description
		links[i] = psql.Tuple(psql.Arg(id), psql.Arg(apiKeyId), psql.Arg(ApiKeyTypeUser), psql.Arg(input.UserId))
	}
	keys, err := insertApiKeys(session, ApiKeyTypeUser, apiKeyIds, tokens, descriptions)
	if err != nil {
		return nil, err
	}
	if _, err := psql.Exec(session, psql.Insert("user_api_keys", "id", "api_key_id", "api_key_type", "user_id").Values(links...)); err != nil {
		return nil, err
	}
	created := make([]UserApiKey, len(inputs))
	for i, key := range keys {
		created[i] = UserApiKey{
			Id: ids[i], ApiKeyId: key.Id, UserId: inputs[i].UserId, Description: key.Description,
			CreatedAt: key.CreatedAt, ExpiresAt: key.ExpiresAt, RevokedAt: key.RevokedAt,
		}
	}
	return created, nil
}

func (PostgresAccess) ApiKeysGet(session psql.Session, ids []uuid.UUID) ([]ApiKey, error) {
	if len(ids) == 0 {
		return []ApiKey{}, nil
	}
	return psql.Scan[ApiKey](session, psql.Select(ApiKeyColumns("a")...).From(psql.Raw("api_keys")).As("a").
		Where(psql.QI("a", "id").EQ(psql.Any(psql.Arg(ids)))))
}

func (PostgresAccess) UserApiKeysGet(session psql.Session, ids []uuid.UUID) ([]UserApiKey, error) {
	if len(ids) == 0 {
		return []UserApiKey{}, nil
	}
	return psql.Scan[UserApiKey](session, userApiKeysFrom().Where(psql.QI("ua", "id").EQ(psql.Any(psql.Arg(ids)))))
}

func (PostgresAccess) UserApiKeysList(session psql.Session) ([]UserApiKey, error) {
	return psql.Scan[UserApiKey](session, userApiKeysFrom().
		OrderBy(psql.Order{Expr: psql.QI("a", "created_at"), Desc: true}, psql.Order{Expr: psql.QI("a", "id"), Desc: true}))
}

// UserApiKeysPage orders by api_keys id: UserApiKeysCreate makes them uuidv7s, which sort by when they were made
func (PostgresAccess) UserApiKeysPage(session psql.Session, q UserApiKeysQuery) ([]UserApiKey, error) {
	where := []psql.Expr{psql.Raw("true")}
	if q.UserId != uuid.Nil {
		where = append(where, psql.QI("ua", "user_id").EQ(psql.Arg(q.UserId)))
	}
	if q.Before != uuid.Nil {
		where = append(where, psql.QI("a", "id").LT(psql.Arg(q.Before)))
	}
	return psql.Scan[UserApiKey](session, userApiKeysFrom().Where(where...).
		OrderBy(psql.Order{Expr: psql.QI("a", "id"), Desc: true}).Limit(psql.Arg(q.Limit)))
}

func (PostgresAccess) ApiKeysRevoke(session psql.Session, ids []uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	return psql.Exec(session, psql.Update("api_keys a", psql.Set("revoked_at", psql.Raw("now()"))).Where(
		psql.QI("a", "id").EQ(psql.Any(psql.Arg(ids))),
		psql.QI("a", "revoked_at").IsNull(),
	))
}

// userApiKeyFound is a valid USER key found by its token
type userApiKeyFound struct {
	UserApiKeyHolder
	ApiKeyId uuid.UUID `db:"api_key_id"`
	UseStale bool      `db:"use_stale"` // apiKeyUseStale
}

// apiKeyUseStale is whether key alias's last use is due to be recorded again
func apiKeyUseStale(alias string) psql.Expr {
	return psql.Coalesce(
		psql.QI(alias, "last_used_at").LT(psql.Raw(fmt.Sprintf("now() - interval '%d seconds'", int(ApiKeyUseInterval.Seconds())))),
		psql.Raw("true"),
	)
}

func findUserApiKey(session psql.Session, token string) (userApiKeyFound, error) {
	if token == "" {
		return userApiKeyFound{}, ErrApiKeyNotFound
	}
	found, err := psql.Scan[userApiKeyFound](session, psql.Select(
		psql.QI("u", "id").As("user_id"),
		psql.QI("u", "time_zone"),
		psql.QI("ua", "id").As("user_api_key_id"),
		psql.QI("ua", "api_key_id"),
		psql.Wrap(apiKeyUseStale("a")).As("use_stale"),
	).From(psql.Raw("api_keys")).As("a").
		Join(psql.Raw("user_api_keys")).As("ua").On(psql.QI("ua", "api_key_id").EQ(psql.QI("a", "id"))).
		Join(psql.Raw("users")).As("u").On(psql.QI("u", "id").EQ(psql.QI("ua", "user_id"))).
		Where(append(ApiKeyMatches("a", token, ApiKeyTypeUser), psql.QI("u", "active"))...))
	if err != nil {
		return userApiKeyFound{}, err
	}
	if len(found) == 0 {
		return userApiKeyFound{}, ErrApiKeyNotFound
	}
	// an app that scopes key_hash's uniqueness can hold one token twice: neither key is the one meant
	if len(found) > 1 {
		return userApiKeyFound{}, fmt.Errorf("auth: %d API keys share one token", len(found))
	}
	return found[0], nil
}

func (PostgresAccess) UserApiKeyByToken(session psql.Session, token string) (UserApiKeyHolder, error) {
	found, err := findUserApiKey(session, token)
	return found.UserApiKeyHolder, err
}

func (PostgresAccess) UserApiKeySignIn(session psql.Session, token string) (UserApiKeyHolder, error) {
	found, err := findUserApiKey(session, token)
	if err != nil || !found.UseStale {
		return found.UserApiKeyHolder, err
	}
	// checked again, as a concurrent request may have recorded it since
	_, err = psql.Exec(session, psql.Update("api_keys a", psql.Set("last_used_at", psql.Raw("now()"))).Where(
		psql.QI("a", "id").EQ(psql.Arg(found.ApiKeyId)),
		apiKeyUseStale("a"),
	))
	if err != nil {
		return UserApiKeyHolder{}, err
	}
	return found.UserApiKeyHolder, nil
}
