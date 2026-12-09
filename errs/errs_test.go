package errs

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

type recorded struct {
	status int
	msg    string
	called bool
}

func serve(t *testing.T, header http.Header, panicWith any) recorded {
	t.Helper()
	var got recorded
	handler := Recoverer(func(w http.ResponseWriter, r *http.Request, status int, msg string) {
		got = recorded{status: status, msg: msg, called: true}
	}, func(w http.ResponseWriter, r *http.Request) {
		if panicWith != nil {
			panic(panicWith)
		}
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for k, v := range header {
		req.Header[k] = v
	}
	handler(httptest.NewRecorder(), req)
	return got
}

func TestRecovererMapsPanicsToStatus(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		panic  func()
		status int
		msg    string
	}{
		{"assert external", func() { AssertExternal(false, "name is required") }, http.StatusBadRequest, "name is required"},
		{"assert err external", func() { AssertErrExternal(errors.New("db"), "could not save") }, http.StatusBadRequest, "could not save"},
		{"assert err external no msg", func() { AssertErrExternalNoMsg(errors.New("bad input")) }, http.StatusBadRequest, "bad input"},
		{"permission", func() { panic(NewPermissionError("not yours")) }, http.StatusForbidden, "not yours"},
		{"wrapped permission", func() { panic(fmt.Errorf("saving: %w", NewPermissionError("not yours"))) }, http.StatusForbidden, "not yours"},
		{"wrapped validation", func() { panic(fmt.Errorf("saving: %w", NewValidationError("too long"))) }, http.StatusBadRequest, "too long"},
		{"assert internal hides message", func() { AssertInternal(false, "secret invariant") }, http.StatusInternalServerError, "Internal Server Error"},
		{"assert err internal", func() { AssertErrInternal(errors.New("db"), "secret") }, http.StatusInternalServerError, "Internal Server Error"},
		{"assert err internal no msg", func() { AssertErrInternalNoMsg(errors.New("db")) }, http.StatusInternalServerError, "Internal Server Error"},
		{"string panic", func() { panic("boom") }, http.StatusInternalServerError, "Internal Server Error"},
		{"other value", func() { panic(42) }, http.StatusInternalServerError, "Internal Server Error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var got recorded
			handler := Recoverer(func(w http.ResponseWriter, r *http.Request, status int, msg string) {
				got = recorded{status: status, msg: msg, called: true}
			}, func(w http.ResponseWriter, r *http.Request) { c.panic() })
			handler(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			if !got.called || got.status != c.status || got.msg != c.msg {
				t.Fatalf("got %+v, want %d %q", got, c.status, c.msg)
			}
		})
	}
}

func TestRecovererPassesThroughWithoutPanic(t *testing.T) {
	t.Parallel()
	if got := serve(t, nil, nil); got.called {
		t.Fatalf("onError called without a panic: %+v", got)
	}
}

func TestRecovererPanicsOnForAbortAndUpgrade(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		header http.Header
		value  any
	}{
		{"abort handler", nil, http.ErrAbortHandler},
		{"upgraded connection", http.Header{"Connection": {"Upgrade"}}, NewValidationError("x")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			defer func() {
				if rvr := recover(); rvr != c.value {
					t.Fatalf("recovered %v, want %v", rvr, c.value)
				}
			}()
			serve(t, c.header, c.value)
			t.Fatal("Recoverer swallowed the panic")
		})
	}
}

func TestValidationErrorFromKeepsCause(t *testing.T) {
	t.Parallel()
	cause := &PermissionError{Message: "cause"}
	err := NewValidationErrorFrom("readable", cause)
	if err.Error() != "readable" {
		t.Fatalf("message %q", err.Error())
	}
	var got *PermissionError
	if !errors.As(err, &got) || got != cause {
		t.Fatal("cause not reachable through errors.As")
	}
	if !errors.Is(err, cause) {
		t.Fatal("cause not reachable through errors.Is")
	}
	if errors.Unwrap(NewValidationError("plain")) != nil {
		t.Fatal("plain validation error has a cause")
	}
}

func TestCheckAndCollect(t *testing.T) {
	t.Parallel()
	if Check(nil) {
		t.Fatal("Check(nil) is true")
	}
	if !Check(fmt.Errorf("wrapped: %w", errors.ErrUnsupported)) {
		t.Fatal("Check(err) is false")
	}
	errs := CollectNonNilErr(nil, nil)
	errs = CollectNonNilErr(errs, errors.New("a"))
	if len(errs) != 1 {
		t.Fatalf("collected %d errors, want 1", len(errs))
	}
}
