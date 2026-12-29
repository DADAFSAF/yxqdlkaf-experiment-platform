package executor

import (
	"bytes"
	"context"
	"io"
	"sync"
)

type executableReader struct {
	ctx    context.Context
	reader io.Reader
}

// Read checks cancellation before each executable copy chunk.
func (r executableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

type boundedOutput struct {
	mu        sync.Mutex
	bytes     []byte
	limit     int
	truncated bool
}

// Write accepts the entire chunk but retains only the configured prefix.
func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := min(len(p), b.limit-len(b.bytes))
	b.bytes = append(b.bytes, p[:n]...)
	b.truncated = b.truncated || n < len(p)
	return len(p), nil
}

func (b *boundedOutput) read() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.bytes), b.truncated
}
