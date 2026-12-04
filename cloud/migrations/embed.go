// Package migrations holds the numbered, forward-only SQL schema files.
package migrations

import "embed"

// FS contains every NNNN_name.sql file in this directory.
//
//go:embed *.sql
var FS embed.FS
