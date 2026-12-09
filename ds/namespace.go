package ds

import (
	"encoding/base64"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

var (
	canonicalUUIDInNamespace = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	compactUUIDInNamespace   = regexp.MustCompile(`(?i)[0-9a-f]{32}`)
)

// SafeNamespace joins parts into a namespace usable in signal paths and element ids: hyphens dropped, spaces as
// underscores, wrapped in underscores so namespaces don't run into each other ("_a_b_").
func SafeNamespace(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		var b strings.Builder
		for _, r := range part {
			switch {
			case r == '-':
				continue
			case unicode.IsSpace(r):
				b.WriteRune('_')
			default:
				b.WriteRune(r)
			}
		}
		cleaned = append(cleaned, b.String())
	}
	return "_" + strings.Join(cleaned, "_") + "_"
}

// SignalNamespace shortens UUIDs inside an existing namespace for use
// in signal paths. It intentionally does not change HTML IDs or other values.
func SignalNamespace(namespace string) string {
	encodeUUID := func(raw string) string {
		id, err := uuid.Parse(raw)
		if err != nil {
			return raw
		}
		encoded := base64.RawURLEncoding.EncodeToString(id[:])
		return strings.NewReplacer("-", "_h", "_", "_u").Replace(encoded)
	}
	namespace = canonicalUUIDInNamespace.ReplaceAllStringFunc(namespace, encodeUUID)
	return compactUUIDInNamespace.ReplaceAllStringFunc(namespace, encodeUUID)
}
