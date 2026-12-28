package artifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// BodyExpectation reserves a key even for versions no longer readable.
type BodyExpectation struct {
	Ref       contract.Ref
	State     Availability
	SizeBytes int64
}

// Inventory is diagnostic only. Never infer a deletion or publish an
// unregistered body from a directory listing.
type Inventory struct {
	Orphans          []string
	Missing, Corrupt []contract.Ref
}

// ScanInventory compares one index snapshot with the owning volume. Share
// the publication gate so a just-installed body cannot be reported mid-write.
// Hashing stays on the verified read path, outside the startup budget.
func (l *Lifecycle) ScanInventory(ctx context.Context) (Inventory, error) {
	if err := l.enter(ctx); err != nil {
		return Inventory{}, err
	}
	defer l.leave()
	indexed, err := l.index.IndexedBodyKeys(ctx)
	if err != nil {
		return Inventory{}, fmt.Errorf("read indexed artifact ownership: %w", err)
	}
	dir, err := l.publisher.bodies.root.Open(objectsDir)
	if err != nil {
		return Inventory{}, fmt.Errorf("open artifact directory: %w", err)
	}
	defer dir.Close()
	return l.scanIndexedBodies(ctx, dir, indexed)
}

func (l *Lifecycle) scanIndexedBodies(ctx context.Context, dir *os.File, indexed map[string]BodyExpectation) (Inventory, error) {
	uncertain := make(map[string]bool, len(l.publisher.unconfirmed))
	for _, record := range l.publisher.unconfirmed {
		uncertain[record.Body.Key] = true
	}
	var result Inventory
	for {
		if err := ctx.Err(); err != nil {
			return Inventory{}, err
		}
		entries, err := dir.ReadDir(256)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Inventory{}, fmt.Errorf("scan artifact bodies: %w", err)
		}
		if err := inspectInventoryEntries(entries, indexed, uncertain, &result); err != nil {
			return Inventory{}, err
		}
	}
	for _, expected := range indexed {
		if expected.State == Available {
			result.Missing = append(result.Missing, expected.Ref)
		}
	}
	if err := ctx.Err(); err != nil {
		return Inventory{}, err
	}
	return result, nil
}

func inspectInventoryEntries(entries []fs.DirEntry, indexed map[string]BodyExpectation, uncertain map[string]bool, result *Inventory) error {
	for _, entry := range entries {
		key, body := strings.CutSuffix(entry.Name(), ".body")
		if !body || !isHex(key, 16) {
			continue
		}
		expected, found := indexed[key]
		if !found {
			if entry.Type().IsRegular() && !uncertain[key] {
				result.Orphans = append(result.Orphans, key)
			}
			continue
		}
		delete(indexed, key)
		if expected.State != Available {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect artifact entry: %w", err)
		}
		if !info.Mode().IsRegular() || info.Size() != expected.SizeBytes {
			result.Corrupt = append(result.Corrupt, expected.Ref)
		}
	}
	return nil
}
