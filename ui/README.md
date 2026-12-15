# ui

Server-rendered components for [gomponents](https://www.gomponents.com) and [Datastar](https://data-star.dev): modals,
toasts, buttons, confirm buttons, form modals, pickers, click-to-edit text, dropdown menus, tabs, tables, badges,
breadcrumbs, checkboxes, toggles, inputs, tooltips, avatars, presence, a layered graph and code highlighting.

Components are plain functions that return a `gomponents.Node`. Their behavior is Datastar expressions in the markup,
plus a little JavaScript on `window.ui` for what Datastar can't do alone: arrow keys through lists, a form as JSON,
the headers a write sends.

`collection` is the collection component: one filtered, sorted, paginated set of rows on `github.com/factorialhq/factor/query`, its
filter controls, and a page's saved-view menu. It holds the collection's enums, signals, HTML and test ids, its core
(`CollectionInput`, `CRenderCtx`, `Collection`, `CRunQuery`), the content that renders the rows as a list, cards or a
table (`KItems`, `KGallery`, `KGoldenTable`, with `KContentFeature` for pagination, selection and reordering),
`CollectionFilters`, the pickers (`CollectionPicker`), the search bar, CSV import (`CImportCSV`) and `SavedViewMenu`.
It is generic over the app's own query, filter, signal and node types, which the app reads once with
`collection.NewApp`; the app's writes, links and schema lookups come in as props and hooks.

## Setup

It needs three things: Tailwind v4 for the classes, the stylesheet and scripts in the page's head, and the asset
handler mounted.

**Tailwind.** Import `ui.css` from your Tailwind entry, after Tailwind's theme. It brings the color, font and spacing
tokens the components' classes use, a few component classes (and the collection's `.collection-*` classes, imported
from `collection/collection.css`), and an `@source` for this package's Go and JS files, so Tailwind finds the classes
the components render:

```css
@import "tailwindcss";
@import "<path to this package>/ui.css";
```

Override a token in your own `@theme` block after the import.

**Head.** `ui.HeadAssets` is the default theme (`uiassets/theme.css`, the CSS variables the tokens resolve to),
`ui.js` and `presence.js`. Put it before Datastar's script:

```go
Head(
	Link(Rel("stylesheet"), Href("/app.css")), // your Tailwind build
	ui.HeadAssets(ui.HeadAssetsProps{HeaderPrefix: web.DefaultHeaderPrefix}),
	Script(Type("module"), Src("/datastar.js")),
)
```

The theme is light by default, dark under `[data-theme="dark"]`, with an accent chosen by `[data-accent]` (sky, pink,
purple or evergreen). To change colors, set the variables in a stylesheet loaded after it.

**Assets.** The files are embedded and served under a content version, cached for a year and busted on change
(see `github.com/factorialhq/factor/assets`):

```go
mux.Handle("/uiassets/", ui.Assets.Handler())
```

## What the JavaScript expects from the server

- `ui.actionHeaders(el, headers)` adds headers to a write from inside a dialog or form, so the server can close the
  dialog once the write commits (`<prefix>create-form`), keep a form's input after a failure
  (`<prefix>keep-input`), redirect on success (`<prefix>success-redirect`), or re-render one region
  (`<prefix>refresh-scope-*`). The prefix is `HeadAssetsProps.HeaderPrefix`, the server's own (`web.Headers` in
  `github.com/factorialhq/factor/web` names them all; `HeadAssets` panics without it). A dialog whose write sends them, like
  `FormModal`, stays open until the server closes it, so the server must read them. `ui.SendsActionHeaders` says whether an action sends them.
- `presence.js` posts focus changes to `/presence`, or to `HeadAssetsProps.PresenceURL`, as
  `{tab, key, target, seq}`. The server sends each person's presence back over the page's live connection as a
  `ui.PresenceMark` appended to `#presence-inbox`.
- `ui.formToJson(form)` reads named inputs, selects and textareas. Add your own fields with
  `ui.formToJsonHooks.push((form, data) => { ... })`.

## Signals

Components with signals of their own describe them in `internal/uidefs` (one struct per component, json and persist
tags; list a new one in `internal/gensignals`), and use the typed helpers generated from them in `internal/uisignals`. After
changing a def, regenerate with `go generate ./pkg/ui/internal/uisignals`; a test fails while it's stale. The generator
is `github.com/factorialhq/factor/signalgen`.
