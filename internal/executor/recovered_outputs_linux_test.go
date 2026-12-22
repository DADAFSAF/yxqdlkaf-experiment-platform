package executor

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveredOutputs(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p := &LocalProcesses{workspace: t.TempDir(), cgroups: t.TempDir()}
	ref := ProcessRef{RunID: "run", AttemptID: "attempt", OperationID: "operation", Handle: "pg-" + strings.Repeat("f", 32)}
	group := filepath.Join(p.cgroups, ref.Handle)
	work := filepath.Join(p.workspace, ref.Handle)
	dir := filepath.Join(work, "outputs")
	check(os.Mkdir(group, 0700))
	check(os.MkdirAll(dir, 0700))
	root, err := os.OpenRoot(group)
	check(err)
	defer root.Close()
	const name = "result.json"
	events := filepath.Join(group, "cgroup.events")
	check(os.WriteFile(events, []byte("populated 0\n"), 0600))
	check(os.WriteFile(filepath.Join(dir, name), []byte("verified"), 0600))
	check(persistProcessOwner(ref, &preparedProcess{work: work, group: root, outputs: map[string]bool{name: true, "link": true}}))
	reader := RecoveredOutputs{Processes: p}
	blocked := func(r ProcessRef, name string) {
		t.Helper()
		f, err := reader.OpenOutput(t.Context(), r, name)
		if err == nil {
			f.Close()
			t.Fatal("unverified output was readable")
		}
	}
	f, err := reader.OpenOutput(t.Context(), ref, name)
	check(err)
	data, err := io.ReadAll(f)
	check(err)
	check(f.Close())
	if string(data) != "verified" {
		t.Fatal("wrong body")
	}
	other := ref
	other.OperationID = "different"
	blocked(other, name)
	check(os.WriteFile(filepath.Join(dir, "extra"), []byte("extra"), 0600))
	blocked(ref, "extra")
	check(os.Symlink(name, filepath.Join(dir, "link")))
	blocked(ref, "link")
	check(os.WriteFile(events, []byte("populated 1\n"), 0600))
	blocked(ref, name)
	check(os.WriteFile(events, []byte("populated 0\n"), 0600))
	check(os.Rename(dir, dir+"-old"))
	check(os.Mkdir(dir, 0700))
	check(os.WriteFile(filepath.Join(dir, name), data, 0600))
	blocked(ref, name)
	check(os.Rename(work, work+"-old"))
	check(os.Mkdir(work, 0700))
	marker, err := os.ReadFile(filepath.Join(work+"-old", processOwnerFile))
	check(err)
	check(os.WriteFile(filepath.Join(work, processOwnerFile), marker, 0600))
	if g, err := p.openOriginalGroup(ref); err == nil {
		g.Close()
		t.Fatal("copied marker accepted for replacement workspace")
	}
	// Legacy markers can identify the original group for cleanup only.
	owner, err := groupOwner(ref, root)
	check(err)
	legacy, err := json.Marshal(owner)
	check(err)
	check(os.WriteFile(filepath.Join(work, processOwnerFile), legacy, 0600))
	g, err := p.openOriginalGroup(ref)
	check(err)
	check(g.Close())
	blocked(ref, name)
}
