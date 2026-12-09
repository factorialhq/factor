package query

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/factorialhq/factor/pagination"

	"github.com/google/uuid"
)

// Validate checks structure and static fields without I/O. Custom fields are checked against their definitions by
// Prepare, once per query.
func (s *Schema[N, R, F, O]) Validate(query Query[N, R, O]) error {
	return s.validate(query, true)
}

// ValidateQuietly is Validate without logging why a sort or cursor was rejected, for where a rejected query is
// expected and read often: a saved view whose sort a release renamed loads for the navigation of every page.
func (s *Schema[N, R, F, O]) ValidateQuietly(query Query[N, R, O]) error {
	return s.validate(query, false)
}

func (s *Schema[N, R, F, O]) validate(query Query[N, R, O], log_rejected bool) error {
	node, ok := s.Node(query.RootNodeName)
	if !ok {
		return invalid(fmt.Sprintf("Invalid query root '%s'.", query.RootNodeName.String()))
	}
	if _, err := sortOption(node, query); err != nil {
		if log_rejected {
			logErr(err)
		}
		return invalid("This sort isn't available here.")
	}
	if len(query.Filters) > MaxFilters {
		return invalid(fmt.Sprintf("A query may have at most %d filters.", MaxFilters))
	}
	for _, filter := range query.Filters {
		if err := s.validateFilter(filter, node); err != nil {
			return err
		}
	}
	raw_cursor, _ := query.Pagination.Cursor.Get()
	if raw_cursor == "" {
		return nil
	}
	direction := query.Pagination.Direction
	if direction != "" && direction != pagination.DirectionForward && direction != pagination.DirectionBackward {
		return invalid("Pagination direction must be forward or backward")
	}
	decoded_cursor, err := pagination.DecodeCursor(raw_cursor)
	if err != nil {
		if log_rejected {
			logErr(err)
		}
		return invalid("Invalid cursor.")
	}
	if query.SortBy != "" && decoded_cursor.SortBy != query.SortBy {
		return invalid("Sort by must match last cursor")
	}
	// every cursor holds an item id (see Paginate), and every cursor condition compares it to a uuid column
	if !isUUIDValue(decoded_cursor.Val) {
		return invalid("Invalid cursor")
	}
	return nil
}

func (s *Schema[N, R, F, O]) validateFilter(filter Filter[R, O], root_node Node[N, R, F]) error {
	if len(filter.RelationshipPath) > MaxRelationshipDepth {
		return invalid(fmt.Sprintf("A filter may follow at most %d relationships.", MaxRelationshipDepth))
	}
	node := root_node
	for _, rel_name := range filter.RelationshipPath {
		rel, ok := node.Rel(rel_name)
		if !ok {
			return invalid(fmt.Sprintf("Invalid relationship name '%s' for '%s'.", rel_name, node.NodeName.String()))
		}
		node, ok = s.Node(rel.NodeName)
		if !ok {
			return fmt.Errorf("unexpected invalid rel node name '%s', schema must be incorrect", rel.NodeName.String())
		}
	}
	field, ok := node.Field(filter.FieldName)
	if !ok && s.custom.Prefix != "" && strings.HasPrefix(filter.FieldName, s.custom.Prefix) {
		if s.custom.Supports == nil || !s.custom.Supports(node.NodeName) {
			return invalid("Custom fields are not supported on this query node.")
		}
		key := strings.TrimPrefix(filter.FieldName, s.custom.Prefix)
		if key == "" || (s.custom.ValidKey != nil && !s.custom.ValidKey(key)) {
			return invalid("Invalid custom field key.")
		}
		// Validate operand shape/limits now; type and option membership need metadata.
		return filter.ValidateValue(TEXT, nil)
	}
	if !ok {
		return invalid(fmt.Sprintf("Invalid field '%s' on node '%s'", filter.FieldName, node.NodeName.String()))
	}
	return filter.ValidateValue(field.Type.QueryKind(), field.EnumValues)
}

// ValidateValue checks the filter's op and value(s) against a field of type field_type (enum_values for ENUM)
func (filter Filter[R, O]) ValidateValue(field_type Kind, enum_values []string) error {
	var vals []string
	switch filter.Op.QueryOp() {
	case ISNULL, ISNOTNULL:
		// a relationship is an inner join, so the related record's id is never null and this would match nothing. Ids
		// are named "id" by convention here
		if filter.Op.QueryOp() == ISNULL && len(filter.RelationshipPath) > 0 && filter.FieldName == "id" {
			return invalid(fmt.Sprintf(
				"ISNULL on the id of relationship '%s' never matches. For records without one, use ISNOTNULL with not set to true.",
				filter.RelationshipPath[len(filter.RelationshipPath)-1].String(),
			))
		}
		return nil
	case IN, NOTIN:
		if err := json.Unmarshal(filter.Value, &vals); err != nil {
			return invalid("Filter list value is invalid. Must be a list of strings.")
		}
		if len(vals) == 0 {
			return invalid("Filter list value must not be empty.")
		}
		if len(vals) > MaxInValues {
			return invalid(fmt.Sprintf("Filter list value may have at most %d values.", MaxInValues))
		}
	case LIKE, ILIKE, NOTLIKE, NOTILIKE:
		// postgres has no like operator for uuid, bool, number or timestamp columns
		if field_type != TEXT {
			return invalid(fmt.Sprintf("Invalid op '%s' for field '%s'", filter.Op.String(), filter.FieldName))
		}
		fallthrough
	case EQ, NEQ, GT, GTE, LT, LTE:
		var val string
		if err := json.Unmarshal(filter.Value, &val); err != nil {
			return invalid("Filter value is invalid. Must be a string value.")
		}
		vals = []string{val}
	default:
		return invalid(fmt.Sprintf("Invalid op type '%s'", filter.Op.String()))
	}
	for _, val := range vals {
		if !acceptsValue(field_type, enum_values, val) {
			return invalid(fmt.Sprintf("Invalid %s value for field '%s'", strings.ToLower(string(field_type)), filter.FieldName))
		}
	}
	return nil
}

// numberPattern is plain decimal notation, which postgres numeric accepts, unlike Go extras such as hex or Inf
var numberPattern = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d{1,3})?$`)

// dateLayouts are the ISO forms a date filter input and API callers send. Postgres accepts far more (and would
// reject some of what Go accepts), so only these pass.
var dateLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02T15:04", "2006-01-02"}

// acceptsValue reports whether postgres can compare a column of field_type to val, so a bad filter is rejected
// up front instead of failing as SQL (every tick, in a live page's loop).
func acceptsValue(field_type Kind, enum_values []string, val string) bool {
	switch field_type {
	case UUID:
		return isUUIDValue(val)
	case BOOL:
		_, err := strconv.ParseBool(val)
		return err == nil
	case NUMBER:
		if len(val) > 64 || !numberPattern.MatchString(val) {
			return false
		}
		_, err := strconv.ParseFloat(val, 64)
		return err == nil
	case DATE:
		for _, layout := range dateLayouts {
			// postgres has no year 0
			if t, err := time.Parse(layout, val); err == nil && t.Year() >= 1 {
				return true
			}
		}
		return false
	case ENUM:
		return slices.Contains(enum_values, val)
	default:
		return true
	}
}

// isUUIDValue only accepts the canonical form: uuid.Parse also takes forms postgres rejects, such as urn:uuid:
func isUUIDValue(val string) bool {
	_, err := uuid.Parse(val)
	return err == nil && len(val) == 36
}
