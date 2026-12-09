package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/experiment"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/fault"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/httpapi"
)

func main() {
	port := flag.Int("port", 8095, "IPv4 loopback API port")
	dataDir := flag.String("data-dir", "./platform-data", "data directory for this service instance")
	flag.Parse()
	token := os.Getenv("EXPERIMENT_PLATFORM_TOKEN")
	if token != "" && (len(token) < 32 || strings.ContainsAny(token, " \t\n\r")) {
		slog.Error("EXPERIMENT_PLATFORM_TOKEN must contain at least 32 non-whitespace characters when configured")
		os.Exit(2)
	}
	if *port < 1 || *port > 65535 || strings.TrimSpace(*dataDir) == "" {
		slog.Error("provide a valid port and data directory")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *port, *dataDir, token); err != nil {
		slog.Error("experiment platform stopped", "error", err)
		os.Exit(1)
	}
}

// 故障实验 API 仅监听本机回环地址。
func run(ctx context.Context, port int, dataDir, token string) error {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("listen for fault API: %w", err)
	}
	defer listener.Close()

	fixture, err := fault.Listen()
	if err != nil {
		return err
	}
	defer fixture.Close()
	service, err := experiment.Open(ctx, filepath.Join(dataDir, "runs"), fixture)
	if err != nil {
		return err
	}

	server := &http.Server{
		Handler:           httpapi.Handler(service, token),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
	}
	serving := make(chan error, 1)
	go func() { serving <- server.Serve(listener) }()
	slog.Info("experiment platform listening", "address", listener.Addr())

	var serveErr error
	select {
	case serveErr = <-serving:
	case <-ctx.Done():
	}
	// Allow cleanup to finish after the signal context has been canceled.
	shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	serviceErr := service.Close(shutdown)
	shutdownErr := server.Shutdown(shutdown)
	return errors.Join(serveErr, serviceErr, shutdownErr)
}
