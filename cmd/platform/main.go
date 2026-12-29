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

func main() {
	var checkInstall common.Tool
	flag.Func("check-tool-install", "offline check: NAME DIRECTORY VERSION_OR_SHA256", func(name string) error {
		if name == "" || checkInstall != "" {
			return errors.New("specify exactly one tool")
		}
		checkInstall = common.Tool(name)
		return nil
	})
	port := flag.Int("port", 8095, "IPv4 loopback API port")
	dataDir := flag.String("data-dir", "./platform-data", "data directory for this service instance")
	intake := flag.String("intake", "", "deployment intake action: init, status, pause, open, begin-restore, review-restore, finish-restore")
	restoreFile := flag.String("restore-file", "", "JSON scope and evidence for a deployment restore")
	initialize := flag.Bool("initialize-db", false, "initialize or resume the V3 database while stopped with intake paused, then exit")
	printConsole := flag.Bool("print-console-nginx", false, "print the local Console nginx configuration and exit")
	backup := flag.String("backup", "", "create a maintenance recovery point in an existing directory")
	verify := flag.String("verify-backup", "", "verify a published recovery point directory")
	digest := flag.String("manifest-sha256", "", "expected backup manifest digest")
	backupTimeout := flag.Duration("backup-timeout", defaultMaintenanceTimeout, "overall backup, verification or cleanup time limit")
	online := flag.Bool("online-backup", false, "request a backup from the running controller")
	cleanup := flag.Bool("cleanup-expired", false, "request a sweep of expired artifacts from the running controller")
	releaseManifestPath := flag.String("release-manifest", "", "check this installed app against its Infra manifest and print its release identity")
	acceptedRelease := flag.String("accepted-release", "", "verify the paused listener against an independently accepted release identity")
	flag.Parse()
	var invalidFlag string
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "check-tool-install" {
			return // flag.Func validates its argument during parsing.
		}
		if f.Value.String() == "" || f.Name == "backup-timeout" && (*backupTimeout <= 0 || *backup == "" && *verify == "" && !*online && !*cleanup) {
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
	offline := *backup != "" || *verify != "" || *digest != ""
	if *releaseManifestPath != "" || *acceptedRelease != "" {
		if *releaseManifestPath == "" || offline || *online || *cleanup || *initialize || *printConsole || *restoreFile != "" ||
			(*intake != "" && (*intake != "open" || *acceptedRelease == "")) || flag.NArg() != 0 ||
			*port < 1 || *port > 65535 || strings.TrimSpace(*dataDir) == "" {
			slog.Error("release verification requires a manifest and only supports opening intake with an accepted release")
			os.Exit(2)
		}
		if err := releaseCommand(*releaseManifestPath, *acceptedRelease, *dataDir, *port, *intake == "open", os.Stdout); err != nil {
			slog.Error("release verification failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if offline || *online || *cleanup {
		mixed := (*online || *cleanup) && offline || *online && *cleanup
		if mixed || *intake != "" || *restoreFile != "" || *initialize || *printConsole || flag.NArg() != 0 {
			slog.Error("maintenance requires exactly one action")
			os.Exit(2)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		limited, cancel := context.WithTimeout(ctx, *backupTimeout)
		var err error
		switch {
		case *online:
			err = requestMaintenance(limited, *dataDir, "backup", *backupTimeout, os.Stdout)
		case *cleanup:
			err = requestMaintenance(limited, *dataDir, "cleanup", *backupTimeout, os.Stdout)
		default:
			err = backupCommand(limited, *dataDir, *backup, *verify, *digest)
		}
		cancel()
		stop()
		if err != nil {
			slog.Error("maintenance command failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if *intake != "" || *restoreFile != "" {
		if *intake == "open" && releaseBuild != "" {
			slog.Error("release builds require --release-manifest and --accepted-release to open intake")
			os.Exit(2)
		}
		if *initialize || *printConsole || flag.NArg() != 0 || strings.TrimSpace(*dataDir) == "" {
			slog.Error("intake action requires a data directory and cannot be combined with another command")
			os.Exit(2)
		}
		if err := manageIntake(*dataDir, *intake, *restoreFile); err != nil {
			slog.Error("deployment intake action failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if *printConsole {
		if *initialize || flag.NArg() != 0 {
			slog.Error("print-console-nginx cannot initialize the database or accept positional arguments")
			os.Exit(2)
		}
		if _, err := fmt.Fprint(os.Stdout, config.LocalConsoleNginx); err != nil {
			slog.Error("write local Console configuration", "error", err)
			os.Exit(1)
		}
		return
	}
	if *port < 1 || *port > 65535 || strings.TrimSpace(*dataDir) == "" {
		slog.Error("provide a valid port and data directory")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *port, *dataDir, *initialize); err != nil {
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
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("listen for platform API: %w", err)
	}
	defer listener.Close()

	server := &http.Server{
		Handler:           localAccess(handler, listener.Addr().String(), origin),
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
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
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(struct {
			Status string           `json:"status"`
			Code   common.ErrorCode `json:"code"`
		}{Status: "not_ready", Code: readinessCode})
	})
	return mux
}
