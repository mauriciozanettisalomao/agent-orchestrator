package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const repoRoot = "../.."

// checkedTrees are the directories (relative to the repository root) whose
// every .go file, tests included, follows the import rule; their non-test
// files also follow the no-struct-tag rule.
var checkedTrees = []string{"internal/core", "pkg/apperrors"}

// denied are standard-library packages (and the packages under them) the core
// must not import even though they are standard: they do I/O or know a file
// format, which is the adapters' job (§3.1).
//
// path/filepath is denied too: Plan.Validate and Config.Validate check paths
// with package path and an explicit "stays inside the root" test
// (domain.isLocalPath), since the paths come from plan.json and config.json
// and are slash-separated whatever the host.
var denied = []string{
	"encoding/json",
	"net/http",
	"os",
	"path/filepath",
	"syscall",
}

// importProblem says why the file may not import path, or "" if it may.
func importProblem(module, path string) string {
	if path == module+"/pkg/apperrors" || path == module+"/internal/core" || strings.HasPrefix(path, module+"/internal/core/") {
		return ""
	}
	// The go command treats a path whose first element has no dot as the
	// standard library; module paths always have one.
	first, _, _ := strings.Cut(path, "/")
	if strings.Contains(first, ".") {
		return "only the standard library, pkg/apperrors and internal/core/... may be imported"
	}
	for _, d := range denied {
		if path == d || strings.HasPrefix(path, d+"/") {
			return "the core does no I/O and knows no file format; that belongs in an adapter"
		}
	}
	return ""
}

// importProblems parses the imports of one file (src as for parser.ParseFile:
// nil reads filename) and lists every forbidden one, naming file and import.
func importProblems(module, filename string, src any) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		if why := importProblem(module, path); why != "" {
			problems = append(problems, fmt.Sprintf("%s imports %q: %s", filename, path, why))
		}
	}
	return problems, nil
}

// tagProblems lists every struct field with a tag: JSON shapes belong to the
// adapters, not to the domain (§3.1).
func tagProblems(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var problems []string
	ast.Inspect(f, func(n ast.Node) bool {
		st, ok := n.(*ast.StructType)
		if !ok {
			return true
		}
		for _, field := range st.Fields.List {
			if field.Tag == nil {
				continue
			}
			var names []string
			for _, name := range field.Names {
				names = append(names, name.Name)
			}
			problems = append(problems, fmt.Sprintf("%s: field %s has the struct tag %s",
				fset.Position(field.Pos()), strings.Join(names, ", "), field.Tag.Value))
		}
		return true
	})
	return problems, nil
}

// goModProblems lists every require directive: go.mod stays without
// dependencies (§1.3).
func goModProblems(gomod string) []string {
	var problems []string
	for i, line := range strings.Split(gomod, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (fields[0] == "require" || strings.HasPrefix(fields[0], "require(")) {
			problems = append(problems, fmt.Sprintf("go.mod:%d: %q: go.mod must have no require directive (§1.3)", i+1, strings.TrimSpace(line)))
		}
	}
	return problems
}

func modulePath(gomod string) string {
	for _, line := range strings.Split(gomod, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "module" {
			return strings.Trim(fields[1], `"`)
		}
	}
	return ""
}

func readGoMod(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCoreImportsOnlyStandardLibrary(t *testing.T) {
	module := modulePath(readGoMod(t))
	if module == "" {
		t.Fatal("go.mod has no module line")
	}
	files := 0
	for _, tree := range checkedTrees {
		root := filepath.Join(repoRoot, tree)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			files++
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			problems, err := importProblems(module, rel, readFile(t, path))
			if err != nil {
				return err
			}
			if !strings.HasSuffix(path, "_test.go") {
				tags, err := tagProblems(rel, readFile(t, path))
				if err != nil {
					return err
				}
				problems = append(problems, tags...)
			}
			for _, p := range problems {
				t.Error(p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 10 {
		t.Fatalf("checked only %d files: is the walk looking in the right place?", files)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestImportRule(t *testing.T) {
	const module = "github.com/mauriciozanettisalomao/agent-orchestrator"
	tests := []struct {
		path     string
		wantFail bool
	}{
		{"acme.example/lib", true},
		{"os/exec", true},
		{"net/http", true},
		{"encoding/json", true},
		{"os", true},
		{"path/filepath", true},
		{"net/http/httptest", true},
		{module + "/store", true},
		{module + "/internal/adapter/out/claude", true},
		{"strings", false},
		{"path", false},
		{"io", false},
		{module + "/pkg/apperrors", false},
		{module + "/internal/core/domain", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			src := fmt.Sprintf("package x\n\nimport %q\n", tt.path)
			problems, err := importProblems(module, "internal/core/domain/x.go", src)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantFail {
				if len(problems) != 0 {
					t.Fatalf("refused: %v", problems)
				}
				return
			}
			if len(problems) != 1 {
				t.Fatalf("problems = %v, want one", problems)
			}
			if !strings.Contains(problems[0], "internal/core/domain/x.go") || !strings.Contains(problems[0], strconv.Quote(tt.path)) {
				t.Fatalf("problem does not name the file and the import: %s", problems[0])
			}
		})
	}
}

func TestTagRule(t *testing.T) {
	tagged := "package x\n\ntype State struct {\n\tID string `json:\"id\"`\n\tName string\n}\n"
	problems, err := tagProblems("internal/core/domain/x.go", tagged)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || !strings.Contains(problems[0], "internal/core/domain/x.go:4") || !strings.Contains(problems[0], "field ID") {
		t.Fatalf("problems = %v", problems)
	}
	nested := "package x\n\ntype A struct {\n\tB struct {\n\t\tC int `json:\"c\"`\n\t}\n}\n"
	if problems, _ := tagProblems("x.go", nested); len(problems) != 1 {
		t.Fatalf("nested struct: problems = %v", problems)
	}
	clean := "package x\n\ntype State struct {\n\tID string\n}\n"
	if problems, _ := tagProblems("x.go", clean); len(problems) != 0 {
		t.Fatalf("untagged struct: problems = %v", problems)
	}
}

// adapterProblem says why a file of the adapter in dir (e.g.
// internal/adapter/out/claude) may not import path, or "" if it may: an
// adapter never imports another adapter (§3.1).
func adapterProblem(module, dir, path string) string {
	own := module + "/" + dir
	if strings.HasPrefix(path, module+"/internal/adapter/") && path != own && !strings.HasPrefix(path, own+"/") {
		return "adapters do not import each other"
	}
	return ""
}

func TestAdaptersDoNotImportEachOther(t *testing.T) {
	module := modulePath(readGoMod(t))
	adapters, err := filepath.Glob(filepath.Join(repoRoot, "internal", "adapter", "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(adapters) < 5 {
		t.Fatalf("found only %d adapters: is the glob looking in the right place?", len(adapters))
	}
	for _, adapter := range adapters {
		dir, err := filepath.Rel(repoRoot, adapter)
		if err != nil {
			t.Fatal(err)
		}
		dir = filepath.ToSlash(dir)
		err = filepath.WalkDir(adapter, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return err
				}
				if why := adapterProblem(module, dir, p); why != "" {
					t.Errorf("%s imports %q: %s", path, p, why)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestAdapterRule(t *testing.T) {
	const module = "example.com/m"
	const dir = "internal/adapter/out/claude"
	for path, wantFail := range map[string]bool{
		module + "/internal/adapter/out/filestore":  true,
		module + "/internal/adapter/in/cli":         true,
		module + "/internal/adapter/out/claude":     false,
		module + "/internal/adapter/out/claude/sub": false,
		module + "/internal/platform/childenv":      false,
		module + "/internal/core/port/out":          false,
		"os/exec":                                   false,
	} {
		if got := adapterProblem(module, dir, path) != ""; got != wantFail {
			t.Errorf("adapterProblem(%q) failing = %v, want %v", path, got, wantFail)
		}
	}
}

func TestGoModRule(t *testing.T) {
	tests := []struct {
		name     string
		gomod    string
		wantFail bool
	}{
		{"no require", "module example.com/m\n\ngo 1.26\n", false},
		{"commented require", "module example.com/m\n\n// require nothing\ngo 1.26\n", false},
		{"single require", "module example.com/m\n\ngo 1.26\n\nrequire acme.example/lib v1.2.3\n", true},
		{"require block", "module example.com/m\n\ngo 1.26\n\nrequire (\n\tacme.example/lib v1.2.3\n)\n", true},
		{"require block without space", "module example.com/m\n\nrequire(\n\tacme.example/lib v1.2.3\n)\n", true},
		{"indented require", "module example.com/m\n\n  require acme.example/lib v1.2.3\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := goModProblems(tt.gomod)
			if got := len(problems) > 0; got != tt.wantFail {
				t.Fatalf("problems = %v, want failure: %v", problems, tt.wantFail)
			}
		})
	}
}

func TestGoModHasNoRequire(t *testing.T) {
	for _, p := range goModProblems(readGoMod(t)) {
		t.Error(p)
	}
}
