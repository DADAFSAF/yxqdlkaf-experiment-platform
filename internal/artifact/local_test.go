package artifact

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPublicationAndVerifiedRead(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	first, err := store.Publish(t.Context(), strings.NewReader("first"), 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Publish(t.Context(), strings.NewReader("second"), 6, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.Key == second.Key || first.SizeBytes != 5 || first.SHA256 != "a7937b64b8caa58f03721bb6bacf5c78cb235febe0e70b1b84cd99541461a08e" {
		t.Fatalf("wrong first body or duplicate key: %+v / %+v", first, second)
	}
	reopened := openTestStore(t, root)
	for _, tc := range []struct {
		body Body
		want string
	}{{first, "first"}, {second, "second"}} {
		content, err := reopened.OpenVerified(t.Context(), tc.body)
		if err != nil {
			t.Fatal(err)
		}
		got, readErr := io.ReadAll(content)
		if err := errors.Join(readErr, content.Close()); err != nil || string(got) != tc.want {
			t.Fatalf("read %q, want %q, err %v", got, tc.want, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, bodyPath(first.Key)), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.OpenVerified(t.Context(), first); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("same-size corrupted body: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, bodyPath(first.Key)), []byte("fir"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.OpenVerified(t.Context(), first); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("truncated body: %v", err)
	}
	if err := os.Remove(filepath.Join(root, bodyPath(first.Key))); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.OpenVerified(t.Context(), first); !errors.Is(err, ErrBodyMissing) {
		t.Fatalf("missing body: %v", err)
	}
	first.Key = "../escape"
	if _, err := reopened.OpenVerified(t.Context(), first); !errors.Is(err, ErrInvalidBody) {
		t.Fatalf("escaped reference: %v", err)
	}
}

func TestRejectedPublicationLeavesNoBody(t *testing.T) {
	root := t.TempDir()
	store := openTestStore(t, root)
	interrupted := errors.New("upload stream closed mid-body")
	canceled, cancel := context.WithCancel(t.Context())
	for _, tc := range []struct {
		name     string
		ctx      context.Context
		body     io.Reader
		limit    int64
		expected *Integrity
		want     error
	}{
		{name: "byte limit", ctx: t.Context(), body: strings.NewReader("long"), limit: 3, want: ErrTooLarge},
		{name: "digest mismatch", ctx: t.Context(), body: strings.NewReader("good"), limit: 4,
			expected: &Integrity{SizeBytes: 4, SHA256: strings.Repeat("a", 64)}, want: ErrIntegrity},
		{name: "stream read interrupted", ctx: t.Context(), body: io.MultiReader(strings.NewReader("partial"), errorReader{interrupted}),
			limit: 64, want: interrupted},
		{name: "canceled while writing", ctx: canceled, body: abortReader{cancel}, limit: 64, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := store.Publish(tc.ctx, tc.body, tc.limit, tc.expected)
			if !errors.Is(err, tc.want) || body != (Body{}) {
				t.Fatalf("body %+v, error %v, want %v", body, err, tc.want)
			}
			entries, err := os.ReadDir(filepath.Join(root, objectsDir))
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed publication left files %v: %v", entries, err)
			}
		})
	}
}

func openTestStore(t *testing.T, root string) *LocalStore {
	t.Helper()
	store, err := OpenLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

type abortReader struct{ cancel context.CancelFunc }

func (r abortReader) Read(buf []byte) (int, error) {
	r.cancel()
	return copy(buf, "partial"), nil
}
