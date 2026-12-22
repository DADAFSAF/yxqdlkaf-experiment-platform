// Package migrations embeds the exact V3 schema scripts in the platform binary.
package migrations

import "embed"

// Scripts contains the explicitly applied schema migrations.
//
//go:embed [0-9][0-9][0-9]_*.sql
var Scripts embed.FS
