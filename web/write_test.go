package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

type testSession struct {
	actor  string
	dryRun bool
}

// fakeWrites runs writes in a fake transaction that records whether it was open when the auth failure answered, and
// whether it committed. authorize decides the check.
func fakeWrites(open *bool, committed *bool, authorize func(*testSession, WriteAuth[string]) (bool, func())) Writes[testSession, string, string] {
	return Writes[testSession, string, string]{
		RunWrite: func(_ context.Context, dryRun bool, write func(*testSession) error) error {
			*open = true
			defer func() { *open = false }()
			err := write(&testSession{dryRun: dryRun})
			*committed = err == nil && !dryRun
			return err
		},
		Authorize: func(session *testSession, _ *RequestContext[testSession], auth WriteAuth[string]) (bool, func()) {
			return authorize(session, auth)
		},
		Actor:      func(s testSession) string { return s.actor },
		Recoverer:  func(_ bool, next http.HandlerFunc) http.HandlerFunc { return next },
		WriteError: func(w http.ResponseWriter, _ *http.Request, _ bool, status int, _ string) { w.WriteHeader(status) },
		Refresh:    Refresher{Headers: NewHeaders(DefaultHeaderPrefix), Router: http.NewServeMux()},
		Refusal:    func(error) (string, bool) { return "", false },
	}
}

func TestWriteAnswersAuthFailureAfterTheWrite(t *testing.T) {
	var open, committed, answered, answeredOpen, ran bool
	c := fakeWrites(&open, &committed, func(*testSession, WriteAuth[string]) (bool, func()) {
		return false, func() { answered, answeredOpen = true, open }
	})
	c.Write("perm", func(RequestContext[testSession]) WriteHandlerOutput {
		ran = true
		return WriteHandlerOutput{}
	})(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/action", nil))
	if ran || committed || !answered || answeredOpen {
		t.Fatalf("handler ran %v, committed %v, failure answered %v, inside the write %v", ran, committed, answered, answeredOpen)
	}
}

func TestBrowserJSONWriteCommitsOnSuccess(t *testing.T) {
	var open, committed bool
	c := fakeWrites(&open, &committed, func(s *testSession, _ WriteAuth[string]) (bool, func()) {
		s.actor = "maya"
		return true, nil
	})
	var actor string
	rr := httptest.NewRecorder()
	c.BrowserJSONWrite("perm", func(req RequestContext[testSession]) error {
		actor = req.Session.actor
		return nil
	})(rr, httptest.NewRequest(http.MethodPost, "/action", nil))
	if rr.Code != http.StatusNoContent || !committed || actor != "maya" {
		t.Fatalf("status %d, committed %v, actor %q", rr.Code, committed, actor)
	}
}

func TestJSONWriteDryRunRollsBack(t *testing.T) {
	var open, committed bool
	var auth WriteAuth[string]
	c := fakeWrites(&open, &committed, func(_ *testSession, a WriteAuth[string]) (bool, func()) {
		auth = a
		return true, nil
	})
	var sawDryRun bool
	req := httptest.NewRequest(http.MethodPost, "/api", nil)
	req.Header.Set(c.Refresh.Headers.DryRun, "true")
	rr := httptest.NewRecorder()
	c.JSONWrite("perm", func(req RequestContext[testSession]) ApiWriteHandlerOutput {
		sawDryRun = req.Session.dryRun
		return ApiWriteHandlerOutput{JSON: []byte(`{}`)}
	})(rr, req)
	if !auth.API || auth.Permission != "perm" || !sawDryRun || committed || rr.Body.String() != `{}` {
		t.Fatalf("auth %+v, dry run %v, committed %v, body %q", auth, sawDryRun, committed, rr.Body.String())
	}
}
