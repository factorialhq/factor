package web

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/factorialhq/factor/errs"

	"github.com/google/uuid"
	"maragu.dev/gomponents"
	"maragu.dev/gomponents/html"
)

// testStd wraps a page in a <main> saying its page, and reads the id from the request's "id" query param
var testStd = Std[testSession]{
	Shell: func(req RequestContext[testSession], content gomponents.Node, page Page) gomponents.Node {
		return html.Main(html.TitleAttr(page.Title), gomponents.If(page.Live, html.Class("live")), content)
	},
	PathParam: func(r *http.Request, name string) string { return r.URL.Query().Get(name) },
}

func stdRequest(method, target, body string) RequestContext[testSession] {
	return RequestContext[testSession]{
		Request: httptest.NewRequest(method, target, strings.NewReader(body)),
		Session: testSession{actor: "maya"},
	}
}

// panicked is what f panicked with, nil when it didn't
func panicked(f func()) (rvr any) {
	defer func() { rvr = recover() }()
	f()
	return nil
}

func TestStdGetShellsTheRecord(t *testing.T) {
	id := uuid.New()
	handler := StdGet(testStd, func(s testSession, ids []uuid.UUID) []string {
		if len(ids) != 1 || ids[0] != id {
			return nil
		}
		return []string{s.actor}
	}, func(actor string, q url.Values) gomponents.Node {
		return html.P(gomponents.Text(actor + " " + q.Get("view")))
	}, Page{Live: true}, func(actor string) string { return actor + "'s page" })

	got := handler(stdRequest(http.MethodGet, "/?view=list&id="+id.String(), "")).HTML
	if want := `<main title="maya&#39;s page" class="live"><p>maya list</p></main>`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if rvr := panicked(func() { handler(stdRequest(http.MethodGet, "/?view=list&id="+uuid.NewString(), "")) }); rvr == nil {
		t.Error("an id data_func doesn't find rendered")
	}
}

func TestStdWritesRefreshUnlessNothingChanged(t *testing.T) {
	var got []int
	create := StdCreate(func(_ testSession, rows []int) (int64, error) {
		got = rows
		return int64(len(rows)), nil
	})
	if out := create(stdRequest(http.MethodPost, "/", `[1,2]`)); out.DoNotRefresh || len(got) != 2 {
		t.Errorf("created %v, refresh skipped %v", got, out.DoNotRefresh)
	}
	if out := create(stdRequest(http.MethodPost, "/", `[]`)); !out.DoNotRefresh {
		t.Error("a write changing nothing refreshed")
	}
}

func TestStdWritesKeepPermissionAndValidationErrors(t *testing.T) {
	for _, err := range []error{errs.NewPermissionError("no"), errs.NewValidationError("bad")} {
		update := StdUpdate(func(testSession, int) (int64, error) { return 0, err })
		if rvr := panicked(func() { update(stdRequest(http.MethodPatch, "/", `1`)) }); rvr != err {
			t.Errorf("panicked %v, want %v", rvr, err)
		}
	}
	other := errors.New("db down")
	update := StdUpdate(func(testSession, int) (int64, error) { return 0, other })
	if rvr := panicked(func() { update(stdRequest(http.MethodPatch, "/", `1`)) }); rvr == other || rvr == nil {
		t.Errorf("an internal error panicked %v, want it wrapped", rvr)
	}
}

func TestStdApiWritesAnswerRowsChangedAndRefuseUnknownKeys(t *testing.T) {
	type input struct {
		Name string `json:"name"`
	}
	create := StdApiCreate(func(_ testSession, rows []input) (int64, error) { return int64(len(rows)), nil })
	if got := string(create(stdRequest(http.MethodPost, "/", `[{"name":"a"}]`)).JSON); got != `{"rows_changed":1}` {
		t.Errorf("got %s", got)
	}
	if rvr := panicked(func() { create(stdRequest(http.MethodPost, "/", `[{"nmae":"a"}]`)) }); rvr == nil {
		t.Error("a misspelled key was dropped")
	}
}

func TestStdApiQueryTakesAnEmptyBody(t *testing.T) {
	type query struct {
		Name string `json:"name"`
	}
	handler := StdApiQuery(func(_ testSession, q query) ([]string, error) { return []string{q.Name}, nil })
	if got := string(handler(stdRequest(http.MethodPost, "/", "")).JSON); got != `[""]` {
		t.Errorf("empty body got %s", got)
	}
	if got := string(handler(stdRequest(http.MethodPost, "/", `{"name":"a"}`)).JSON); got != `["a"]` {
		t.Errorf("got %s", got)
	}
	if rvr := panicked(func() { handler(stdRequest(http.MethodPost, "/", `{"name":"a"}{}`)) }); rvr == nil {
		t.Error("two bodies were taken")
	}
}
