package main

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/persistence"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var errUnsupportedGSSMode = errors.New("unsupported PostgreSQL GSS encryption mode")

// pgx treats the libpq-only gssencmode option as a server setting. Never
// silently downgrade a connection that requested encryption.
func parseDatabaseConfig(dsn string) (*pgx.ConnConfig, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return nil, errors.New("invalid PostgreSQL URL")
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil || len(query["gssencmode"]) > 1 {
			return nil, errors.New("invalid PostgreSQL connection options")
		}
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	if mode, present := cfg.RuntimeParams["gssencmode"]; present {
		if mode != "disable" {
			return nil, errUnsupportedGSSMode
		}
		delete(cfg.RuntimeParams, "gssencmode")
	}
	return cfg, nil
}

// Driver messages and server detail may contain credentials or tenant data.
func databaseFailureReason(err error) string {
	var server *pgconn.PgError
	var connection *pgconn.ConnectError
	switch {
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, persistence.ErrVerificationCopy):
		return "verification_copy"
	case errors.As(err, &server):
		return postgresFailureReason(server.Code)
	case errors.As(err, &connection):
		return "connection_failed"
	default:
		return "schema_validation_failed"
	}
}

func postgresFailureReason(code string) string {
	switch code {
	case "42501":
		return "permission_denied"
	case "28P01", "28000":
		return "authentication_failed"
	case "3D000":
		return "database_missing"
	case "42P01", "42703", "3F000":
		return "schema_mismatch"
	default:
		return "database_error"
	}
}
