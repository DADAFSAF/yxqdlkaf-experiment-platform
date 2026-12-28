package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
)

// Only replace the Toxiproxy endpoints. Use the same plan, launch gate,
// PostgreSQL receipts, lost-response relay and restart assertions as the binary.
func TestProxyRuleContract(t *testing.T) { checkProxyRule(t, proxyContractRoute) }

func proxyContractRoute(t *testing.T) config.ProxyControl {
	return proxyFixture(t, "127.0.0.1:9002", 100, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
}

func pairedProxyFixture(t *testing.T, endpoint string) config.ProxyControl {
	t.Helper()
	target, err := url.Parse(endpoint)
	proxyOK(t, err)
	return proxyFixture(t, target.Host, 25, httputil.NewSingleHostReverseProxy(target))
}

func proxyFixture(t *testing.T, upstream string, expectedLatency int, next http.Handler) config.ProxyControl {
	t.Helper()
	var mu sync.Mutex
	var rule struct {
		Name, Type, Stream string
		Attributes         struct{ Latency int }
	}
	var rules = []json.RawMessage{}
	data := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		delay := rule.Attributes.Latency
		mu.Unlock()
		time.Sleep(time.Duration(delay) * time.Millisecond)
		next.ServeHTTP(w, r)
	}))
	t.Cleanup(data.Close)
	listen := strings.TrimPrefix(data.URL, "http://")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"version": "2.13.0"})
	})
	const path = "/proxies/private-route"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"name": "private-route", "listen": listen, "upstream": upstream, "enabled": true, "toxics": rules})
	})
	mux.HandleFunc("POST "+path+"/toxics", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var raw json.RawMessage
		candidate := rule
		if len(rules) != 0 || json.NewDecoder(r.Body).Decode(&raw) != nil || json.Unmarshal(raw, &candidate) != nil || candidate.Name == "" || candidate.Type != "latency" || candidate.Stream != "downstream" || candidate.Attributes.Latency != expectedLatency {
			w.WriteHeader(400)
			return
		}
		rule = candidate
		rules = append(rules, raw)
		json.NewEncoder(w).Encode(raw)
	})
	mux.HandleFunc("DELETE "+path+"/toxics/{name}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.PathValue("name") != rule.Name {
			t.Error("wrong rule identity")
		}
		if len(rules) != 1 || r.PathValue("name") != rule.Name {
			w.WriteHeader(404)
			return
		}
		rules = rules[:0]
		rule.Attributes.Latency = 0
		w.WriteHeader(204)
	})
	// A second user of the same service must survive every recovery path.
	mux.HandleFunc("GET /proxies/shared-neighbor", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected shared-service call: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	t.Cleanup(func() {
		client := api.Client()
		client.Timeout = 2 * time.Second
		resp, err := client.Get(api.URL + "/proxies/shared-neighbor")
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
		if resp.StatusCode != 204 {
			t.Errorf("shared endpoint unavailable: %d", resp.StatusCode)
		}
	})
	return config.ProxyControl{BaseURL: api.URL, Listen: listen, Upstream: upstream}
}
