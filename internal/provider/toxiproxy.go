package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/executor"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/planner"
)

// Toxiproxy owns one registered, exclusive latency route. It never creates,
// resets or deletes a proxy, nor accepts a control URL from a scenario.
type Toxiproxy struct {
	http                 *executor.ProxyHTTP
	binding              planner.ExecutionBinding
	route                capability.ProxyRoute
	control              config.ProxyControl
	maxDelay, maxSeconds int64
}

func NewToxiproxy(t config.LatencyTarget, binding planner.ExecutionBinding, starts *executor.StartPool) (*Toxiproxy, error) {
	if t.Control == nil || t.ProxyName == "" || strings.ContainsAny(t.ProxyName, "/?#%") || t.Direction != "downstream" ||
		binding.HandleScope != "proxy-rule" || binding.ProviderImplementation.ID != capability.ToxiproxyImplementation ||
		binding.ExecutorImplementation.ID != capability.ProxyExecutor || binding.ContractDigest == "" {
		return nil, errors.New("invalid proxy deployment binding")
	}
	for _, addr := range []string{t.Control.Listen, t.Control.Upstream} {
		host, port, err := net.SplitHostPort(addr)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || e != nil || n == 0 {
			return nil, errors.New("invalid registered proxy address")
		}
	}
	channel, err := executor.NewProxyHTTP(t.Control.BaseURL, starts)
	if err != nil {
		return nil, err
	}
	ref := func(r config.Registration) contract.Ref { return contract.Ref{ID: r.ID, Version: r.Revision} }
	route := capability.ProxyRoute{Instance: ref(t.Instance), ResetScope: ref(t.ResetScope), ProxyName: t.ProxyName, Direction: t.Direction, ToolVersion: t.ToolVersion}
	return &Toxiproxy{http: channel, binding: binding, route: route, control: *t.Control, maxDelay: t.MaxLatencyMS, maxSeconds: t.MaxDurationSeconds}, nil
}

type proxyToxic struct {
	Name       string           `json:"name"`
	Type       string           `json:"type"`
	Stream     string           `json:"stream"`
	Toxicity   float64          `json:"toxicity"`
	Attributes map[string]int64 `json:"attributes"`
}

func (p *Toxiproxy) rule(c contract.ExecutionCall, raw json.RawMessage, handle string, ms int64) (proxyToxic, error) {
	var binding planner.ExecutionBinding
	if json.Unmarshal(raw, &binding) != nil || !reflect.DeepEqual(binding, p.binding) ||
		c.Provider != binding.ProviderImplementation || c.Executor != binding.ExecutorImplementation || c.BindingDigest != binding.ContractDigest ||
		ms < 1 || ms > p.maxDelay || handle != capability.LatencyRule(c, ms) {
		return proxyToxic{}, errors.New("proxy binding or original rule mismatch")
	}
	return proxyToxic{Name: handle, Type: "latency", Stream: p.route.Direction, Toxicity: 1, Attributes: map[string]int64{"latency": ms, "jitter": 0}}, nil
}

func (p *Toxiproxy) path() string { return "/proxies/" + p.route.ProxyName }

// A 404 is ambiguous. Absence requires a complete rule list on the matching
// data route. Any competing rule makes the intervention non-exclusive.
func (p *Toxiproxy) inspect(read executor.ProxyRead, want proxyToxic) (bool, error) {
	var version struct{ Version string }
	var proxy struct {
		Name, Listen, Upstream string
		Enabled                bool
		Toxics                 []proxyToxic
	}
	for _, item := range []struct {
		path string
		dest any
	}{{"/version", &version}, {p.path(), &proxy}} {
		raw, err := read(item.path)
		if err != nil {
			return false, err
		}
		if raw.Status != http.StatusOK || json.Unmarshal(raw.Body, item.dest) != nil {
			return false, fmt.Errorf("unverified proxy observation (HTTP %d)", raw.Status)
		}
	}
	if version.Version != p.route.ToolVersion || proxy.Name != p.route.ProxyName || proxy.Listen != p.control.Listen ||
		proxy.Upstream != p.control.Upstream || !proxy.Enabled || proxy.Toxics == nil {
		return false, errors.New("unverified proxy route or incomplete rule list")
	}
	if len(proxy.Toxics) == 0 {
		return false, nil
	}
	if len(proxy.Toxics) != 1 || !reflect.DeepEqual(proxy.Toxics[0], want) {
		return false, errors.New("unexpected proxy rule or attributes")
	}
	return true, nil
}

func (p *Toxiproxy) Start(ctx context.Context, c contract.StartCall) (contract.StartReceipt, error) {
	op := c.Intent
	rejected := contract.StartReceipt{RunID: op.RunID, AttemptID: op.AttemptID, OperationID: op.OperationID, RequestID: c.RequestID, ObservedAt: time.Now().UTC(), Delivery: contract.NotDispatched}
	var intent capability.LatencyIntent
	if json.Unmarshal(op.Payload, &intent) != nil || intent.Route != p.route || intent.DurationSeconds < 1 || intent.DurationSeconds > p.maxSeconds {
		return rejected, errors.New("invalid frozen latency intent")
	}
	want, err := p.rule(c.ExecutionCall(), op.Binding, op.ExternalKey, intent.LatencyMS)
	if err != nil {
		return rejected, err
	}
	body, err := json.Marshal(want)
	if err != nil {
		return rejected, err
	}
	receipt, raw, err := p.http.Start(ctx, c, p.path()+"/toxics", body, func(read executor.ProxyRead) error {
		present, err := p.inspect(read, want)
		if present {
			return errors.New("original proxy rule already exists")
		}
		return err
	})
	if err != nil || receipt.Delivery == contract.NotDispatched {
		return receipt, err
	}
	var got proxyToxic
	if raw.Status != http.StatusOK || json.Unmarshal(raw.Body, &got) != nil || !reflect.DeepEqual(got, want) {
		return receipt, fmt.Errorf("unconfirmed proxy creation (HTTP %d)", raw.Status)
	}
	receipt.Handle, receipt.Delivery = want.Name, contract.Dispatched
	return receipt, nil
}

func (p *Toxiproxy) Control(ctx context.Context, c contract.ControlCall) (receipt contract.ControlReceipt, err error) {
	receipt = contract.ControlReceipt{RequestID: c.RequestID, RunID: c.RunID, AttemptID: c.AttemptID, OperationID: c.OperationID, Action: c.Action, Delivery: contract.NotDispatched}
	defer func() { receipt.ObservedAt = time.Now().UTC() }()
	delay, _, _ := strings.Cut(strings.TrimPrefix(c.Handle, "pg-"), "-")
	ms, _ := strconv.ParseInt(delay, 10, 64)
	want, err := p.rule(c.ExecutionCall(), c.Binding, c.Handle, ms)
	if err != nil {
		return receipt, err
	}
	receipt.Delivery = contract.DispatchUnknown
	present, raw, err := p.http.Control(ctx, c.Action, c.Deadline, p.path()+"/toxics/"+want.Name, func(read executor.ProxyRead) (bool, error) {
		matched, e := p.inspect(read, want)
		if e == nil && matched {
			at := time.Now().UTC()
			receipt.Snapshot = &contract.OperationSnapshot{ProxyRuleMatchedAt: &at}
		}
		return matched, e
	})
	if err != nil {
		return receipt, err
	}
	status := capability.ProxyRuleAbsent
	if present {
		status = capability.ProxyRulePresent
		if c.Action == contract.ActionStop {
			if raw.Status != http.StatusNoContent {
				return receipt, fmt.Errorf("unconfirmed proxy deletion (HTTP %d)", raw.Status)
			}
			status = capability.ProxyDeleteAccepted
		}
	}
	receipt.Delivery = contract.Dispatched
	if receipt.Snapshot == nil {
		receipt.Snapshot = &contract.OperationSnapshot{}
	}
	receipt.Snapshot.RemoteStatus = status
	return receipt, nil
}
