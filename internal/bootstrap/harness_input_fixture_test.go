package bootstrap

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

func harnessInputValue(raw json.RawMessage, kind string) bool {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return false
	}
	var text string
	var number int64
	var flag bool
	if json.Unmarshal(raw, &text) == nil {
		if kind == "date" {
			date, err := time.Parse(time.DateOnly, text)
			return err == nil && date.Year() > 0 && date.Format(time.DateOnly) == text
		}
		return (kind == "string" || kind == "primitive") && utf8.RuneCountInString(text) <= 1024 && strings.IndexFunc(text, func(r rune) bool { return r < 32 }) < 0
	}
	return (kind == "integer" || kind == "primitive") && json.Unmarshal(raw, &number) == nil ||
		(kind == "boolean" || kind == "primitive") && json.Unmarshal(raw, &flag) == nil
}
