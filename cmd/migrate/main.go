// Command migrate applies the moderation service's migrations to DB_DSN.
package main

import (
	"os"

	"github.com/iBlog/iblog-ms-go-moderation/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-moderation/migrations"
)

func main() {
	if err := runx.Migrate(migrations.FS, os.Args[1:]); err != nil {
		runx.Fatal("moderation migrate", err)
	}
}
