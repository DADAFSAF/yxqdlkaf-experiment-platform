package common

import (
	"strings"
	"unicode/utf8"
)

// ValidDeploymentGeneration validates the persisted deployment identity.
// Leave room for a separator and a suffix in a submission key.
func ValidDeploymentGeneration(value string) bool {
	return value != "" && len(value) <= 254 && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && !strings.ContainsAny(value, ":\x00\r\n")
}
