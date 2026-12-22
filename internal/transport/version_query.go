package transport

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
)

// exactVersionQuery rejects partial decoding before a missing selector can
// accidentally select the initial report or widen evidence lookup to a Run.
func exactVersionQuery(r *http.Request, names ...string) (url.Values, bool) {
	q, ok := selectorQuery(r, names...)
	return q, ok && len(q) == len(names)
}

// selectorQuery accepts only unambiguous selections, including optional cursors.
func selectorQuery(r *http.Request, names ...string) (url.Values, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, false
	}
	for name, values := range q {
		if !slices.Contains(names, name) || len(values) != 1 {
			return nil, false
		}
		v := values[0]
		if !validSelector(v) {
			return nil, false
		}
	}
	return q, true
}

func validSelector(v string) bool {
	return common.ValidIdentifier(v)
}
