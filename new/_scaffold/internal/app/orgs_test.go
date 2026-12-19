package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/auth/login"

	"github.com/google/uuid"
)

// reads and writes check Public and SignedIn alike, without asking a role: anyone, or anyone signed in, may
func TestRefusalForPublicAndSignedIn(t *testing.T) {
	t.Parallel()
	a := &App{refusals: login.Refusals{LoginPath: R_LOGIN}}
	signedIn := Session{User: auth.User{Id: uuid.Must(uuid.NewV7())}}
	for _, read := range []bool{true, false} {
		for _, c := range []struct {
			name       string
			s          Session
			permission Permission
			refused    bool
		}{
			{"public, signed out", Session{}, Public, false},
			{"public, signed in", signedIn, Public, false},
			{"signed in", signedIn, SignedIn, false},
			{"signed out", Session{}, SignedIn, true},
			{"a permission, signed out", Session{}, NotesRead, true},
		} {
			refuse, err := a.refusalFor(c.s, c.permission, false, read)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if (refuse != nil) != c.refused {
				t.Fatalf("%s (read %v): want refused %v", c.name, read, c.refused)
			}
			if refuse != nil {
				w := httptest.NewRecorder()
				refuse(w, httptest.NewRequest(http.MethodGet, R_NOTES, nil))
				if w.Code != http.StatusFound {
					t.Fatalf("%s: want a signed-out browser sent to sign in, got %d", c.name, w.Code)
				}
			}
		}
	}
}
