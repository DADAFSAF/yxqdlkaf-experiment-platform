package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/runtime"
)

const releaseHeader = "X-Proving-Ground-Release"

// Only the release checker requests a process fingerprint. A fresh challenge
// prevents a cached readiness response from standing in for the live listener.
func releaseProof(id releaseIdentity, root, generation, challenge string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id.Binary+"\x00"+id.Catalog+"\x00"+root+"\x00"+generation+"\x00"+challenge)))
}

func releaseRoot(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func releaseReadiness(settings config.DatabaseSettings, ready http.HandlerFunc) http.HandlerFunc {
	root, rootErr := releaseRoot(settings.StateDir)
	identity := sync.OnceValues(processRelease)
	return func(w http.ResponseWriter, r *http.Request) {
		if nonce := r.Header.Get(releaseHeader); nonce != "" && len(nonce) <= 64 && rootErr == nil {
			if id, err := identity(); err == nil {
				w.Header().Set(releaseHeader, releaseProof(id, root, settings.Generation, nonce))
			}
		}
		ready(w, r)
	}
}

func verifyListener(ctx context.Context, endpoint string, store instance.IntakeStore, id releaseIdentity) error {
	root, err := releaseRoot(store.Root)
	if err != nil {
		return err
	}
	nonce := rand.Text()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/readyz", nil)
	if err != nil {
		return err
	}
	req.Header.Set(releaseHeader, nonce)
	// Use a single direct request. Never follow a redirect to another instance.
	t := http.Transport{DisableKeepAlives: true}
	res, err := t.RoundTrip(req)
	if err != nil {
		return fmt.Errorf("read release readiness: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("release listener not ready: HTTP %d", res.StatusCode)
	}
	return checkListenerResponse(ctx, res, releaseProof(id, root, store.Generation, nonce))
}

func checkListenerResponse(ctx context.Context, res *http.Response, expected string) error {
	proofs := res.Header.Values(releaseHeader)
	if len(proofs) != 1 || proofs[0] != expected {
		return errors.New("listener does not match accepted app, catalog or deployment")
	}
	var state struct {
		Status string
		Intake runtime.IntakeStatus
	}
	// An incomplete readiness document must not imply an idle runtime.
	state.Intake = runtime.IntakeStatus{AdmissionPending: true, RecoveryPending: true, Busy: true}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(raw) > 4096 || decodeDeploymentJSON(raw, &state) != nil || state.Status != "ready" ||
		!state.Intake.Paused || !state.Intake.PauseConfirmed || state.Intake.AdmissionPending ||
		state.Intake.RecoveryPending || state.Intake.Busy {
		return errors.New("release requires a confirmed pause and an idle, recovered runtime")
	}
	return ctx.Err()
}

func releaseCommand(manifest, accepted, dir string, port int, open bool, out io.Writer) error {
	id, err := checkedRelease(manifest)
	if err != nil {
		return err
	}
	if accepted == "" {
		if open {
			return errors.New("opening intake requires the accepted release record")
		}
		return json.NewEncoder(out).Encode(id)
	}
	var approved releaseIdentity
	if err = readReleaseFile(accepted, &approved); err != nil {
		return err
	}
	if approved != id {
		return errors.New("installed app or catalog differs from accepted release")
	}
	return verifyAcceptedRelease(id, dir, port, open, out)
}

func verifyAcceptedRelease(id releaseIdentity, dir string, port int, open bool, out io.Writer) error {
	settings, err := config.Database()
	if err != nil {
		return err
	}
	if settings.Isolated() || settings.URL == "" {
		return errors.New("release check requires a writable deployment")
	}
	store := instance.IntakeStore{Root: dir, Generation: settings.Generation}
	if port == config.ApplicationPort {
		port = settings.Port
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	state, err := store.VerifyPaused(open, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		return verifyListener(ctx, endpoint, store, id)
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		Release    releaseIdentity `json:"release"`
		Endpoint   string          `json:"endpoint"`
		Generation string          `json:"submission_generation"`
		Intake     string          `json:"intake"`
	}{id, endpoint, state.Generation, state.Intake})
}
