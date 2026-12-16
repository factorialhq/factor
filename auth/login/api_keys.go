package login

import (
	"encoding/json"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/web"
)

// CreateApiKey is a browser write that creates one API key: its body is a one element JSON array of create's input,
// create returns the new key's token, and reveal is the patch that shows it, once (only its hash is stored).
func CreateApiKey[S, T any](
	create func(S, T) (string, error),
	reveal func(token string) (web.PatchElements, error),
) web.WriteHandlerFunc[S] {
	return func(req web.RequestContext[S]) web.WriteHandlerOutput {
		var input []T
		errs.AssertErrExternal(json.NewDecoder(req.Request.Body).Decode(&input), "error parsing API key request")
		errs.AssertExternal(len(input) == 1, "can only create one API key at a time")
		token, err := create(req.Session, input[0])
		web.AssertDataErr(err, "error creating API key")
		patch, err := reveal(token)
		errs.AssertErrInternal(err, "rendering new API key")
		return web.WriteHandlerOutput{Elements: []web.PatchElements{patch}}
	}
}
