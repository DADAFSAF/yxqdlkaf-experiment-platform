package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalAccess(t *testing.T) {
	const host = "127.0.0.1:8095"
	const console = "http://127.0.0.1:4287"
	const peer = "127.0.0.1:52345"
	for _, bad := range []string{"null", "https://example.org:443", console + "/", console + "?x", console + "#", "http://127.0.0.1:0", "http://user@127.0.0.1:4287"} {
		if checkConsoleOrigin(bad) == nil {
			t.Errorf("unexpected allowed origin %q", bad)
		}
	}
	if checkConsoleOrigin(console) != nil || checkConsoleOrigin("") != nil {
		t.Fatal("invalid local configuration")
	}
	for _, tc := range []struct {
		name, remote, authority, configured, site string
		origins                                   []string
		allow                                     bool
	}{
		{"cli", peer, host, "", "", nil, true},
		{"console", peer, host, console, "same-origin", []string{console}, true},
		{"unregistered", peer, host, "", "", []string{console}, false},
		{"host", peer, "other:8095", console, "", nil, false},
		{"remote", "192.0.2.1:1234", host, console, "", nil, false},
		{"wrong origin", peer, host, console, "", []string{console + "1"}, false},
		{"duplicate", peer, host, console, "", []string{console, console}, false},
		{"empty", peer, host, console, "", []string{""}, false},
		{"cross site", peer, host, console, "cross-site", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h := localAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }), host, tc.configured)
			req := httptest.NewRequest(http.MethodPost, "/api/v3/runs", nil)
			req.Host = tc.authority
			req.RemoteAddr = tc.remote
			req.Header["Origin"] = tc.origins
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			req.Header.Set("X-Forwarded-Host", host)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if called != tc.allow || (!called && rec.Code != http.StatusForbidden) {
				t.Fatalf("called=%v status=%d", called, rec.Code)
			}
		})
	}
}
