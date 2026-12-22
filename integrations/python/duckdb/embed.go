// Package duckdb packages the project data comparison adapter.
package duckdb

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed compare.py
var source string

// Adapter returns the packaged script and its platform-independent digest.
func Adapter() ([]byte, string) {
	body := []byte(strings.ReplaceAll(source, "\r\n", "\n"))
	return body, fmt.Sprintf("%x", sha256.Sum256(body))
}
