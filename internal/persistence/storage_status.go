package persistence

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// CheckTrafficStorage probes the database independently of the live tool.
func (r Runs) CheckTrafficStorage(ctx context.Context) error { return r.DB.PingContext(ctx) }

// StorageInterrupted classifies transport failures and unknown commits. It
// keeps conflicts and other definitive contract rejections off the outage path.
func StorageInterrupted(err error) bool {
	if errors.Is(err, ErrExecutionWriteUnknown) || errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var server *pgconn.PgError
	if errors.As(err, &server) {
		return strings.HasPrefix(server.Code, "08") || server.Code == "57P01" ||
			server.Code == "57P02" || server.Code == "57P03"
	}
	var network net.Error
	return errors.As(err, &network)
}
