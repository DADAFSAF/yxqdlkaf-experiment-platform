package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/integrations/python/mitmdump"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
)

func TestManagedMitmdumpPublishesSanitizedFlow(t *testing.T) {
	for _, limit := range []int64{100000, 1} {
		t.Run(strconv.FormatInt(limit, 10), func(t *testing.T) { verifyManagedCapture(t, limit) })
	}
}

func verifyManagedCapture(t *testing.T, limit int64) {
	mitmPath, cgroup := os.Getenv("PG_V3_TEST_MITMDUMP"), os.Getenv("PG_V3_TEST_CGROUP")
	if mitmPath == "" || cgroup == "" {
		t.Skip("requires a standalone mitmdump and delegated cgroup")
	}
	workspace := t.TempDir()
	if err := os.Chmod(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	pool, err := executor.NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	driver, err := executor.NewLocalProcesses(pool, workspace, cgroup, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	check := sha256.New()
	file, err := os.Open(mitmPath)
	if err != nil {
		t.Fatal(err)
	}
	size, err := io.Copy(check, file)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	toolSHA := hex.EncodeToString(check.Sum(nil))
	_, addonSHA, err := mitmdump.Recorder()
	if err != nil {
		t.Fatal(err)
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "private-cookie-marker")
		fmt.Fprint(w, "private-response-marker")
	}))
	defer target.Close()
	socket, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address, err := netip.ParseAddrPort(socket.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	socket.Close()
	deadline := time.Now().Add(22 * time.Second)
	intent := contract.OperationIntent{RunID: "run", StepKey: "record", AttemptID: "attempt", OperationID: "op", Action: contract.ActionStart, Deadline: deadline,
		Binding: []byte(fmt.Sprintf(`{"tool_artifact_sha256":%q,"support_artifact_sha256":%q}`, toolSHA, addonSHA)),
		Payload: []byte(fmt.Sprintf(`{"endpoint":%q,"duration_seconds":3,"max_bytes":%d}`, target.URL+"/health", limit))}
	process, err := NewProcess(driver, RecordingStrategy{Executable: mitmPath, ListenAddress: address,
		MaxExecutableBytes: size, MaxLogBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := process.Start(t.Context(), contract.StartCall{RequestID: "start", Intent: intent, Permit: livePermit{deadline: deadline, done: make(chan struct{})}})
	if err != nil || receipt.Delivery != contract.Dispatched {
		t.Fatalf("launch recorder: %+v %v", receipt, err)
	}
	ref := executor.ProcessRef{RunID: intent.RunID, AttemptID: intent.AttemptID, OperationID: intent.OperationID, Handle: receipt.Handle}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = driver.Stop(ctx, ref)
		_ = driver.ReleaseOutputs(ref)
	})
	client := &http.Client{Timeout: 500 * time.Millisecond}
	var got bool
	until := time.Now().Add(12 * time.Second)
	for !got && time.Now().Before(until) {
		if state, _ := driver.Inspect(ref); state.Exited {
			break
		}
		response, err := client.Get("http://" + address.String() + "/health")
		if err == nil {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			got = response.StatusCode == 200 && string(body) == "private-response-marker"
		}
		if !got {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !got {
		stdout, stderr, _, _ := driver.RawLogs(ref)
		t.Fatalf("did not capture upstream response: stdout=%s stderr=%s", stdout, stderr)
	}
	if other, err := client.Get("http://" + address.String() + "/different"); err == nil {
		other.Body.Close()
		if other.StatusCode != 403 {
			t.Fatalf("unregistered path status %s", strconv.Itoa(other.StatusCode))
		}
	}
	for time.Now().Before(deadline) {
		state, err := driver.Inspect(ref)
		if err != nil {
			t.Fatal(err)
		}
		if state.Reaped {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	index := &trustedCaptureIndex{}
	store, err := artifact.OpenLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	publisher, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	collector := RecordingCollector{Executor: driver, Artifacts: publisher}
	capture, err := collector.Collect(t.Context(), intent, ref)
	if limit == 1 {
		statusFile, readErr := driver.OpenOutput(t.Context(), ref, captureStatus)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var status captureSummary
		readErr = json.NewDecoder(statusFile).Decode(&status)
		statusFile.Close()
		if err == nil || readErr != nil || status.Reason != "size_limit" || status.Count != 0 || status.Size != 0 || index.record.Ref.Valid() {
			t.Fatalf("partial record was published or stop reason lost: %+v, %v, %+v, %v", capture, err, status, readErr)
		}
		if err := driver.ReleaseOutputs(ref); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		stdout, stderr, _, _ := driver.RawLogs(ref)
		t.Fatalf("collect: %v stdout=%s stderr=%s", err, stdout, stderr)
	}
	if capture.FlowCount != 1 || capture.StopReason != "duration_limit" || capture.Artifact.Identity.AttemptID != intent.AttemptID {
		t.Fatalf("incorrect collected result: %+v", capture)
	}
	reader, err := store.OpenVerified(t.Context(), capture.Artifact.Body)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || bytes.Contains(raw, []byte("private-cookie-marker")) || bytes.Contains(raw, []byte("private-response-marker")) ||
		!bytes.Contains(raw, []byte("/health")) || strings.Contains(string(raw), "/different") {
		t.Fatalf("unexpected sanitized flow (%d bytes): %v", len(raw), err)
	}
	if err := driver.ReleaseOutputs(ref); err != nil {
		t.Fatal(err)
	}
	verifyRecordedFlowReplay(t, driver, store, publisher, index, capture, mitmPath, toolSHA, size)
}

type trustedCaptureIndex struct{ record artifact.Record }

func (s *trustedCaptureIndex) Lookup(_ context.Context, identity artifact.PublicationIdentity) (artifact.Record, error) {
	if s.record.Ref.Valid() && s.record.Identity == identity {
		return s.record, nil
	}
	return artifact.Record{}, artifact.ErrNotIndexed
}
func (s *trustedCaptureIndex) Create(_ context.Context, record artifact.Record) (artifact.Record, error) {
	record.Ref = contract.Ref{ID: "local-flow", Version: "1"}
	s.record = record
	return record, nil
}

func verifyRecordedFlowReplay(t *testing.T, driver *executor.LocalProcesses, store *artifact.LocalStore, publisher *artifact.Publisher,
	index *trustedCaptureIndex, capture CaptureResult, executable string, toolSHA string, toolSize int64) {
	t.Helper()
	var redirected, replayed atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirect.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/replay-here" || r.Header.Get("Cookie") != "" {
			t.Errorf("unsafe replay scope: %s %s", r.Method, r.URL.Path)
		}
		replayed.Add(1)
		http.Redirect(w, r, redirect.URL+"/wrong-target", http.StatusFound)
	}))
	defer target.Close()

	_, addonSHA, err := mitmdump.Replay()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(14 * time.Second)
	intent := contract.OperationIntent{RunID: "replay-run", StepKey: "replay", AttemptID: "replay-attempt",
		OperationID: "replay-op", Action: contract.ActionStart, Deadline: deadline,
		Binding: []byte(fmt.Sprintf(`{"tool_artifact_sha256":%q,"support_artifact_sha256":%q}`, toolSHA, addonSHA)),
		Payload: []byte(fmt.Sprintf(`{"endpoint":%q,"sample":{"id":%q,"version":%q},"max_entries":5,"timeout_seconds":5,"max_sample_bytes":100000}`,
			target.URL+"/replay-here", capture.Artifact.Ref.ID, capture.Artifact.Ref.Version)),
	}
	publisherForRead, err := artifact.NewPublisher(store, index)
	if err != nil {
		t.Fatal(err)
	}
	ledger := &replayUseFixture{record: capture.Artifact}
	lifecycle, err := artifact.NewLifecycle(publisherForRead, ledger)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := NewProcess(driver, ReplayStrategy{Executable: executable, MaxExecutableBytes: toolSize, MaxLogBytes: 8192,
		Artifacts: lifecycle, Uses: ledger})
	if err != nil {
		t.Fatal(err)
	}
	start, err := replay.Start(t.Context(), contract.StartCall{RequestID: "replay", Intent: intent, Permit: livePermit{deadline: deadline, done: make(chan struct{})}})
	if err != nil || start.Delivery != contract.Dispatched {
		t.Fatalf("real replay failed to start: %+v, %v", start, err)
	}
	ref := executor.ProcessRef{RunID: intent.RunID, AttemptID: intent.AttemptID, OperationID: intent.OperationID, Handle: start.Handle}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = driver.Stop(ctx, ref)
		_ = driver.ReleaseOutputs(ref)
	})
	wait, cancel := context.WithDeadline(t.Context(), deadline.Add(time.Second))
	defer cancel()
	if err := driver.Wait(wait, ref); err != nil {
		t.Fatal(err)
	}
	output, summary, err := (ReplayCollector{Executor: driver, Artifacts: publisher}).Collect(t.Context(), intent, ref)
	if err != nil {
		stdout, stderr, _, _ := driver.RawLogs(ref)
		t.Fatalf("collect real replay: %v, stdout=%s, stderr=%s", err, stdout, stderr)
	}
	if len(summary.Entries) != 1 || summary.Entries[0].Status != 302 || summary.Entries[0].ExpectedStatus != 200 ||
		replayed.Load() != 1 || redirected.Load() != 0 || output.Identity.OutputSlot != "result" {
		t.Fatalf("unexpected replay scope or result: %+v, requests %d, redirects %d", summary, replayed.Load(), redirected.Load())
	}
	if err := driver.ReleaseOutputs(ref); err != nil {
		t.Fatal(err)
	}
}

type replayUseFixture struct {
	artifact.LifecycleIndex
	record artifact.Record
}

func (f *replayUseFixture) FindBoundUse(_ context.Context, use artifact.BoundUse) (artifact.LifecycleRecord, error) {
	if use.RunID != "replay-run" || use.AttemptID != "replay-attempt" || use.Slot != "sample" ||
		use.OperationID != "replay-op" || use.Ref != f.record.Ref {
		return artifact.LifecycleRecord{}, artifact.ErrUnavailable
	}
	record := f.record
	// An earlier durable use remains valid past admission expiry, while a
	// newly attempted read of the same artifact would be denied.
	record.Available = false
	record.ExpiredForNewUse = true
	return artifact.LifecycleRecord{Record: record, State: artifact.Available}, nil
}
