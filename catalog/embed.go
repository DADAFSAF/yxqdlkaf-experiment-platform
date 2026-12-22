// Package catalog contains the released capability and Provider declarations.
package catalog

import "embed"

// Declarations contains the Git-versioned catalog packaged with the service.
//
//go:embed capabilities/*.yaml providers/*.yaml
var Declarations embed.FS
