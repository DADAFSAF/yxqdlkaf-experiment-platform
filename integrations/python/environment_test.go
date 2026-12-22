package python

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvironmentDigestTracksLibraries(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib", "python3.12")
	pkg := filepath.Join(root, "site-packages")
	for _, dir := range []string{lib, pkg} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cache := new(EnvironmentCache)
	digest := func() string {
		t.Helper()
		got, err := cache.Digest(t.Context(), root, pkg)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, f := range []string{filepath.Join(lib, "json.py"), filepath.Join(pkg, "_duckdb.so")} {
		if err := os.WriteFile(f, []byte("one"), 0600); err != nil {
			t.Fatal(err)
		}
		before := digest()
		if before != digest() {
			t.Fatal("cache changed digest")
		}
		info, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("two"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		if digest() == before {
			t.Fatal("same-size dependency change missed")
		}
	}
}

func TestEnvironmentRequiresDirectories(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	if err := os.Mkdir(lib, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(lib, "libpython3.so")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnvironmentDigest(t.Context(), root, t.TempDir()); err == nil {
		t.Fatal("shared library alone accepted")
	}
	if err := os.Mkdir(filepath.Join(lib, "python3.12"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := EnvironmentDigest(t.Context(), root, file); err == nil {
		t.Fatal("package path is a file")
	}
}
