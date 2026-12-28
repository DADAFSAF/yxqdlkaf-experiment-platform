package provider

import "testing"

func TestK6ModulesLocal(t *testing.T) {
	for script, want := range map[string]bool{
		`import http from 'k6/http'; export default function(){http.get("https://target");}`: true,
		`export {sleep} from "k6";`:                                       true,
		`import x from "k6/x/bundled";`:                                   true,
		`const http=require('k6/http');`:                                  true,
		`// import "https://invalid/"`:                                    true,
		`import "https://invalid/url.js";`:                                false,
		`export * from "https://invalid/url.js";`:                         false,
		`import "missing.js";`:                                            false,
		`import "./missing.js";`:                                          false,
		`export default function(){ return import("https://invalid/"); }`: false,
		`const a = require("https://invalid/");`:                          false,
		`require(url);`:                                                   false,
		`const loader=require; loader(url);`:                              false,
		`import 'k6/../other';`:                                           false,
		`invalid syntax!!`:                                                false,
	} {
		if got := K6ModulesLocal([]byte(script)); got != want {
			t.Errorf("local=%t for %s", got, script)
		}
	}
}

func TestK6MissingModuleRequiresDiagnostic(t *testing.T) {
	for line, want := range map[string]bool{
		`{"level":"error","hint":"script exception","msg":"GoError: unknown module: k6/x/absent"}`:        true,
		`{"level":"info","hint":"script exception","msg":"GoError: unknown module: k6/x/absent"}`:         false,
		`{"level":"error","source":"console","msg":"GoError: unknown module: k6/x/absent"}`:               false,
		`{"level":"error","hint":"script exception","msg":"Error: GoError: unknown module: k6/x/absent"}`: false,
		`{"level":"error","hint":"script exception","msg":"GoError: unknown module: other"}`:              false,
		`{"level":"error","hint":"script exception","msg":"GoError: unknown module: k6/x/absent"`:         false,
	} {
		if got := missingK6Module([]byte("unstructured line\n" + line + "\n")); got != want {
			t.Errorf("unexpected classification %v for %s", got, line)
		}
	}
}
