package state

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const latestSchemaVersion = 15

func migrations() (fs.FS, error) {
	return fs.Sub(migrationFiles, "migrations")
}
