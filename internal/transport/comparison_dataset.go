package transport

import (
	"bytes"
	"context"
	"io"
	"os"
	"unicode/utf8"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/dataset"
)

// Validate complete object lines at publication. Keep the exact bytes so the
// producer digest and the physical row positions stay valid for later use.
func comparisonJSONL(ctx context.Context, src *os.File) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(src, capability.ComparisonInputMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > capability.ComparisonInputMaxBytes {
		return nil, artifact.ErrTooLarge
	}
	if !utf8.Valid(body) {
		return nil, artifact.ErrInvalidSample
	}
	count := 0
	for line := range bytes.SplitSeq(body, []byte("\n")) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(bytes.Trim(line, " \t\r\f\v")) == 0 {
			continue
		}
		count++
		if count > capability.ComparisonInputMaxRows || !dataset.ValidRow(line) {
			return nil, artifact.ErrInvalidSample
		}
	}
	if count == 0 {
		return nil, artifact.ErrInvalidSample
	}
	return body, nil
}
