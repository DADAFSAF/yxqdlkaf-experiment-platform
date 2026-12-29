package main

import (
	"bufio"
	"encoding/hex"
	"errors"
	"io"
	"net/textproto"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/common"
)

// Only a confirmed absence in an existing directory permits preparation.
// Never execute a candidate binary, import a package or contact a package index.
func checkToolInstall(tool common.Tool, dir, expected string) (string, error) {
	switch tool.Kind() {
	case common.NativeExecutable:
		sum, err := hex.DecodeString(expected)
		if err != nil || len(sum) != 32 || expected != strings.ToLower(expected) {
			return "", errors.New("expected a registered lowercase SHA-256")
		}
	case common.PythonPackage:
		if !packageRelease.MatchString(expected) {
			return "", errors.New("expected a pinned numeric package version")
		}
	case common.PreinstalledRuntime, common.ExternalService:
		return "", errors.New("runtime or service must be provisioned separately")
	default:
		return "", errors.New("unsupported tool")
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", errors.New("expected an absolute tool directory")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("tool directory unavailable")
	}
	if tool.Kind() == common.PythonPackage {
		return checkPackage(dir, string(tool), expected)
	}
	path := filepath.Join(dir, string(tool))
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0) {
		return "", errors.New("invalid installed executable")
	}
	if _, err := verifyExecutionAsset(path, expected, 256<<20, io.Discard); err != nil {
		return "", errors.New("cannot verify installed executable against the registered digest")
	}
	return "reuse", nil
}

var packageRelease = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)

// The supported distributions have a top-level package of the same name.
// Reject partial and conflicting installations instead of overwriting them.
func checkPackage(dir, name, version string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", errors.New("cannot inspect package directory")
	}
	var metadata string
	var found bool
	for _, entry := range entries {
		base := strings.ToLower(entry.Name())
		switch {
		case base == name:
			if !entry.IsDir() || entry.Name() != name {
				return "", errors.New("invalid package directory")
			}
			found = true
		case base == name+".py" || base == name+".egg-info":
			return "", errors.New("conflicting Python module")
		case strings.HasPrefix(base, name+"-") && (strings.HasSuffix(base, ".dist-info") || strings.HasSuffix(base, ".egg-info")):
			if metadata != "" || !entry.IsDir() || base != name+"-"+version+".dist-info" {
				return "", errors.New("installed package version conflict")
			}
			metadata = filepath.Join(dir, entry.Name(), "METADATA")
		}
	}
	if !found && metadata == "" {
		return "missing", nil
	}
	initFile, err := os.Lstat(filepath.Join(dir, name, "__init__.py"))
	if !found || metadata == "" || err != nil || !initFile.Mode().IsRegular() || !matchesMetadata(metadata, name, version) {
		return "", errors.New("incomplete or inconsistent package installation")
	}
	return "reuse", nil
}

func matchesMetadata(path, name, version string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	reader := textproto.NewReader(bufio.NewReader(io.LimitReader(file, 64<<10)))
	header, err := reader.ReadMIMEHeader()
	return err == nil && len(header.Values("Name")) == 1 && len(header.Values("Version")) == 1 &&
		strings.EqualFold(header.Get("Name"), name) && header.Get("Version") == version
}
