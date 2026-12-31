package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/config"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/instance"
)

const defaultMaintenanceTimeout = 30 * time.Minute

type commandOptions struct {
	port                int
	dataDir             string
	intake              string
	restoreFile         string
	initialize          bool
	printConsole        bool
	backup              string
	verify              string
	digest              string
	backupTimeout       time.Duration
	online              bool
	cleanup             bool
	releaseManifestPath string
	acceptedRelease     string
	portSet             bool
}

func main() {
	var checkInstall common.Tool
	flag.Func("check-tool-install", "offline check: NAME DIRECTORY VERSION_OR_SHA256", func(name string) error {
		if name == "" || checkInstall != "" {
			return errors.New("specify exactly one tool")
		}
		checkInstall = common.Tool(name)
		return nil
	})
	var opts commandOptions
	flag.IntVar(&opts.port, "port", 8095, "IPv4 loopback API port")
	flag.StringVar(&opts.dataDir, "data-dir", "./platform-data", "data directory for this service instance")
	flag.StringVar(&opts.intake, "intake", "", "deployment intake action: init, status, pause, open, begin-restore, review-restore, finish-restore")
	flag.StringVar(&opts.restoreFile, "restore-file", "", "JSON scope and evidence for a deployment restore")
	flag.BoolVar(&opts.initialize, "initialize-db", false, "initialize or resume the V3 database while stopped with intake paused, then exit")
	flag.BoolVar(&opts.printConsole, "print-console-nginx", false, "print the local Console nginx configuration and exit")
	flag.StringVar(&opts.backup, "backup", "", "create a maintenance recovery point in an existing directory")
	flag.StringVar(&opts.verify, "verify-backup", "", "verify a published recovery point directory")
	flag.StringVar(&opts.digest, "manifest-sha256", "", "expected backup manifest digest")
	flag.DurationVar(&opts.backupTimeout, "backup-timeout", defaultMaintenanceTimeout, "overall backup, verification or cleanup time limit")
	flag.BoolVar(&opts.online, "online-backup", false, "request a backup from the running controller")
	flag.BoolVar(&opts.cleanup, "cleanup-expired", false, "request a sweep of expired artifacts from the running controller")
	flag.StringVar(&opts.releaseManifestPath, "release-manifest", "", "check this installed app against its Infra manifest and print its release identity")
	flag.StringVar(&opts.acceptedRelease, "accepted-release", "", "verify the paused listener against an independently accepted release identity")
	flag.Parse()
	var invalidFlag string

	flag.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			opts.portSet = true
		}
		if f.Name == "check-tool-install" {
			return // flag.Func validates its argument during parsing.
		}
		if f.Value.String() == "" || f.Name == "backup-timeout" && (opts.backupTimeout <= 0 || opts.backup == "" && opts.verify == "" && !opts.online && !opts.cleanup) {
			invalidFlag = f.Name
		}
	})
	if invalidFlag != "" {
		slog.Error("invalid command option", "flag", invalidFlag)
		os.Exit(2)
	}
	if checkInstall != "" {
		if flag.NFlag() != 1 || flag.NArg() != 2 {
			slog.Error("use -check-tool-install NAME DIRECTORY VERSION_OR_SHA256 without other options")
			os.Exit(2)
		}
		result, err := checkToolInstall(checkInstall, flag.Arg(0), flag.Arg(1))
		if err != nil {
			slog.Error("tool installation blocked", "error", err)
			os.Exit(1)
		}
		fmt.Println(result)
		return
	}
	if !opts.portSet {
		opts.port = config.ApplicationPort
	}
	opts.dispatch()
}

func (opts commandOptions) dispatch() {
	offline := opts.backup != "" || opts.verify != "" || opts.digest != ""
	if opts.releaseManifestPath != "" || opts.acceptedRelease != "" {
		if opts.releaseManifestPath == "" || offline || opts.online || opts.cleanup || opts.initialize || opts.printConsole || opts.restoreFile != "" ||
			(opts.intake != "" && (opts.intake != "open" || opts.acceptedRelease == "")) || flag.NArg() != 0 ||
			opts.portSet && (opts.port < 1 || opts.port > 65535) || strings.TrimSpace(opts.dataDir) == "" {
			slog.Error("release verification requires a manifest and only supports opening intake with an accepted release")
			os.Exit(2)
		}
		if err := releaseCommand(opts.releaseManifestPath, opts.acceptedRelease, opts.dataDir, opts.port, opts.intake == "open", os.Stdout); err != nil {
			slog.Error("release verification failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if offline || opts.online || opts.cleanup {
		opts.maintenance(offline)
		return
	}
	opts.start()
}

func (opts commandOptions) maintenance(offline bool) {

	mixed := (opts.online || opts.cleanup) && offline || opts.online && opts.cleanup
	if mixed || opts.intake != "" || opts.restoreFile != "" || opts.initialize || opts.printConsole || flag.NArg() != 0 {
		slog.Error("maintenance requires exactly one action")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	limited, cancel := context.WithTimeout(ctx, opts.backupTimeout)
	var err error
	switch {
	case opts.online:
		err = requestMaintenance(limited, opts.dataDir, "backup", opts.backupTimeout, os.Stdout)
	case opts.cleanup:
		err = requestMaintenance(limited, opts.dataDir, "cleanup", opts.backupTimeout, os.Stdout)
	default:
		err = backupCommand(limited, opts.dataDir, opts.backup, opts.verify, opts.digest)
	}
	cancel()
	stop()
	if err != nil {
		slog.Error("maintenance command failed", "error", err)
		os.Exit(1)
	}
	return
}
func (opts commandOptions) start() {
	if opts.intake != "" || opts.restoreFile != "" {
		if opts.intake == "open" && releaseBuild != "" {
			slog.Error("release builds require --release-manifest and --accepted-release to open intake")
			os.Exit(2)
		}
		if opts.initialize || opts.printConsole || flag.NArg() != 0 || strings.TrimSpace(opts.dataDir) == "" {
			slog.Error("intake action requires a data directory and cannot be combined with another command")
			os.Exit(2)
		}
		if err := manageIntake(opts.dataDir, opts.intake, opts.restoreFile); err != nil {
			slog.Error("deployment intake action failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if opts.printConsole {
		if opts.initialize || flag.NArg() != 0 {
			slog.Error("print-console-nginx cannot initialize the database or accept positional arguments")
			os.Exit(2)
		}
		if opts.portSet && opts.port < 1 {
			slog.Error("invalid API port")
			os.Exit(2)
		}
		proxy, err := config.ConsoleProxy(opts.port)
		if err != nil {
			slog.Error("cannot configure local Console", "error", err)
			os.Exit(2)
		}
		if _, err := fmt.Fprint(os.Stdout, proxy); err != nil {
			slog.Error("write local Console configuration", "error", err)
			os.Exit(1)
		}
		return
	}
	if opts.portSet && (opts.port < 1 || opts.port > 65535) || strings.TrimSpace(opts.dataDir) == "" {
		slog.Error("provide a valid port and data directory")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, opts.port, opts.dataDir, opts.initialize); err != nil {
		slog.Error("experiment platform stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, port int, dataDir string, initialize bool) error {
	origin := os.Getenv("PROVING_GROUND_CONSOLE_ORIGIN")
	if err := checkConsoleOrigin(origin); err != nil {
		return err
	}
	lock, err := instance.TryLock(dataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	return runLocked(ctx, port, dataDir, initialize, origin)
}

func runLocked(ctx context.Context, port int, dataDir string, initialize bool, origin string) error {
	settings, err := config.Database()
	if err != nil {
		return err
	}
	settings.StateDir = dataDir
	if initialize && !settings.Isolated() && settings.URL != "" {
		// Acquire in the same order as stopped backups. Keep both locks through
		// migration, commit verification and connection shutdown.
		decision, err := (instance.IntakeStore{Root: dataDir, Generation: settings.Generation}).LockPaused()
		if err != nil {
			return fmt.Errorf("database initialization blocked: %w", err)
		}
		defer decision.Close()
	}
	// Reserve the actual socket before recovery can consume a first-start grant.
	// Serve only after setup succeeds. Offline initialization needs no listener.
	var listener net.Listener
	if !initialize {
		if port == config.ApplicationPort {
			port = settings.Port
		}
		listener, err = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return fmt.Errorf("listen for platform API: %w", err)
		}
		defer listener.Close()
	}
	return serveConfigured(ctx, settings, initialize, listener, origin)
}
func serveConfigured(ctx context.Context, settings config.DatabaseSettings, initialize bool, listener net.Listener, origin string) error {
	handler, db, err := configureService(ctx, settings, initialize)
	if db != nil {
		defer db.Close()
	}
	if err != nil {
		return err
	}
	if owned, ok := handler.(interface{ Shutdown() }); ok {
		defer owned.Shutdown()
	}
	if initialize {
		return nil
	}
	return servePlatform(ctx, listener, handler, origin, time.Duration(settings.HTTPTimeoutSeconds)*time.Second)
}

func servePlatform(ctx context.Context, listener net.Listener, handler http.Handler, origin string, timeout time.Duration) error {
	server := &http.Server{
		Handler:           localAccess(handler, listener.Addr().String(), origin),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       timeout,
		WriteTimeout:      timeout,
		IdleTimeout:       30 * time.Second,
	}
	serving := make(chan error, 1)
	go func() { serving <- server.Serve(listener) }()
	slog.Info("experiment platform listening", "address", listener.Addr())

	select {
	case err := <-serving:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func platformHandler() http.Handler {
	return probeMux(common.CodeV3NotInitialized)
}

func probeMux(readinessCode common.ErrorCode) *http.ServeMux {
	return serviceProbes(readinessCode, nil)
}

func serviceProbes(readinessCode common.ErrorCode, ready http.HandlerFunc) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"status":"ok"}`)
	})
	if ready != nil {
		mux.HandleFunc("GET /readyz", ready)
		return mux
	}
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(struct {
			Status string           `json:"status"`
			Code   common.ErrorCode `json:"code"`
		}{Status: "not_ready", Code: readinessCode})
	})
	return mux
}
