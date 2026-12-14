package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"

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

// apiKeyHash is what api_keys.key_hash stores for token
func apiKeyHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

var apiKeyColumnNames = []string{"id", "key_type", "description", "created_at", "expires_at", "revoked_at"}

func apiKeyColumns(alias string) []psql.Expr {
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
	).From(psql.Raw("user_api_keys")).As("ua").
		Join(psql.Raw("api_keys")).As("a").On(psql.QI("a", "id").EQ(psql.QI("ua", "api_key_id")))
}

// insertApiKeys adds api_keys rows of keyType under ids, one per token, and returns them in input order
func insertApiKeys(session psql.Session, keyType string, ids []uuid.UUID, tokens []string, descriptions []string) ([]ApiKey, error) {
	rows := make([]psql.Expr, len(ids))
	for i := range ids {
		rows[i] = psql.Tuple(psql.Arg(ids[i]), psql.Arg(apiKeyHash(tokens[i])), psql.Arg(keyType), psql.Arg(descriptions[i]))
	}
	created, err := psql.Scan[ApiKey](session, psql.Insert("api_keys as a", "id", "key_hash", "key_type", "description").
		Values(rows...).Returning(apiKeyColumns("a")...))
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
	apiKeyIds, tokens, descriptions := make([]uuid.UUID, len(inputs)), make([]string, len(inputs)), make([]string, len(inputs))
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
		apiKeyIds[i], tokens[i], descriptions[i] = apiKeyId, input.Token, input.Description
		links[i] = psql.Tuple(psql.Arg(id), psql.Arg(apiKeyId), psql.Arg(ApiKeyTypeUser), psql.Arg(input.UserId))
	}
	if _, err := insertApiKeys(session, ApiKeyTypeUser, apiKeyIds, tokens, descriptions); err != nil {
		return nil, err
	}
	if _, err := psql.Exec(session, psql.Insert("user_api_keys", "id", "api_key_id", "api_key_type", "user_id").Values(links...)); err != nil {
		return nil, err
	}
	created, err := psql.Scan[UserApiKey](session, userApiKeysFrom().Where(psql.QI("ua", "api_key_id").EQ(psql.Any(psql.Arg(apiKeyIds)))))
	if err != nil {
		return nil, err
	}
	byApiKey := make(map[uuid.UUID]UserApiKey, len(created))
	for _, key := range created {
		byApiKey[key.ApiKeyId] = key
	}
	ordered := make([]UserApiKey, len(inputs))
	for i, apiKeyId := range apiKeyIds {
		ordered[i] = byApiKey[apiKeyId]
	}
	return ordered, nil
}

func (PostgresAccess) ApiKeysGet(session psql.Session, ids []uuid.UUID) ([]ApiKey, error) {
	if len(ids) == 0 {
		return []ApiKey{}, nil
	}
	return psql.Scan[ApiKey](session, psql.Select(apiKeyColumns("a")...).From(psql.Raw("api_keys")).As("a").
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

func (PostgresAccess) ApiKeysRevoke(session psql.Session, ids []uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	return psql.Exec(session, psql.Update("api_keys a", psql.Set("revoked_at", psql.Raw("now()"))).Where(
		psql.QI("a", "id").EQ(psql.Any(psql.Arg(ids))),
		psql.QI("a", "revoked_at").IsNull(),
	))
}

func (PostgresAccess) OrgApiKeyByToken(session psql.Session, token string) (ApiKey, error) {
	keys, err := psql.Scan[ApiKey](session, psql.Select(apiKeyColumns("a")...).From(psql.Raw("api_keys")).As("a").
		Where(append(apiKeyValid("a"),
			psql.QI("a", "key_hash").EQ(psql.Arg(apiKeyHash(token))),
			psql.QI("a", "key_type").EQ(psql.Arg(ApiKeyTypeOrg)),
		)...))
	if err != nil {
		return ApiKey{}, err
	}
	if len(keys) == 0 {
		return ApiKey{}, ErrApiKeyNotFound
	}
	return keys[0], nil
}

func (PostgresAccess) UserApiKeyByToken(session psql.Session, token string) (UserApiKeyHolder, error) {
	holders, err := psql.Scan[UserApiKeyHolder](session, psql.Select(
		psql.QI("u", "id").As("user_id"),
		psql.QI("u", "time_zone"),
		psql.QI("ua", "id").As("user_api_key_id"),
	).From(psql.Raw("api_keys")).As("a").
		Join(psql.Raw("user_api_keys")).As("ua").On(psql.QI("ua", "api_key_id").EQ(psql.QI("a", "id"))).
		Join(psql.Raw("users")).As("u").On(psql.QI("u", "id").EQ(psql.QI("ua", "user_id"))).
		Where(append(apiKeyValid("a"),
			psql.QI("a", "key_hash").EQ(psql.Arg(apiKeyHash(token))),
			psql.QI("a", "key_type").EQ(psql.Arg(ApiKeyTypeUser)),
			psql.QI("u", "active"),
		)...))
	if err != nil {
		return UserApiKeyHolder{}, err
	}
	if len(holders) == 0 {
		return UserApiKeyHolder{}, ErrApiKeyNotFound
	}
	return holders[0], nil
}
