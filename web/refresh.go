package web

import (
	"encoding/json"
	"fmt"
	"github.com/factorialhq/factor/perf"
	"github.com/factorialhq/factor/sse"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"

	"github.com/starfederation/datastar-go/datastar"
)

// SkipRefreshHeader "true" on a write skips the page refresh after it succeeds (live pages' saves, kanban reorders),
// and the nav counts with it. Unprefixed: generated actions send it as is.
const SkipRefreshHeader = "x-skip-refresh"

/*
Refresher answers a browser write with SSE: it re-renders the page the write came from (its referer), or only the
element the write's refresh scope names, by serving them in-process through the app's router.
*/
type Refresher struct {
	// the names of the headers a write carries
	Headers Headers
	// serves the referer and the refresh scope in-process
	Router http.Handler
	// whether the page r came from must not be refreshed after a write; nil refreshes every page
	NeverRefresh func(r *http.Request) bool
}

var refreshScopeIDPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_:.-]*$`)

type refreshScope struct {
	ID  string
	URL string
}

func (f Refresher) refreshScopeFromRequest(r *http.Request) (refreshScope, bool) {
	id := r.Header.Get(f.Headers.RefreshScopeID)
	rawURL := r.Header.Get(f.Headers.RefreshScopeURL)
	if id == "" ||
		rawURL == "" ||
		!refreshScopeIDPattern.MatchString(id) {
		return refreshScope{}, false
	}
	parsed, ok := LocalPath(rawURL)
	if !ok || parsed.Fragment != "" {
		return refreshScope{}, false
	}
	return refreshScope{ID: id, URL: parsed.RequestURI()}, true
}

// LocalPath parses a path on this app's own origin ("/parts?x=1"), refusing
// anything that names a scheme or host, including protocol-relative "//host".
func LocalPath(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	if err != nil ||
		parsed.IsAbs() ||
		parsed.Host != "" ||
		!strings.HasPrefix(parsed.Path, "/") ||
		strings.HasPrefix(parsed.Path, "//") {
		return nil, false
	}
	return parsed, true
}

// LocalRedirect is target when it's safe to send a browser to: a path on this app's own origin. Otherwise "".
func LocalRedirect(target string) string {
	if target == "" || !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return ""
	}
	parsed, ok := LocalPath(target)
	if !ok || strings.Contains(parsed.Path, `\`) {
		return ""
	}
	return target
}

func (f Refresher) neverRefresh(r *http.Request) bool {
	return f.NeverRefresh != nil && f.NeverRefresh(r)
}

// RefreshPage starts the SSE response to a browser write and patches in the page it came from, or only its refresh
// scope. doNotRefresh starts the response without either.
func (f Refresher) RefreshPage(w http.ResponseWriter, r *http.Request, doNotRefresh bool) *datastar.ServerSentEventGenerator {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	sse := datastar.NewSSE(w, r)

	if doNotRefresh {
		return sse
	}
	scopeRequested := r.Header.Get(f.Headers.RefreshScopeID) != "" || r.Header.Get(f.Headers.RefreshScopeURL) != ""
	scope, hasScope := f.refreshScopeFromRequest(r)
	if scopeRequested && !hasScope {
		return sse
	}
	if hasScope {
		if r.Header.Get(f.Headers.RefreshScopeOnly) != "true" && !f.neverRefresh(r) {
			refererHTML, _, _, _ := f.RenderReferer(r) // TODO: Probably validate the Referer against Cfg.BaseUrl before routing its path in-process.
			SendElements(sse, refererHTML)
		}
		scopeHTML, status, _, err := f.RenderRefreshScope(r, scope.URL)
		if err == nil && status >= http.StatusOK && status < http.StatusMultipleChoices {
			SendElements(sse, scopeHTML, datastar.WithSelector("#"+scope.ID), datastar.WithMode(datastar.ElementPatchModeOuter))
		}
		return sse
	}
	if !f.neverRefresh(r) {
		refererHTML, _, _, _ := f.RenderReferer(r) // TODO: Probably validate the Referer against Cfg.BaseUrl before routing its path in-process.
		SendElements(sse, refererHTML)
	}
	return sse
}

/*
SendElements patches html in through Datastar's SDK. Use it rather than the SDK's own method, which splits html into lines at
"\n" only: a "\r" in user text would start an event of its own in the reader's page (sse.LineBreaks).
*/
func SendElements(stream *datastar.ServerSentEventGenerator, html string, opts ...datastar.PatchElementOption) error {
	return stream.PatchElements(sse.LineBreaks(html), opts...)
}

// RenderReferer serves the page r came from in-process, with r's headers
func (f Refresher) RenderReferer(r *http.Request) (string, int, http.Header, error) {
	ref := r.Referer()
	if ref == "" {
		return "", 0, nil, fmt.Errorf("missing referer")
	}

	req, err := http.NewRequestWithContext(perf.InternalRequestContext(r.Context()), http.MethodGet, ref, nil)
	if err != nil {
		log.Printf("Error on render referrer %v", err)
		return "", 0, nil, err
	}

	req.Header = r.Header.Clone()
	rr := httptest.NewRecorder()
	f.Router.ServeHTTP(rr, req)

	return rr.Body.String(), rr.Code, rr.Header(), nil
}

// RenderRefreshScope serves refreshURL in-process, with r's headers but its refresh ones
func (f Refresher) RenderRefreshScope(r *http.Request, refreshURL string) (string, int, http.Header, error) {
	req, err := http.NewRequestWithContext(perf.InternalRequestContext(r.Context()), http.MethodGet, refreshURL, nil)
	if err != nil {
		return "", 0, nil, err
	}
	req.Header = r.Header.Clone()
	req.Header.Del(f.Headers.RefreshScopeID)
	req.Header.Del(f.Headers.RefreshScopeURL)
	req.Header.Del(f.Headers.RefreshScopeOnly)
	req.Header.Del(SkipRefreshHeader)
	req.Host = r.Host
	rr := httptest.NewRecorder()
	f.Router.ServeHTTP(rr, req)

	return rr.Body.String(), rr.Code, rr.Header(), nil
}

// SkipsRefresh is whether r is a write that skips the page refresh, and the nav counts with it
func SkipsRefresh(r *http.Request) bool {
	return r.Header.Get(SkipRefreshHeader) == "true"
}

// WriteSuccessResponse is what a committed browser write sends back. Errors go through the app's error response
// instead. navCounts reads the viewer's nav counts patch; nil, or returning nil, sends none.
func (f Refresher) WriteSuccessResponse(w http.ResponseWriter, r *http.Request, result WriteHandlerOutput, navCounts func() []byte) {
	if target := LocalRedirect(r.Header.Get(f.Headers.SuccessRedirect)); target != "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		sse := datastar.NewSSE(w, r)
		// before the redirect, which holds it up: a patch sent after it would be lost with the page
		PatchNavCounts(sse, navCounts)
		sse.Redirect(target)
		return
	}
	// x-skip-refresh only skips the refresh after a successful write (live pages re-render
	// themselves). Error responses always refresh: a failed write sends no live update.
	skipRefresh := SkipsRefresh(r)
	if form := r.Header.Get(f.Headers.CreateForm); form != "" {
		id, _ := json.Marshal(form)
		datastar.NewSSE(w, r).ExecuteScript(fmt.Sprintf("document.getElementById(%s)?.closest('dialog')?.close()", id))
	}
	sse := f.RefreshPage(w, r, result.DoNotRefresh || skipRefresh)
	for _, r := range result.Elements {
		SendElements(sse, r.Html, r.Opts...)
	}
	if form := r.Header.Get(f.Headers.NotifyForm); form != "" {
		id, _ := json.Marshal(form)
		sse.ExecuteScript(fmt.Sprintf("document.getElementById(%s)?.dispatchEvent(new Event('write-success'))", id))
	}
	// last, so reading them holds up nothing else the write sends
	PatchNavCounts(sse, navCounts)
}

// PatchNavCounts sends the nav counts navCounts reads, if any. The nav persists the counts, so a page navigated to
// after the write shows them too. A failed send is a browser that went away, like the other patches of the response.
func PatchNavCounts(sse *datastar.ServerSentEventGenerator, navCounts func() []byte) {
	if navCounts == nil {
		return
	}
	if counts := navCounts(); counts != nil {
		_ = sse.PatchSignals(counts)
	}
}
