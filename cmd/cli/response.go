package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
)

// A failed dial cannot have reached the server. A broken connection after
// dispatch tells us nothing about the outcome of a write.
func (c call) transportError(req *http.Request, err error) error {
	if req.Method != http.MethodPost {
		return err
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return fmt.Errorf("request not sent: %w", err)
	}
	hint := "check the original operation before retrying"
	switch c.name {
	case "submit":
		hint = "recover with the original plan, --key and --retry-of (if supplied)"
	case "create", "copy", "revise":
		hint = "check scenario history before saving again"
	case "cancel", "reconcile", "reevaluate":
		hint = "check the same Run and keep the original key and request"
	}
	return fmt.Errorf("request outcome unconfirmed, %s: %w", hint, err)
}

func (c call) response(req *http.Request, res *http.Response, out io.Writer) error {
	status := res.StatusCode
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if status < 200 || status >= 300 {
		raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
		var problem struct{ Code string }
		if err != nil || len(raw) > 65536 || kind != "application/json" || json.Unmarshal(raw, &problem) != nil || problem.Code == "" {
			return c.transportError(req, fmt.Errorf("HTTP %d without a valid API error", status))
		}
		failure := fmt.Errorf("HTTP %d: %s", status, bytes.TrimSpace(raw))
		if status >= 500 && problem.Code != "run_intake_paused" && problem.Code != "run_recovery_in_progress" {
			return c.transportError(req, failure)
		}
		return failure
	}
	switch c.name {
	case "review-export":
		if status != http.StatusOK || kind != "text/markdown" || res.Header.Get("Content-Range") != "" {
			return errors.New("unexpected export response")
		}
		_, err := io.Copy(out, res.Body)
		return err
	}
	// Never publish a partial JSON receipt to a downstream command.
	if kind != "application/json" {
		return c.transportError(req, fmt.Errorf("HTTP %d: unexpected content type", status))
	}
	const limit = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return c.transportError(req, fmt.Errorf("HTTP %d: %w", status, err))
	}
	if len(raw) > limit || !c.validResponse(req, status, raw) {
		return c.transportError(req, fmt.Errorf("HTTP %d: invalid, mismatched or oversized %s response", status, c.name))
	}
	_, err = io.Copy(out, bytes.NewReader(raw))
	return err
}

type scenarioIdentity struct{ ID, Version string }

type scenarioWrite struct {
	From    scenarioIdentity
	Project string `json:"project_id"`
	FromRun string `json:"from_run_id"`
	Base    string `json:"base_version"`
}

type scenarioReceipt struct {
	Base          string `json:"base_version"`
	Configuration struct {
		Ref, From scenarioIdentity
		Project   string `json:"project_id"`
		FromRun   string `json:"from_run_id"`
	}
}

func (c call) validResponse(req *http.Request, status int, raw []byte) bool {
	switch c.name {
	case "scenario", "create", "revise", "copy":
		var saved scenarioReceipt
		if json.Unmarshal(raw, &saved) != nil {
			return false
		}
		ref := saved.Configuration.Ref
		sent := c.scenarioWrite
		if c.name != "scenario" && (sent.Project == "" || saved.Configuration.Project != sent.Project) {
			return false
		}
		switch c.name {
		case "copy", "create":
			if ref.Version != "v1" || saved.Base != "" || ref.ID == sent.From.ID ||
				saved.Configuration.From != sent.From || saved.Configuration.FromRun != sent.FromRun {
				return false
			}
		case "revise":
			// Copy lineage is inherited from the base, not submitted again.
			if sent.Base == "" || saved.Base != sent.Base || ref.Version == sent.Base || ref.Version == "v1" {
				return false
			}
		}
		return segment.MatchString(ref.ID) && segment.MatchString(ref.Version) &&
			(c.id == "" || ref.ID == c.id) && (c.version == "" || ref.Version == c.version) &&
			((c.name == "scenario" && status == 200) || (c.name != "scenario" && status == 201))
	case "compare":
		var pair struct{ Left, Right scenarioReceipt }
		if status != 200 || json.Unmarshal(raw, &pair) != nil {
			return false
		}
		q := req.URL.Query()
		left, right := pair.Left.Configuration.Ref, pair.Right.Configuration.Ref
		return left.ID == q.Get("left_id") && left.Version == q.Get("left_version") && right.ID == q.Get("right_id") && right.Version == q.Get("right_version")
	case "capability":
		var capability struct{ Metadata struct{ ID, Version string } }
		return status == 200 && json.Unmarshal(raw, &capability) == nil && capability.Metadata.ID == c.id && capability.Metadata.Version == c.version
	case "evaluations":
		var items []struct {
			Run   string `json:"run_id"`
			ID    string `json:"evaluation_id"`
			State string
		}
		if status != 200 || json.Unmarshal(raw, &items) != nil || items == nil {
			return false
		}
		for _, item := range items {
			if item.Run != c.id || item.ID == "" || item.State == "" {
				return false
			}
		}
		return true
	case "evidence":
		var evidence struct {
			Run string `json:"run_id"`
			ID  string `json:"evidence_id"`
		}
		return status == 200 && json.Unmarshal(raw, &evidence) == nil && evidence.Run == c.id && evidence.ID == c.evidenceID
	case "preview", "plan":
		plan, ok := decodeFrozenPlan(raw)
		return ok &&
			((c.name == "preview" && status == 201) || (c.name == "plan" && status == 200 && plan.ID == c.id))
	case "submit", "run", "cancel", "events", "reconcile", "reconciliation", "report", "reevaluate":
		return c.validRunResponse(req, status, raw)
	case "upload":
		var sample struct{ Ref struct{ ID, Version string } }
		requested := req.URL.Query().Get("file_id")
		if status != 201 || json.Unmarshal(raw, &sample) != nil || !segment.MatchString(sample.Ref.ID) || (requested != "" && sample.Ref.ID != requested) {
			return false
		}
		version, err := strconv.ParseInt(sample.Ref.Version, 10, 64)
		return err == nil && version > 0 && strconv.FormatInt(version, 10) == sample.Ref.Version
	case "review-save", "review":
		var review struct {
			ID      string `json:"retrospective_id"`
			Version string
		}
		return json.Unmarshal(raw, &review) == nil && review.ID != "" && review.Version != "" &&
			((c.name == "review-save" && status == 201) || (c.name == "review" && status == 200 && review.ID == c.id && review.Version == req.URL.Query().Get("version")))
	default:
		return status == http.StatusOK && json.Valid(raw)
	}
}

func (c call) validRunResponse(req *http.Request, status int, raw []byte) bool {
	var v struct {
		Run                    string `json:"run_id"`
		Plan                   string `json:"plan_id"`
		Request                string `json:"request_id"`
		Review                 string `json:"reconcile_id"`
		Operation              string `json:"operation_id"`
		Report                 string `json:"report_id"`
		Evaluation             string `json:"evaluation_id"`
		Stream                 string `json:"event_stream_version"`
		Events                 []struct{ Seq int64 }
		Next                   *int64 `json:"next_after_seq"`
		More                   *bool  `json:"has_more"`
		Status, State, Version string
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	if c.name == "events" {
		q := req.URL.Query()
		if status != 200 || v.Events == nil || v.Stream != q.Get("event_stream_version") || v.Next == nil || v.More == nil {
			return false
		}
		cursor, err := strconv.ParseInt(q.Get("after_seq"), 10, 64)
		if err != nil || cursor < 0 {
			return false
		}
		limit := 100
		if q.Has("limit") {
			limit, err = strconv.Atoi(q.Get("limit"))
		}
		if err != nil || limit < 1 || limit > 500 || len(v.Events) > limit || *v.More && len(v.Events) == 0 {
			return false
		}
		for _, event := range v.Events {
			if event.Seq <= cursor || event.Seq != cursor+1 {
				return false
			}
			cursor = event.Seq
		}
		return *v.Next == cursor
	}
	if !segment.MatchString(v.Run) || (c.id != "" && v.Run != c.id) {
		return false
	}
	terminal := v.Status == "completed" || v.Status == "failed" || v.Status == "cancelled"
	active := v.Status == "accepted" || v.Status == "running" || v.Status == "needs_review"
	switch c.name {
	case "submit":
		return status == 202 && (active || terminal) && v.Run != c.retryOf
	case "run":
		return status == 200 && (active || terminal) && v.Plan != "" && hexDigest.MatchString(v.Stream)
	case "cancel":
		return v.Request != "" && ((status == 200 && terminal) || (status == 202 && active))
	case "report":
		version := req.URL.Query().Get("version")
		if version == "" {
			version = "v1"
		}
		return status == 200 && v.Report == c.id+"-report" && v.Version == version
	case "reevaluate":
		return v.Evaluation != "" && v.State != "" && (status == 200 || status == 202)
	case "reconcile", "reconciliation":
		if !segment.MatchString(v.Review) || v.Operation == "" || v.State == "" {
			return false
		}
		if c.name == "reconciliation" {
			return status == 200 && v.Review == c.reviewID
		}
		return v.Operation == c.operation && ((status == 200 && v.State == "already_closed") ||
			(status == 202 && (v.State == "pending" || v.State == "confirmed" || v.State == "needs_review")))
	}
	return false
}
