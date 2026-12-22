package contract

import (
	"encoding/json"
	"time"
)

const MiddlewareProvider = "infra-middleware"

// MiddlewareIdentity is supplied by the original operation ledger, never
// inferred from a recent deployment or a machine name.
type MiddlewareIdentity struct {
	Requests     json.RawMessage
	PlanDigest   string
	Kind         string
	RequestKey   string
	Handle       string
	PreflightID  string
	PreflightKey string
	Instances    []string
	Expires      time.Time
	Decision     string
}
