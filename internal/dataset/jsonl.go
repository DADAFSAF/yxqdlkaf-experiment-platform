package dataset

import (
	"bytes"
	"encoding/json"
	"io"
)

// ValidRow requires one complete JSON object with unique properties.
func ValidRow(line []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') || !readComparisonContainer(decoder, '{', 1) {
		return false
	}
	_, err = decoder.Token()
	return err == io.EOF
}

// Duplicate object properties have no stable field value even when nested.
func readComparisonContainer(decoder *json.Decoder, delimiter json.Delim, depth int) bool {
	if depth > 128 {
		return false
	}
	var seen map[string]struct{}
	if delimiter == '{' {
		seen = make(map[string]struct{})
	}
	for decoder.More() {
		if seen != nil {
			raw, err := decoder.Token()
			name, ok := raw.(string)
			if err != nil || !ok {
				return false
			}
			if _, duplicate := seen[name]; duplicate {
				return false
			}
			seen[name] = struct{}{}
		}
		value, err := decoder.Token()
		if err != nil {
			return false
		}
		if opening, ok := value.(json.Delim); ok {
			if (opening != '{' && opening != '[') || !readComparisonContainer(decoder, opening, depth+1) {
				return false
			}
		}
	}
	end, err := decoder.Token()
	return err == nil && (delimiter == '{' && end == json.Delim('}') || delimiter == '[' && end == json.Delim(']'))
}
