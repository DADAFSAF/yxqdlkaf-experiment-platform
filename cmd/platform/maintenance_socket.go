package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func maintenancePath(state string) string {
	return filepath.Join(state, "deployment", "maintenance.sock")
}

// The caller holds the controller's instance lock. Only its private deployment
// directory is used for the socket, never the public API listener.
func startMaintenance(parent context.Context, maintenance *onlineMaintenance) (func(), error) {
	path := maintenancePath(maintenance.settings.StateDir)
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("maintenance requires a private deployment directory")
	}
	if info, err = os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("maintenance socket path is occupied")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	ctx, cancel := context.WithCancel(parent)
	server := http.Server{
		Handler: maintenance, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("maintenance socket stopped", "error", err)
		}
	}()
	return func() {
		cancel()
		// No artifact volume can close before the last protected copy drains.
		if err := server.Shutdown(context.Background()); err != nil {
			slog.Error("maintenance shutdown failed", "error", err)
		}
		<-done
	}, nil
}

func requestMaintenance(ctx context.Context, state, action string, limit time.Duration, out io.Writer) error {
	path := maintenancePath(state)
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, "unix", path)
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://deployment/"+action, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Maintenance-Timeout", limit.String())
	response, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		msg, err := io.ReadAll(io.LimitReader(response.Body, 1024))
		if err != nil {
			return err
		}
		return fmt.Errorf("maintenance returned %d: %s", response.StatusCode, msg)
	}
	const limitBytes = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, limitBytes+1))
	if err != nil {
		return err
	}
	if len(body) > limitBytes || !validMaintenanceReceipt(action, body) {
		return errors.New("maintenance result unconfirmed: invalid receipt")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	n, err := out.Write(body)
	if err == nil && n != len(body) {
		return io.ErrShortWrite
	}
	return err
}
