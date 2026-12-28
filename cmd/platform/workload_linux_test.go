package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

type workloadPermit struct{ deadline time.Time }

func (p workloadPermit) Deadline() time.Time                               { return p.deadline }
func (workloadPermit) Done() <-chan struct{}                               { return nil }
func (workloadPermit) Check(context.Context, contract.StartIdentity) error { return nil }
func (workloadPermit) Claim(context.Context, contract.StartIdentity) error { return nil }

func TestWorkloadEngines(t *testing.T) {
	group := os.Getenv("PG_V3_TEST_CGROUP")
	if group == "" {
		t.Skip("requires delegated cgroup")
	}
	for _, mode := range []string{"docker", "k8s"} {
		for _, stop := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stop=%v", mode, stop), func(t *testing.T) {
				root := t.TempDir()
				if err := os.Chmod(root, 0700); err != nil {
					t.Fatal(err)
				}
				target := contract.WorkloadTarget{Mode: mode, Socket: filepath.Join(root, "api"), Image: "tool@sha256:" + strings.Repeat("a", 64)}
				if mode == "k8s" {
					target.Node = "worker"
					target.Namespace = "test"
				}
				listener, err := net.Listen("unix", target.Socket)
				if err != nil {
					t.Fatal(err)
				}
				uid := strings.Repeat("d", 64)
				var pod atomic.Value
				var created, deleted, blocked, streamed atomic.Bool
				blocked.Store(stop)
				srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					path := r.URL.Path
					if strings.HasSuffix(path, "/log") || strings.HasSuffix(path, "/logs") {
						if r.URL.Query().Get("follow") != "true" || streamed.Swap(true) {
							t.Error("expected one live log stream")
						}
					}
					switch {
					case r.Method == "POST" && strings.HasSuffix(path, "/start"):
						if !strings.Contains(path, uid) {
							t.Error("wrong docker start id")
						}
						w.WriteHeader(204)
					case r.Method == "POST":
						data, _ := io.ReadAll(r.Body)
						if created.Swap(true) || !strings.Contains(string(data), target.Image) || !strings.Contains(string(data), "/job/tool") {
							t.Error("invalid workload launch")
						}
						if mode == "docker" {
							fmt.Fprintf(w, `{"Id":%q}`, uid)
							return
						}
						var job struct {
							Metadata struct{ Name string }
							Spec     struct {
								Template struct{ Spec json.RawMessage }
							}
						}
						if json.Unmarshal(data, &job) != nil || !strings.Contains(string(data), `"backoffLimit":0`) || !strings.Contains(string(data), `"imagePullPolicy":"Never"`) {
							t.Error("invalid job")
						}
						pod.Store(job.Spec.Template.Spec)
						fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q}}`, job.Metadata.Name, uid)
					case r.Method == "DELETE":
						b, _ := io.ReadAll(r.Body)
						if mode == "k8s" && !strings.Contains(string(b), `"preconditions":{"uid":"`+uid+`"}`) || mode == "docker" && !strings.Contains(path, uid) {
							t.Error("missing original engine identity")
						}
						if deleted.Swap(true) {
							t.Error("repeated accepted delete while awaiting release")
						}
						w.WriteHeader(202)
					case strings.HasSuffix(path, "/pods"):
						if !strings.Contains(r.URL.RawQuery, uid) {
							t.Error("unscoped pods")
						}
						if deleted.Load() && !blocked.Load() {
							fmt.Fprint(w, `{"items":[]}`)
							return
						}
						if !streamed.Load() && !deleted.Load() {
							fmt.Fprintf(w, `{"items":[{"metadata":{"name":"test-pod","ownerReferences":[{"uid":%q}]},"spec":%s,"status":{"containerStatuses":[{"name":"tool","state":{"running":{}}}]}}]}`, uid, pod.Load())
							return
						}
						if stop && !deleted.Load() {
							fmt.Fprint(w, `{"items":[]}`)
							return
						}
						fmt.Fprintf(w, `{"items":[{"metadata":{"name":"test-pod","ownerReferences":[{"uid":%q}]},"spec":%s,"status":{"containerStatuses":[{"name":"tool","state":{"terminated":{"exitCode":0}}}]}}]}`, uid, pod.Load())
					case deleted.Load() && (!blocked.Load() || mode == "k8s"):
						w.WriteHeader(404)
						if mode == "docker" {
							fmt.Fprintf(w, `{"message":"No such container: %s"}`, uid)
						} else {
							fmt.Fprintf(w, `{"kind":"Status","reason":"NotFound","code":404,"details":{"kind":"jobs","group":"batch","name":%q}}`, filepath.Base(path))
						}
					case strings.HasSuffix(path, "/logs"):
						w.Write([]byte{1, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'})
					case strings.HasSuffix(path, "/log"):
						fmt.Fprint(w, "ok")
					default:
						state := "exited"
						if stop || !streamed.Load() {
							state = "running"
						}
						fmt.Fprintf(w, `{"Id":%q,"State":{"Status":%q,"ExitCode":0}}`, uid, state)
					}
				})}
				go srv.Serve(listener)
				defer srv.Close()
				pool, _ := executor.NewStartPool(1)
				native, err := executor.NewLocalProcesses(pool, root, group, 1, 1)
				if err != nil {
					t.Fatal(err)
				}
				engine, err := native.BindWorkload(target)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile("/bin/true")
				if err != nil {
					t.Fatal(err)
				}
				digest := fmt.Sprintf("%x", sha256.Sum256(data))
				deadline := time.Now().Add(12 * time.Second)
				call := contract.StartCall{RequestID: "request", Permit: workloadPermit{deadline}, Intent: contract.OperationIntent{RunID: "run", AttemptID: "attempt", OperationID: "op", Deadline: deadline}}
				call.Intent.Binding = []byte(fmt.Sprintf(`{"execution_mode":%q,"environment_sha256":%q,"tool_artifact_sha256":%q}`, mode, target.Digest(), digest))
				spec := executor.ProcessSpec{Executable: "/bin/true", SHA256: digest, MaxExecutableBytes: int64(len(data)), MaxLogBytes: 64, OutputFiles: []string{"summary.json"}}
				if _, err := native.Start(t.Context(), call, spec); err == nil {
					t.Fatal("fell back to local execution")
				}
				receipt, err := engine.Start(t.Context(), call, spec)
				if err != nil || receipt.Delivery != contract.Dispatched {
					t.Fatalf("%+v %v", receipt, err)
				}
				ref := executor.ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: receipt.Handle}
				ctx, cancel := context.WithDeadline(t.Context(), deadline)
				defer cancel()
				if stop {
					for {
						b, _, _, e := engine.RawLogs(ref)
						if e != nil {
							t.Fatal(e)
						}
						if string(b) == "ok" {
							break
						}
						if ctx.Err() != nil {
							t.Fatal("no live logs")
						}
						time.Sleep(10 * time.Millisecond)
					}
					if state, err := engine.Inspect(ref); err != nil || state.Exited {
						t.Fatal("expected live task before stop")
					}
					// Simulate a restart against a different registration. An empty local
					// cgroup cannot prove that the original container was removed.
					other, err := executor.NewLocalProcesses(pool, root, group, 1, 1)
					if err != nil {
						t.Fatal(err)
					}
					changed := target
					changed.Image = "other@sha256:" + strings.Repeat("b", 64)
					if _, err := other.BindWorkload(changed); err != nil {
						t.Fatal(err)
					}
					stopCall := contract.ControlCall{RunID: ref.RunID, AttemptID: ref.AttemptID, OperationID: ref.OperationID, Handle: ref.Handle, Action: contract.ActionStop, Deadline: time.Now().Add(30 * time.Second)}
					if _, _, err := other.Control(ctx, stopCall); err == nil || deleted.Load() {
						t.Fatal("cross-binding stop")
					}
					if err := other.ReleaseRecovered(ref); err == nil {
						t.Fatal("released workload from empty cgroup")
					}
					short, end := context.WithTimeout(ctx, 150*time.Millisecond)
					state, _, err := engine.Control(short, stopCall)
					end()
					if err == nil || state.Reaped {
						t.Fatal("premature release")
					}
					// Reopen the workspace as a fresh executor while the original
					// removal is accepted but a container or child Pod remains.
					recovered, err := executor.NewLocalProcesses(pool, root, group, 1, 1)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := recovered.BindWorkload(target); err != nil {
						t.Fatal(err)
					}
					marker := filepath.Join(root, ref.Handle, ".pg-engine-removing")
					for {
						if b, e := os.ReadFile(marker); e == nil && string(b) == uid {
							break
						}
						if ctx.Err() != nil {
							t.Fatal("missing removal receipt")
						}
						time.Sleep(10 * time.Millisecond)
					}
					if state, _, err := recovered.Control(ctx, stopCall); err == nil || state.Reaped {
						t.Fatal("restart assumed accepted deletion was final")
					}
					blocked.Store(false)
				}
				if err := engine.Wait(ctx, ref); err != nil {
					t.Fatal(err)
				}
				state, err := engine.Inspect(ref)
				if err != nil || !state.Reaped || !deleted.Load() || !created.Load() || state.ExitCodeUnknown != stop {
					t.Fatalf("state %+v err %v", state, err)
				}
				if !stop {
					b, _, _, err := engine.RawLogs(ref)
					if err != nil || string(b) != "ok" {
						t.Fatalf("logs %q %v", b, err)
					}
				}
				if err := engine.ReleaseOutputs(ref); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
