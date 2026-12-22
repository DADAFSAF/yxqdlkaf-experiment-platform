package executor

import (
	"context"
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
	if err == nil || reply.Delivery != contract.NotDispatched || posts.Load() != 0 {
		t.Fatalf("withdrawn launch %+v, err=%v, posts=%d", reply, err, posts.Load())
	}
	select {
	case <-permit.withdrawn:
	default:
		t.Fatal("did not reach connection boundary")
	}
}
