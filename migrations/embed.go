// Package migrations embeds the SQL schema of the Orion control plane so the
// root module can apply it at runtime through kit/postgres.ApplyMigrations
// without depending on the working directory of the process.
package migrations

import "embed"

// Files carries every *.sql migration of this directory in lexical order.
//
//go:embed *.sql
var Files embed.FS
