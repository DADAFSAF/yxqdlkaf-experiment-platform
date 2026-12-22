package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// The private checkout is never copied into the fixture or the service.
func TestOrderSourceSnapshot(t *testing.T) {
	root := os.Getenv("PG_V3_TLMALL_ROOT")
	if root == "" {
		t.Skip("set PG_V3_TLMALL_ROOT to verify the private checkout")
	}
	var sources []struct {
		Path   string
		SHA256 string
	}
	var rule contract.RecordAssertion
	for name, dest := range map[string]any{"sources": &sources, "assertion": &rule} {
		data, err := os.ReadFile("testdata/order-context-v1/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(data, dest); err != nil {
			t.Fatal(err)
		}
	}
	if len(sources) != 2 || !rule.Valid() || len(rule.Required) != 6 {
		t.Fatal("unexpected sample format")
	}
	var lines [2][]string
	for i, s := range sources {
		data, err := os.ReadFile(filepath.Join(root, s.Path))
		if err != nil {
			t.Fatal(err)
		}
		if contract.RecordDigest(data) != s.SHA256 {
			t.Fatalf("source changed: %s", s.Path)
		}
		lines[i] = strings.Split(string(data), "\n")
	}
	if !strings.Contains(lines[0][39], "/order") || !strings.Contains(lines[0][52], "/generateOrder") || !strings.Contains(lines[0][52], "POST") || rule.Required[0] != "C.generateOrder.L53.POST.order.generateOrder" {
		t.Fatal("controller mapping mismatch")
	}
	for i, n := range []int{170, 174, 213, 260, 323} {
		method := "generateOrder"
		if i == 4 {
			method = "paySuccess"
		}
		call := strings.Split(rule.Required[i+1], ".")
		if len(call) != 4 || call[0] != "S" || call[1] != method || call[2] != "L"+strconv.Itoa(n) || !strings.Contains(lines[1][n-1], "."+call[3]+"(") {
			t.Errorf("source mismatch at line %d", n)
		}
	}
}
