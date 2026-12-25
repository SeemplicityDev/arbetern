package apidoc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// SourceConstants reads the string constants of a named type from the source of this module, checked out at root.
func SourceConstants(root string) Constants {
	module := strings.TrimSuffix(reflect.TypeOf(Op{}).PkgPath(), "/internal/apidoc")
	parsed := map[string][]*ast.File{}
	return func(pkgPath, typeName string) []string {
		rel, inModule := strings.CutPrefix(pkgPath, module)
		if pkgPath == "main" {
			rel, inModule = "", true
		}
		if !inModule {
			return nil
		}
		dir := filepath.Join(root, filepath.FromSlash(rel))
		files, done := parsed[dir]
		if !done {
			files = parseDir(dir)
			parsed[dir] = files
		}
		var out []string
		for _, f := range files {
			for _, decl := range f.Decls {
				if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.CONST {
					out = append(out, constantsIn(gen, typeName)...)
				}
			}
		}
		return out
	}
}

func parseDir(dir string) []*ast.File {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var files []*ast.File
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution); err == nil {
			files = append(files, f)
		}
	}
	return files
}

// constantsIn finds `Name T = "value"` and `Name = T("value")` in one const block.
func constantsIn(gen *ast.GenDecl, typeName string) []string {
	var out []string
	for _, spec := range gen.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		typed := false
		if id, ok := vs.Type.(*ast.Ident); ok {
			typed = id.Name == typeName
		}
		for _, v := range vs.Values {
			lit, _ := v.(*ast.BasicLit)
			if call, ok := v.(*ast.CallExpr); ok && !typed && len(call.Args) == 1 {
				if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == typeName {
					lit, _ = call.Args[0].(*ast.BasicLit)
				}
			} else if !typed {
				lit = nil
			}
			if lit == nil || lit.Kind != token.STRING {
				continue
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, s)
			}
		}
	}
	return out
}
