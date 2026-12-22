package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"runtime/debug"
	"time"

	catalogfiles "github.com/DADAFSAF/yxqdlkaf-experiment-platform/catalog"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/bootstrap"
)

// scripts/package_release.py sets this only on the Linux deployment app.
var releaseBuild string

const releaseProject = "yxqdlkaf-experiment-platform"

// releaseIdentity is the part of the accepted candidate that must survive
// promotion. Environment-specific paths and credentials do not travel with it.
type releaseIdentity struct {
	Project      string `json:"project"`
	Source       string `json:"source_commit"`
	Architecture string `json:"architecture"`
	Binary       string `json:"sha256"`
	Catalog      string `json:"catalog_sha256"`
}

type releaseManifest struct {
	Schema     string                            `json:"schema_version"`
	Project    string                            `json:"project"`
	Deployment string                            `json:"deployment_type"`
	Sources    map[string]string                 `json:"sources"`
	BuiltAt    time.Time                         `json:"built_at"`
	Target     struct{ OS, Architecture string } `json:"target"`
	Runtime    struct {
		Linkage, Entrypoint string
		Changes             string `json:"data_changes"`
	} `json:"runtime"`
	Binary string `json:"sha256"`
}

func (m releaseManifest) matches(id releaseIdentity) bool {
	return m.Schema == "release-manifest/1" && m.Project == id.Project &&
		m.Deployment == "systemd_binary" && !m.BuiltAt.IsZero() &&
		len(m.Sources) == 1 && m.Sources["experiment"] == id.Source &&
		m.Target.OS == "linux" && m.Target.Architecture == id.Architecture &&
		m.Runtime.Linkage == "static" && m.Runtime.Entrypoint == "app" &&
		m.Runtime.Changes == "none" && m.Binary == id.Binary
}

func readReleaseFile(path string, dst any) error {
	const limit = 64 << 10
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return errors.New("invalid release record")
	}
	dec := json.NewDecoder(io.LimitReader(f, limit+1))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF || dec.InputOffset() > limit {
		return errors.New("invalid release JSON")
	}
	return nil
}

// The path and content digest of each embedded file are framed separately.
// WalkDir provides lexical order independent of the source filesystem.
func catalogSHA(source fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%x\n", name, sha256.Sum256(raw))
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func processRelease() (releaseIdentity, error) {
	var id releaseIdentity
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	info, ok := debug.ReadBuildInfo()
	if !ok || releaseBuild != "infra" || runtime.GOOS != "linux" || arch == "" {
		return id, errors.New("release requires a supported Linux build")
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	revision := settings["vcs.revision"]
	if settings["vcs"] != "git" || len(revision) != 40 || settings["vcs.modified"] != "false" || settings["CGO_ENABLED"] != "0" {
		return id, errors.New("release requires a clean, versioned static Go build")
	}
	// The installation path may now point at a replacement. Always read the
	// executable mapped by this process, including after an atomic upgrade.
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		return id, err
	}
	defer exe.Close()
	h := sha256.New()
	if _, err = io.Copy(h, exe); err != nil {
		return id, err
	}
	digest, err := catalogSHA(catalogfiles.Declarations)
	if err != nil {
		return id, err
	}
	return releaseIdentity{Project: releaseProject, Source: revision, Architecture: arch, Binary: hex.EncodeToString(h.Sum(nil)), Catalog: digest}, nil
}

func checkedRelease(path string) (releaseIdentity, error) {
	var manifest releaseManifest
	if err := readReleaseFile(path, &manifest); err != nil {
		return releaseIdentity{}, err
	}
	id, err := processRelease()
	if err != nil {
		return releaseIdentity{}, err
	}
	if !manifest.matches(id) {
		return releaseIdentity{}, errors.New("release manifest does not match installed app")
	}
	if _, err = bootstrap.LoadCatalog(); err != nil {
		return releaseIdentity{}, fmt.Errorf("validate embedded catalog: %w", err)
	}
	return id, nil
}
