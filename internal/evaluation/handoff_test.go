package evaluation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type blockedEvaluation struct {
	Repository
	started           chan struct{}
	resume            chan struct{}
	begins, publishes atomic.Int32
}

func (r *blockedEvaluation) PendingEvaluations(context.Context, int) ([]string, error) {
	return []string{"ev"}, nil
}
func (r *blockedEvaluation) Begin(ctx context.Context, id string, _ int) (Job, bool, error) {
	if r.begins.Add(1) == 1 {
		close(r.started)
		select {
		case <-r.resume:
		case <-ctx.Done():
			return Job{}, false, ctx.Err()
		}
	}
	return Job{ID: id, RunID: "run", Rule: HTTPTaskRule, FixedInputs: []byte(`{"run_status":"completed"}`)}, true, nil
}
func (r *blockedEvaluation) Publish(context.Context, Job, Result) error {
	r.publishes.Add(1)
	return nil
}

func TestConcurrentEvaluationHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	repo := &blockedEvaluation{started: make(chan struct{}), resume: make(chan struct{})}
	w := Worker{Repository: repo, Artifacts: testBodyReader{}}
	done := make(chan error, 1)
	go func() { done <- w.Sweep(ctx) }()
	select {
	case <-repo.started:
	case <-ctx.Done():
		t.Fatal("worker never claimed job")
	}
	err := w.Sweep(ctx)
	close(repo.resume)
	if first := <-done; err != nil || first != nil || repo.begins.Load() != 1 || repo.publishes.Load() != 1 {
		t.Fatalf("first=%v second=%v attempts=%d publications=%d", first, err, repo.begins.Load(), repo.publishes.Load())
	}
}

func TestFrozenInputCannotDeclareVerification(t *testing.T) {
	ref := Evidence{ID: "proof", File: contract.Ref{ID: "sample", Version: "1"}}
	for _, pin := range []EvidenceResult{
		{Evidence: ref, Status: "verified"},
		{Evidence: ref, Status: "available", BindingMissing: true},
	} {
		fixed, err := json.Marshal(Result{RunStatus: "completed", FlowCount: 1, ThroughSeq: 1, Pinned: []EvidenceResult{pin}})
		if err != nil {
			t.Fatal(err)
		}
		worker := Worker{Artifacts: testBodyReader{}}
		_, err = worker.compute(t.Context(), Job{Rule: RecordingRule, FixedInputs: fixed, EvidenceIDs: []string{ref.ID}})
		if err == nil {
			t.Errorf("invalid admission state %q could verify a file", pin.Status)
		}
	}
}

func TestFrozenEvidenceCannotFollowReplacement(t *testing.T) {
	repo := new(testEvidenceRepository)
	pinned := Evidence{ID: "fixed-evidence", File: contract.Ref{ID: "recording", Version: "2"}}
	input := Result{RunStatus: "completed", FlowCount: 1, Pinned: []EvidenceResult{{Evidence: pinned, Status: "available"}}}
	fixed, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: "ev", RunID: "run", Rule: RecordingRule, FixedInputs: fixed, EvidenceIDs: []string{pinned.ID}}
	w := Worker{Repository: repo, Artifacts: testBodyReader{err: errors.New("wrong association must not be opened")}}
	result, err := w.compute(t.Context(), job)
	if err != nil || len(result.Evidence) != 1 || result.Evidence[0].Evidence != pinned || result.Evidence[0].Status != "missing" || result.Dimensions[1].Status != "unverified" {
		t.Fatalf("replacement was used: %+v %v", result, err)
	}
	input.ThroughSeq = 12
	job.FixedInputs, err = json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	w.Artifacts = testBodyReader{err: artifact.ErrNotIndexed}
	result, err = w.compute(t.Context(), job)
	if err != nil || len(result.Evidence) != 1 || result.Evidence[0].Status != "missing" || result.Evidence[0].Evidence != pinned {
		t.Fatalf("missing version lost: %+v %v", result, err)
	}
}

type timeoutEvaluation struct {
	testEvidenceRepository
	failures int
}

func (*timeoutEvaluation) PendingEvaluations(context.Context, int) ([]string, error) {
	return []string{"ev", "next"}, nil
}
func (*timeoutEvaluation) Begin(_ context.Context, id string, _ int) (Job, bool, error) {
	return Job{ID: id, RunID: "run", Rule: RecordingRule, FixedInputs: []byte(`{"run_status":"completed","flow_count":1}`), EvidenceIDs: []string{"fixed-evidence"}}, true, nil
}
func (r *timeoutEvaluation) RecordFailure(ctx context.Context, id, code string, max int) error {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 2*time.Second || ctx.Err() != nil || id != "ev" || code != "evaluation_input_unavailable" || max != MaxAttempts {
		return errors.New("invalid failure write")
	}
	r.failures++
	return nil
}
func (*timeoutEvaluation) Open(ctx context.Context, _ contract.Ref) (io.ReadCloser, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestEvidenceTimeoutPreservesDiagnostic(t *testing.T) {
	r := new(timeoutEvaluation)
	w := Worker{Repository: r, Artifacts: r}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := w.Sweep(ctx); !errors.Is(err, context.DeadlineExceeded) || r.failures != 1 || r.reads != 1 {
		t.Fatalf("failures=%d reads=%d err=%v", r.failures, r.reads, err)
	}
}

type publicationHandoff struct {
	Repository
	completed                   bool
	begins, publishes, failures int
}

func (p *publicationHandoff) PendingEvaluations(context.Context, int) ([]string, error) {
	if p.completed {
		return nil, nil
	}
	return []string{"first", "second"}, nil
}

func (p *publicationHandoff) Begin(ctx context.Context, id string, _ int) (Job, bool, error) {
	p.begins++
	if id == "first" {
		time.Sleep(9 * time.Second)
	}
	return Job{ID: id, RunID: "same-run", Rule: HTTPTaskRule, FixedInputs: []byte(`{"run_status":"completed"}`)}, true, ctx.Err()
}

func (p *publicationHandoff) Publish(ctx context.Context, job Job, _ Result) error {
	p.publishes++
	if job.ID == "first" {
		return nil
	}
	time.Sleep(2 * time.Second)
	if err := ctx.Err(); err != nil {
		return err
	}
	p.completed = true
	return io.ErrUnexpectedEOF
}

func (p *publicationHandoff) RecordFailure(ctx context.Context, id, code string, limit int) error {
	if ctx.Err() != nil || id != "second" || code != "evaluation_publication_failed" || limit != MaxAttempts {
		return errors.New("incorrect publication diagnostic")
	}
	p.failures++
	return nil
}

func TestEvaluationHandoffSeparatesDeadlinesAndLostPublish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		repo := new(publicationHandoff)
		w := Worker{Repository: repo, Artifacts: testBodyReader{}}
		if err := w.Sweep(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		// A new worker only receives durably pending identities.
		restarted := Worker{Repository: repo, Artifacts: testBodyReader{}}
		if err := restarted.Sweep(t.Context()); err != nil {
			t.Fatal(err)
		}
		if repo.begins != 2 || repo.publishes != 2 || repo.failures != 1 || !repo.completed {
			t.Fatalf("unexpected attempts or publication: %+v", repo)
		}
	})
}
