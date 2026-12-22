package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// a Refresher whose router serves /page, counting each render
func pageRefresher(renders *int) Refresher {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /page", func(w http.ResponseWriter, _ *http.Request) {
		*renders++
		_, _ = w.Write([]byte(`<main id="page">page</main>`))
	})
	return Refresher{Headers: NewHeaders(DefaultHeaderPrefix), Router: mux}
}

func writeRequest() *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/action", nil)
	req.Header.Set("Referer", "http://example.com/page")
	return req
}

func TestRefreshPageHonorsDoNotRefresh(t *testing.T) {
	renders := 0
	pageRefresher(&renders).RefreshPage(httptest.NewRecorder(), writeRequest(), true)
	if renders != 0 {
		t.Fatalf("expected referer not to render, rendered %d times", renders)
	}
}

func TestRefreshPageRendersRefererByDefault(t *testing.T) {
	renders := 0
	pageRefresher(&renders).RefreshPage(httptest.NewRecorder(), writeRequest(), false)
	if renders != 1 {
		t.Fatalf("expected referer to render once, rendered %d times", renders)
	}
}

func TestRefreshPageSkipsNeverRefreshPages(t *testing.T) {
	renders := 0
	refresher := pageRefresher(&renders)
	refresher.NeverRefresh = func(*http.Request) bool { return true }
	refresher.RefreshPage(httptest.NewRecorder(), writeRequest(), false)
	if renders != 0 {
		t.Fatalf("expected referer not to render, rendered %d times", renders)
	}
}

// a scope re-renders only its element, unless the scope is invalid, which refreshes nothing
func TestRefreshPageScope(t *testing.T) {
	renders := 0
	refresher := pageRefresher(&renders)
	h := refresher.Headers
	for name, tc := range map[string]struct {
		id, url, only string
		renders       int
		patched       bool
	}{
		"scope and page":  {id: "part-row", url: "/page", renders: 2, patched: true},
		"scope only":      {id: "part-row", url: "/page", only: "true", renders: 1, patched: true},
		"external url":    {id: "part-row", url: "//evil.example/page"},
		"bad id":          {id: "1 row", url: "/page"},
		"fragment in url": {id: "part-row", url: "/page#x"},
	} {
		renders = 0
		req := writeRequest()
		req.Header.Set(h.RefreshScopeID, tc.id)
		req.Header.Set(h.RefreshScopeURL, tc.url)
		req.Header.Set(h.RefreshScopeOnly, tc.only)
		res := httptest.NewRecorder()
		refresher.RefreshPage(res, req, false)
		if renders != tc.renders {
			t.Fatalf("%s: expected %d renders, got %d", name, tc.renders, renders)
		}
		if patched := strings.Contains(res.Body.String(), "#part-row"); patched != tc.patched {
			t.Fatalf("%s: expected scope patched %v, got %q", name, tc.patched, res.Body.String())
		}
	}
}

func TestSuccessRedirectOnlyToLocalPaths(t *testing.T) {
	renders := 0
	refresher := pageRefresher(&renders)
	request := func(target string) *http.Request {
		req := writeRequest()
		req.Header.Set(refresher.Headers.SuccessRedirect, target)
		return req
	}

	committed := httptest.NewRecorder()
	refresher.WriteSuccessResponse(committed, request("/redlines/abc"), WriteHandlerOutput{}, nil)
	if body := committed.Body.String(); !strings.Contains(body, "/redlines/abc") || strings.Contains(body, `id="page"`) {
		t.Fatalf("expected a redirect instead of a refresh, got %q", body)
	}

	// only same origin paths, so the header can't send the browser elsewhere
	external := httptest.NewRecorder()
	refresher.WriteSuccessResponse(external, request("//evil.example/x"), WriteHandlerOutput{}, nil)
	if body := external.Body.String(); strings.Contains(body, "evil.example") || !strings.Contains(body, `id="page"`) {
		t.Fatalf("expected a refresh for an external target, got %q", body)
	}
}

// a write's response carries the nav counts it was given, whether it refreshes the page or goes elsewhere
func TestWriteSuccessSendsNavCounts(t *testing.T) {
	renders := 0
	refresher := pageRefresher(&renders)
	counts := []byte(`{"navCountsNotifications":0}`)
	for _, redirect := range []string{"", "/redlines/abc"} {
		req := writeRequest()
		if redirect != "" {
			req.Header.Set(refresher.Headers.SuccessRedirect, redirect)
		}
		res := httptest.NewRecorder()
		refresher.WriteSuccessResponse(res, req, WriteHandlerOutput{}, func() []byte { return counts })
		if body := res.Body.String(); !strings.Contains(body, "datastar-patch-signals") || !strings.Contains(body, string(counts)) {
			t.Fatalf("expected the nav counts in the response (redirect %q), got %q", redirect, body)
		}
	}
}

func TestLocalRedirect(t *testing.T) {
	for target, want := range map[string]string{
		"/parts?x=1":           "/parts?x=1",
		"":                     "",
		"parts":                "",
		"//evil.example/x":     "",
		"https://evil.example": "",
		`/\evil.example`:       "",
	} {
		if got := LocalRedirect(target); got != want {
			t.Fatalf("LocalRedirect(%q) = %q, want %q", target, got, want)
		}
	}
}

// a "\r" in the page's text ends a line in an event stream, so it must not start an event of its own
func TestRefreshPageKeepsCarriageReturnsInItsEvent(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /page", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<main id=\"page\">x\r\revent: datastar-patch-signals\rdata: signals alert(1)\r\ry</main>"))
	})
	w := httptest.NewRecorder()
	Refresher{Headers: NewHeaders(DefaultHeaderPrefix), Router: mux}.RefreshPage(w, writeRequest(), false)
	body := w.Body.String()
	if strings.Contains(body, "\r") || strings.Count(body, "\n\n") != 1 || !strings.Contains(body, "data: elements event: datastar-patch-signals\n") {
		t.Fatalf("want the page in one event, got %q", body)
	}
}
