# live

Live server-rendered pages over SSE, for [gomponents](https://www.gomponents.com) and
[Datastar](https://data-star.dev). A page connects once. When what it shows changes, the server renders it again
and Datastar morphs the patch in. There is no client state to keep in sync, and no LISTEN/NOTIFY or triggers to set up.

- **Polling, once per topic.** Every tick (2s by default) a loop per kind of page reads the data of every open topic
  in one transaction, one batch per `BatchKey`. It hashes the data and renders only the topics that changed. A frame
  is rendered once and written to every connection on the topic.
- **Fast lane.** Right after a write commits, `FastLane.Publish` sends a small patch to exactly the pages showing a
  key, without rendering the page.
- **Parts.** Heavy pieces of a page, like a table's rows, are read only when their generation moves. The fast lane
  patches them in between. See `Parts`.
- **Presence.** Shows where others are on a page, for example the cell someone is editing. It rides the fast lane and
  looks like a document's carets (see `pkg/ui`'s presence).
- **Sessions.** A stream on a login session that's gone ends. One lookup per interval re-checks all of them.

One process serves the pages of a database: topics, the fast lane and presence live in memory.

## Use

```go
srv := live.New(live.Config[User]{
	Pool:         pool,
	Authenticate: func(w http.ResponseWriter, r *http.Request) (User, string, error) { ... },
	Stopping:     stopping, // closed on shutdown: pages reconnect to the next process
})

r.Post("/live/orders/{id}", live.Handle(srv, live.Page[uuid.UUID, Order, User]{
	Name:    "order",
	ParseID: func(r *http.Request) (uuid.UUID, error) { return uuid.Parse(chi.URLParam(r, "id")) },
	// every open order in one query: it runs each tick
	Load:   func(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) []Order { return ordersGet(ctx, tx, ids) },
	ID:     func(o Order) uuid.UUID { return o.Id },
	Render: func(o Order, viewers []User) gomponents.Node { return orderPage(o, viewers) },
}))
r.Post("/presence", srv.Lane().PresenceHandler())
```

`User` implements `live.Viewer` (`LiveViewer() live.ViewerInfo`). A page connects with a Datastar `@post` with
`live.ConnectOptions(rendered)`: `retry:'always'` and `retryMaxCount: Infinity` (Datastar's default gives up after 10
network errors in a row), sending `live.RenderedHeader` (when it read what it shows) and, for presence,
`live.TabHeader`. `live.Connect(url, rendered)` renders that connection: put it on the page outside what the frames
patch.

To push a change between ticks, publish once it has committed:

```go
srv.Lane().Publish(live.NewFastPatch("order:"+id, "status", "#order-status", "outer", html))
```

A page receives messages for a key once its data shows that key, through `Page.Parts` or `live.PresenceKeyer`.

A stream on a login session that's gone ends only while the sessions are re-checked, so run that loop once (a
logout or deactivation then cuts live updates within the interval):

```go
go srv.Sessions().Loop(30*time.Second, func(keys []string) ([]string, error) { return sessionsStillValid(keys) })
```

`srv.StatsHandler()` serves each loop's tick costs as JSON, for load tests. It has no auth, so serve it on a
localhost debug listener.
