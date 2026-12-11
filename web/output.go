package web

import (
	"github.com/factorialhq/factor/errs"
	"net/http"

	"github.com/starfederation/datastar-go/datastar"
)

// Handler funcs, each taking the request with an app session of type S.
type ReadHandlerFunc[S any] func(RequestContext[S]) ReadHandlerOutput
type WriteHandlerFunc[S any] func(RequestContext[S]) WriteHandlerOutput
type ApiReadHandlerFunc[S any] func(RequestContext[S]) ApiReadHandlerOutput
type ApiWriteHandlerFunc[S any] func(RequestContext[S]) ApiWriteHandlerOutput
type BrowserJSONWriteHandlerFunc[S any] func(RequestContext[S]) error
type TextReadHandlerFunc[S any] func(RequestContext[S])

type DatastarPatchHeaders struct {
	Selector          string
	Mode              datastar.ElementPatchMode
	UseViewTransition bool
}

func (h DatastarPatchHeaders) ToMap() map[string]string {
	headers := map[string]string{}
	if h.Selector != "" {
		headers["datastar-selector"] = h.Selector
	}
	if h.Mode != "" {
		headers["datastar-mode"] = string(h.Mode)
	}
	if h.UseViewTransition {
		headers["datastar-use-view-transition"] = "true"
	}
	return headers
}

type ReadHandlerOutput struct {
	HTML                 string
	DatastarPatchHeaders DatastarPatchHeaders
	// sends the browser here instead of rendering
	Redirect string
}

type WriteHandlerOutput struct {
	DoNotRefresh bool
	Elements     []PatchElements
}

type ApiReadHandlerOutput struct {
	JSON []byte
}

type ApiWriteHandlerOutput struct {
	JSON []byte
}

type PatchElements struct {
	Html string
	Opts []datastar.PatchElementOption
}

func WriteHtml(w http.ResponseWriter, html string, headers map[string]string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	_, err := w.Write([]byte(html))
	errs.AssertErrInternal(err, "Error writing response")
}

func WriteJSON(w http.ResponseWriter, json []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err := w.Write(json)
	errs.AssertErrInternal(err, "Error writing response")
}
