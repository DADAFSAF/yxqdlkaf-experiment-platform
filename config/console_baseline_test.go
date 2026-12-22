package config

import (
	"regexp"
	"strings"
	"testing"
)

// Exercise the embedded proxy rules, including the query order sent by Console.
func TestConsoleBaselineRoutes(t *testing.T) {
	id := strings.Repeat("a", 32)
	query := "GET:/console/experiment-v3/runs/" + id + "/measurement?version=v2&report_id=" + id + "-report&evaluation_id=evaluation-" + id + "&rule_version=harness-task-v1&metric="
	tests := map[string]string{
		"GET:/console/experiment-v3/readyz":               "read",
		"GET:/console/experiment-v3/readyz?extra=1":       "deny",
		"POST:/console/experiment-v3/readyz":              "deny",
		"POST:/console/experiment-v3/baselines":           "save",
		"GET:/console/experiment-v3/baselines/" + id + id: "read",
		"GET:/console/experiment-v3/baselines/" + id:      "deny",
		"POST:/console/experiment-v3/baselines?extra=1":   "deny",
		query + "model_calls_v1":                          "read",
		query + "replay_match_v1":                         "read",
		query + "load_error_rate_v1&window=before":        "read",
		query + "load_error_rate_v1&window=recovery":      "read",
		query + "model_calls_v1&window=before":            "deny",
		query + "load_error_rate_v1":                      "deny",
		query + "unknown":                                 "deny",
	}
	entries := regexp.MustCompile(`"~([^"]+)" (read|save);`).FindAllStringSubmatch(LocalConsoleNginx, -1)
	for input, want := range tests {
		got := "deny"
		for _, entry := range entries {
			if regexp.MustCompile(entry[1]).MatchString(input) {
				got = entry[2]
				break
			}
		}
		if got != want {
			t.Errorf("%s: got %s, want %s", input, got, want)
		}
	}
}

// TestConsoleProxyBudget checks the same response wait as the Console development proxy.
func TestConsoleProxyBudget(t *testing.T) {
	blocks := strings.Split(LocalConsoleNginx, "location ")
	checked := 0
	for _, block := range blocks {
		location, _, _ := strings.Cut(block, "{")
		if !strings.Contains(location, "/console/experiment-v3/") {
			continue
		}
		checked++
		for _, directive := range []string{
			"proxy_next_upstream off;",
			"proxy_read_timeout 180s;",
			"proxy_set_header Idempotency-Key $http_idempotency_key;",
			"proxy_set_header Origin $http_origin;",
		} {
			if !strings.Contains(block, directive) {
				t.Errorf("%s missing %s", location, directive)
			}
		}
	}
	if checked < 4 {
		t.Fatalf("incomplete console routes: %d", checked)
	}
}
