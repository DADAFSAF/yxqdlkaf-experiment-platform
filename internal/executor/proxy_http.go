package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/propagation"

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
	instanceID    string
	credentialEnv string
	origin        string
	postOrigin    string
	client        *http.Client
	starts        *StartPool
	queries       chan struct{}
	stops         chan struct{}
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
	u := contract.ParseHTTPEndpoint(origin)
	return u != nil && (u.EscapedPath() == "" || u.EscapedPath() == "/")
}

// NewOriginHTTP binds the Origin header to its registered
// endpoint. Never forward the browser origin or add it to unrelated proxy calls.
func NewOriginHTTP(origin string, starts *StartPool) (*BoundHTTP, error) {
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
	return &BoundHTTP{origin: strings.TrimSuffix(origin, "/"), starts: starts, queries: make(chan struct{}, 1), stops: make(chan struct{}, 1),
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
	return h.requestKey(ctx, method, path, query, body, "")
}

// CredentialAvailable never exports the credential to the planner.
func CredentialAvailable(name string) bool {
	return managementToken(name) != ""
}

func managementToken(name string) string {
	token := os.Getenv(name)
	for _, c := range token {
		if c <= 32 || c > 126 {
			return ""
		}
	}
	return token
}

// Do not pass through the raw URL or transport error to receipts.
var errManagementRequest = errors.New("management request failed")

func (h *BoundHTTP) requestKey(ctx context.Context, method, path, query string, body []byte, key string) (ProxyResponse, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#%") || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") {
		return ProxyResponse{}, errors.New("invalid management operation path")
	}
	req, err := http.NewRequestWithContext(ctx, method, h.origin+path, bytes.NewReader(body))
	if err != nil {
		return ProxyResponse{}, err
	}
	req.URL.RawQuery = query
	// Guarded task services must enforce the instance condition before side effects.
	var nonce string
	if h.instanceID != "" {
		nonce = rand.Text()
		req.Header.Set("If-Task-Instance", h.instanceID)
		req.Header.Set("X-Task-Nonce", nonce)
		req.Header.Set("Cache-Control", "no-store")
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(req.Header))
	if h.credentialEnv != "" {
		token := managementToken(h.credentialEnv)
		if token == "" {
			return ProxyResponse{}, contract.ErrCredentialUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if method == http.MethodPost && h.postOrigin != "" {
		req.Header.Set("Origin", h.postOrigin)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := h.client.Do(req)
	if err != nil {
		return ProxyResponse{}, errors.Join(errManagementRequest, ctx.Err())
	}
	defer response.Body.Close()
	// Management calls never request ranges. A fragment cannot prove task
	// ownership or release, even if it contains a complete JSON object.
	if response.StatusCode == http.StatusPartialContent || len(response.Header.Values("Content-Range")) != 0 {
		return ProxyResponse{}, errors.New("partial management response")
	}
	if h.instanceID != "" && (len(response.Header.Values("X-Task-Instance")) != 1 || response.Header.Get("X-Task-Instance") != h.instanceID || len(response.Header.Values("X-Task-Nonce")) != 1 || response.Header.Get("X-Task-Nonce") != nonce) {
		return ProxyResponse{}, errors.New("unverified task instance or stale response")
	}
	const maximum = 256 << 10
	raw, err := io.ReadAll(io.LimitReader(response.Body, maximum+1))
	if err != nil || len(raw) > maximum {
		return ProxyResponse{}, errors.Join(errors.New("invalid or oversized management response"), ctx.Err())
	}
	// Chunked responses expose trailers only at EOF. A late range or a
	// second identity must not turn partial or stale data into a receipt.
	if len(response.Trailer.Values("Content-Range")) != 0 {
		return ProxyResponse{}, errors.New("partial management response")
	}
	if h.instanceID != "" && (len(response.Trailer.Values("X-Task-Instance")) != 0 || len(response.Trailer.Values("X-Task-Nonce")) != 0) {
		return ProxyResponse{}, errors.New("ambiguous task response identity")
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
	return h.submitKey(ctx, call, path, body, verify, beforeSend, "")
}
func (h *BoundHTTP) submitKey(ctx context.Context, call contract.StartCall, path string, body []byte, verify, beforeSend func(context.Context) error, key string) (contract.StartReceipt, ProxyResponse, error) {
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
			var connected, entered atomic.Bool
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
				connected.Store(true)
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
			raw, err = h.requestKey(httptrace.WithClientTrace(ctx, trace), http.MethodPost, path, "", body, key)
			if !entered.Load() {
				if !connected.Load() && errors.Is(err, errManagementRequest) && ctx.Err() == nil {
					err = errors.Join(contract.ErrEngineUnavailable, err)
				}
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
func (h *ProxyHTTP) Control(ctx context.Context, call contract.ControlCall, path string, inspect func(ProxyRead) (bool, error)) (bool, ProxyResponse, error) {
	slots, err := controlCapacity(call, h.inspect, h.stop)
	if err != nil {
		return false, ProxyResponse{}, err
	}
	ctx, cancel := context.WithDeadline(ctx, call.Deadline)
	defer cancel()
	select {
	case <-ctx.Done():
		return false, ProxyResponse{}, errors.Join(ErrControlNotSent, ctx.Err())
	case slots <- struct{}{}:
	}
	defer func() { <-slots }()
	if err := ctx.Err(); err != nil {
		return false, ProxyResponse{}, errors.Join(ErrControlNotSent, err)
	}
	present, err := inspect(func(p string) (ProxyResponse, error) { return h.send(ctx, http.MethodGet, p, nil) })
	if err != nil || !present || call.Action == contract.ActionInspect {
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

// CollectWindow shares ordinary read capacity, never stop capacity.
func (h *BoundHTTP) CollectWindow(ctx context.Context, deadline time.Time, query url.Values) (ProxyResponse, error) {
	return h.query(ctx, h.queries, deadline, http.MethodGet, "/v1/request-count", query.Encode(), nil)
}

func (h *BoundHTTP) inspect(ctx context.Context, call contract.ControlCall, method, path, query string, body []byte) (ProxyResponse, error) {
	if call.Action != contract.ActionInspect || call.Handle == "" || call.Deadline.IsZero() {
		return ProxyResponse{}, errors.New("invalid management query")
	}
	slots, err := controlCapacity(call, h.queries, h.stops)
	if err != nil {
		return ProxyResponse{}, err
	}
	return h.query(ctx, slots, call.Deadline, method, path, query, body)
}
func (h *BoundHTTP) query(ctx context.Context, slots chan struct{}, deadline time.Time, method, path, query string, body []byte) (ProxyResponse, error) {
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return ProxyResponse{}, errors.Join(ErrControlNotSent, ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return ProxyResponse{}, errors.Join(ErrControlNotSent, err)
	}
	return h.request(ctx, method, path, query, body)
}
