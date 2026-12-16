package login

import (
	"errors"
	"github.com/factorialhq/factor/errs"
	"github.com/factorialhq/factor/web"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type keyInput struct {
	Description string `json:"description"`
}

func createKeyRequest(body string) web.RequestContext[string] {
	return web.RequestContext[string]{
		Request: httptest.NewRequest(http.MethodPost, "/api-keys", strings.NewReader(body)),
		Session: "session",
	}
}

func reveal(token string) (web.PatchElements, error) {
	return web.PatchElements{Html: "<div>" + token + "</div>"}, nil
}

func TestCreateApiKeyRevealsTheNewToken(t *testing.T) {
	t.Parallel()
	handler := CreateApiKey(func(session string, input keyInput) (string, error) {
		if session != "session" || input.Description != "ci" {
			t.Fatalf("expected the request's session and input, got %q %+v", session, input)
		}
		return "token", nil
	}, reveal)
	out := handler(createKeyRequest(`[{"description":"ci"}]`))
	if len(out.Elements) != 1 || out.Elements[0].Html != "<div>token</div>" {
		t.Fatalf("expected the reveal patch, got %+v", out)
	}
}

// panicked is what fn panicked with, nil for nothing
func panicked(fn func()) (recovered any) {
	defer func() { recovered = recover() }()
	fn()
	return nil
}

func TestCreateApiKeyRefuses(t *testing.T) {
	t.Parallel()
	created := false
	handler := CreateApiKey(func(string, keyInput) (string, error) {
		created = true
		return "token", nil
	}, reveal)
	for _, body := range []string{`not json`, `[]`, `[{"description":"a"},{"description":"b"}]`} {
		var validation *errs.ValidationError
		if err, _ := panicked(func() { handler(createKeyRequest(body)) }).(error); !errors.As(err, &validation) {
			t.Fatalf("expected %s refused as a validation error, got %v", body, err)
		}
	}
	if created {
		t.Fatal("expected no key created from a refused request")
	}

	refused := CreateApiKey(func(string, keyInput) (string, error) {
		return "", errs.NewPermissionError("admins only")
	}, reveal)
	var permission *errs.PermissionError
	if err, _ := panicked(func() { refused(createKeyRequest(`[{}]`)) }).(error); !errors.As(err, &permission) {
		t.Fatalf("expected create's permission error as is, got %v", err)
	}
}
