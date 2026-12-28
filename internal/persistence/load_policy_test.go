package persistence

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLoadPolicyProjection(t *testing.T) {
	const controls = `{"windowMs":500,"maxAgeMs":2000,"missingToleranceMs":0,"stopErrorBps":125,"private":"hidden"}`
	valid := loadPolicyView([]byte(controls))
	if valid == nil || valid.WindowMS != 500 || valid.MaxAgeMS != 2000 || valid.MissingToleranceMS != 0 || valid.StopErrorBPS != 125 {
		t.Fatal("lost frozen policy")
	}
	raw, err := json.Marshal(valid)
	if err != nil || strings.Contains(string(raw), "hidden") {
		t.Fatal("invalid public controls")
	}
	for _, input := range []string{"", "null", "{}", strings.Replace(controls, "missingToleranceMs", "omitted", 1), strings.Replace(controls, ":0,", ":-1,", 1), strings.Replace(controls, "125", "10001", 1), strings.Replace(controls, "500", "0", 1)} {
		if loadPolicyView([]byte(input)) != nil {
			t.Errorf("accepted invalid policy %s", input)
		}
	}
}
