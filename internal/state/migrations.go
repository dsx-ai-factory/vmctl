package state

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

const latestSchemaVersion = 20

func SchemaVersion() int { return latestSchemaVersion }

func migrations() (fs.FS, error) {
	return fs.Sub(migrationFiles, "migrations")
}
