package contract

import (
	"net/url"
	"strconv"
	"strings"
)

// ParseHTTPEndpoint checks the registered base URL without connecting.
// Callers that require a bare origin must also reject paths.
// An omitted port uses the scheme default. An explicit port must be usable.
func ParseHTTPEndpoint(origin string) *url.URL {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		strings.ContainsAny(origin, "?#") || strings.HasSuffix(u.Host, ":") {
		return nil
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil
		}
	}
	return u
}
