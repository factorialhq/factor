package migrations

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/factorialhq/factor/auth"
)

// the declarative schema's copy of pkg/auth's is current: after a change there, run `just authgen`, then
// `just migrationgen <name>`
func TestAuthSchemaCurrent(t *testing.T) {
	t.Parallel()
	// the test runs in this package's directory, SCHEMA_ORDER is relative to the module root
	order := filepath.Join("..", "..", SCHEMA_ORDER)
	files := auth.RenderFiles()
	for _, file := range files {
		got, err := os.ReadFile(filepath.Join(filepath.Dir(order), AUTH_DIR, file.Name))
		if err != nil || string(got) != file.Content {
			t.Errorf("%s/%s differs from pkg/auth's (%v): run just authgen, then just migrationgen", AUTH_DIR, file.Name, err)
		}
	}
	current, err := os.ReadFile(order)
	if err != nil {
		t.Fatal(err)
	}
	want, err := auth.RenderSchemaOrder(string(current), AUTH_DIR, files)
	if err != nil || want != string(current) {
		t.Errorf("schema_order.yaml doesn't list pkg/auth's files (%v): run just authgen, then just migrationgen", err)
	}
}
