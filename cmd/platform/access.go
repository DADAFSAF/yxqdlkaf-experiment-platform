package main

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// The Console origin identifies one local HTTP(S) listener, never a URL prefix.
func checkConsoleOrigin(origin string) error {
	if origin == "" {
		return nil
	}
	u, err := url.Parse(origin)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() == "127.0.0.1" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err == nil && port > 0 && origin == u.Scheme+"://127.0.0.1:"+strconv.FormatUint(port, 10) {
			return nil
		}
	}
	return errors.New("PROVING_GROUND_CONSOLE_ORIGIN must be a loopback origin with an explicit port")
}

func localAccess(next http.Handler, host, origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		origins := r.Header.Values("Origin")
		if err != nil || peer != "127.0.0.1" || r.Host != host ||
			(len(origins) > 0 && (origin == "" || len(origins) != 1 || origins[0] != origin)) ||
			r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
