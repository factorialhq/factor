// authgen writes pkg/auth's schema (users, sessions, roles, API keys) into the declarative schema: run it from the
// module root after pkg/auth's schema changes, then cmd/migrationgen
package main

import (
	"fmt"

	"github.com/factorialhq/factor/auth"
	"scaffold/internal/migrations"
)

func main() {
	if err := auth.Write(migrations.SCHEMA_ORDER, migrations.AUTH_DIR); err != nil {
		panic(err)
	}
	fmt.Println("auth schema SQL generated successfully")
}
