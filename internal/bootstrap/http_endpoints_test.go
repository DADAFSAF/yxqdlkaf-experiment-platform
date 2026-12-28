package bootstrap

import (
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestRegisteredHTTPEndpoints(t *testing.T) {
	reg := config.Registration{ID: "target", Authority: "fixture", Revision: "v1"}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		endpoint            string
		traffic, management bool
	}{
		{"https://example.invalid", true, true},
		{"http://[::1]:65535/", true, true},
		{"https://example.invalid:443/api/list", true, false},
		{"https://example.invalid/%2F", true, false},
		{"http://127.0.0.1:/path", false, false},
		{"http://[::1]:", false, false},
		{"https://example.invalid:00", false, false},
		{"http://127.0.0.1:65536", false, false},
		{"http://127.0.0.1:65536/path", false, false},
		{"https://example.invalid:bad", false, false},
		{"https://example.invalid:443:8080", false, false},
		{"http://::1:8080", false, false},
		{"http://[example.invalid]:80", false, false},
		{"http://[2001:db8::1]:8080", true, true},
		{"https://user@example.invalid", false, false},
		{"https://example.invalid/api?q=1", false, false},
		{"https://example.invalid/#part", false, false},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			target := config.HTTPTarget{Registration: reg, ProjectID: "shop", URL: tc.endpoint}
			_, err := validateRecordingDeployment(config.PreviewSettings{Location: reg, RecordingMaxBytes: 5000, RecordingToolSHA256: strings.Repeat("a", 64), Targets: []config.HTTPTarget{target}})
			if (err == nil) != tc.traffic || validLoadEndpoint("GET", tc.endpoint) != tc.traffic {
				t.Errorf("traffic acceptance should be %v, recording error %v", tc.traffic, err)
			}
			if _, err := executor.NewTaskHTTP(tc.endpoint, pool, "", ""); (err == nil) != tc.management {
				t.Errorf("management acceptance should be %v, got %v", tc.management, err)
			}
		})
	}
}
