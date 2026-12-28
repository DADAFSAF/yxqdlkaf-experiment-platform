package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// Use the production load admission path. The executable is copied into the
// private mount, but a missing image must never allow a local launch.
func TestUnavailableWorkloadImage(t *testing.T) {
	t.Setenv("PG_V3_TEST_K6", "/bin/true")
	for _, mode := range []string{"missing_docker_image", "missing_k8s_image", "missing_namespace"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func TestWorkloadMissingExtension(t *testing.T) {
	t.Setenv("PG_V3_TEST_K6", "/bin/true")
	for _, mode := range []string{"docker_extension", "k8s_extension"} {
		t.Run(mode, func(t *testing.T) { testK6(t, mode) })
	}
}

func workloadErrorEngine(t *testing.T, mode string) *contract.WorkloadTarget {
	t.Helper()
	target := contract.WorkloadTarget{Mode: "docker", Socket: filepath.Join(t.TempDir(), "api"), Image: "tool@sha256:" + strings.Repeat("a", 64)}
	if mode != "missing_docker_image" && mode != "docker_extension" {
		target.Mode = "k8s"
		target.Namespace = "test"
		target.Node = "worker"
	}
	listener, err := net.Listen("unix", target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	const jobs = "/apis/batch/v1/namespaces/test/jobs"
	const pods = "/api/v1/namespaces/test/pods"
	const uid = "original-uid"
	const message = `{"hint":"script exception","level":"error","msg":"GoError: unknown module: k6/x/missing_fixture"}` + "\n"
	dockerID := strings.Repeat("d", 64)
	container := "/v1.45/containers/" + dockerID
	var logs int
	var mu sync.Mutex
	var name string
	var created, deleted, confirmed, podsGone int
	var pod json.RawMessage
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path := r.URL.Path
		switch {
		case target.Mode == "docker" && r.Method == "POST" && path == "/v1.45/containers/create":
			created++
			var c struct {
				Image string
				Env   []string
			}
			if json.NewDecoder(r.Body).Decode(&c) != nil || c.Image != target.Image || !slices.Contains(c.Env, "K6_AUTO_EXTENSION_RESOLUTION=false") {
				t.Error("wrong image")
			}
			if mode == "docker_extension" {
				fmt.Fprintf(w, `{"Id":%q}`, dockerID)
				return
			}
			w.WriteHeader(404)
			fmt.Fprintf(w, `{"message":"No such image: %s"}`, target.Image)
		case mode == "docker_extension" && r.Method == "POST" && path == container+"/start":
			w.WriteHeader(204)
		case mode == "docker_extension" && r.Method == "GET" && path == container+"/json":
			if deleted > 0 {
				confirmed++
				w.WriteHeader(404)
				fmt.Fprintf(w, `{"message":"No such container: %s"}`, dockerID)
				return
			}
			fmt.Fprintf(w, `{"Id":%q,"State":{"Status":"exited","ExitCode":107}}`, dockerID)
		case mode == "docker_extension" && r.Method == "GET" && path == container+"/logs":
			logs++
			if r.URL.Query().Get("stderr") != "true" {
				t.Error("missing Docker stderr")
				return
			}
			w.Write([]byte{2, 0, 0, 0, 0, 0, 0, byte(len(message))})
			fmt.Fprint(w, message)
		case mode == "docker_extension" && r.Method == "DELETE" && path == container:
			deleted++
			w.WriteHeader(204)
		case target.Mode == "k8s" && r.Method == "POST" && path == jobs:
			created++
			var job struct {
				Metadata struct{ Name string }
				Spec     struct {
					Template     struct{ Spec json.RawMessage }
					BackoffLimit *int
				}
			}
			if json.NewDecoder(r.Body).Decode(&job) != nil || job.Metadata.Name == "" || job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 0 {
				t.Error("invalid job")
				w.WriteHeader(400)
				return
			}
			if mode == "missing_namespace" {
				w.WriteHeader(404)
				fmt.Fprintf(w, `{"kind":"Status","reason":"NotFound","details":{"name":%q,"kind":"namespaces"},"code":404}`, target.Namespace)
				return
			}
			name = job.Metadata.Name
			pod = job.Spec.Template.Spec
			var spec struct {
				NodeName, RestartPolicy string
				Containers              []struct {
					Image, ImagePullPolicy, Name string
					Env                          []struct{ Name, Value string }
				}
			}
			if json.Unmarshal(pod, &spec) != nil || spec.NodeName != target.Node || spec.RestartPolicy != "Never" || len(spec.Containers) != 1 || spec.Containers[0].Name != "tool" || spec.Containers[0].Image != target.Image || spec.Containers[0].ImagePullPolicy != "Never" || !slices.Contains(spec.Containers[0].Env, struct{ Name, Value string }{"K6_AUTO_EXTENSION_RESOLUTION", "false"}) {
				t.Error("job can fetch or relocate the image")
			}
			fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q}}`, name, uid)
		case name != "" && path == pods && r.Method == "GET" && r.URL.Query().Get("labelSelector") == "batch.kubernetes.io/controller-uid="+uid:
			if deleted > 0 {
				podsGone++
				fmt.Fprint(w, `{"items":[]}`)
				return
			}
			if mode == "k8s_extension" {
				fmt.Fprintf(w, `{"items":[{"metadata":{"name":"pod","ownerReferences":[{"uid":%q}]},"spec":%s,"status":{"containerStatuses":[{"name":"tool","state":{"terminated":{"exitCode":107}}}]}}]}`, uid, pod)
				return
			}
			fmt.Fprintf(w, `{"items":[{"metadata":{"name":"pod","ownerReferences":[{"uid":%q}]},"spec":%s,"status":{"containerStatuses":[{"name":"tool","state":{"waiting":{"reason":"ErrImageNeverPull","message":"private details"}}}]}}]}`, uid, pod)
		case mode == "k8s_extension" && path == pods+"/pod/log" && r.Method == "GET":
			logs++
			fmt.Fprint(w, message)
		case name != "" && path == jobs+"/"+name && r.Method == "DELETE":
			var req struct {
				Preconditions     struct{ UID string }
				PropagationPolicy string
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Preconditions.UID != uid || req.PropagationPolicy != "Foreground" {
				t.Error("unscoped deletion")
			}
			deleted++
			w.WriteHeader(202)
		case deleted > 0 && path == jobs+"/"+name && r.Method == "GET":
			confirmed++
			w.WriteHeader(404)
			fmt.Fprintf(w, `{"kind":"Status","reason":"NotFound","code":404,"details":{"kind":"jobs","group":"batch","name":%q}}`, name)
		default:
			t.Errorf("unexpected engine operation %s %s", r.Method, path)
			w.WriteHeader(400)
		}
	})}
	go srv.Serve(listener)
	t.Cleanup(func() {
		srv.Close()
		mu.Lock()
		defer mu.Unlock()
		extension := strings.HasSuffix(mode, "_extension")
		if extension && logs != 1 {
			t.Errorf("log reads %d", logs)
		}
		accepted := mode == "missing_k8s_image" || extension
		if created != 1 || !accepted && deleted != 0 || accepted && (deleted != 1 || confirmed == 0 || target.Mode == "k8s" && podsGone == 0) {
			t.Errorf("create=%d delete=%d verified=%d pods=%d", created, deleted, confirmed, podsGone)
		}
	})
	return &target
}
