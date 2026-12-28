package executor

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestEngineRejectionRequiresExactCreate(t *testing.T) {
	job := engineTask{name: "job", target: contract.WorkloadTarget{Mode: "docker", Image: "test"}}
	path := "/v1.45/containers/create?name=job"
	body := `{"message":"No such image: test"}`
	for _, raw := range []string{body + "{}", body + "partial", body + strings.Repeat(" ", 4096), `{"message":"No such image: other"}`, "not found"} {
		if job.createRejection(path, strings.NewReader(raw)) != nil {
			t.Fatal("accepted ambiguous Docker response")
		}
	}
	if job.createRejection(path+"2", strings.NewReader(body)) != nil {
		t.Fatal("accepted another container")
	}
	job.target.Mode = "k8s"
	job.target.Namespace = "sandbox"
	if job.createRejection(job.jobs(), strings.NewReader(`{"kind":"Status","reason":"NotFound","code":404,"details":{"kind":"namespaces","name":"other"}}`)) != nil {
		t.Fatal("accepted another namespace")
	}
}

func TestEngineConnectionBoundary(t *testing.T) {
	for _, mode := range []string{"docker", "k8s"} {
		t.Run(mode, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "api")
			writes := 0
			job := engineTask{name: "task", target: contract.WorkloadTarget{Socket: socket, Mode: mode, Namespace: "sandbox"}, boundary: func(write func() error) error { writes++; return write() }}
			path := job.jobs()
			if mode == "docker" {
				path = "/containers/create?name=task"
			}
			_, err := job.request(t.Context(), "POST", path, nil, nil)
			if !errors.Is(err, contract.ErrEngineUnavailable) || writes != 0 {
				t.Fatalf("dial error %v writes=%d", err, writes)
			}
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				conn.Close()
			})}
			go srv.Serve(listener)
			defer srv.Close()
			_, err = job.request(t.Context(), "POST", path, nil, nil)
			if err == nil || errors.Is(err, contract.ErrEngineUnavailable) || mode == "k8s" && writes != 1 {
				t.Fatalf("uncertain send %v writes=%d", err, writes)
			}
		})
	}
}

func TestEngineCreationIdentity(t *testing.T) {
	id := strings.Repeat("d", 64)
	docker := `{"Id":"` + id + `","Warnings":null}`
	k8s := `{"metadata":{"name":"job","uid":"original","namespace":"sandbox"}}`
	for _, tc := range []struct {
		name, mode string
		code       int
		raw, want  string
	}{
		{"docker", "docker", 201, docker, id},
		{"job", "k8s", 201, k8s, "original"},
		{"partial docker", "docker", 206, docker, ""},
		{"partial job", "k8s", 206, k8s, ""},
		{"ranged job", "k8s", 200, k8s, ""},
		{"ambiguous docker", "docker", 201, `{"ID":"other",` + docker[1:], ""},
		{"invalid docker id", "docker", 201, strings.Replace(docker, id, strings.Repeat("z", 64), 1), ""},
		{"duplicate job uid", "k8s", 201, strings.Replace(k8s, `"uid"`, `"u\u0069d":"other","uid"`, 1), ""},
		{"foreign namespace", "k8s", 201, strings.Replace(k8s, "sandbox", "other", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "api")
			job := engineTask{name: "job", target: contract.WorkloadTarget{Socket: socket, Mode: tc.mode, Namespace: "sandbox"}}
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if tc.name == "ranged job" {
					w.Header().Set("Content-Range", "bytes 0-40/80")
				}
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.raw)
			})}
			go srv.Serve(listener)
			defer srv.Close()
			err = job.create(t.Context(), &preparedProcess{cmd: &exec.Cmd{Args: []string{"tool"}}}, 5)
			if calls.Load() != 1 || job.uid != tc.want || tc.want == "" && !errors.Is(err, ErrProcessUnverified) || tc.want != "" && err != nil {
				t.Fatalf("create calls=%d uid=%q err=%v", calls.Load(), job.uid, err)
			}
		})
	}
}

func TestWorkloadRejectsChangedPod(t *testing.T) {
	for _, change := range []string{"owner", "node", "policy", "image", "partial", "wrongList", "duplicate owner", "multiple statuses", "mixed state"} {
		t.Run(change, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "api")
			job := engineTask{name: "job", uid: "owner", target: contract.WorkloadTarget{Socket: socket, Mode: "k8s", Namespace: "sandbox", Node: "node", Image: "image"}}
			fields := map[string]string{"owner": "owner", "node": "node", "policy": "Never", "image": "image"}
			fields[change] = "changed"
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				prefix := ""
				switch change {
				case "partial":
					prefix = `"metadata":{"continue":"next"},`
				case "wrongList":
					prefix = `"kind":"JobList",`
				}
				raw := fmt.Sprintf(`{%s"items":[{"metadata":{"name":"pod","ownerReferences":[{"uid":%q}]},"spec":{"nodeName":%q,"restartPolicy":"Never","containers":[{"name":"tool","image":%q,"imagePullPolicy":%q}]},"status":{"containerStatuses":[{"name":"tool","state":{"running":{}}}]}}]}`, prefix, fields["owner"], fields["node"], fields["image"], fields["policy"])
				switch change {
				case "duplicate owner":
					raw = strings.Replace(raw, `"uid":`, `"uid":"foreign","uid":`, 1)
				case "multiple statuses":
					raw = strings.Replace(raw, `"containerStatuses":[`, `"containerStatuses":[{"name":"tool","state":{"terminated":{"exitCode":0}}},`, 1)
				case "mixed state":
					raw = strings.Replace(raw, `"running":{}`, `"running":{},"terminated":{"exitCode":0}`, 1)
				}
				fmt.Fprint(w, raw)
			})}
			go srv.Serve(listener)
			defer srv.Close()
			if _, path, done, err := job.status(t.Context()); err != ErrProcessUnverified || path != "" || done {
				t.Fatal("accepted a pod outside the frozen binding")
			}
		})
	}
}

func TestDockerStatusEvidence(t *testing.T) {
	id := strings.Repeat("e", 64)
	for _, tc := range []struct {
		name, state string
		valid, done bool
	}{
		{"running", `{"Status":"running","Running":true,"ExitCode":0}`, true, false},
		{"exit", `{"Status":"exited","Running":false,"ExitCode":7}`, true, true},
		{"still running", `{"Status":"exited","Running":true,"ExitCode":0}`, false, false},
		{"not running", `{"Status":"running","Running":false}`, false, false},
		{"null running", `{"Status":"exited","Running":null,"ExitCode":0}`, false, false},
		{"duplicate code", `{"Status":"exited","ExitCode":1,"ExitCode":0}`, false, false},
		{"missing code", `{"Status":"exited"}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "api")
			task := engineTask{uid: id, target: contract.WorkloadTarget{Mode: "docker", Socket: socket}}
			listener, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"Id":%q,"State":%s}`, id, tc.state)
			})}
			go srv.Serve(listener)
			defer srv.Close()
			code, path, done, err := task.status(t.Context())
			if !tc.valid {
				if !errors.Is(err, ErrProcessUnverified) || path != "" || done {
					t.Fatalf("ambiguous state returned %q done=%t err=%v", path, done, err)
				}
				return
			}
			if err != nil || path == "" || done != tc.done || done && code != 7 {
				t.Fatalf("status %q done=%t code=%d err=%v", path, done, code, err)
			}
		})
	}
}

func TestKubernetesResourceEvidence(t *testing.T) {
	job := engineTask{name: "job", uid: "owner", target: contract.WorkloadTarget{Mode: "k8s", Namespace: "sandbox", Node: "node", Image: "image"}}
	const pod = `{"kind":"Pod","apiVersion":"v1",
		"metadata":{"name":"pod","ownerReferences":[{"uid":"owner","name":"job","kind":"Job","apiVersion":"batch/v1","controller":true}]},
		"spec":{"nodeName":"node","restartPolicy":"Never","containers":[{"name":"tool","image":"image","imagePullPolicy":"Never"}]},
		"status":{"containerStatuses":[{"name":"tool","state":{"terminated":{"exitCode":0}}}]}}`
	if code, path, done, err := job.podStatus(engineObject([]byte(pod))); err != nil || path == "" || !done || code != 0 {
		t.Fatalf("original Pod: %d %q %v %v", code, path, done, err)
	}
	for _, wrong := range []string{
		strings.Replace(pod, `"Pod"`, `"Job"`, 1),
		strings.Replace(pod, `"v1"`, `"apps/v1"`, 1),
		strings.Replace(pod, `"batch/v1"`, `"apps/v1"`, 1),
	} {
		if _, path, done, err := job.podStatus(engineObject([]byte(wrong))); !errors.Is(err, ErrProcessUnverified) || path != "" || done {
			t.Errorf("accepted inconsistent Pod type or owner: %s", wrong)
		}
	}
	const missingNamespace = `{"kind":"Status","reason":"NotFound","code":404,"details":{"kind":"namespaces","name":"sandbox"}}`
	if !errors.Is(job.createRejection(job.jobs(), strings.NewReader(missingNamespace)), contract.ErrNamespaceUnavailable) {
		t.Fatal("rejected minimal namespace response")
	}
	for _, wrong := range []string{
		strings.Replace(missingNamespace, `"details":{`, `"details":{"group":"apps",`, 1),
		strings.Replace(missingNamespace, `"code":404`, `"code":404,"status":null`, 1),
	} {
		if job.createRejection(job.jobs(), strings.NewReader(wrong)) != nil {
			t.Error("inconsistent rejection ruled out Job creation")
		}
	}
	const gone = `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404,"details":{"kind":"jobs","group":"batch","name":"job"}}`
	if !job.confirmsAbsence(http.MethodGet, job.resource(), strings.NewReader(gone)) {
		t.Fatal("rejected explicit absence")
	}
	for _, wrong := range []string{strings.Replace(gone, "Failure", "Success", 1), strings.Replace(gone, "v1", "apps/v1", 1)} {
		if job.confirmsAbsence(http.MethodGet, job.resource(), strings.NewReader(wrong)) {
			t.Errorf("accepted contradictory 404: %s", wrong)
		}
	}
}
