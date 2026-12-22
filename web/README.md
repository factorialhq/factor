# pkg/web

The request core an app's HTTP handlers share: the request a handler takes, the outputs it returns, the read and write
middlewares that run it in a transaction and send the output, and the refresh a browser write answers with. It knows
nothing about this app's sessions, permissions, pages or routes; those come in as type parameters and hooks.

## Files
- `request.go`: `RequestContext[S]`, one request as a handler sees it, `S` being the app's session type.
- `output.go`: the handler func types (`ReadHandlerFunc[S]`, `WriteHandlerFunc[S]`, the JSON and text ones), their
  outputs, and `WriteHtml` / `WriteJSON`.
- `read.go`: `Reads[S, P]`, the read middlewares: `Read`, `SnapshotRead`, `BoundedSnapshotRead` (stopped past
  `SnapshotReadDeadline`), `TextRead`, `BrowserJSONRead`, `JSONRead`. Each opens a transaction it never commits.
- `write.go`: `Writes[S, P, A]`, the write middlewares: `Write` (browser, answered with SSE), `BrowserJSONWrite` (204 or
  a JSON error), `JSONWrite` (API, honors the dry run header).
- `refresh.go`: `Refresher`, which answers a browser write with SSE: re-renders the page it came from (its referer), or
  only the element its refresh scope names, through the app's router in-process; then the handler's patches and the nav
  counts. Also `SendElements`, which every HTML patch through Datastar's SDK goes through (user text
  holding a `\r` could otherwise start events of its own; the SDK's scripts and signals don't go through it, so escape
  values in them with `%q` or JSON), `LocalPath` / `LocalRedirect` (safe same-origin targets) and `SkipRefreshHeader`.
- `headers.go`: `Headers`, the names of the request headers a write can carry, and `DefaultHeaderPrefix`.
- `std.go`: the standard handlers over a data function. Pages: `StdAll`, `StdGetStatic`, `StdGetStaticData`, `StdGet`
  (the record the route's `{id}` names), each taking `Std[S]` and wrapped in its `Shell`. Browser writes: `StdCreate`,
  `StdUnstableUpdate`, `StdUpdate`, `StdDelete`, refreshing unless nothing changed. API: `StdApiGet`, `StdApiQuery`,
  `StdApiSessionGet`, and the writes `StdApiCreate`, `StdApiUnstableUpdate`, `StdApiUpdate`, `StdApiDelete`, answering
  `RowsChanged` (`RenderApiStdWrite`) and refusing unknown keys (`DecodeApiWrite`). `AssertDataErr` panics with a data
  function's error: permission and validation errors as is, anything else as internal.

## Hooks
The app fills these in on `Reads` and `Writes` (see `reads()` and `writes()` in
`internal/handlers/h_middleware.go`, with the hooks built in `internal/handlers/h_web_hooks.go`), and on `Std` (`std` in
`internal/handlers/h_std_handlers.go`):

| Hook | On | Does |
| --- | --- | --- |
| `NewSession` | Reads | starts a read's session on its transaction |
| `RunWrite` | Writes | runs a write on a new session in a transaction it commits, or rolls back on a dry run |
| `Authorize` | both | checks login and permission. A read's has already answered when it fails; a write's may return a `failure` that answers once the write's connection is released |
| `Actor` | Writes | who a session that passed `Authorize` writes as, passed to `NavCounts` |
| `Recoverer` | both | turns a panic in the handler into an error response, JSON when `api` |
| `WriteError` | both | answers with a status and message: an error page (read), an error toast (browser write), or a JSON error (`api`) |
| `Refresh` | Writes | the `Refresher`: its `Headers`, the `Router` it renders through, and `NeverRefresh` for pages that mustn't be refreshed |
| `NavCounts` | Writes | the nav counts patch once a write has committed; nil sends none |
| `Refusal` | Writes | the message a write hook refused an error with, answered as a 400 |
| `Shell` | Std | wraps a standard page's content in the app's page shell, given its `Page`: title, live, and whether it needs the viewer's permissions |
| `PathParam` | Std | reads a path parameter of the request's route (`chi.URLParam`), for the `{id}` of `StdGet` and `StdApiGet` |

In this app the error page, the error toast and the page refresh all come through these hooks (`webHooks` in
`h_web_hooks.go`), and the page shell through `Std.Shell` (`stdPageShell`, which calls `WithMenu`), so the package
renders no app UI itself.

## Header prefix
Every write header is a prefix and a fixed name (`refresh-scope-id`, `dry-run`, `success-redirect`, `keep-input`, ...).
`NewHeaders(prefix)` names them; an app builds one `Headers` and uses it on both sides: handlers read them, and the
page sends them (`ui.HeadAssetsProps.HeaderPrefix`, read by `ui.actionHeaders` in pkg/ui), so the two must match. This
app uses `constants.HeaderNames = web.NewHeaders(web.DefaultHeaderPrefix)` (`x-factorial-`); keep the default, fctl
sends `x-factorial-dry-run` as a literal. `SkipRefreshHeader` (`x-skip-refresh`) is unprefixed: generated actions send
it as is.

## Thin wrappers left in internal/handlers
These only delegate to this package, so the app's call sites didn't change when it moved here:

- `AppHandler` methods in `h_middleware.go`, each `a.reads()` or `a.writes()` and one call:
  - `ReadMiddleware` → `Reads.Read`
  - `SnapshotReadMiddleware` → `Reads.SnapshotRead`
  - `BoundedSnapshotReadMiddleware` → `Reads.BoundedSnapshotRead`
  - `TextReadMiddleware` → `Reads.TextRead`
  - `BrowserJSONReadMiddleware` → `Reads.BrowserJSONRead`
  - `ApiReadMiddleware` → `Reads.JSONRead`
  - `WriteMiddleware` → `Writes.Write`
  - `BrowserJSONWriteMiddleware` → `Writes.BrowserJSONWrite`
  - `ApiWriteMiddleware` → `Writes.JSONWrite`
- Aliases in `h_utils.go`: the handler func types and outputs (`ReadHandlerFunc`, `WriteHandlerOutput`, `PatchElements`,
  ...) instantiated with `constants.Session`, and `WriteHtml` / `WriteJSON`.
- The `Std*` funcs in `h_std_handlers.go` (`StdCreate`, `StdApiGet`, `StdGetWithViewer`, ...), each one call to its
  `web.Std*` with `constants.Session` and `std`; `assertDataErr = web.AssertDataErr` there, `RenderApiStdWrite` in
  `h_utils.go`. Generated `registers.go` mounts them as `handlers.Std*`. The collection, picker and bulk picker handlers
  there are the app's own.
- Outside handlers: `constants.RequestContext = web.RequestContext[Session]` and `constants.HeaderNames`.

`WebsocketMiddleware`, `WriteErrorResponse`, `RouteErrorHandler` and `Recoverer` are the app's own, not wrappers.
