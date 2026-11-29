package selfupdate

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/obalunenko/fallout"

// TestImportBoundaries guards Principle I and FR-029: the self-update adapter
// depends only on internal/app and internal/domain, and no inbound adapter or
// inner layer reaches it. TestAssistantHasNoUpdatePort covers the path
// through internal/app.
func TestImportBoundaries(t *testing.T) {
	forbiddenForSelfupdate := []string{
		modulePath + "/internal/store",
		modulePath + "/internal/ui",
		modulePath + "/internal/mcpserver",
	}
	mustNotImportSelfupdate := []string{"../mcpserver", "../ui/fyneui", "../app", "../domain"}

	for _, goos := range []string{"darwin", "linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			for _, imp := range directImports(t, goos, ".") {
				for _, forbidden := range forbiddenForSelfupdate {
					if imp == forbidden || strings.HasPrefix(imp, forbidden+"/") {
						t.Errorf("internal/selfupdate imports %s (Principle I)", imp)
					}
				}
			}
			for _, dir := range mustNotImportSelfupdate {
				for _, imp := range directImports(t, goos, dir) {
					if imp == modulePath+"/internal/selfupdate" {
						t.Errorf("%s imports internal/selfupdate (Principle I, FR-029)", filepath.Clean(filepath.Join("internal/selfupdate", dir)))
					}
				}
			}
		})
	}
}

// directImports returns the non-test imports of the package in dir for goos.
func directImports(t *testing.T, goos, dir string) []string {
	t.Helper()
	ctxt := build.Default
	ctxt.GOOS = goos
	ctxt.CgoEnabled = true
	pkg, err := ctxt.ImportDir(dir, 0)
	if err != nil {
		t.Fatalf("read package %s for %s: %v", dir, goos, err)
	}
	return pkg.Imports
}

// TestAssistantHasNoUpdatePort guards FR-029 on the path through internal/app:
// the assistant adapter names nothing that internal/app declares for
// self-update, so it can neither start nor apply an update.
func TestAssistantHasNoUpdatePort(t *testing.T) {
	updateNames := make(map[string]bool)
	for _, f := range parseDir(t, "../app", "update_*.go") {
		for _, name := range topLevelNames(f) {
			if ast.IsExported(name) {
				updateNames[name] = true
			}
		}
	}
	if !updateNames["Updater"] || !updateNames["UpdateService"] {
		t.Fatalf("update names not found in internal/app: %v", updateNames)
	}

	for path, f := range parseDir(t, "../mcpserver", "*.go") {
		appName := importName(f, modulePath+"/internal/app")
		if appName == "" {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == appName && updateNames[sel.Sel.Name] {
				t.Errorf("%s uses app.%s (FR-029)", path, sel.Sel.Name)
			}
			return true
		})
	}
}

// parseDir parses the non-test Go files in dir that match pattern, for every
// build target.
func parseDir(t *testing.T, dir, pattern string) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string]*ast.File)
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files[filepath.ToSlash(path)] = f
	}
	if len(files) == 0 {
		t.Fatalf("no Go files match %s in %s", pattern, dir)
	}
	return files
}

// importName returns the name f uses for the package at importPath, or ""
// when f does not import it.
func importName(f *ast.File, importPath string) string {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err != nil || p != importPath {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return filepath.Base(importPath)
	}
	return ""
}

// topLevelNames returns the names that f declares at package level, except
// methods.
func topLevelNames(f *ast.File) []string {
	var names []string
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				names = append(names, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						names = append(names, n.Name)
					}
				}
			}
		}
	}
	return names
}
