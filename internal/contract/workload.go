package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"regexp"
)

// WorkloadTarget is deployment-owned. Socket points at a preconfigured
// Docker Engine or namespace-restricted Kubernetes API proxy on this node.
type WorkloadTarget struct {
	Mode      string `json:"mode"`
	Socket    string `json:"socket"`
	Image     string `json:"image"`
	Namespace string `json:"namespace,omitempty"`
	Node      string `json:"node,omitempty"`
}

var imagePin = regexp.MustCompile(`^[a-z0-9][a-z0-9./:_-]*@sha256:[0-9a-f]{64}$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func (w WorkloadTarget) Validate() error {
	if !path.IsAbs(w.Socket) || path.Clean(w.Socket) != w.Socket || !imagePin.MatchString(w.Image) {
		return errors.New("workload requires absolute engine socket and digest-pinned image")
	}
	if w.Mode == "docker" && w.Namespace == "" && w.Node == "" {
		return nil
	}
	if w.Mode == "k8s" && dnsLabel.MatchString(w.Namespace) && dnsLabel.MatchString(w.Node) {
		return nil
	}
	return errors.New("expected docker or k8s with namespace and local node")
}

func (w WorkloadTarget) Digest() string {
	b, _ := json.Marshal(w)
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}
