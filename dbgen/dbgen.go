/*
Package dbgen generates typed psql helpers for a database's tables and views: a struct of column names per relation,
aliasable column expressions, row structs and scanners, and insert and bulk update functions for tables.

Column comments refine what the catalog says: @not_nullable marks a view column that can't be null, and @primary_key a
view column that identifies its row.
*/
package dbgen

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/factorialhq/factor/psql"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/tools/imports"
)

type Config struct {
	// Schemas are the database schemas whose tables and views get helpers. They share one Go package, so two relations
	// with the same name in different schemas are refused
	Schemas []string
	// Package is the generated file's package name
	Package string
	// Regenerate is the command the header tells a reader to run instead of editing, e.g. "go generate". Optional
	Regenerate string
}

// Generate reads the tables and views in cfg.Schemas through q and returns the formatted Go source of their helpers.
// The Go types of column types come from the catalog under q's search_path
func Generate(ctx context.Context, q psql.Querier, cfg Config) (src []byte, err error) {
	columns, err := readColumns(ctx, q, cfg.Schemas)
	if err != nil {
		return nil, err
	}
	// rendering panics on what it can't generate, an unsupported column type say
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("dbgen: %v", r)
		}
	}()
	return imports.Process(cfg.Package+".go", []byte(render(columns, cfg)), nil)
}

const thirdPartyImports = `	"github.com/aarondl/opt/null"
	"github.com/aarondl/opt/omit"
	"github.com/aarondl/opt/omitnull"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
`

var placeholder = regexp.MustCompile(`\{\{[a-zA-Z0-9_]+\}\}`)

// fstr fills each {{key}} in tmpl from values
func fstr(tmpl string, values map[string]string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(match string) string {
		key := strings.TrimSuffix(strings.TrimPrefix(match, "{{"), "}}")
		value, ok := values[key]
		if !ok {
			panic(fmt.Sprintf("missing template value %q", key))
		}
		return value
	})
}

// Postgres to Go type map
func PostgresToGoType(pg_type string) string {
	og := pg_type
	db_type_to_go := map[string]string{
		"text":                        "string",
		"uuid":                        "uuid.UUID",
		"smallint":                    "int16",
		"int2":                        "int16",
		"integer":                     "int",
		"int":                         "int",
		"int4":                        "int",
		"bigint":                      "int64",
		"int8":                        "int64",
		"real":                        "float32",
		"float4":                      "float32",
		"double precision":            "float64",
		"float8":                      "float64",
		"numeric":                     "decimal.Decimal",
		"decimal":                     "decimal.Decimal",
		"boolean":                     "bool",
		"bool":                        "bool",
		"date":                        "time.Time",
		"timestamp":                   "time.Time",
		"timestamp without time zone": "time.Time",
		"timestamptz":                 "time.Time",
		"timestamp with time zone":    "time.Time",
		"json":                        "json.RawMessage",
		"jsonb":                       "json.RawMessage",
		"bytea":                       "[]byte",
		"text[]":                      "[]string",
	}

	pg_type = strings.ToLower(strings.TrimSpace(pg_type))

	// strip postgres length/precision ex: varchar(255), numeric(10,2)
	if i := strings.IndexByte(pg_type, '('); i >= 0 {
		pg_type = pg_type[:i]
	}

	go_type, ok := db_type_to_go[pg_type]
	if !ok {
		panic(fmt.Sprintf("type '%v' not supported, add a type to the golang type map", og))
	}
	return go_type
}

type DBInfo struct {
	SchemaName      string `db:"schema_name"`
	TableName       string `db:"table_name"`
	RelationKind    string `db:"relation_kind"`
	OrdinalPosition int    `db:"ordinal_position"`
	ColumnName      string `db:"column_name"`
	ColumnType      string `db:"column_type"`
	Nullable        bool   `db:"is_nullable"`
	IsPrimaryKey    bool   `db:"is_primary_key"`
	IsUnique        bool   `db:"is_unique"`
}

func readColumns(ctx context.Context, q psql.Querier, schemas []string) ([]DBInfo, error) {
	rows, err := q.Query(ctx, `
select
    n.nspname as schema_name,
    c.relname as table_name,
    case c.relkind
        when 'r' then 'table'
        when 'p' then 'partitioned_table'
        when 'v' then 'view'
        when 'm' then 'materialized_view'
    end as relation_kind,
    a.attnum as ordinal_position,
    a.attname as column_name,
    a.atttypid::regtype::text as column_type,

    not coalesce(pg_catalog.col_description(c.oid, a.attnum) like '%@not_nullable%', a.attnotnull)
    	as is_nullable,

     (
         coalesce(pg_catalog.col_description(c.oid, a.attnum) like '%@primary_key%', false)
         or exists (
             select 1
             from pg_index i
             where
                 i.indrelid = c.oid
                 and i.indisprimary
                 and a.attnum = any (i.indkey::int2[])
         )
     ) as is_primary_key,

    exists (
        select 1
        from pg_index i
        where
            i.indrelid = c.oid
            and i.indisunique
            and not i.indisprimary
            and i.indnkeyatts = 1
            and a.attnum = any (i.indkey::int2[])
    ) as is_unique

from pg_attribute a
join pg_class c
    on c.oid = a.attrelid
join pg_namespace n
    on n.oid = c.relnamespace
where
    c.relkind in ('r', 'p', 'v', 'm')
    and n.nspname = any($1)
    and a.attnum > 0
    and not a.attisdropped
    and c.relname not in ('pg_stat_statements') --skip list
order by
    n.nspname,
    c.relname,
    a.attnum;
    `, schemas)
	if err != nil {
		return nil, fmt.Errorf("dbgen: reading columns: %w", err)
	}
	columns, err := pgx.CollectRows(rows, pgx.RowToStructByName[DBInfo])
	if err != nil {
		return nil, fmt.Errorf("dbgen: reading columns: %w", err)
	}
	return columns, nil
}

func render(col_desc []DBInfo, cfg Config) string {
	type relation struct {
		schema string
		name   string
	}
	table_map := make(map[relation][]DBInfo)
	tables := make([]relation, 0)
	names := make(map[string]relation)
	for _, col := range col_desc {
		table := relation{schema: col.SchemaName, name: col.TableName}
		if _, ok := table_map[table]; !ok {
			// Go helpers share one package: reject collisions rather than merging relations.
			name := snakeToTitle(table.name)
			if previous, exists := names[name]; exists {
				panic(fmt.Sprintf("dbgen: %s.%s and %s.%s generate the same Go name %s", previous.schema, previous.name, table.schema, table.name, name))
			}
			names[name] = table
			tables = append(tables, table)
		}
		table_map[table] = append(table_map[table], col)
	}
	slices.SortFunc(tables, func(a, b relation) int {
		if order := strings.Compare(a.schema, b.schema); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	var b strings.Builder
	var header bytes.Buffer
	regenerate := ""
	if cfg.Regenerate != "" {
		regenerate = " Run '" + cfg.Regenerate + "' to regenerate."
	}
	fmt.Fprintf(&header, "// this file is generated by dbgen.%s Manual edits will be clobbered.\npackage %s\n\n", regenerate, cfg.Package)
	// every package the helpers can reference, named: goimports then only drops the unused ones, and never resolves a
	// name against whatever module cache it finds
	fmt.Fprintf(&header, "import (\n\t\"encoding/json\"\n\t\"errors\"\n\t%q\n\t\"time\"\n\n%s)\n", reflect.TypeFor[psql.Built]().PkgPath(), thirdPartyImports)
	b.WriteString(header.String())
	for _, relation := range tables {
		table := relation.name
		cols := table_map[relation]
		slices.SortFunc(cols, func(a, b DBInfo) int {
			if a.OrdinalPosition < b.OrdinalPosition {
				return -1
			}
			return 1
		})

		b.WriteString(genDBTableStruct(table, cols))
		b.WriteString(genDBPks(table, cols))
		b.WriteString(genDBStructVals(table, cols))
		b.WriteString(genDBAliasHelper(table, cols))
		b.WriteString(genDBAliasSelects(table, cols))
		b.WriteString(genExprHelpers(table, cols))
		b.WriteString(genDBCols(table, cols))
		b.WriteString(genDBModelStructs(table, cols))
		b.WriteString(genDBScanClause(table, cols))

		// views dont get autogenerated insert/update helpers
		if cols[0].RelationKind == "table" {
			b.WriteString(genTupleHelper(table, cols))
			b.WriteString(genInsertHelper(table))
			// Bulk updates need a primary key to identify each target row.
			if slices.ContainsFunc(cols, func(col DBInfo) bool { return col.IsPrimaryKey }) {
				b.WriteString(genDBUpdateInput(table, cols))
				b.WriteString(genDBUpdateTuple(table, cols))
				b.WriteString(genDBUpdateHelper(table, cols))
			}
		}
	}
	return b.String()
}

func snakeToTitle(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	s = cases.Title(language.English).String(s)
	return strings.ReplaceAll(s, " ", "")
}

func snakeToTitleSingular(s string) string {
	s_name := snakeToTitle(s)
	if !strings.HasSuffix(s_name, "s") {
		s_name = s_name + "Row"
	}
	if strings.HasSuffix(s_name, "ies") {
		return strings.TrimSuffix(s_name, "ies") + "y"
	}
	s_name = strings.TrimSuffix(s_name, "s")
	return s_name
}

func genDBTableStruct(table_name string, cols []DBInfo) string {
	var b strings.Builder
	for _, c := range cols {
		fmt.Fprintf(&b, "\t")
		b.WriteString(snakeToTitle(c.ColumnName))
		fmt.Fprintf(&b, " string\n")
	}

	s := fstr(`
type {{sname}}Table struct{
{{cols}}}

func (s {{sname}}Table) Table() string{
	return {{tableName}}
}
`, map[string]string{
		"sname":     snakeToTitle(table_name),
		"cols":      b.String(),
		"tableName": fmt.Sprintf("%q", pgx.Identifier{cols[0].SchemaName, table_name}.Sanitize()),
	})

	return s
}

func genDBStructVals(table_name string, cols []DBInfo) string {
	var col_names strings.Builder
	var col_types strings.Builder
	for _, c := range cols {
		col_names.WriteString("\t")
		col_names.WriteString(snakeToTitle(c.ColumnName))
		col_names.WriteString(`: "`)
		col_names.WriteString(c.ColumnName)
		fmt.Fprintf(&col_names, "\",\n")

		col_names.WriteString("\t")
		col_types.WriteString(snakeToTitle(c.ColumnName))
		col_types.WriteString(`: "`)
		col_types.WriteString(c.ColumnType)
		fmt.Fprintf(&col_types, "\",\n")
	}

	return fstr(`
// column names
func {{sName}}() {{sName}}Table {
	return {{sName}}Table{
	{{colNames}}}
}

// column types
func {{sName}}T() {{sName}}Table{
	return {{sName}}Table{
	{{colTypes}}}
}

`, map[string]string{
		"sName":    snakeToTitle(table_name),
		"colNames": col_names.String(),
		"colTypes": col_types.String(),
	})
}

func genDBPks(table_name string, cols []DBInfo) string {
	var col_str strings.Builder
	var expr_str strings.Builder
	for _, c := range cols {
		if c.IsPrimaryKey {
			col_str.WriteString(`"`)
			col_str.WriteString(c.ColumnName)
			col_str.WriteString(`", `)

			expr_str.WriteString("psql.QI(s.alias, \"")
			expr_str.WriteString(c.ColumnName)
			expr_str.WriteString("\"), ")
		}
	}
	return fstr(`
func (s {{sName}}Aliased) PKs() []psql.Expr{
	return []psql.Expr{{{colExprs}}}
}

func (s {{sName}}Table) PKs() []string{
	return []string{{{cols}}}
}
`, map[string]string{
		"sName":    snakeToTitle(table_name),
		"cols":     col_str.String(),
		"colExprs": expr_str.String(),
	})
}

func genDBAliasHelper(table_name string, cols []DBInfo) string {
	var alias_cols strings.Builder
	var alias_vals strings.Builder
	var col_names strings.Builder
	for _, c := range cols {
		alias_cols.WriteString(snakeToTitle(c.ColumnName))
		alias_cols.WriteString(" psql.RawClause\n\t")

		alias_vals.WriteString(snakeToTitle(c.ColumnName))
		alias_vals.WriteString(": psql.QI(alias, ss.")
		alias_vals.WriteString(snakeToTitle(c.ColumnName))
		alias_vals.WriteString("),\n\t")

		col_names.WriteString(`"`)
		col_names.WriteString(c.ColumnName)
		col_names.WriteString(`", `)

	}

	return fstr(`
// alias helpers
type {{sName}}Aliased struct{
	alias string
	{{aliasCols}}
}

func (s {{sName}}Aliased) Alias() string{
	return s.alias
}

func (s {{sName}}Aliased) Table() string{
	return {{tableName}}
}

func (s {{sName}}Table) Alias(alias string) {{sName}}Aliased{
	ss := {{sName}}()
	return {{sName}}Aliased{
		alias: alias,
		{{aliasVals}}
	}
}

func (a {{sName}}Aliased) New(alias string) psql.Aliasable {
	ss := {{sName}}()
	return {{sName}}Aliased{
		alias:     alias,
		{{aliasVals}}
	}
}

func (s {{sName}}Aliased) Cols() []string{
	return []string{{{cols}}}
}

func (s {{sName}}Table) Cols() []string{
	return []string{{{cols}}}
}
`, map[string]string{
		"tableName": fmt.Sprintf("%q", pgx.Identifier{cols[0].SchemaName, table_name}.Sanitize()),
		"sName":     snakeToTitle(table_name),
		"aliasCols": alias_cols.String(),
		"aliasVals": alias_vals.String(),
		"cols":      col_names.String(),
	})
}

func genDBAliasSelects(table_name string, cols []DBInfo) string {
	var b strings.Builder
	for _, c := range cols {
		b.WriteString("a.")
		b.WriteString(snakeToTitle(c.ColumnName))
		b.WriteString(", ")
	}
	return fstr(`
func (a {{sName}}Aliased) Select() psql.FromClause {
	return psql.Select(
		{{cols}}
	).FromAs(a)
}

func (a {{sName}}Aliased) SelectDistinct() psql.FromClause {
	return psql.SelectDistinct(
		{{cols}}
	).FromAs(a)
}

func (a {{sName}}Aliased) SelectExists() psql.FromClause {
	return psql.SelectExists(psql.Raw("1")).FromAs(a)
}

func (a {{sName}}Aliased) SelectDistinctOn(distinct_on []psql.Expr) psql.FromClause {
	return psql.SelectDistinctOn(
		distinct_on, {{cols}}
	).FromAs(a)
}

`, map[string]string{
		"sName":         snakeToTitle(table_name),
		"cols":          b.String(),
		"sNameSingular": snakeToTitleSingular(table_name),
	})
}

func genDBCols(table_name string, cols []DBInfo) string {
	var fields strings.Builder
	var vals strings.Builder

	for _, c := range cols {
		fields.WriteString(snakeToTitle(c.ColumnName))
		fields.WriteString(" psql.Col\n\t")

		vals.WriteString(snakeToTitle(c.ColumnName))
		vals.WriteString(": psql.NewCol(\"")
		vals.WriteString(c.ColumnName)
		vals.WriteString("\"),\n\t")
	}

	return fstr(`
type {{sName}}Cols struct{
	{{sFields}}
}

func {{sName}}C() {{sName}}Cols {
	return {{sName}}Cols{
		{{sVals}}
	}
}
`, map[string]string{
		"sName":   snakeToTitle(table_name),
		"sFields": fields.String(),
		"sVals":   vals.String(),
	})
}

func genDBModelStructs(table_name string, cols []DBInfo) string {
	var scan_cols strings.Builder
	var set_cols strings.Builder
	for _, c := range cols {
		scan_cols.WriteString(snakeToTitle(c.ColumnName))
		scan_cols.WriteString(" ")
		if c.Nullable {
			scan_cols.WriteString("null.Val[")
			scan_cols.WriteString(PostgresToGoType(c.ColumnType))
			scan_cols.WriteString("]")
		} else {
			scan_cols.WriteString(PostgresToGoType(c.ColumnType))
		}
		scan_cols.WriteString(" `db:\"")
		scan_cols.WriteString(c.ColumnName)
		scan_cols.WriteString("\"`\n\t")

		set_cols.WriteString(snakeToTitle(c.ColumnName))
		set_cols.WriteString(" ")
		if c.Nullable {
			set_cols.WriteString("omitnull.Val[")
		} else {
			set_cols.WriteString("omit.Val[")
		}
		set_cols.WriteString(PostgresToGoType(c.ColumnType))
		set_cols.WriteString("]")
		set_cols.WriteString(" `db:\"")
		set_cols.WriteString(c.ColumnName)
		set_cols.WriteString("\"`\n\t")

	}

	return fstr(`
type {{sName}} struct{
{{scanCols}}
}

type {{sName}}Insert struct{
{{setCols}}
}
`, map[string]string{
		"sName":    snakeToTitleSingular(table_name),
		"scanCols": scan_cols.String(),
		"setCols":  set_cols.String(),
	})
}

func genDBScanClause(table_name string, cols []DBInfo) string {
	var b strings.Builder
	for _, c := range cols {
		b.WriteString("a.")
		b.WriteString(snakeToTitle(c.ColumnName))
		b.WriteString(", ")
	}

	return fstr(`
func {{sName}}Select(a {{sName}}Aliased) psql.FromClause{
	return psql.Select(
		{{cols}}
	).FromAs(a)
}

func {{sName}}SelectDistinct(a {{sName}}Aliased) psql.FromClause{
	return psql.SelectDistinct(
		{{cols}}
	).FromAs(a)
}

func {{sName}}SelectDistinctOn(a {{sName}}Aliased, distinct_on []psql.Expr) psql.FromClause{
	return psql.SelectDistinctOn(
		distinct_on,
		{{cols}}
	).FromAs(a)
}
`, map[string]string{
		"sName": snakeToTitle(table_name),
		"cols":  b.String(),
	})
}

func genExprHelpers(table_name string, cols []DBInfo) string {
	var aliased_exprs strings.Builder
	var table_exprs strings.Builder

	for _, c := range cols {
		aliased_exprs.WriteString("s.")
		aliased_exprs.WriteString(snakeToTitle(c.ColumnName))
		aliased_exprs.WriteString(", ")

		table_exprs.WriteString("psql.Raw(\"")
		table_exprs.WriteString(c.ColumnName)
		table_exprs.WriteString("\"), ")
	}

	return fstr(`
func (s {{sName}}Aliased) Exprs() []psql.Expr {
	return []psql.Expr{
		{{aliasedExprs}}
	}
}

func (s {{sName}}Table) Exprs() []psql.Expr {
	return []psql.Expr{
		{{tableExprs}}
	}
}
`, map[string]string{
		"sName":        snakeToTitle(table_name),
		"aliasedExprs": aliased_exprs.String(),
		"tableExprs":   table_exprs.String(),
	})
}

func genTupleHelper(table_name string, cols []DBInfo) string {
	var args strings.Builder
	for _, c := range cols {
		args.WriteString(fstr(`
	if s.{{colName}}.IsValue() {
		args = append(args, psql.Arg(s.{{colName}}.MustGet()))
	} else {
		args = append(args, psql.Raw("default"))
	}
`, map[string]string{
			"colName": snakeToTitle(c.ColumnName),
		}))
	}

	return fstr(`
func (s {{sName}}Insert) Tuple() psql.Expr {
	args := make([]psql.Expr, 0, {{colCount}})

	{{args}}

	return psql.Tuple(args...)
}
`, map[string]string{
		"sName":    snakeToTitleSingular(table_name),
		"colCount": fmt.Sprintf("%d", len(cols)),
		"args":     args.String(),
	})
}

func genInsertHelper(table_name string) string {
	return fstr(`
func {{sName}}Insert(session psql.Session, inputs []{{sNameSingular}}Insert) ([]{{sNameSingular}}, error) {
	if len(inputs) == 0{
		return []{{sNameSingular}}{}, nil
	}
	a := {{sName}}().Alias("a")
	q := psql.InsertAs(a, a.Cols()...).Values(
		psql.ToTuples(inputs)...,
	).Returning({{sName}}().Exprs()...)
	return psql.Scan[{{sNameSingular}}](session, q)
}
		`, map[string]string{
		"sName":         snakeToTitle(table_name),
		"sNameSingular": snakeToTitleSingular(table_name),
	})
}

func genDBUpdateInput(table_name string, cols []DBInfo) string {
	var b strings.Builder
	for _, c := range cols {
		omit_type := "omit.Val"
		if c.Nullable {
			omit_type = "omitnull.Val"
		}
		if c.IsPrimaryKey {
			b.WriteString(fstr("{{fName}} {{fType}} `db:\"{{col}}\"`\n", map[string]string{
				"fName": snakeToTitle(c.ColumnName),
				"fType": PostgresToGoType(c.ColumnType),
				"col":   c.ColumnName,
			}))
		} else {
			b.WriteString(fstr("{{fName}} {{omitType}}[{{fType}}] `db:\"{{col}}\"`\n", map[string]string{
				"fName":    snakeToTitle(c.ColumnName),
				"fType":    PostgresToGoType(c.ColumnType),
				"col":      c.ColumnName,
				"omitType": omit_type,
			}))
		}
	}

	return fstr(`
type {{sNameSingular}}Update struct{
	{{cols}}
}


		`, map[string]string{
		"sNameSingular": snakeToTitleSingular(table_name),
		"cols":          b.String(),
	})
}

func genDBUpdateTuple(table_name string, cols []DBInfo) string {
	var b strings.Builder
	for _, c := range cols {
		if c.IsPrimaryKey {
			b.WriteString(fstr(`
args = append(args, psql.Cast(psql.Arg(s.{{col}}), t.{{col}}))
`, map[string]string{"col": snakeToTitle(c.ColumnName)}))
		} else if c.Nullable {
			b.WriteString(fstr(`
if s.{{col}}.IsUnset() {
	args = append(args, psql.Cast(psql.Raw("null"), t.{{col}}), psql.Raw("false"))
} else if s.{{col}}.IsNull() {
	args = append(args, psql.Cast(psql.Raw("null"), t.{{col}}), psql.Raw("true"))
} else {
	args = append(args, psql.Cast(psql.Arg(s.{{col}}.MustGet()), t.{{col}}), psql.Raw("true"))
}
`, map[string]string{"col": snakeToTitle(c.ColumnName)}))
		} else {
			b.WriteString(fstr(`
if s.{{col}}.IsValue() {
	args = append(args, psql.Cast(psql.Arg(s.{{col}}.MustGet()), t.{{col}}), psql.Raw("true"))
} else {
	args = append(args, psql.Cast(psql.Raw("null"), t.{{col}}), psql.Raw("false"))
}
`, map[string]string{"col": snakeToTitle(c.ColumnName)}))
		}
	}

	return fstr(`
func (s {{sNameSingular}}Update) Tuple() psql.Expr {
	args := make([]psql.Expr, 0, {{num}})
	t := {{sName}}T()
	{{cols}}
	return psql.Tuple(args...)
}
		`, map[string]string{
		"sNameSingular": snakeToTitleSingular(table_name),
		"sName":         snakeToTitle(table_name),
		"num":           fmt.Sprintf("%d", len(cols)),
		"cols":          b.String(),
	})
}

func genDBUpdateHelper(table_name string, cols []DBInfo) string {
	var setAs strings.Builder
	var colStr strings.Builder
	var where strings.Builder
	var pkFields strings.Builder
	var setPkFields strings.Builder

	for _, c := range cols {
		title_case_name := snakeToTitle(c.ColumnName)
		if c.IsPrimaryKey {
			pkFields.WriteString(fstr(
				"{{title_case_name}} {{go_type}}\n",
				map[string]string{
					"title_case_name": title_case_name,
					"go_type":         PostgresToGoType(c.ColumnType),
				},
			))
			setPkFields.WriteString(fstr(
				"{{title_case_name}}: input.{{title_case_name}},\n",
				map[string]string{"title_case_name": title_case_name},
			))

			where.WriteString(fstr(
				"input.{{col}}.EQ(target.{{col}}),\n",
				map[string]string{"col": title_case_name}),
			)

		} else {
			setAs.WriteString(fstr(`
psql.SetAs(psql.Raw(base.{{colTitle}}), psql.Case(
	psql.When(psql.QI("i", "{{col}}_present"), input.{{colTitle}}),
).Else(target.{{colTitle}})),
`, map[string]string{
				"col":      c.ColumnName,
				"colTitle": title_case_name,
			}))

		}

		colStr.WriteString(`"`)
		colStr.WriteString(c.ColumnName)
		colStr.WriteString(`", `)

		if !c.IsPrimaryKey {
			colStr.WriteString(`"`)
			colStr.WriteString(c.ColumnName)
			colStr.WriteString(`_present", `)
		}
	}

	return fstr(`
func {{sName}}Update(session psql.Session, inputs []{{sNameSingular}}Update) ([]{{sNameSingular}}, error){
	if len(inputs) == 0 {
		return []{{sNameSingular}}{}, nil
	}

	type pk struct {
		{{pkFields}}
	}
	seen := make(map[pk]struct{}, len(inputs))
	for _, input := range inputs {
		key := pk{
			{{setPkFields}}
		}
		_, is_seen := seen[key]
		if is_seen {
			return nil, errors.New("Invalid inputs: do not specify the same entity multiple times in update inputs.")
		}
		seen[key] = struct{}{}
	}

	base := {{sName}}()
	target := base.Alias("t")
	input := base.Alias("i")
	q := psql.UpdateAs(target,
		{{setAs}}
	).From(
		psql.Values(psql.ToTuples(inputs)...),
	).AsTable(input.Alias(), {{colNames}}).
	Where({{where}}).
			Returning(target.Exprs()...)
	return psql.Scan[{{sNameSingular}}](session, q)
}
		`, map[string]string{
		"sName":         snakeToTitle(table_name),
		"sNameSingular": snakeToTitleSingular(table_name),
		"setAs":         setAs.String(),
		"colNames":      colStr.String(),
		"where":         where.String(),
		"pkFields":      pkFields.String(),
		"setPkFields":   setPkFields.String(),
	})
}
