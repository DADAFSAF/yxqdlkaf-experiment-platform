package artifact

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
)

// ScanOrphans lists complete local bodies without an indexed owner. The shared
// write gate keeps body installation and index registration out of the scan.
// An index read failure prevents returning a usable orphan list.
func (l *Lifecycle) ScanOrphans(ctx context.Context) ([]string, error) {
	if err := l.enter(ctx); err != nil {
		return nil, err
	}
	defer l.leave()

	indexed, err := l.index.IndexedBodyKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("read indexed artifact ownership: %w", err)
	}
	entries, err := fs.ReadDir(l.publisher.bodies.root.FS(), objectsDir)
	if err != nil {
		return nil, fmt.Errorf("scan artifact bodies: %w", err)
	}
	orphans := make([]string, 0)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, body := strings.CutSuffix(entry.Name(), ".body")
		if body && isHex(key, 16) && entry.Type().IsRegular() && !indexed[key] && !l.publisher.unconfirmed[key] {
			orphans = append(orphans, key)
		}
	}
	return orphans, nil
}
