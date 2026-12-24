package gates

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"path"
	"slices"
	"strings"
)

const switchDir = "internal/exit"
const switchName = "exitProtectionEnabled"

// releaseTargets are the platforms and tags releases build Nodes for. Keep
// them as the Makefile and scripts/build-*.sh build: a platform added there
// must be added here.
var releaseTargets = [][2]string{
	{"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"}, {"android", "arm64"},
}
var releaseTags = [][]string{nil, {"webui"}, {"webui", "relayworker"}}

// enabled reads the Exit protection switch of commit. Every file of the
// package counts, whatever its build constraints: the switch must be
// declared once, as a literal, in a file every build includes, with
// nothing in the package renaming true or false; and every release
// platform must then see the same value.
func enabled(commit string) (bool, error) {
	list, err := Git("ls-tree", "-z", "--name-only", commit+":"+switchDir)
	if err != nil {
		return false, err
	}
	fset := token.NewFileSet()
	sources := map[string][]byte{}
	parsed := map[string]*ast.File{}
	var declared []string
	value := false
	for _, name := range strings.Split(string(list), "\x00") {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		src, err := Git("show", commit+":"+path.Join(switchDir, name))
		if err != nil {
			return false, err
		}
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			return false, err
		}
		sources[name], parsed[name] = src, f
		on, found, err := declarations(f)
		if err != nil {
			return false, fmt.Errorf("%s: %w", name, err)
		}
		if found {
			declared = append(declared, name)
			value = on
		}
	}
	if len(declared) != 1 {
		return false, fmt.Errorf("the Exit protection switch must be declared once, not %d times", len(declared))
	}
	if !unconstrained(declared[0], parsed[declared[0]]) {
		return false, fmt.Errorf("%s: the Exit protection switch must build everywhere", declared[0])
	}
	for _, target := range releaseTargets {
		for _, tags := range releaseTags {
			got, err := evaluate(fset, sources, parsed, target, tags)
			if err != nil {
				return false, err
			}
			if got != value {
				return false, fmt.Errorf("the Exit protection switch differs on %s/%s", target[0], target[1])
			}
		}
	}
	return value, nil
}

// declarations finds the switch in f, refusing anything that could change
// what it means.
func declarations(f *ast.File) (on, found bool, err error) {
	reserved := func(name string) bool { return name == "true" || name == "false" || name == switchName }
	for _, imp := range f.Imports {
		if imp.Name != nil && reserved(imp.Name.Name) {
			return false, false, errors.New("an import renames a reserved identifier")
		}
	}
	for _, d := range f.Decls {
		switch decl := d.(type) {
		case *ast.FuncDecl:
			if decl.Recv == nil && reserved(decl.Name.Name) {
				return false, false, fmt.Errorf("function %s redeclares a reserved identifier", decl.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range decl.Specs {
				var names []*ast.Ident
				switch spec := s.(type) {
				case *ast.TypeSpec:
					names = []*ast.Ident{spec.Name}
				case *ast.ValueSpec:
					names = spec.Names
					if len(names) == 1 && names[0].Name == switchName && decl.Tok == token.CONST && len(spec.Values) == 1 && spec.Type == nil {
						if id, ok := spec.Values[0].(*ast.Ident); ok && (id.Name == "true" || id.Name == "false") {
							if found {
								return false, false, errors.New("the Exit protection switch is declared twice")
							}
							on, found = id.Name == "true", true
							continue
						}
					}
				}
				for _, n := range names {
					if reserved(n.Name) {
						return false, false, fmt.Errorf("%s is redeclared", n.Name)
					}
				}
			}
		}
	}
	return on, found, nil
}

// unconstrained reports whether every build includes the file named name,
// parsed as f: no _test, GOOS or GOARCH suffix, and no build constraint
// among the comments before its package clause.
func unconstrained(name string, f *ast.File) bool {
	if strings.HasSuffix(name, "_test.go") {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(name, ".go"), "_")
	for _, part := range parts[1:] {
		if knownOS[part] || knownArch[part] {
			return false
		}
	}
	for _, group := range f.Comments {
		if group.Pos() >= f.Package {
			break
		}
		for _, c := range group.List {
			if constraint.IsGoBuild(c.Text) || constraint.IsPlusBuild(c.Text) {
				return false
			}
		}
	}
	return true
}

var knownOS = set("aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js", "linux", "nacl", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos")
var knownArch = set("386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips", "mipsle", "mips64", "mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le", "riscv", "riscv64", "s390", "s390x", "sparc", "sparc64", "wasm")

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// evaluate type-checks the files a build for target selects and returns
// the switch's constant value. Imports are left empty: only the
// constant matters.
func evaluate(fset *token.FileSet, sources map[string][]byte, parsed map[string]*ast.File, target [2]string, tags []string) (bool, error) {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.BuildTags, ctx.CgoEnabled = target[0], target[1], tags, false
	ctx.JoinPath = func(elem ...string) string { return elem[len(elem)-1] }
	ctx.OpenFile = func(name string) (io.ReadCloser, error) {
		src, ok := sources[name]
		if !ok {
			return nil, errors.New("no such file")
		}
		return io.NopCloser(bytes.NewReader(src)), nil
	}
	var files []*ast.File
	names := make([]string, 0, len(parsed))
	for name := range parsed {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if ok, err := ctx.MatchFile("", name); err != nil {
			return false, err
		} else if ok {
			files = append(files, parsed[name])
		}
	}
	conf := types.Config{Importer: emptyImporter{}, Error: func(error) {}}
	pkg, _ := conf.Check(switchDir, fset, files, nil)
	c, ok := pkg.Scope().Lookup(switchName).(*types.Const)
	if !ok || c.Val().Kind() != constant.Bool {
		return false, fmt.Errorf("no constant Exit protection switch on %s/%s", target[0], target[1])
	}
	return constant.BoolVal(c.Val()), nil
}

type emptyImporter struct{}

func (emptyImporter) Import(p string) (*types.Package, error) {
	pkg := types.NewPackage(p, path.Base(p))
	pkg.MarkComplete()
	return pkg, nil
}
