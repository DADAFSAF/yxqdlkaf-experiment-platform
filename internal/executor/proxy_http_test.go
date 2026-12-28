package executor

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type proxyPermit struct {
	harnessTestPermit
	withdrawn chan struct{}
}

func (p proxyPermit) Done() <-chan struct{} { return p.withdrawn }
func (p proxyPermit) LaunchAtBoundary(_ context.Context, _ contract.StartIdentity, start func() error) error {
	return start()
}

func TestProxyFailureBoundary(t *testing.T) {
	for _, before := range []bool{true, false} {
		var requests atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			// Terminate an accepted connection without an HTTP reply.
			panic(http.ErrAbortHandler)
		}))
		defer server.Close()
		pool, err := NewStartPool(1)
		if err != nil {
			t.Fatal(err)
		}
		client, err := NewProxyHTTP(server.URL, pool)
		if err != nil {
			t.Fatal(err)
		}
		if before {
			client.client.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("offline test")}
			}
		}
		permit := proxyPermit{harnessTestPermit{time.Now().Add(3 * time.Second)}, make(chan struct{})}
		reply, _, err := client.Start(t.Context(), contract.StartCall{Permit: permit}, "/create", []byte("{}"), func(ProxyRead) error { return nil })
		if err == nil || before != errors.Is(err, contract.ErrEngineUnavailable) {
			t.Fatalf("before=%t: wrong classification %v", before, err)
		}
		if before && (reply.Delivery != contract.NotDispatched || requests.Load() != 0) || !before && (reply.Delivery != contract.DispatchUnknown || requests.Load() != 1) {
			t.Fatalf("before=%t: %v, requests=%d", before, reply.Delivery, requests.Load())
		}
	}
}

func TestProxyWithdrawalDuringDial(t *testing.T) {
	var posts atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { posts.Add(1) }))
	defer s.Close()
	pool, err := NewStartPool(1)
	if err != nil {
		t.Fatal(err)
	}
	transport, err := NewProxyHTTP(s.URL, pool)
	if err != nil {
		t.Fatal(err)
	}
	permit := proxyPermit{harnessTestPermit{time.Now().Add(2 * time.Second)}, make(chan struct{})}
	transport.client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		close(permit.withdrawn)
		return conn, err
	}
	reply, _, err := transport.Start(t.Context(), contract.StartCall{Permit: permit}, "/create", []byte("{}"), func(ProxyRead) error { return nil })
	if err == nil || errors.Is(err, contract.ErrEngineUnavailable) || reply.Delivery != contract.NotDispatched || posts.Load() != 0 {
		t.Fatalf("withdrawn launch %+v, err=%v, posts=%d", reply, err, posts.Load())
	}
	select {
	case <-permit.withdrawn:
	default:
		t.Fatal("did not reach connection boundary")
	}
}
