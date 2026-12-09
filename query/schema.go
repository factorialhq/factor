package query

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/factorialhq/factor/psql"

	"github.com/aarondl/opt/omit"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Node is what a query can be rooted at or reach through a relationship: a table, its fields, relationships, sorts
// and search. NewSchema fills in its display names and lookups; read it through Field and Rel after that.
type Node[N Name, R Name, F FieldType] struct {
	NodeName              N
	Table                 psql.Tableable
	Fields                []Field[F]
	Relationships         []Rel[N, R]
	SortByOptions         []SortByOption
	SearchPlaceholderText string
	Search                func(
		tracker AliasSuffixTracker,
		alias_str string,
		query psql.Joinable,
		search_value string,
	) (psql.Joinable, []psql.Expr)
	// DisplayName defaults to NodeName in title case
	DisplayName string
	// fieldMap is Fields by name, filled in by NewSchema
	fieldMap        map[string]Field[F]
	relationshipMap map[R]Rel[N, R]
}

// Field is the node's field named name
func (node Node[N, R, F]) Field(name string) (Field[F], bool) {
	field, ok := node.fieldMap[name]
	return field, ok
}

// Rel is the node's relationship named name
func (node Node[N, R, F]) Rel(name R) (Rel[N, R], bool) {
	rel, ok := node.relationshipMap[name]
	return rel, ok
}

type Field[F FieldType] struct {
	FieldName  string
	Type       F
	ColumnName string
	// Joins resolves fields stored on a related table, such as the public inventory group ID.
	Joins func(AliasSuffixTracker, string, psql.Joinable) JoinsOutput
	// the allowed values for an ENUM field, offered as filter options
	EnumValues []string
	// DisplayName defaults to FieldName in title case
	DisplayName string
}

type Rel[N Name, R Name] struct {
	RelName  R
	NodeName N
	Joins    func(tracker AliasSuffixTracker, alias_str string, query psql.Joinable) JoinsOutput
	// DisplayName defaults to RelName in title case
	DisplayName string
}

type JoinsOutput struct {
	NewExpr     psql.Joinable
	OutputAlias string
}

type SortByOption struct {
	DisplayName     string
	Value           string
	CursorLte       omit.Val[bool]
	CursorValToCond func(
		tracker AliasSuffixTracker,
		rootAlias string,
		cursorValue string,
		useLte bool,
	) []psql.Expr
	// Generally you're sorting on the root tables, but accepting a map and allowing joins on filters allows inventory to be sorted by part num
	OrderBy func(tracker AliasSuffixTracker, root_alias string) (
		func(root_alias string, sql_stmt psql.Joinable) psql.Joinable, []psql.Order,
	)
}

// Custom filters on fields a schema doesn't declare, ones an app finds when a query runs (user-defined fields, say).
// A filter's field is custom when its name starts with Prefix and no static field has it.
type Custom[N Name, R Name, O Operator] struct {
	// Prefix marks custom field names; static fields may not use it
	Prefix string
	// Supports tells whether a node has custom fields at all. Required with Prefix
	Supports func(node N) bool
	// ValidKey checks a custom field's name after Prefix, without I/O. Nil accepts any non-empty name
	ValidKey func(key string) bool
	// Resolve looks up the custom fields filters name, once per Prepare (one round trip for all of them), and returns
	// one CustomField per filter, in order. It validates the filters against the fields it found. Required with Prefix.
	Resolve func(session psql.Session, filters []CustomFilter[N, R, O]) ([]CustomField[R, O], error)
}

type CustomFilter[N Name, R Name, O Operator] struct {
	// the node the filter's field is on, at the end of its relationship path
	Node N
	// the field's name after Custom.Prefix
	Key    string
	Filter Filter[R, O]
}

// CustomField is how a custom filter runs. Only what resolving may change: the rest of the filter (its relationship
// path, field, operator, Not) stays as asked.
type CustomField[R Name, O Operator] struct {
	// Value is the filter's value as it runs, when that differs from what was asked (an option's id for its label,
	// say). Nil keeps the value asked.
	Value json.RawMessage
	// Where is the filter's condition on the row aliased alias
	Where func(tracker AliasSuffixTracker, alias string, filter Filter[R, O]) psql.Expr
}

type Config[N Name, R Name, F FieldType, O Operator] struct {
	Nodes  []Node[N, R, F]
	Custom Custom[N, R, O]
}

// Schema is the nodes queries run against. Read-only once made, so safe to share
type Schema[N Name, R Name, F FieldType, O Operator] struct {
	nodes  map[N]Node[N, R, F]
	custom Custom[N, R, O]
}

// NewSchema checks the nodes and fills in their display names and lookup maps. Display names are read by people in a
// filter editor and sort menu, so none may have an underscore in it
func NewSchema[N Name, R Name, F FieldType, O Operator](config Config[N, R, F, O]) (*Schema[N, R, F, O], error) {
	if config.Custom.Prefix != "" && (config.Custom.Supports == nil || config.Custom.Resolve == nil) {
		return nil, fmt.Errorf("custom query fields (%s) need Supports and Resolve", config.Custom.Prefix)
	}
	s := &Schema[N, R, F, O]{nodes: make(map[N]Node[N, R, F], len(config.Nodes)), custom: config.Custom}
	nodes := make([]Node[N, R, F], 0, len(config.Nodes))
	for _, node := range config.Nodes {
		if _, ok := s.nodes[node.NodeName]; ok {
			return nil, fmt.Errorf("two query nodes are named %s", node.NodeName.String())
		}
		// defaults are filled in below: the caller's slices stay as they were
		node.Fields = slices.Clone(node.Fields)
		node.Relationships = slices.Clone(node.Relationships)
		if len(node.SortByOptions) == 0 {
			return nil, fmt.Errorf("query node (%s) has no SortByOptions at all", node.NodeName.String())
		}
		sort_values := make(map[string]bool, len(node.SortByOptions))
		for _, opt := range node.SortByOptions {
			if opt.CursorLte.IsUnset() {
				return nil, fmt.Errorf("query node (%s) has SortByOptions with no CursorLte value %s", node.NodeName.String(), opt.DisplayName)
			}
		}
		for _, opt := range node.SortByOptions {
			if err := checkDisplayName(node.NodeName, opt.DisplayName); err != nil {
				return nil, err
			}
			if sort_values[opt.Value] {
				return nil, fmt.Errorf("query node (%s) has two sort options valued %q", node.NodeName.String(), opt.Value)
			}
			sort_values[opt.Value] = true
		}
		if node.DisplayName == "" {
			node.DisplayName = snakeCaseToDisplayName(node.NodeName.String())
		}
		if err := checkDisplayName(node.NodeName, node.DisplayName); err != nil {
			return nil, err
		}
		// cached values
		node.fieldMap = make(map[string]Field[F], len(node.Fields))
		for i, f := range node.Fields {
			if config.Custom.Prefix != "" && strings.HasPrefix(f.FieldName, config.Custom.Prefix) {
				return nil, fmt.Errorf("static query fields must not use the reserved %s prefix", config.Custom.Prefix)
			}
			if f.FieldName == "" {
				return nil, fmt.Errorf("a query node (%s) field is missing a FieldName", node.NodeName.String())
			}
			if _, ok := node.fieldMap[f.FieldName]; ok {
				return nil, fmt.Errorf("query node (%s) has two fields named %q", node.NodeName.String(), f.FieldName)
			}
			if !slices.Contains(kinds, f.Type.QueryKind()) {
				return nil, fmt.Errorf("query node (%s) field %q has type %s, which is no Kind", node.NodeName.String(), f.FieldName, f.Type.String())
			}
			if f.DisplayName == "" {
				f.DisplayName = snakeCaseToDisplayName(f.FieldName)
			}
			if err := checkDisplayName(node.NodeName, f.DisplayName); err != nil {
				return nil, err
			}
			node.fieldMap[f.FieldName] = f
			node.Fields[i] = f
		}

		node.relationshipMap = make(map[R]Rel[N, R], len(node.Relationships))
		for i, r := range node.Relationships {
			// a filter names a field the way a relationship's name reads lowercased (as Starlark plugins spell both), so
			// the two may not clash
			rel_name := strings.ToLower(r.RelName.String())
			if rel_name == "" {
				return nil, fmt.Errorf("a query node (%s) relationship is missing a RelName", node.NodeName.String())
			}
			if _, ok := node.fieldMap[rel_name]; ok {
				return nil, fmt.Errorf("query node (%s) has both a field and relationship named %q", node.NodeName.String(), rel_name)
			}
			if _, ok := node.relationshipMap[r.RelName]; ok {
				return nil, fmt.Errorf("query node (%s) has two relationships named %q", node.NodeName.String(), rel_name)
			}
			if r.DisplayName == "" {
				r.DisplayName = snakeCaseToDisplayName(rel_name)
			}
			if err := checkDisplayName(node.NodeName, r.DisplayName); err != nil {
				return nil, err
			}
			node.relationshipMap[r.RelName] = r
			node.Relationships[i] = r
		}
		s.nodes[node.NodeName] = node
		nodes = append(nodes, node)
	}

	for _, node := range nodes {
		for _, relationship := range node.Relationships {
			if _, ok := s.nodes[relationship.NodeName]; !ok {
				return nil, fmt.Errorf(
					"query node (%s) relationship %q points to unregistered node %q",
					node.NodeName.String(), relationship.RelName.String(), relationship.NodeName.String(),
				)
			}
		}
	}
	return s, nil
}

// checkDisplayName bans underscores: display names are what people read in a filter editor and sort menu, and an
// underscore there is a code name that slipped through
func checkDisplayName[N Name](node N, display_name string) error {
	if strings.Contains(display_name, "_") {
		return fmt.Errorf("query node (%s) has display name %q with an underscore in it", node.String(), display_name)
	}
	return nil
}

func snakeCaseToDisplayName(s string) string {
	words := strings.Split(s, "_")
	for i, word := range words {
		if word == "id" {
			words[i] = "ID"
			continue
		}
		words[i] = cases.Title(language.English).String(word)
	}
	return strings.Join(words, " ")
}

func (s *Schema[N, R, F, O]) Node(name N) (Node[N, R, F], bool) {
	n, ok := s.nodes[name]
	return n, ok
}

// Nodes is a copy of every node by name
func (s *Schema[N, R, F, O]) Nodes() map[N]Node[N, R, F] {
	return maps.Clone(s.nodes)
}

// NodeAt is the node a relationship path from root ends at
func (s *Schema[N, R, F, O]) NodeAt(root N, path []R) (Node[N, R, F], bool) {
	node, ok := s.nodes[root]
	if !ok {
		return Node[N, R, F]{}, false
	}
	for _, r := range path {
		rel, ok := node.relationshipMap[r]
		if !ok {
			return Node[N, R, F]{}, false
		}
		node, ok = s.nodes[rel.NodeName]
		if !ok {
			return Node[N, R, F]{}, false
		}
	}
	return node, true
}
