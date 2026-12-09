package query

import (
	"fmt"

	"github.com/factorialhq/factor/pagination"
	"github.com/factorialhq/factor/psql"
)

// List runs the prepared query on table in one statement, maps each row with mapper and pages the items
func List[DB any, M Item, N Name, R Name, F FieldType, O Operator](
	session psql.Session,
	prepared Prepared[N, R, F, O],
	table psql.Aliasable,
	mapper func(DB) M,
	scopes ...Scope,
) (Result[M], error) {
	query := prepared.query
	rows, err := psql.Scan[DB](session, prepared.ToExpr(table, scopes...))
	if err != nil {
		return Result[M]{}, err
	}
	items := make([]M, len(rows))
	for i, row := range rows {
		items[i] = mapper(row)
	}
	node, ok := prepared.schema.Node(query.RootNodeName)
	assertInternal(ok, fmt.Sprintf("Node %s is invalid.", query.RootNodeName.String()))
	sort_by := ""
	for _, opt := range node.SortByOptions {
		if opt.Value == query.SortBy {
			sort_by = opt.Value
			break
		}
	}
	return Paginate(items, query.Pagination, sort_by), nil
}

func encodeCursor(sortBy string, val string, which string) string {
	cursor, err := pagination.EncodeCursor(pagination.Cursor{SortBy: sortBy, Val: val})
	if err != nil {
		logErr(err)
		panic(fmt.Errorf("Failed to encode %s cursor (sort_by, val) (%s, %s).", which, sortBy, val))
	}
	return cursor
}

// Paginate makes a page of items a query selected: a page and two rows more. Past the first page the first row is
// the cursor's own (the last row of the page before), and the row after the page tells there's another.
func Paginate[M Item](items []M, p pagination.Request, sortBy string) Result[M] {
	rawLen := len(items)
	pageSize := p.PageSize()
	firstPage := p.IsFirstPage()
	result := Result[M]{
		Items:           items,
		HasPreviousPage: !firstPage,
	}
	if firstPage {
		if rawLen > pageSize {
			result.HasNextPage = true
			result.NextCursor = encodeCursor(sortBy, items[pageSize-1].GetIdFromItem().String(), "next")
			items = items[:pageSize]
		}
	} else if p.PageDirection() == pagination.DirectionForward {
		// The first result is the overlap with the previous virtual page.
		if len(items) > 0 {
			items = items[1:]
		}
		if len(items) > pageSize {
			result.HasNextPage = true
			items = items[:pageSize]
		}
		if result.HasNextPage && len(items) > 0 {
			result.NextCursor = encodeCursor(sortBy, items[len(items)-1].GetIdFromItem().String(), "page")
		}
		if len(items) > 0 {
			result.PreviousCursor = encodeCursor(sortBy, items[0].GetIdFromItem().String(), "previous")
		}
	} else {
		// The first result is the overlap with the page we navigated from.
		if len(items) > 0 {
			items = items[1:]
		}
		result.HasPreviousPage = len(items) > pageSize
		if result.HasPreviousPage {
			items = items[:pageSize]
		}
		for left, right := 0, len(items)-1; left < right; left, right = left+1, right-1 {
			items[left], items[right] = items[right], items[left]
		}
		if len(items) > 0 {
			result.HasNextPage = true
			previousCursor := encodeCursor(sortBy, items[0].GetIdFromItem().String(), "previous")
			if result.HasPreviousPage {
				result.PreviousCursor = previousCursor
			}
			result.NextCursor = encodeCursor(sortBy, items[len(items)-1].GetIdFromItem().String(), "next")
		}
	}
	result.Items = items
	return result
}
