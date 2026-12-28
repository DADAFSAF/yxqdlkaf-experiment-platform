package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

type observationLedger interface {
	RecordCollection(context.Context, contract.CollectCall) error
	FinishCollection(context.Context, contract.CollectCall, contract.CollectReceipt) error
}
type observationRouter interface {
	Collect(context.Context, contract.CollectCall) (contract.CollectReceipt, error)
}

// CollectWindow records an independent read. Each closed window has its own request and receipt. A lost read is never
// substituted with the measured tool's counters or submitted a second time.
func (d RecordedDispatch) CollectWindow(ctx context.Context, b contract.ObservationBinding, w contract.LoadObservation) error {
	return d.readCounter(ctx, b, w, false)
}

func (d RecordedDispatch) readCounter(ctx context.Context, b contract.ObservationBinding, w contract.LoadObservation, requireTraffic bool) error {
	ledger, ok := d.Ledger.(observationLedger)
	router, canRead := d.Router.(observationRouter)
	if !ok || !canRead {
		return errLoadObservation
	}
	o := w.Origin
	read, cancel := context.WithTimeout(ctx, time.Duration(b.BudgetMS)*time.Millisecond)
	defer cancel()
	deadline, _ := read.Deadline()
	c := contract.CollectCall{Action: contract.ActionCollect, ID: recordingID(), Request: recordingID(), Binding: b, Run: o.RunID, Step: o.StepKey, Attempt: o.AttemptID, Original: o.OperationID, Start: w.Start.UTC(), End: w.End.UTC(), Deadline: deadline.UTC()}
	if err := ledger.RecordCollection(read, c); err != nil {
		return errors.Join(errLoadObservation, err)
	}
	receipt, err := router.Collect(read, c)
	result := contract.CollectReceipt{ID: c.ID, Request: c.Request}
	switch {
	case read.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		result.Gap = "observation_timeout_or_cancelled"
	case err != nil || !receipt.Read:
		result.Gap = "observation_unavailable"
	case receipt.ID != c.ID || receipt.Request != c.Request || receipt.Gap != "" || receipt.Observation == nil || !receipt.Observation.Matches(c):
		result.Read = true
		result.Gap = "observation_identity_mismatch"
	default:
		result = receipt
	}
	// A cancelled read still needs a durable gap. Bound the final write separately.
	finish := ctx
	if result.Gap != "" {
		var done context.CancelFunc
		finish, done = context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer done()
	}
	if err = ledger.FinishCollection(finish, c, result); err != nil {
		return errors.Join(errLoadObservation, err)
	}
	// A valid zero is evidence, but cannot prove traffic for an intervention.
	if result.Gap != "" || requireTraffic && *result.Observation.Count == 0 {
		return errLoadObservation
	}
	return nil
}
