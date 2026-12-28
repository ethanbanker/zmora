package daemon

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Every event type the code has is known, or the daemon would not start on a log
// it wrote itself.
func TestEveryEventTypeIsKnown(t *testing.T) {
	files, err := filepath.Glob("../*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			v, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, id := range v.Names {
				if i >= len(v.Values) || !strings.HasPrefix(id.Name, "Ev") {
					continue
				}
				s, ok := v.Values[i].(*ast.BasicLit)
				if !ok || s.Kind != token.STRING {
					continue
				}
				typ, _ := strconv.Unquote(s.Value)
				if found++; !known[typ] {
					t.Errorf("%s: %s = %q is not in known", f, id.Name, typ)
				}
			}
			return true
		})
	}
	if found < 70 {
		t.Fatalf("only %d event types found; the test does not see them", found)
	}
}
