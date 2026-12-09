// Package migrations embeds SQL schema migrations for the hosted API.
package migrations

import "embed"

// Files holds the ordered SQL migration files.
//
//go:embed *.sql
var Files embed.FS

