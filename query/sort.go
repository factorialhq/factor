package query

import (
	"fmt"
	"strings"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/omit"
)

// AliasSuffixTracker hands out table aliases unique within one statement: users_1, users_2...
type AliasSuffixTracker map[string]int

func NewAliasSuffixTracker() AliasSuffixTracker {
	return make(map[string]int, 0)
}

func (tracker AliasSuffixTracker) UniqueAlias(tbl psql.Tableable) string {
	alias_base := strings.NewReplacer("\"", "", ".", "_").Replace(tbl.Table())
	tracker[alias_base] += 1
	suffix := tracker[alias_base]
	return fmt.Sprintf("%s_%d", alias_base, suffix)
}

func UniqueAliased[T psql.Aliasable](tracker AliasSuffixTracker, tbl psql.AliasableTable[T]) T {
	return tbl.Alias(tracker.UniqueAlias(tbl))
}

// SortOption is the sort option query.SortBy names on its root node, the node's first when it names none
func (s *Schema[N, R, F, O]) SortOption(query Query[N, R, O]) (SortByOption, error) {
	node, ok := s.nodes[query.RootNodeName]
	if !ok {
		return SortByOption{}, fmt.Errorf("invalid root node %q", query.RootNodeName.String())
	}
	return sortOption(node, query)
}

func sortOption[N Name, R Name, F FieldType, O Operator](node Node[N, R, F], query Query[N, R, O]) (SortByOption, error) {
	// NewSchema ensures len(node.SortByOptions) > 0, but assert it anyway
	assertInternal(len(node.SortByOptions) > 0, "Invalid node SortByOptions.")

	if query.SortBy == "" {
		return node.SortByOptions[0], nil
	}

	for _, opt := range node.SortByOptions {
		if opt.Value == query.SortBy {
			return opt, nil
		}
	}
	return SortByOption{}, fmt.Errorf(
		"invalid sortBy %q for node %q",
		query.SortBy,
		node.NodeName.String(),
	)
}

type SortByColumnInput struct {
	Display string
	Value   string
	Col     string
	Desc    bool
}

// SortByColumn sorts by the table's id. The cursor is an id and pages compare ids, so any other column would page
// out of order, use SortByOrderKey for those.
func SortByColumn[T psql.Aliasable](table psql.AliasableTable[T], input SortByColumnInput) SortByOption {
	pks := table.Alias("t").PKs()
	if len(pks) != 1 || pks[0] != psql.QI("t", input.Col) {
		panic(fmt.Errorf(
			"SortByColumn (%s) sorts %s by %s, which isn't its id. Use SortByOrderKey.", input.Value, table.Table(), input.Col,
		))
	}
	return SortByOption{
		DisplayName: input.Display,
		Value:       input.Value,
		CursorLte:   omit.From(input.Desc),
		OrderBy: func(tracker AliasSuffixTracker, root_alias string) (
			func(root_alias string, sql_stmt psql.Joinable) psql.Joinable, []psql.Order,
		) {
			return nil, []psql.Order{
				{Expr: psql.QI(root_alias, input.Col), Desc: input.Desc},
			}
		},
	}
}

type SortByOrderKeyInput struct {
	Display string
	Value   string
	// sort column, ids don't follow it (e.g. an order_key rows are reordered by)
	Col string
	// the column the cursor's id is looked up by
	IdCol string
	// breaks ties between equal Col values, IdCol when empty. Must be unique per row and match whatever the
	// ordering functions break ties by, so a drop lands next to the row it was dropped by
	TieCol string
	Desc   bool
}

// SortByOrderKey sorts by (Col, TieCol), ascending unless Desc. The cursor is an id that doesn't follow Col, so
// pages start from the cursor row's (Col, TieCol) instead of comparing ids like SortByColumn does. Col must not
// be nullable, a null never compares as before or after the cursor.
func SortByOrderKey[T psql.Aliasable](table psql.AliasableTable[T], input SortByOrderKeyInput) SortByOption {
	tie_col := input.TieCol
	if tie_col == "" {
		tie_col = input.IdCol
	}
	return SortByOption{
		DisplayName: input.Display,
		Value:       input.Value,
		// ascending, so the next page starts at or after the cursor row. Descending, at or before it
		CursorLte: omit.From(input.Desc),
		OrderBy: func(_ AliasSuffixTracker, root_alias string) (func(string, psql.Joinable) psql.Joinable, []psql.Order) {
			return nil, []psql.Order{
				{Expr: psql.QI(root_alias, input.Col), Desc: input.Desc},
				{Expr: psql.QI(root_alias, tie_col), Desc: input.Desc},
			}
		},
		CursorValToCond: func(tracker AliasSuffixTracker, root_alias string, cursor_val string, use_lte bool) []psql.Expr {
			cursor_row := UniqueAliased(tracker, table)
			cursor_tuple := psql.Wrap(psql.Select(psql.QI(cursor_row.Alias(), input.Col), psql.QI(cursor_row.Alias(), tie_col)).
				FromAs(cursor_row).
				Where(psql.QI(cursor_row.Alias(), input.IdCol).EQ(psql.Arg(cursor_val))))
			root_tuple := psql.Tuple(psql.QI(root_alias, input.Col), psql.QI(root_alias, tie_col))
			if use_lte {
				return []psql.Expr{root_tuple.LTE(cursor_tuple)}
			}
			return []psql.Expr{root_tuple.GTE(cursor_tuple)}
		},
	}
}

// SortsByText is the A-Z and Z-A pair for a text column, valued "<value>_asc" and "<value>_desc".
func SortsByText[T psql.Aliasable](table psql.AliasableTable[T], display string, value string, col string, id_col string) []SortByOption {
	return []SortByOption{
		SortByOrderKey(table, SortByOrderKeyInput{Display: display + " (A-Z)", Value: value + "_asc", Col: col, IdCol: id_col}),
		SortByOrderKey(table, SortByOrderKeyInput{Display: display + " (Z-A)", Value: value + "_desc", Col: col, IdCol: id_col, Desc: true}),
	}
}

// SortByStatusPriority sorts by what priority makes of the status column, highest first, then newest. The cursor
// is an id, so pages start from the cursor row's (priority, id).
func SortByStatusPriority[T psql.Aliasable](
	table psql.AliasableTable[T], display string, value string, status_col string, id_col string,
	priority func(status psql.RawClause) psql.Expr,
) SortByOption {
	return SortByOption{
		DisplayName: display,
		Value:       value,
		CursorLte:   omit.From(true),
		OrderBy: func(_ AliasSuffixTracker, root_alias string) (func(string, psql.Joinable) psql.Joinable, []psql.Order) {
			return nil, []psql.Order{
				{Expr: priority(psql.QI(root_alias, status_col)), Desc: true},
				{Expr: psql.QI(root_alias, id_col), Desc: true},
			}
		},
		CursorValToCond: func(tracker AliasSuffixTracker, root_alias string, cursor_val string, use_lte bool) []psql.Expr {
			// TODO: Encode the priority with the id in the cursor. Looking it up here makes pagination unstable
			// if the cursor row changes status or is deleted.
			cursor_row := UniqueAliased(tracker, table)
			cursor_tuple := psql.Wrap(psql.Select(priority(psql.QI(cursor_row.Alias(), status_col)), psql.QI(cursor_row.Alias(), id_col)).
				FromAs(cursor_row).
				Where(psql.QI(cursor_row.Alias(), id_col).EQ(psql.Arg(cursor_val))))
			root_tuple := psql.Tuple(priority(psql.QI(root_alias, status_col)), psql.QI(root_alias, id_col))
			if use_lte {
				return []psql.Expr{root_tuple.LTE(cursor_tuple)}
			}
			return []psql.Expr{root_tuple.GTE(cursor_tuple)}
		},
	}
}
