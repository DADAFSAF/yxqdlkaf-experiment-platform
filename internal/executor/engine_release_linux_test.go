package executor

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

func TestPodListRejectsAmbiguousPagination(t *testing.T) {
	for _, raw := range []string{
		`{"Metadata":{"continue":"next"},"items":[]}`,
		`{"metadata":{"Continue":"next"},"items":[]}`,
		`{"metadata":{"RemainingItemCount":1},"items":[]}`,
		`{"Kind":"ServiceList","items":[]}`,
	} {
		if !errors.Is(confirmEmptyPods(strings.NewReader(raw)), ErrProcessUnverified) {
			t.Fatalf("accepted partial or ambiguous list %s", raw)
		}
	}
	if err := confirmEmptyPods(strings.NewReader(`{"metadata":{"resourceVersion":"1","continue":"","remainingItemCount":0},"items":[]}`)); err != nil {
		t.Fatal(err)
	}
}

// Reopen the same workspace after acceptance. Only a response naming this
// resource (and a complete, empty Pod list) can prove release.
func TestEngineReleaseProof(t *testing.T) {
	for _, mode := range []string{"docker", "k8s"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			work, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer work.Close()
			job := engineTask{name: "original", uid: strings.Repeat("d", 64), target: contract.WorkloadTarget{Mode: mode, Socket: filepath.Join(dir, "api"), Namespace: "sandbox"}}
			if err := recordTask(work, taskID, job.uid); err != nil {
				t.Fatal(err)
			}
			var deletes atomic.Int32
			var stage atomic.Int32
			listener, err := net.Listen("unix", job.target.Socket)
			if err != nil {
				t.Fatal(err)
			}
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "DELETE" {
					// A second stop arrives before the first acknowledgement
					// can be persisted. It must not send another DELETE.
					if deletes.Add(1) == 1 {
						other := job
						if err := other.remove(r.Context(), work); !errors.Is(err, ErrProcessUnverified) {
							t.Errorf("overlapping removal returned %v", err)
						}
					}
					w.WriteHeader(202)
					return
				}
				if r.URL.Path == job.pods() {
					switch stage.Load() {
					case 7:
						w.WriteHeader(http.StatusPartialContent)
						fmt.Fprint(w, `{"items":[]}`)
					case 8:
						fmt.Fprint(w, `{"metadata":{"continue":null},"items":[]}`)
					case 9:
						fmt.Fprint(w, `{"metadata":{"remainingItemCount":1},"items":[]}`)
					case 4:
						fmt.Fprint(w, `{"metadata":{"continue":"next"},"items":[]}`)
					case 5:
						fmt.Fprint(w, `{"items":[]}{}`)
					case 6:
						fmt.Fprint(w, `{"items":[],"items":[]}`)
					default:
						fmt.Fprint(w, `{"items":[]}`)
					}
					return
				}
				if stage.Load() == 10 {
					w.Header().Set("Content-Range", "bytes 0-63/128")
				}
				w.WriteHeader(404)
				if stage.Load() == 0 {
					fmt.Fprint(w, "unknown proxy route")
					return
				}
				id, name := job.uid, job.name
				if stage.Load() == 1 {
					id, name = "different", "other-job"
				}
				if mode == "docker" {
					fmt.Fprintf(w, `{"message":"No such container: %s"}`, id)
				} else {
					fmt.Fprintf(w, `{"kind":"Status","code":404,"reason":"NotFound","details":{"name":%q,"kind":"jobs","group":"batch"}}`, name)
				}
				if stage.Load() == 2 {
					fmt.Fprint(w, "{}")
				}
			})}
			go srv.Serve(listener)
			defer srv.Close()
			for _, n := range []int32{0, 1, 2, 4, 5, 6, 7, 8, 9, 10, 3} {
				if mode == "docker" && n > 3 && n != 10 {
					continue
				}
				stage.Store(n)
				reopened := job
				err := reopened.remove(t.Context(), work)
				if n == 3 && err != nil || n != 3 && !errors.Is(err, ErrProcessUnverified) {
					t.Errorf("stage %d: %v", n, err)
				}
			}
			if deletes.Load() != 1 {
				t.Fatalf("issued %d deletes", deletes.Load())
			}
		})
	}
}

func TestRecoveredWorkloadProof(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := &LocalProcesses{workspace: t.TempDir(), cgroups: t.TempDir(), stopSlots: make(chan struct{}, 1)}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "pg-" + strings.Repeat("a", 32)}
	group, dir := filepath.Join(p.cgroups, ref.Handle), filepath.Join(p.workspace, ref.Handle)
	check(os.Mkdir(group, 0700))
	check(os.MkdirAll(filepath.Join(dir, "outputs"), 0700))
	root, err := os.OpenRoot(group)
	check(err)
	defer root.Close()
	check(os.WriteFile(filepath.Join(group, "cgroup.events"), []byte("populated 0\n"), 0600))
	target := contract.WorkloadTarget{Mode: "k8s", Namespace: "sandbox", Node: "node", Image: "tool@sha256:" + strings.Repeat("d", 64), Socket: filepath.Join(t.TempDir(), "api")}
	_, err = p.BindWorkload(target)
	check(err)
	check(persistProcessOwner(ref, &preparedProcess{work: dir, group: root, target: &target}))
	write := func(name, value string) { check(os.WriteFile(filepath.Join(dir, name), []byte(value), 0600)) }
	// The first read after deletion fails. Discard the in-memory engine task
	// and let the public stop path reopen the workspace after the interruption.
	job := engineTask{name: ref.Handle, uid: "original", target: target}
	var deletes, reads atomic.Int32
	listener, err := net.Listen("unix", target.Socket)
	check(err)
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE" && r.URL.Path == job.resource():
			deletes.Add(1)
			if id, err := os.ReadFile(filepath.Join(dir, taskImageFailure)); err != nil || string(id) != job.uid {
				t.Error("image failure not persisted before deletion")
			}
			w.WriteHeader(http.StatusAccepted)
		case r.Method == "GET" && r.URL.Path == job.resource():
			if reads.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"kind":"Status","code":404,"reason":"NotFound","details":{"name":%q,"kind":"jobs","group":"batch"}}`, ref.Handle)
		case r.Method == "GET" && r.URL.Path == job.pods() && r.URL.Query().Get("labelSelector") == "batch.kubernetes.io/controller-uid="+job.uid:
			fmt.Fprint(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
		default:
			t.Error("unexpected request during recovery")
			w.WriteHeader(http.StatusBadRequest)
		}
	})}
	go srv.Serve(listener)
	defer srv.Close()
	work, err := os.OpenRoot(dir)
	check(err)
	check(recordTask(work, taskID, job.uid))
	if err := job.finishWorkload(t.Context(), work, true); !errors.Is(err, ErrProcessUnverified) || released(work, &target, target.Digest()) {
		t.Fatalf("premature release after interrupted cleanup: %v", err)
	}
	check(work.Close())
	stopCall := contract.ControlCall{RunID: ref.RunID, AttemptID: ref.AttemptID, OperationID: ref.OperationID, Handle: ref.Handle, Action: contract.ActionStop, Deadline: time.Now().Add(30 * time.Second)}
	// The engine now confirms deletion, but the local group cannot be
	// verified. Keep the engine delivery without issuing a release receipt.
	events := filepath.Join(group, "cgroup.events")
	check(os.Remove(events))
	state, delivery, err := p.Control(t.Context(), stopCall)
	if err == nil || delivery != contract.Dispatched || state.Reaped || deletes.Load() != 1 || reads.Load() != 2 {
		t.Errorf("lost engine delivery on interrupted group read: %+v delivery=%v err=%v", state, delivery, err)
	}
	// The next call only reads the marker. It must not inherit the previous
	// delivery while the same local evidence is still unavailable.
	state, delivery, err = p.Control(t.Context(), stopCall)
	if err == nil || delivery != contract.NotDispatched || state.Reaped || deletes.Load() != 1 || reads.Load() != 2 {
		t.Fatalf("unexpected dispatch on local retry: %+v delivery=%v err=%v", state, delivery, err)
	}
	check(os.WriteFile(events, []byte("populated 0\n"), 0600))
	state, _, err = p.Control(t.Context(), stopCall)
	if err != nil || !state.Reaped || !errors.Is(state.ExitError, contract.ErrImageUnavailable) {
		t.Errorf("lost image cause after restart: %+v %v", state, err)
	}
	// A second recovery after local release (before the database receipt)
	// needs no engine call and must retain the same failure.
	check(srv.Close())
	state, _, err = p.Control(t.Context(), stopCall)
	if err != nil || !state.Reaped || !errors.Is(state.ExitError, contract.ErrImageUnavailable) || deletes.Load() != 1 || reads.Load() != 2 {
		t.Fatalf("recovery inconsistent: %+v %v deletes=%d reads=%d", state, err, deletes.Load(), reads.Load())
	}
	for _, file := range []string{taskID, taskRemoving, taskImageFailure} {
		write(file, "foreign")
		state, _, err = p.Control(t.Context(), stopCall)
		if !errors.Is(err, ErrProcessUnverified) || state.Reaped {
			t.Errorf("accepted conflicting %s", file)
		}
		write(file, "original")
	}
}

// Docker also accepts container names on DELETE. A 64-byte name is not
// sufficient evidence of a persisted container ID after process takeover.
func TestRecoveryRejectsDockerName(t *testing.T) {
	p := &LocalProcesses{workspace: t.TempDir(), cgroups: t.TempDir(), stopSlots: make(chan struct{}, 1)}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "op", Handle: "pg-" + strings.Repeat("a", 32)}
	group, dir := filepath.Join(p.cgroups, ref.Handle), filepath.Join(p.workspace, ref.Handle)
	for _, path := range []string{group, filepath.Join(dir, "outputs")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(group)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	target := contract.WorkloadTarget{Mode: "docker", Image: "tool@sha256:" + strings.Repeat("a", 64), Socket: filepath.Join(t.TempDir(), "api")}
	if _, err = p.BindWorkload(target); err != nil {
		t.Fatal(err)
	}
	if err = persistProcessOwner(ref, &preparedProcess{work: dir, group: root, target: &target}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, taskID), []byte(strings.Repeat("z", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", target.Socket)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})}
	go srv.Serve(listener)
	defer srv.Close()
	stop := contract.ControlCall{RunID: ref.RunID, AttemptID: ref.AttemptID, OperationID: ref.OperationID, Handle: ref.Handle, Action: contract.ActionStop, Deadline: time.Now().Add(5 * time.Second)}
	state, delivery, err := p.Control(t.Context(), stop)
	if !errors.Is(err, ErrProcessUnverified) || state.Reaped || delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatalf("unverified identity calls=%d delivery=%v reaped=%t err=%v", calls.Load(), delivery, state.Reaped, err)
	}
	if err := os.Remove(filepath.Join(dir, taskID)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "outputs", "tool-id"), []byte(strings.Repeat("a", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("outputs/tool-id", filepath.Join(dir, taskID)); err != nil {
		t.Fatal(err)
	}
	state, delivery, err = p.Control(t.Context(), stop)
	if !errors.Is(err, ErrProcessUnverified) || state.Reaped || delivery != contract.NotDispatched || calls.Load() != 0 {
		t.Fatalf("linked id reached engine: calls=%d delivery=%v reaped=%t err=%v", calls.Load(), delivery, state.Reaped, err)
	}
}

// After a restart a matching pair of task files alone is not proof of
// release. Every consumer must verify the original engine and task identity.
func TestRecoveredReleaseBinding(t *testing.T) {
	for _, name := range []string{"valid", "docker_name", "changed_engine", "unregistered"} {
		t.Run(name, func(t *testing.T) {
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			p := &LocalProcesses{workspace: t.TempDir(), cgroups: t.TempDir(), stopSlots: make(chan struct{}, 1)}
			ref := ProcessRef{RunID: "r", AttemptID: "a", OperationID: "o", Handle: "pg-" + strings.Repeat("a", 32)}
			dir, group := filepath.Join(p.workspace, ref.Handle), filepath.Join(p.cgroups, ref.Handle)
			must(os.MkdirAll(filepath.Join(dir, "outputs"), 0700))
			must(os.WriteFile(filepath.Join(dir, "outputs", "summary"), []byte("ok"), 0600))
			must(os.Mkdir(group, 0700))
			must(os.WriteFile(filepath.Join(p.cgroups, "cgroup.controllers"), nil, 0600))
			events := filepath.Join(group, "cgroup.events")
			must(os.WriteFile(events, []byte("populated 0\n"), 0600))
			root, err := os.OpenRoot(group)
			must(err)
			defer root.Close()
			target := contract.WorkloadTarget{Mode: "docker", Image: "tool@sha256:" + strings.Repeat("b", 64), Socket: filepath.Join(t.TempDir(), "api")}
			must(persistProcessOwner(ref, &preparedProcess{work: dir, group: root, target: &target, outputs: map[string]bool{"summary": true}}))
			uid := strings.Repeat("d", 64)
			if name == "docker_name" {
				uid = strings.Repeat("z", 64)
			}
			for file, value := range map[string]string{taskID: uid, taskRemoving: uid, taskReleased: target.Digest()} {
				must(os.WriteFile(filepath.Join(dir, file), []byte(value), 0600))
			}
			if name == "changed_engine" {
				target.Socket += "-other"
			}
			if name != "unregistered" {
				_, err = p.BindWorkload(target)
				must(err)
			}
			call := contract.ControlCall{RunID: ref.RunID, AttemptID: ref.AttemptID, OperationID: ref.OperationID, Handle: ref.Handle, Action: contract.ActionStop, Deadline: time.Now().Add(5 * time.Second)}
			state, delivery, err := p.Control(t.Context(), call)
			ok := name == "valid"
			if state.Reaped != ok || ok && err != nil || !ok && (!errors.Is(err, ErrProcessUnverified) || delivery != contract.NotDispatched) {
				t.Errorf("unexpected release: %+v %v %v", state, delivery, err)
			}
			out, err := (RecoveredOutputs{Processes: p}).OpenOutput(t.Context(), ref, "summary")
			if out != nil {
				must(out.Close())
			}
			if (err == nil) != ok {
				t.Errorf("output proof: %v", err)
			}
			// Simulate removal of the original empty group after its receipt.
			must(os.Remove(events))
			must(os.Remove(group))
			if err := p.CleanRecovered(ref); (err == nil) != ok {
				t.Errorf("unexpected workspace cleanup: %v", err)
			}
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) != ok {
				t.Errorf("incorrect workspace retention: %v", err)
			}
		})
	}
}

func TestRecoveryRejectsLinkedEngineRecords(t *testing.T) {
	for _, key := range []string{taskID, taskRemoving, taskReleased, taskImageFailure} {
		for _, link := range []string{"symlink", "hardlink"} {
			t.Run(key+"/"+link, func(t *testing.T) {
				root, err := os.OpenRoot(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				uid := strings.Repeat("a", 64)
				target := contract.WorkloadTarget{Mode: "docker"}
				digest := target.Digest()
				for file, value := range map[string]string{taskID: uid, taskRemoving: uid, taskReleased: digest, taskImageFailure: uid} {
					if err := recordTask(root, file, value); err != nil {
						t.Fatal(err)
					}
				}
				if !released(root, &target, digest) {
					t.Fatal("valid records rejected")
				}
				if err := root.Rename(key, "copy"); err != nil {
					t.Fatal(err)
				}
				makeLink := root.Symlink
				if link == "hardlink" {
					makeLink = root.Link
				}
				if err := makeLink("copy", key); err != nil {
					t.Fatal(err)
				}
				if released(root, &target, digest) {
					t.Fatal("linked file counted as independent release evidence")
				}
			})
		}
	}
}

func TestEngineRecordBounds(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := readTaskRecord(root, taskID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent record: %v", err)
	}
	for _, tc := range []struct {
		name  string
		size  int
		mode  os.FileMode
		valid bool
	}{
		{"maximum", 128, 0600, true},
		{"oversized", 129, 0600, false},
		{"incomplete", 0, 0600, false},
		{"shared", 64, 0644, false},
	} {
		name := filepath.Join(dir, tc.name)
		if err := os.WriteFile(name, []byte(strings.Repeat("a", tc.size)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(name, tc.mode); err != nil {
			t.Fatal(err)
		}
		got, err := readTaskRecord(root, tc.name)
		if tc.valid && (err != nil || len(got) != tc.size) || !tc.valid && !errors.Is(err, ErrProcessUnverified) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
