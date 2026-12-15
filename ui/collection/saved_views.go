package collection

import (
	"fmt"

	"github.com/factorialhq/factor/ds"
	"github.com/factorialhq/factor/ui"

	lucide "github.com/eduardolat/gomponents-lucide"
	"github.com/google/uuid"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

const (
	SavedViewNeedsUpdateReason = "This view's saved filters no longer apply, so it opens the page without them. Set the page up again and update the view."
	SavedViewManageReason      = "Only its owner or an administrator can change this view."
)

// The app's side of a collection page's view menu (see SavedViewMenu): the page it is on, the writes it makes and
// where it links.
type SavedViewMenuProps[C comparable] struct {
	// the page the menu is on. The view the page was opened from is acted on only if it is a view of this page
	Collection C
	// the queue a queue's page shows, uuid.Nil otherwise
	QueueId uuid.UUID
	// saves the page as a new view. The expression has the new view's id, name and is_shared in scope, and the page's
	// state is window.location.search
	SaveAction string
	// overwrites the view's state with the page's, window.location.search
	UpdateAction func(view_id uuid.UUID) string
	// adds the view to the viewer's favorites, or takes it out
	FavoriteAction func(view_id uuid.UUID, is_favorite bool) string
	// the page that lists every view
	ManageHref    string
	NameMaxLength int
}

// The view a collection's menu acts on: the one the page was opened from, unless that is a view of another page.
func activeSavedView[C comparable](views CSavedViews[C], props SavedViewMenuProps[C]) (CSavedViewActive[C], bool) {
	active, ok := views.Active.Get()
	if !ok || active.Collection != props.Collection || active.QueueId != props.QueueId {
		return CSavedViewActive[C]{}, false
	}
	return active, true
}

// What a favorite toggle says: add when off, remove when on.
func FavoriteToggleLabel(is_favorite bool) string {
	if is_favorite {
		return "Remove from favorites"
	}
	return "Add to favorites"
}

// Who can open a view, as a form's choice. The form reads "true" for a view shared with everyone.
func savedViewVisibilityField(id string, name string) Node {
	option := func(value string, label string, description string) Node {
		return Label(
			Class("flex cursor-pointer items-start gap-2 text-xs"),
			Input(Type("radio"), Name(name), Value(value), Class("mt-0.5"), If(value == "false", Checked())),
			Span(Class("grid"), Span(Class("font-medium text-fg"), Text(label)), Span(Class("text-[11px] text-muted"), Text(description))),
		)
	}
	return FieldSet(
		ID(id),
		Class("mt-3 grid gap-1.5 disabled:opacity-60"),
		Legend(Class("mb-1 text-[10px] font-semibold uppercase tracking-wider text-muted"), Text("Visible to")),
		option("false", "Only me", "Stays in your views."),
		option("true", "Everyone", "Anyone in the organization can open it. Only you and administrators can change it."),
	)
}

// A collection page's view button: open one of the page's saved views, save the page as it is now as a new one,
// or update or favorite the view the page was opened from.
func SavedViewMenu[Q, F, QS, FS, N, H any, C comparable](ctx CRenderCtx[Q, F, QS, FS, N, H, C], props SavedViewMenuProps[C]) Node {
	root_id := ctx.Hids[CID_ROOT]
	modal_id := root_id + "SaveViewModal"
	form_id := modal_id + "Form"
	// also the input's id, so it is the page's own: a page's create form can have a "name" input of its own
	name_field := modal_id + "Name"
	visibility_field := modal_id + "Visibility"
	active, has_active := activeSavedView(ctx.SavedViews, props)

	// The browser makes the new view's id so it can land on the page with that view open, once the write commits.
	save := ui.Fstr(`evt.preventDefault()
		const form = new FormData(el)
		const name = form.get({{nameField}})
		const is_shared = form.get({{visibilityField}}) === 'true'
		const id = crypto.randomUUID()
		const url = new URL(window.location.href)
		url.searchParams.set({{viewParam}}, id)
		el.dataset.successRedirect = url.pathname + url.search
		{{modalId}}.close()
		{{save}}`, map[string]string{
		"nameField":       ds.Lit(name_field).JS(),
		"visibilityField": ds.Lit(visibility_field).JS(),
		"viewParam":       ds.Lit(CParamSavedView).JS(),
		"modalId":         modal_id,
		"save":            props.SaveAction,
	})

	items := make([]ui.IconDropdownMenuItem, 0, len(ctx.SavedViews.Views))
	for _, view := range ctx.SavedViews.Views {
		items = append(items, ui.IconDropdownMenuItem{
			Label:   view.Name,
			Action:  fmt.Sprintf("window.location.href = %s", ds.Lit(view.Href).JS()),
			Current: has_active && view.Id == active.Id,
		})
	}
	// what can be done here follows the views themselves, and only an open view can be updated or favorited
	viewActions := []ui.IconDropdownMenuItem{}
	update_confirm_id := root_id + "UpdateViewConfirm"
	update_action := ""
	if has_active {
		update_action = props.UpdateAction(active.Id)
		update := ui.IconDropdownMenuItem{Label: "Update view", Action: update_action}
		// the page keeps naming the view it was opened from through every change to it, so overwriting one that
		// everyone opens gets a second look
		if active.IsShared {
			update.Action = ui.OpenConfirmDialogExpr(update_confirm_id)
		}
		if !active.CanManage {
			update.Disabled = true
			update.DisabledReason = SavedViewManageReason
		}
		viewActions = append(viewActions, update, ui.IconDropdownMenuItem{
			Label:  FavoriteToggleLabel(active.IsFavorite),
			Action: props.FavoriteAction(active.Id, active.IsFavorite),
		})
	}
	viewActions = append(viewActions,
		ui.IconDropdownMenuItem{Label: "Save as new view", Action: modal_id + ".showModal()"},
		// the menu lists only so many, the Views page has every one
		ui.IconDropdownMenuItem{Label: "Manage views", Action: fmt.Sprintf("window.location.href = %s", ds.Lit(props.ManageHref).JS())},
	)
	viewActions[0].Separator = len(items) > 0
	items = append(items, viewActions...)

	label := "Saved views"
	trigger := Text("View")
	if has_active {
		label = "Saved view: " + active.Name
		trigger = Span(Class("max-w-40 truncate"), Data("testid", "savedViewActiveName"), Text(active.Name))
	}

	return Div(
		ID(root_id+"SavedViewMenu"),
		Class("flex shrink-0 items-center gap-1"),
		ui.IconDropdownMenu(ui.IconDropdownMenuProps{
			Namespace:           root_id + "SavedView",
			Label:               label,
			InitialContent:      Group{trigger, lucide.ChevronDown(Class("size-3.5 shrink-0 text-muted"))},
			InitialContentClass: ui.ActionBtn,
			Items:               items,
		}),
		If(has_active && active.NeedsUpdate, Span(
			Title(SavedViewNeedsUpdateReason),
			ui.Badge(ui.WARNING, Text("Needs update")),
		)),
		Iff(has_active && active.IsShared && active.CanManage, func() Node {
			return ui.ConfirmDialog(ui.ConfirmButtonProps{
				ModalId:      update_confirm_id,
				Header:       Text("Update Shared View"),
				MonoHeader:   "UPDATE",
				Subtitle:     "Everyone who opens " + active.Name + " will see this page's search, filters, sort and layout instead.",
				ConfirmLabel: "Update",
				Action:       update_action,
			})
		}),
		ui.ModalFrame(ui.ModalFrameProps{
			ModalId:             modal_id,
			ResetFormIdsOnClose: []string{form_id},
			Title:               Text("Save View"),
			MonoHeader:          "NEW VIEW",
			Subtitle:            "Keeps this page's search, filters, sort and layout.",
			Body: []Node{
				Form(
					ID(form_id),
					Class("flex flex-col p-3"),
					Data("on:submit", save),
					ui.StyledInput(
						name_field, "Name",
						Type("text"), Required(), MaxLength(fmt.Sprintf("%d", props.NameMaxLength)),
						Placeholder("Open brackets, line 3"),
					),
					savedViewVisibilityField(visibility_field+"Choice", visibility_field),
				),
			},
			FooterActions: []Node{
				ui.ModalCancelButton(modal_id),
				Button(Type("submit"), Attr("form", form_id), Class(ui.ModalPrimaryActionBtn), Text("Save")),
			},
		}),
	)
}
