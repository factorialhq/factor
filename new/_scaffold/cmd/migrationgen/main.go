// migrationgen writes the next migration from the declarative schema: go run ./cmd/migrationgen <name>, or --check.
// Run from the module root, with SCAFFOLD_DATABASE_URL connecting to an admin database it makes scratch ones beside.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"

	"github.com/factorialhq/factor/migrate/migrationgen"
	"scaffold/internal/migrations"
)

func main() {
	migrationgen.Main(migrationgen.Config{
		DatabaseURL:   os.Getenv("SCAFFOLD_DATABASE_URL"),
		MigrationsDir: migrations.SQL_DIR,
		SchemaOrder:   migrations.SCHEMA_ORDER,
		Schemas:       []string{migrations.SCHEMA},
		SearchPath:    migrations.SCHEMA,
		DiffDatabase:  diffDatabase(),
		Migrate: func(databaseURL, database string) error {
			// from disk, not the build's embedded copy, so a migration written by an earlier run counts
			return migrations.Run(context.Background(), os.DirFS(migrations.SQL_DIR), databaseURL, database, true, "", nil)
		},
	}, os.Args[1:])
}

// diffDatabase is per checkout, named for the module root's path: each run drops and rebuilds it, and checkouts sharing
// a server may run at once
func diffDatabase() string {
	root, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256([]byte(root))
	return "schema_diff_scaffold_" + hex.EncodeToString(sum[:4])
}
