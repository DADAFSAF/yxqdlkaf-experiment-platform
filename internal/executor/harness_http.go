package executor

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// HarnessHTTP owns the HTTP calls to one deployment-registered Harness service.
type HarnessHTTP struct {
	read, write        *harness.Client
	starts             *StartPool
	inspections, stops chan struct{}
}

// NewHarnessHTTP initializes the pinned upstream Client without contacting the service.
func NewHarnessHTTP(settings config.HarnessSettings) (*HarnessHTTP, error) {
	start, _, _, err := settings.HTTPSlots.Limits()
	if err != nil {
		return nil, err
	}
	pool, err := NewStartPool(start)
	if err != nil {
		return nil, err
	}
	return NewHarnessHTTPWithPool(settings, pool)
}

// NewHarnessHTTPWithPool shares the configured ordinary capacity with grouped launches.
func NewHarnessHTTPWithPool(settings config.HarnessSettings, pool *StartPool) (*HarnessHTTP, error) {
	start, inspect, stop, err := settings.HTTPSlots.Limits()
	if err != nil || pool == nil || pool.capacity != start {
		return nil, errors.New("inconsistent Harness capacity")
	}
	cfg := harness.Config{BaseURL: settings.BaseURL, MaxAttempts: 1, Token: func(context.Context) (string, error) {
		file, err := os.Open(settings.TokenFile)
		if err != nil {
			return "", err
		}
		defer file.Close()
		body, err := io.ReadAll(io.LimitReader(file, 1025))
		if err != nil || len(body) > 1024 {
			return "", errors.New("Harness token file is unavailable or invalid")
		}
		return strings.TrimSpace(string(body)), nil
	}}
	read, err := harness.New(cfg)
	if err != nil {
		return nil, err
	}
	// A reused connection can replay a POST carrying Idempotency-Key even
	// with one SDK attempt. Keep pooling for reads and isolate every write.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	cfg.HTTPClient = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		Protocols:             protocols,
		DisableKeepAlives:     true,
		DialContext:           (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSHandshakeTimeout:   3 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}}
	write, err := harness.New(cfg)
	if err != nil {
		return nil, err
	}
	return &HarnessHTTP{read: read, write: write, starts: pool, inspections: make(chan struct{}, inspect), stops: make(chan struct{}, stop)}, nil
}

// Submit consumes the exact Runtime permit before a single remote submission.
func (h *HarnessHTTP) Submit(ctx context.Context, call contract.StartCall, input harness.SubmitRequest) (harness.Task, contract.Delivery, error) {
	if call.Permit == nil || call.Intent.ExternalKey == "" {
		return harness.Task{}, contract.NotDispatched, errors.New("Harness submission requires its original key and a live permit")
	}
	ctx, cancel := context.WithDeadline(ctx, call.Permit.Deadline())
	defer cancel()
	if g := call.Intent.SlotGroup; g != nil && g.Leader == call.Intent.StepKey {
		return harness.Task{}, contract.NotDispatched, errors.New("short HTTP call cannot own a persistent overlap group")
	}
	if _, err := h.starts.acquire(ctx, call); err != nil {
		return harness.Task{}, contract.NotDispatched, err
	}
	defer h.starts.release()
	id := call.Identity()
	if err := call.Permit.Check(ctx, id); err != nil {
		return harness.Task{}, contract.NotDispatched, err
	}
	if err := call.Permit.Claim(ctx, id); err != nil {
		return harness.Task{}, contract.NotDispatched, err
	}
	if boundary, ok := call.Permit.(contract.LaunchBoundary); ok {
		if err := boundary.LaunchAtBoundary(ctx, id, func() error { return nil }); err != nil {
			return harness.Task{}, contract.NotDispatched, err
		}
	}
	select {
	case <-call.Permit.Done():
		return harness.Task{}, contract.NotDispatched, errors.New("Harness submission withdrawn")
	case <-ctx.Done():
		return harness.Task{}, contract.NotDispatched, ctx.Err()
	default:
	}
	task, err := h.write.Submit(ctx, call.Intent.ExternalKey, input)
	if errors.Is(err, harness.ErrInvalidInput) {
		return harness.Task{}, contract.NotDispatched, err
	}
	if err != nil {
		return harness.Task{}, contract.DispatchUnknown, err
	}
	return task, contract.Dispatched, nil
}

// Get queries the original task ID through the registered service.
func (h *HarnessHTTP) Get(ctx context.Context, id string) (harness.Task, error) {
	return boundedControl(ctx, h.inspections, id, h.read.Get)
}

// Cancel requests cancellation once. Termination is checked separately with Get.
func (h *HarnessHTTP) Cancel(ctx context.Context, id string) (harness.Task, error) {
	return boundedControl(ctx, h.stops, id, h.write.Cancel)
}

func boundedControl(ctx context.Context, slots chan struct{}, id string, call func(context.Context, string) (harness.Task, error)) (harness.Task, error) {
	select {
	case <-ctx.Done():
		return harness.Task{}, ctx.Err()
	case slots <- struct{}{}:
	}
	defer func() { <-slots }()
	if err := ctx.Err(); err != nil {
		return harness.Task{}, err
	}
	return call(ctx, id)
}
