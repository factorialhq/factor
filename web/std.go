package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/factorialhq/factor/errs"

	"github.com/google/uuid"
	"maragu.dev/gomponents"
)

/*
Std is what the standard page reads need from the app: its page shell and its router's path params. The standard
writes and API handlers below need neither and take none, except StdApiGet's path param.
*/
type Std[S any] struct {
	// Shell wraps a page's content in the app's page shell, as page describes it
	Shell func(req RequestContext[S], content gomponents.Node, page Page) gomponents.Node
	// PathParam is the request's path parameter name, e.g. chi.URLParam
	PathParam func(r *http.Request, name string) string
}

// Page is what a standard read says about the page it renders, for Std.Shell
type Page struct {
	Title string
	// Live: the page follows its live route, re-rendering when what it shows changes
	Live bool
	// Viewer: the page has controls gated on the viewer's permissions, so it needs them outside its markup
	Viewer bool
}

// RowsChanged is a standard API write's answer: how many rows it changed
type RowsChanged struct {
	RowsChanged int64 `json:"rows_changed"`
}

/*
AssertDataErr panics with a data function's err: a permission or validation error as is, so it answers 403 or 400
with its own message, anything else as an internal error saying fallback_msg.
*/
func AssertDataErr(err error, fallback_msg string) {
	var permission_err *errs.PermissionError
	if errors.As(err, &permission_err) {
		panic(permission_err)
	}
	var validation_err *errs.ValidationError
	if errors.As(err, &validation_err) {
		panic(validation_err)
	}
	errs.AssertErrInternal(err, fallback_msg)
}

func renderRead(node gomponents.Node) ReadHandlerOutput {
	var b strings.Builder
	errs.AssertErrInternal(node.Render(&b), "Rendering node")
	return ReadHandlerOutput{HTML: b.String()}
}

// pathID is the uuid the route's {id} names
func (std Std[S]) pathID(r *http.Request) uuid.UUID {
	id, err := uuid.Parse(std.PathParam(r, "id"))
	errs.AssertErrExternal(err, "parsing uuid")
	return id
}

// StdAll is a page of everything data_func reads, untitled
func StdAll[S, T any](std Std[S], data_func func(S) []T, render_func func([]T) gomponents.Node) ReadHandlerFunc[S] {
	return func(req RequestContext[S]) ReadHandlerOutput {
		return renderRead(std.Shell(req, render_func(data_func(req.Session)), Page{}))
	}
}

// StdGetStatic is a page that reads nothing, titled page_title when given
func StdGetStatic[S any](std Std[S], render_func func() gomponents.Node, page_title ...string) ReadHandlerFunc[S] {
	return func(req RequestContext[S]) ReadHandlerOutput {
		page := Page{}
		if len(page_title) > 0 {
			page.Title = page_title[0]
		}
		return renderRead(std.Shell(req, render_func(), page))
	}
}

// StdGetStaticData is a page of what data_func reads for the session, titled by page_title when given
func StdGetStaticData[S, T any](
	std Std[S],
	data_func func(S) T,
	render_func func(T) gomponents.Node,
	page_title ...func(T) string,
) ReadHandlerFunc[S] {
	return func(req RequestContext[S]) ReadHandlerOutput {
		d := data_func(req.Session)
		page := Page{}
		if len(page_title) > 0 {
			page.Title = page_title[0](d)
		}
		return renderRead(std.Shell(req, render_func(d), page))
	}
}

/*
StdGet is the page of the record the route's {id} names: render_func given it and the URL's query, in the shell page
describes, titled by page_title when given. An id data_func doesn't find is a 400.
*/
func StdGet[S, T any](
	std Std[S],
	data_func func(S, []uuid.UUID) []T,
	render_func func(T, url.Values) gomponents.Node,
	page Page,
	page_title ...func(T) string,
) ReadHandlerFunc[S] {
	return func(req RequestContext[S]) ReadHandlerOutput {
		d := data_func(req.Session, []uuid.UUID{std.pathID(req.Request)})
		errs.AssertExternal(len(d) == 1, "Id not found")
		page := page
		if len(page_title) > 0 {
			page.Title = page_title[0](d[0])
		}
		return renderRead(std.Shell(req, render_func(d[0], req.Request.URL.Query()), page))
	}
}

// stdWrite decodes a browser write's JSON body into I and runs data_func on it, refreshing the page unless it
// changed nothing
func stdWrite[S, I any](data_func func(S, I) (int64, error), fallback_msg string) WriteHandlerFunc[S] {
	return func(req RequestContext[S]) WriteHandlerOutput {
		var input I
		err := json.NewDecoder(req.Request.Body).Decode(&input)
		errs.AssertErrExternal(err, "error parsing json request")
		n, err := data_func(req.Session, input)
		AssertDataErr(err, fallback_msg)
		return WriteHandlerOutput{DoNotRefresh: n == 0}
	}
}

func StdCreate[S, T any](data_func func(S, []T) (int64, error)) WriteHandlerFunc[S] {
	return stdWrite(data_func, "error creating")
}

func StdUnstableUpdate[S, T any](data_func func(S, []T) (int64, error)) WriteHandlerFunc[S] {
	return stdWrite(data_func, "error updating")
}

func StdUpdate[S, T any](data_func func(S, T) (int64, error)) WriteHandlerFunc[S] {
	return stdWrite(data_func, "error updating")
}

func StdDelete[S, T any](data_func func(S, T) (int64, error)) WriteHandlerFunc[S] {
	return stdWrite(data_func, "error deleting")
}

func marshalApiRead(d any, msg string) ApiReadHandlerOutput {
	b, err := json.Marshal(d)
	errs.AssertErrInternal(err, msg)
	return ApiReadHandlerOutput{JSON: b}
}

// StdApiGet answers the record the route's {id} names as JSON, a 400 when data_func doesn't find it
func StdApiGet[S, T any](std Std[S], data_func func(S, []uuid.UUID) []T) ApiReadHandlerFunc[S] {
	return func(req RequestContext[S]) ApiReadHandlerOutput {
		d := data_func(req.Session, []uuid.UUID{std.pathID(req.Request)})
		errs.AssertExternal(len(d) == 1, "not found")
		return marshalApiRead(d[0], "error marshalling json for api get request")
	}
}

// StdApiQuery answers data_func's result for the query in the JSON body, an empty body being the zero query
func StdApiQuery[S, Q, R any](data_func func(S, Q) (R, error)) ApiReadHandlerFunc[S] {
	return func(req RequestContext[S]) ApiReadHandlerOutput {
		var query Q
		decoder := json.NewDecoder(req.Request.Body)
		// a misspelled key must fail, not silently widen the query to every record
		decoder.DisallowUnknownFields()
		err := decoder.Decode(&query)
		if err != nil && !errors.Is(err, io.EOF) { // empty body is an unfiltered query
			errs.AssertErrExternalNoMsg(fmt.Errorf("Invalid query body: %w", err))
		}
		errs.AssertExternal(errors.Is(decoder.Decode(new(any)), io.EOF), "Expected a single JSON request body")
		d, err := data_func(req.Session, query)
		AssertDataErr(err, "error running api query")
		return marshalApiRead(d, "error marshalling json for api query request")
	}
}

// StdApiSessionGet answers what data_func reads for the session as JSON
func StdApiSessionGet[S, R any](data_func func(S) (R, error)) ApiReadHandlerFunc[S] {
	return func(req RequestContext[S]) ApiReadHandlerOutput {
		d, err := data_func(req.Session)
		AssertDataErr(err, "error running api read")
		return marshalApiRead(d, "error marshalling json for api read request")
	}
}

/*
DecodeApiWrite reads an API write's JSON body into input, refusing keys input doesn't have, like plugin writes do: a
misspelled or removed field (an issue's description on update, say) fails instead of being dropped while the write
reports success
*/
func DecodeApiWrite(r *http.Request, input any) {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(input); err != nil {
		errs.AssertErrExternalNoMsg(fmt.Errorf("Invalid request body: %w", err))
	}
}

// RenderApiStdWrite is a standard API write's answer, the n rows it changed
func RenderApiStdWrite(n int64) ApiWriteHandlerOutput {
	r, err := json.Marshal(RowsChanged{RowsChanged: n})
	errs.AssertErrInternal(err, "error marshalling json for std write")
	return ApiWriteHandlerOutput{JSON: r}
}

// stdApiWrite decodes an API write's JSON body into I (see DecodeApiWrite), runs data_func on it and answers RowsChanged
func stdApiWrite[S, I any](data_func func(S, I) (int64, error), fallback_msg string) ApiWriteHandlerFunc[S] {
	return func(req RequestContext[S]) ApiWriteHandlerOutput {
		var input I
		DecodeApiWrite(req.Request, &input)
		n, err := data_func(req.Session, input)
		AssertDataErr(err, fallback_msg)
		return RenderApiStdWrite(n)
	}
}

func StdApiCreate[S, T any](data_func func(S, []T) (int64, error)) ApiWriteHandlerFunc[S] {
	return stdApiWrite(data_func, "error creating")
}

func StdApiUnstableUpdate[S, T any](data_func func(S, []T) (int64, error)) ApiWriteHandlerFunc[S] {
	return stdApiWrite(data_func, "error updating")
}

func StdApiUpdate[S, T any](data_func func(S, T) (int64, error)) ApiWriteHandlerFunc[S] {
	return stdApiWrite(data_func, "error updating")
}

func StdApiDelete[S, T any](data_func func(S, []T) (int64, error)) ApiWriteHandlerFunc[S] {
	return stdApiWrite(data_func, "error deleting")
}
