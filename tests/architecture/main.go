package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/catalog"
	"go.yaml.in/yaml/v3"
)

func scan(dir string) (*facts, error) {
	result := newFacts()
	if err := bindings(dir, result); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "internal")); os.IsNotExist(err) {
		return result, nil
	}
	cmd := exec.Command("go", "list", "-deps", "-export", "-json=ImportPath,Dir,GoFiles,Export", "./internal/...")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	raw, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	type pkg struct {
		ImportPath, Dir, Export string
		GoFiles                 []string
	}
	paths := map[string]string{}
	var production []pkg
	dec := json.NewDecoder(bytes.NewReader(raw))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		paths[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, prefix) {
			production = append(production, p)
		}
	}
	if len(production) == 0 {
		return nil, fmt.Errorf("no internal packages under %s", dir)
	}
	set := token.NewFileSet()
	imp := importer.ForCompiler(set, "gc", func(path string) (io.ReadCloser, error) { return os.Open(paths[path]) })
	for _, p := range production {
		var files []*ast.File
		for _, name := range p.GoFiles {
			file, err := parser.ParseFile(set, filepath.Join(p.Dir, name), nil, 0)
			if err != nil {
				return nil, err
			}
			files = append(files, file)
		}
		if err := inspect(set, imp, p.ImportPath, files, result); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func bindings(dir string, f *facts) error {
	return filepath.WalkDir(filepath.Join(dir, "catalog"), func(path string, d os.DirEntry, err error) error {
		if os.IsNotExist(err) && path == filepath.Join(dir, "catalog") {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsDir() || !(strings.HasSuffix(path, ".yaml") || strings.HasSuffix(path, ".yml")) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var v struct {
			Kind     string
			Metadata struct{ ID, Version string }
			Spec     map[string]any
		}
		if err := yaml.Unmarshal(raw, &v); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		spec, err := json.Marshal(v.Spec)
		if err != nil {
			return err
		}
		edge := fmt.Sprintf("binding %s %s@%s adapter=%v provider=%v executor=%v supports=%v spec=%x", v.Kind, v.Metadata.ID, v.Metadata.Version, v.Spec["adapter"], v.Spec["defaultProvider"], v.Spec["executor"], v.Spec["supports"], sha256.Sum256(spec))
		f.edges[edge] = filepath.ToSlash(rel)
		return nil
	})
}

func changes(a, b *facts) []string {
	var diff []string
	for k, pos := range a.edges {
		if _, ok := b.edges[k]; !ok {
			diff = append(diff, "- "+pos+" "+k+a.impact(k))
		}
	}
	for k, pos := range b.edges {
		if _, ok := a.edges[k]; !ok {
			diff = append(diff, "+ "+pos+" "+k+b.impact(k))
		}
	}
	sort.Strings(diff)
	return diff
}

func target(name, fallback string) string {
	if s := os.Getenv(name); s != "" {
		return s
	}
	return fallback
}

func check() error {
	fmt.Printf("architecture v1 %s %s/%s GOFLAGS=%s; scope=internal Go production symbols + catalog, interface dispatch requires contract tests\n", runtime.Version(), target("GOOS", runtime.GOOS), target("GOARCH", runtime.GOARCH), os.Getenv("GOFLAGS"))
	current, err := scan(".")
	if err != nil {
		return fmt.Errorf("candidate unverified: %w", err)
	}
	violations := current.violations()
	fmt.Printf("candidate: %d edges, %d violations\n", len(current.edges), len(violations))
	for _, v := range violations {
		fmt.Println("candidate:", v)
	}
	if len(os.Args) == 2 {
		prior, err := scan(os.Args[1])
		if err != nil {
			return fmt.Errorf("baseline unverified: %w", err)
		}
		for _, v := range prior.violations() {
			fmt.Println("baseline:", v)
		}
		for _, v := range changes(prior, current) {
			fmt.Println(v)
		}
		if err := catalog.CheckCompatibility(os.DirFS(filepath.Join(os.Args[1], "catalog")), os.DirFS("catalog")); err != nil {
			return fmt.Errorf("catalog compatibility: %w", err)
		}
		fmt.Println("catalog compatibility: checked retained capability and provider versions")
	} else {
		fmt.Println("architecture diff UNVERIFIED: no baseline")
	}
	if len(current.bad) > 0 {
		return fmt.Errorf("forbidden architecture edges")
	}
	return nil
}

func main() {
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
