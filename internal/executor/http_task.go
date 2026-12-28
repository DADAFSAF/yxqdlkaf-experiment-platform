package executor

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ErrControlNotSent is returned only before a control request enters HTTP.
var ErrControlNotSent = errors.New("control did not enter HTTP transport")

// Resolve the secret only at the transport boundary. The binding stores its name.
func NewTaskHTTP(origin string, starts *StartPool, credentialEnv, instanceID string) (*BoundHTTP, error) {
	h, err := NewBoundHTTP(origin, starts)
	if err != nil {
		return nil, err
	}
	h.credentialEnv = credentialEnv
	h.instanceID = instanceID
	return h, nil
}

func (h *BoundHTTP) StartTask(ctx context.Context, c contract.StartCall, path string, body []byte) (contract.StartReceipt, ProxyResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return h.submitKey(ctx, c, path, body, func(ctx context.Context) error { return ctx.Err() }, nil, c.Intent.OperationID)
}

func (h *BoundHTTP) StopTask(ctx context.Context, c contract.ControlCall, method, path string) (ProxyResponse, error) {
	if c.Action != contract.ActionStop || c.Handle == "" || method != http.MethodDelete && method != http.MethodPost {
		return ProxyResponse{}, errors.New("invalid HTTP stop")
	}
	slots, err := controlCapacity(c, h.queries, h.stops)
	if err != nil {
		return ProxyResponse{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, c.Deadline)
	defer cancel()
	select {
	case <-ctx.Done():
		return ProxyResponse{}, errors.Join(ErrControlNotSent, ctx.Err())
	case slots <- struct{}{}:
		defer func() { <-slots }()
	}
	if err := ctx.Err(); err != nil {
		return ProxyResponse{}, errors.Join(ErrControlNotSent, err)
	}
	return h.request(ctx, method, path, "", nil)
}
