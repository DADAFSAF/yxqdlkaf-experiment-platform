package executor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ProxyHTTP runs bounded calls against a single deployment origin. A stop
// cannot be trapped behind the creation request it is intended to undo.
type ProxyHTTP struct {
	*BoundHTTP
	inspect, stop chan struct{}
}

// BoundHTTP submits a single POST after a connection-time permit check.
type BoundHTTP struct {
	origin     string
	postOrigin string
	client     *http.Client
	starts     *StartPool
	queries    chan struct{}
}

// NewProxyHTTP never inherits a workstation proxy, redirects or automatic
// retries on recycled connections. The caller supplies the shared start pool.
func NewProxyHTTP(origin string, starts *StartPool) (*ProxyHTTP, error) {
	h, err := NewBoundHTTP(origin, starts)
	if err != nil {
		return nil, err
	}
	return &ProxyHTTP{BoundHTTP: h, inspect: make(chan struct{}, 1), stop: make(chan struct{}, 1)}, nil
}

// ValidManagementOrigin verifies a controller address without connecting.
func ValidManagementOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.Path != "" && u.Path != "/" || strings.ContainsAny(origin, "?#") {
		return false
	}
	return true
}

// NewInfraHTTP binds the Origin required by the Infra console to its registered
// endpoint. Never forward the browser origin or add it to unrelated proxy calls.
func NewInfraHTTP(origin string, starts *StartPool) (*BoundHTTP, error) {
	h, err := NewBoundHTTP(origin, starts)
	if err != nil {
		return nil, err
	}
	h.postOrigin = h.origin
	return h, nil
}

// NewBoundHTTP disables redirects, connection reuse and inherited proxies.
func NewBoundHTTP(origin string, starts *StartPool) (*BoundHTTP, error) {
	if starts == nil || !ValidManagementOrigin(origin) {
		return nil, errors.New("invalid management origin")
	}
	return &BoundHTTP{origin: strings.TrimSuffix(origin, "/"), starts: starts, queries: make(chan struct{}, 1),
		client: &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// ProxyResponse is raw transport data. Only the provider interprets it.
type ProxyResponse struct {
	Status int
	Body   []byte
}

func (h *BoundHTTP) send(ctx context.Context, method, path string, body []byte) (ProxyResponse, error) {
	return h.request(ctx, method, path, "", body)
}
func (h *BoundHTTP) request(ctx context.Context, method, path, query string, body []byte) (ProxyResponse, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%") || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") {
		return ProxyResponse{}, errors.New("invalid management operation path")
	}
	req, err := http.NewRequestWithContext(ctx, method, h.origin+path, bytes.NewReader(body))
	if err != nil {
		return ProxyResponse{}, err
	}
	req.URL.RawQuery = query
	if method == http.MethodPost && h.postOrigin != "" {
		req.Header.Set("Origin", h.postOrigin)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := h.client.Do(req)
	if err != nil {
		return ProxyResponse{}, errors.Join(errors.New("management request failed"), ctx.Err())
	}
	defer response.Body.Close()
	const maximum = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil || len(raw) > maximum {
		return ProxyResponse{}, errors.New("invalid or oversized management response")
	}
	return ProxyResponse{response.StatusCode, raw}, nil
}

// ProxyRead is restricted to the inspection part of a prepared call.
type ProxyRead func(path string) (ProxyResponse, error)

// Start checks the original route inside the start pool before claiming the
// permit. The HTTP response is returned unchanged for provider translation.
func (h *ProxyHTTP) Start(ctx context.Context, call contract.StartCall, path string, body []byte, verify func(ProxyRead) error) (contract.StartReceipt, ProxyResponse, error) {
	return h.Submit(ctx, call, path, body, func(ctx context.Context) error {
		return verify(func(path string) (ProxyResponse, error) { return h.send(ctx, http.MethodGet, path, nil) })
	})
}

// Submit reserves capacity before preparation. Only a provider can interpret
// the returned HTTP response as a confirmed acceptance.
func (h *BoundHTTP) Submit(ctx context.Context, call contract.StartCall, path string, body []byte, verify func(context.Context) error) (contract.StartReceipt, ProxyResponse, error) {
	return h.SubmitChecked(ctx, call, path, body, verify, nil)
}

// SubmitChecked can revalidate a persisted binding after a slow connection,
// before entering the permit's critical section.
func (h *BoundHTTP) SubmitChecked(ctx context.Context, call contract.StartCall, path string, body []byte, verify, beforeSend func(context.Context) error) (contract.StartReceipt, ProxyResponse, error) {
	var raw ProxyResponse
	receipt, err := h.starts.Start(ctx, call, func(ctx context.Context) (PreparedLaunch, error) {
		if err := verify(ctx); err != nil {
			return nil, err
		}
		return func(ctx context.Context) (LaunchResult, error) {
			boundary, ok := call.Permit.(contract.LaunchBoundary)
			rejected := LaunchResult{Delivery: contract.NotDispatched}
			if !ok {
				return rejected, errors.New("HTTP launch requires live boundary")
			}
			// Connect first. A slow dial or TLS handshake must not let a stale
			// launch permit cross the send boundary. Connections are never reused.
			var entered atomic.Bool
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
				if beforeSend != nil && beforeSend(ctx) != nil {
					_ = info.Conn.Close()
					return
				}
				err := boundary.LaunchAtBoundary(ctx, call.Identity(), func() error {
					select {
					case <-call.Permit.Done():
						return errors.New("HTTP launch withdrawn")
					default:
						entered.Store(true)
						return nil
					}
				})
				if err != nil {
					_ = info.Conn.Close()
				}
			}}
			var err error
			raw, err = h.send(httptrace.WithClientTrace(ctx, trace), http.MethodPost, path, body)
			if !entered.Load() {
				return rejected, errors.Join(errors.New("HTTP launch did not cross send boundary"), err)
			}
			// An HTTP response by itself cannot prove creation.
			return LaunchResult{Delivery: contract.DispatchUnknown}, err
		}, nil
	})
	return receipt, raw, err
}

// Control checks the original route and performs at most one delete on the
// stop channel. No launch permit is required for cleanup after cancellation.
func (h *ProxyHTTP) Control(ctx context.Context, action contract.Action, deadline time.Time, path string, inspect func(ProxyRead) (bool, error)) (bool, ProxyResponse, error) {
	slots := h.inspect
	if action == contract.ActionStop {
		slots = h.stop
	} else if action != contract.ActionInspect {
		return false, ProxyResponse{}, errors.New("unsupported proxy control")
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	select {
	case <-ctx.Done():
		return false, ProxyResponse{}, ctx.Err()
	case slots <- struct{}{}:
	}
	defer func() { <-slots }()
	present, err := inspect(func(p string) (ProxyResponse, error) { return h.send(ctx, http.MethodGet, p, nil) })
	if err != nil || !present || action == contract.ActionInspect {
		return present, ProxyResponse{}, err
	}
	raw, err := h.send(ctx, http.MethodDelete, path, nil)
	return true, raw, err
}

// InspectPost runs a read-only provider query with independent bounded
// capacity. Queueing and reading the response consume the same deadline.
func (h *BoundHTTP) InspectPost(ctx context.Context, call contract.ControlCall, path string, body []byte) (ProxyResponse, error) {
	return h.inspect(ctx, call, http.MethodPost, path, "", body)
}

// InspectGet uses the same bounded control lane without replaying a submission.
func (h *BoundHTTP) InspectGet(ctx context.Context, call contract.ControlCall, path string, query url.Values) (ProxyResponse, error) {
	return h.inspect(ctx, call, http.MethodGet, path, query.Encode(), nil)
}
func (h *BoundHTTP) inspect(ctx context.Context, call contract.ControlCall, method, path, query string, body []byte) (ProxyResponse, error) {
	if call.Action != contract.ActionInspect || call.Handle == "" || call.Deadline.IsZero() {
		return ProxyResponse{}, errors.New("invalid management query")
	}
	ctx, cancel := context.WithDeadline(ctx, call.Deadline)
	defer cancel()
	select {
	case h.queries <- struct{}{}:
		defer func() { <-h.queries }()
	case <-ctx.Done():
		return ProxyResponse{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return ProxyResponse{}, err
	}
	return h.request(ctx, method, path, query, body)
}
