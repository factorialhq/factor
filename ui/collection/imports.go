package collection

import (
	"fmt"

	"github.com/factorialhq/factor/ui"

	lucide "github.com/eduardolat/gomponents-lucide"
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ImportModal is the dialog that uploads a CSV to path, which also serves the template to download
func ImportModal(
	modal_id string,
	path string,
	test_ids CollectionTestIDs,
	description ...string,
) Node {
	if len(description) == 0 {
		description = []string{"Upload a CSV file to bulk import records."}
	}
	return ui.ModalDialog(modal_id, false,
		Div(
			Class("flex w-full max-w-md flex-col bg-surface shadow-md"),
			Div(
				Class("px-5 pb-4 pt-5"),
				Div(
					Class("flex items-baseline justify-between gap-3"),
					Span(
						Class("text-lg font-semibold text-fg tracking-tight"),
						Text("Import"),
					),
					Span(
						Class("font-sans text-xs uppercase tracking-widest text-subtle"),
						Text("CSV UPLOAD"),
					),
				),
				Div(
					Class("mt-3 space-y-3 text-sm leading-relaxed text-muted"),
					Map(description, func(paragraph string) Node { return P(Text(paragraph)) }),
				),
			),
			Div(
				Class("px-5 py-5 flex flex-col gap-4"),
				Form(
					Attr(
						"data-on:change",
						fmt.Sprintf("%s.close(); @post('%s', { contentType: 'form'})", modal_id, path),
					),
					Attr("enctype", "multipart/form-data"),
					Label(
						Class(`
                        group
                        flex flex-col items-center justify-center
                        gap-3 px-6 py-10
                        border border-dashed border-border
                        bg-bg
                        text-muted
                        cursor-pointer
                        transition-colors
                        hover:border-ring hover:text-fg hover:bg-fill
                    `),
						// Browsers only accept file drops on the input itself, which is sr-only here.
						// Forward dropped files to it and fire change so the form posts.
						Data("on:dragover__prevent", "true"),
						Data("on:drop__prevent", "el.querySelector('input[type=file]').files = evt.dataTransfer.files; el.querySelector('input[type=file]').dispatchEvent(new Event('change', {bubbles: true}))"),
						lucide.FileInput(Class("w-6 h-6")),
						Span(
							Class("text-sm font-medium text-fg"),
							Text("Upload CSV"),
						),
						Span(
							Class("font-sans text-xs uppercase tracking-widest text-subtle"),
							Text("CLICK OR DROP FILE"),
						),
						Input(
							Type("file"),
							Name("file"),
							Accept(".csv"),
							Class("sr-only"),
							Data("testid", test_ids.ImportCSVFileInput),
						),
					),
				),

				Div(
					Class("flex items-center justify-between pt-2"),
					Span(
						Class("font-sans text-xs uppercase tracking-wider text-subtle"),
						Text("NEED A TEMPLATE?"),
					),
					A(
						Href(path),
						Class(ui.ActionBtn),
						lucide.Download(Class("w-4 h-4")),
						Text("Download template"),
					),
				),
			),
			Div(
				Class("flex items-center justify-between bg-bg px-5 py-2.5"),
				Span(
					Class("font-sans text-xs uppercase tracking-wider text-subtle"),
					Text("AWAITING FILE"),
				),
				Button(
					Type("button"),
					Class(ui.ModalActionBtn),
					Data("on:click", fmt.Sprintf("%s.close()", modal_id)),
					Text("Cancel"),
				),
			),
		),
	)
}

func CImportCSV[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], get_template_and_post_data_route string, description ...string) Node {
	return CImportCSVUnless(ctx, get_template_and_post_data_route, "", "", description...)
}

// CImportCSVUnless is a CImportCSV whose button is disabled while blocked, a client expression, saying why
func CImportCSVUnless[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], get_template_and_post_data_route string, blocked string, reason string, description ...string) Node {
	id := ctx.Hids[CID_IMPORTCSV]
	modal_id := ctx.Hids[CID_IMPORTCSVMODAL]
	return Div(
		ID(id),
		Data("testid", ctx.Tids.ImportCSV),
		ui.OpenModalBtnUnless(modal_id, ui.ActionBtn, blocked, reason, []Node{
			Data("testid", ctx.Tids.ImportCSVButton),
			lucide.SquareArrowRight(Class("w-4 h-4")),
			Text("Import"),
			Span(
				Class("font-sans text-xs text-subtle"),
				Text("(CSV)"),
			),
		}),
		ImportModal(modal_id, get_template_and_post_data_route, ctx.Tids, description...),
		ui.VerticalBar(""),
	)
}

// CImportCSVUnavailable stands in for CImportCSV when the viewer can't import.
func CImportCSVUnavailable[Q, F, QS, FS, N, H, C any](ctx CRenderCtx[Q, F, QS, FS, N, H, C], reason string) Node {
	return Div(ID(ctx.Hids[CID_IMPORTCSV]), Data("testid", ctx.Tids.ImportCSV),
		ui.UnavailableActionBtn(ui.ActionBtn, reason, Data("testid", ctx.Tids.ImportCSVButton),
			lucide.SquareArrowRight(Class("w-4 h-4")), Text("Import"), Span(Class("font-sans text-xs text-subtle"), Text("(CSV)"))),
		ui.VerticalBar(""),
	)
}

// TODO: it would be cool to allow cancelling an import, as long as nothing got linked to the inventory we could just delete it
