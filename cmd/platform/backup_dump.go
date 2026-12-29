package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Forward only the database connection to pg_dump. Keep credentials out of
// argv and avoid inheriting the controller's tool or deployment settings.
func dumpEnvironment(dsn string, cfg *pgx.ConnConfig) ([]string, error) {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") || u.Fragment != "" {
		return nil, errors.New("backup requires a PostgreSQL URL")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL backup options")
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "PGHOST=" + cfg.Host, "PGPORT=" + strconv.Itoa(int(cfg.Port)), "PGDATABASE=" + cfg.Database, "PGUSER=" + cfg.User}
	if cfg.Password != "" {
		env = append(env, "PGPASSWORD="+cfg.Password)
	}
	for _, key := range []string{"HOME", "SYSTEMROOT", "PGPASSFILE", "PGSSLMODE", "PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY", "PGSSLPASSWORD"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	for k, values := range query {
		if len(values) != 1 {
			return nil, errors.New("ambiguous PostgreSQL backup option")
		}
		switch k {
		case "gssencmode":
			if values[0] != "disable" {
				return nil, errUnsupportedGSSMode
			}
			env = append(env, "PGGSSENCMODE=disable")
		case "host", "port", "user", "password", "dbname", "search_path":
		case "sslmode", "sslrootcert", "sslcert", "sslkey", "sslpassword", "connect_timeout", "application_name", "passfile":
			env = append(env, "PG"+strings.ToUpper(k)+"="+values[0])
		default:
			return nil, errors.New("unsupported PostgreSQL backup option")
		}
	}
	return env, nil
}

func dumpDatabase(ctx context.Context, env []string, snapshot, schema, path string) (fileDigest, error) {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fileDigest{}, err
	}
	hash := sha256.New()
	pattern := "\"" + strings.ReplaceAll(schema, "\"", "\"\"") + "\""
	args := []string{"--no-password", "--format=custom", "--snapshot=" + snapshot}
	// Explicitly selecting public emits CREATE SCHEMA public, which conflicts
	// with the pre-existing public schema in an empty PostgreSQL database.
	if schema != "public" {
		args = append(args, "--strict-names", "--schema="+pattern)
	}
	cmd := exec.CommandContext(ctx, "pg_dump", args...)
	cmd.Env = env
	cmd.Stdout = io.MultiWriter(out, hash)
	err = cmd.Run()
	info, statErr := out.Stat()
	if err = errors.Join(err, statErr, out.Sync(), out.Close(), ctx.Err()); err != nil {
		return fileDigest{}, fmt.Errorf("pg_dump failed: %w", err)
	}
	if info.Size() == 0 {
		return fileDigest{}, errors.New("empty database dump")
	}
	return fileDigest{SizeBytes: info.Size(), SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}
