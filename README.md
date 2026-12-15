# factor

Go libraries for server-rendered apps on Postgres and [Datastar](https://data-star.dev): a typed query builder,
migrations, live pages over SSE, UI components and code generators. They run [Factorial](https://factorialhq.com), a
manufacturing execution system, in production.

Each directory is its own Go module, so you only pull in what you import:

```sh
go get github.com/factorialhq/factor/psql
```

| Package | What |
|---|---|
| `auth` | What sign-in, sessions, roles and API keys stand on. A `Store` for users and login sessions (create a session for an active user by email, refresh with a timeout and a max, delete, purge; users with their time zone) and an `AccessStore` for roles, role permissions, user roles (link, unlink), API keys and permission checks, seeding the permissions rows from whatever list the app declares and giving them all to a role it names, on Postgres. Policy stays the app's: which role is admin, keeping an active admin, new-user defaults, and permissions a plugin lends. And its schema (users, login sessions, roles, permissions, user roles, API keys), the package's own SQL that an app copies into its declarative schema with `Write` and migrates with its own. No tenant column: an app keeps one database per tenant, and drops a global unique constraint for a scoped one if it shares a database. `auth/idp` decides which email an OIDC provider's ID token vouches for: Google's rules (verified, and a Workspace or Gmail account) for Google's issuer, a tenant's own IdP's (refused only on an explicit `email_verified` false) for any other. `auth/login` is a browser's sign-in on the `Store`: the session cookie (not Secure in local dev), starting a login session that replaces the browser's last one, logout, where to go once signed in (same-origin paths only), the cookie a failed sign-in leaves for the sign-in page, and the OIDC flow (state cookie, code exchange, ID token through `auth/idp`, refusals). The app keeps its sign-in page, which emails it blocks, and where failed sign-ins are recorded, as fields and hooks |
| `assets` | Embedded static files under a content-digest version: immutable caching, no build step |
| `dbgen` | Generates typed `psql` helpers from the database's catalog: columns, row structs and scanners, insert and bulk update functions. Column comments mark view columns `@not_nullable` or `@primary_key` |
| `errs` | Asserts that panic out of a request, `ValidationError` (400, message shown) and `PermissionError` (403), and a `Recoverer` middleware that logs the panic and maps it to a status and message for the app's error writer |
| `flags` | Feature flags from the database: the app defines each in code with its default, a `feature_flags` row only overrides it. Reads come from a polled in-memory snapshot, so a change made in SQL reaches every instance within one poll. No UI or permissions: the app decides who changes them (Factorial: a staff page) |
| `fracindex` | User-ordered rows with fractional keys: generates per-table Postgres functions, moves rows before or after an anchor without renumbering, and a maintenance pass that repairs crowded regions |
| `ds` | Typed Datastar expressions and signals built from Go (`ds.Expr[T]`, `ds.Signal[T]`), escaped so user text can't become an action |
| `jobqueue` | A durable job queue in a Postgres `jobs` table: enqueue in the caller's transaction (a dedupe key makes it once, e.g. once per scheduled time), a job names its subject by id rather than carrying a payload, handlers by kind, and a runner on every app instance that claims a kind at a time with `FOR UPDATE SKIP LOCKED`, counts the attempt and holds the job for its kind's Timeout plus a margin before running (its context ends at the Timeout, or a grace after Stop), drains due jobs each pass round robin with an optional cap per kind, retries with exponential backoff and ends a job `FAILED` after its max attempts, keeping the last error. Finished jobs are kept 30 days, a dedupe key holding as long, then `Prune` deletes them |
| `live` | Live pages over SSE: a polling loop per kind of page that renders a topic again only when its data or viewers changed, a fast lane pushing small patches after a commit, parts read only when their generation moved, presence, and session re-checks. See its README |
| `mail` | Sends email behind one interface: Resend over HTTP when there's a key, otherwise to the log (each send fails, so nothing shows as sent that never left, and messages holding credentials aren't written out). A fake for tests. Errors say whether a send is worth retrying |
| `migrate` | Numbered SQL migrations, each once and in its own transaction, under an advisory lock; refuses a file renumbered under what already ran. `migrate/migrationgen` writes the next one from a declarative schema with pg-schema-diff |
| `pagination` | Cursor and page request/result contracts |
| `perf` | Per-request database metrics: a pgx tracer that counts each request's round trips and database time, chi middleware with a `Server-Timing` readout, slow queries and requests logged and handed in batches to the app's `Sink` once a unit of work's transactions end, and an `Observer` that sees every query (local dev). Carries the app's actor as an opaque value |
| `pgtestdb` | A Postgres database per test, cloned from a migrated template; pid-named so parallel runs don't collide |
| `pgtx` | Runs a function in a pgxpool transaction: runs what it queued with `BeforeCommit` (an error rolls back), commits or rolls back (errors and panics too), then runs what it queued with `AfterCommit` once the connection is back in the pool. Hooks measure each transaction |
| `psql` | Typed Postgres query builder. Queries run in a `psql.Session` (a context and a pgx connection or transaction); constraint violations come back as sentences a user can read |
| `query` | Filter queries (root node, filters through relationships, search, sort, cursor page) validated against a schema of query nodes and built into one `psql` statement. The app's enums name nodes and operators; custom fields resolve through a hook in one round trip. See its README |
| `request` | A request's `Session`: a context, its transaction (a `psql.Session`), an actor of the app's type, and the request id. `FinishHook`s, registered once in a `FinishRegistry`, run what a write queued (plugins, approval rules, validations) in its transaction before it commits, round after round until none queued more |
| `routegen` | Generates from a list of routes: path constants and builders, typed Datastar payload helpers against `ds`, typed action strings (`@post(...)` with request options) against `ui`, and optionally a router's register function (each route's `Mount` written with the names of the app's handler, data and permission packages and middleware methods) and an OpenAPI 3.1 spec reflected from request and response types. The app maps its own permissions, middlewares and handlers onto each route |
| `secrets` | Seals secrets the app must read back, such as API keys for other services: AES-256-GCM under a 32 byte key, each value bound to what it belongs to so it won't open on another row |
| `seed` | Seeds a database with weeks of history in one transaction: a `Calendar` of days around an anchor with working days and hours, a `Timeline` that runs the app's own writes in simulated time order (one can queue the next), a `Clock` that sets `app.now` for each and afterwards maps the real times rows were stamped with (database clock or uuidv7 ids) to simulated ones for `RestampRows`. Plus `SetNow` for tests and uuidv7s at a time (`V7At`, `V7Time`) |
| `server` | Runs an app's HTTP server: serves until SIGTERM or SIGINT, then drains in-flight requests for a grace before closing the rest. A pprof listener refused off localhost, cron wrappers that recover a panicking pass, skip one still running, and claim each scheduled time in a `scheduled_ticks` table so one app instance runs it, and `Config`, the framework settings (database, file storage, mail, OIDC and SAML providers) an app embeds in its own |
| `signalgen` | Generates typed Datastar signal helpers from Go structs (json and persist tags) against `ds`: a constructor that namespaces every signal, accessors for nested structs, and an `InitExpr` from a value of the struct. `ui` generates its own with it |
| `storage` | Objects under string keys behind one `Store` (put, get, delete): S3 or any S3-compatible service, large or unseekable bodies in multipart |
| `sse` | Zero-copy SSE writer and Datastar `patch-elements` framing |
| `ui` | Server-rendered components for gomponents and Datastar: modals, toasts, confirm buttons, form modals, fixed-list pickers, click-to-edit text, dropdown menus, tabs, tables, badges, inputs, tooltips, avatars, presence, and `collection`, a filtered, sorted, paginated set of rows on `query` with its content, filter controls, pickers, CSV import and a page's saved-view menu. Tailwind v4; see its README |
| `web` | What an app's HTTP handlers share: the request (`RequestContext`, generic over the app's session), handler func types and their outputs (HTML read, Datastar write patches, API JSON), the HTML and JSON writers, the names of the request headers a write carries (dry run, refresh scope, success redirect, dialog close), under a prefix the app picks, and a `Refresher` that answers a browser write over SSE: re-renders its page or refresh scope in-process through the app's router, redirects to a same-origin path, patches nav counts. Also the standard handlers over a data function (`Std*`: pages, browser writes, API reads and writes), with the page shell and path params as hooks |

## Developing

`go.work` ties the modules together. Tests that need Postgres read `DATABASE_URL` and skip without it:

```sh
DATABASE_URL=postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable go test ./...
```

MIT licensed. See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.
