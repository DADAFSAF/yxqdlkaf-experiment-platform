package main

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
)

// The Console origin identifies one registered HTTP(S) listener, never a URL prefix.
func checkConsoleOrigin(origin string) error {
	if origin == "" {
		return nil
	}
	u, err := url.Parse(origin)
	if err == nil && allowedConsoleHost(u) {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err == nil && port > 0 && origin == u.Scheme+"://"+u.Hostname()+":"+strconv.FormatUint(port, 10) {
			return nil
		}
	}
	return errors.New("PROVING_GROUND_CONSOLE_ORIGIN requires loopback HTTP(S) or private IPv4 HTTPS with an explicit non-default port")
}

func allowedConsoleHost(u *url.URL) bool {
	if u.Hostname() == "127.0.0.1" {
		return u.Scheme == "http" || u.Scheme == "https"
	}
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" && ip.To4() != nil && ip.IsPrivate() && u.Port() != "443"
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
