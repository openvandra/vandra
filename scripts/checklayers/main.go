// Command checklayers enforces the dependency direction between layers in Go
// packages, proto files and TypeScript workspace packages.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

func main() {
	var violations []string
	for _, check := range []func() ([]string, error){checkGo, checkProto, checkTS} {
		v, err := check()
		if err != nil {
			fmt.Fprintln(os.Stderr, "checklayers:", err)
			os.Exit(2)
		}
		violations = append(violations, v...)
	}
	if len(violations) > 0 {
		sort.Strings(violations)
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, "checklayers:", v)
		}
		os.Exit(1)
	}
}

// Every supported GOOS, so build-tagged files are checked too.
var goosList = []string{"darwin", "linux", "windows"}

type goPackage struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

func checkGo() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, goos := range goosList {
		pkgs, err := goList(goos, "./...")
		if err != nil {
			return nil, err
		}
		for _, p := range pkgs {
			for _, imp := range concat(p.Imports, p.TestImports, p.XTestImports) {
				if goImportAllowed(p.ImportPath, imp) {
					continue
				}
				v := fmt.Sprintf("%s imports %s", p.ImportPath, imp)
				if !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	return out, nil
}

func goList(goos, pattern string) ([]goPackage, error) {
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Imports,TestImports,XTestImports", pattern)
	cmd.Env = append(os.Environ(), "GOOS="+goos)
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	var pkgs []goPackage
	dec := json.NewDecoder(strings.NewReader(string(b)))
	for {
		var p goPackage
		if err := dec.Decode(&p); err == io.EOF {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}

var protoImport = regexp.MustCompile(`^\s*import\s+(?:public\s+|weak\s+)?"vandra/([a-z]+)/`)

func checkProto() ([]string, error) {
	var out []string
	err := walkIfExists("proto/vandra", func(path string) error {
		if filepath.Ext(path) != ".proto" {
			return nil
		}
		from := strings.SplitN(strings.TrimPrefix(path, "proto/vandra/"), "/", 2)[0]
		if rank[from] == 0 {
			out = append(out, fmt.Sprintf("%s is outside a layer directory", path))
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(b), "\n") {
			if m := protoImport.FindStringSubmatch(line); m != nil && !protoImportAllowed(from, m[1]) {
				out = append(out, fmt.Sprintf("%s imports vandra/%s", path, m[1]))
			}
		}
		return nil
	})
	return out, err
}

type tsManifest struct {
	Name                 string            `json:"name"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

func checkTS() ([]string, error) {
	manifests, _ := filepath.Glob("packages/*/package.json")
	apps, _ := filepath.Glob("apps/*/package.json")
	manifests = append(manifests, apps...)

	dirs := map[string]string{}
	parsed := map[string]tsManifest{}
	for _, path := range manifests {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var m tsManifest
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		dir := filepath.ToSlash(filepath.Dir(path))
		dirs[m.Name] = dir
		parsed[dir] = m
	}

	var out []string
	for dir, m := range parsed {
		for _, deps := range []map[string]string{m.Dependencies, m.DevDependencies, m.PeerDependencies, m.OptionalDependencies} {
			for name := range deps {
				to, ok := dirs[name]
				if ok && !tsDepAllowed(dir, to) {
					out = append(out, fmt.Sprintf("%s depends on %s", dir, to))
				}
			}
		}
	}
	return out, nil
}

func walkIfExists(root string, fn func(path string) error) error {
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return fn(filepath.ToSlash(path))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func concat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}
