package checker

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	gotoken "go/token"
	"strconv"
	"strings"
	"testing"
)

func TestExtremaAndAbsoluteValue(t *testing.T) {
	root := "\n" + `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}`
	closeRecord := `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
	negative := `{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"frame","kind":"emit","data":{"delta":-3}}`
	positive := `{"type":"event","id":"b","trace_id":"t","scope_id":"s","seq":3,"name":"frame","kind":"emit","data":{"delta":2}}`
	missing := `{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"frame","kind":"emit","data":{}}`
	nonnumeric := `{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"frame","kind":"emit","data":{"delta":"3"}}`
	degraded := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["frame"]}`
	for _, test := range []struct {
		name, expr, records string
		want                Status
	}{
		{"empty max", "max(frame, delta) <= 2", meta + root + "\n" + closeRecord, Insuf},
		{"empty min", "min(frame, delta) <= 2", meta + root + "\n" + closeRecord, Insuf},
		{"empty sum", "sum(frame, delta) == 0", meta + root + "\n" + closeRecord, Pass},
		{"missing", "max(frame, delta) <= 2", meta + root + "\n" + missing + "\n" + closeRecord, Insuf},
		{"mixed missing", "min(frame, delta) <= 2", meta + root + "\n" + negative + "\n" + strings.Replace(missing, `"id":"a"`, `"id":"c"`, 1) + "\n" + closeRecord, Insuf},
		{"nonnumeric", "max(frame, delta) <= 2", meta + root + "\n" + nonnumeric + "\n" + closeRecord, Insuf},
		{"degraded", "max(frame, delta) <= 2", degraded + "\n" + root + "\n" + positive + "\n" + closeRecord, Insuf},
		{"degraded dependency under abs", "true || abs(max(frame, delta)) <= 2", degraded + "\n" + root + "\n" + positive + "\n" + closeRecord, Insuf},
		{"unclosed", "min(frame, delta) <= 2", meta + root + "\n" + positive, Insuf},
		{"absolute", "abs(-3) == 3", meta + root + "\n" + closeRecord, Pass},
		{"absolute type", "abs('3') == 3", meta + root + "\n" + closeRecord, Insuf},
		{"negative maximum", "abs(max(frame, delta)) <= 2", meta + root + "\n" + negative + "\n" + closeRecord, Fail},
		{"bidirectional", "abs(max(frame, delta)) <= 2 && abs(min(frame, delta)) <= 2", meta + root + "\n" + negative + "\n" + positive + "\n" + closeRecord, Fail},
		{"exact decimals", "max(frame, delta) == 0.10000000000000001", meta + root + "\n" + strings.Replace(positive, `"delta":2`, `"delta":0.10000000000000001`, 1) + "\n" + closeRecord, Pass},
	} {
		t.Run(test.name, func(t *testing.T) {
			contract := mustParse(t, fmt.Sprintf("spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    assert: %q\n", test.expr))
			report, err := Check(contract, mustEvidence(t, test.records))
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(report)["check"]; got != test.want {
				t.Fatalf("got %s, want %s: %s", got, test.want, reasonOf(report, "check"))
			}
		})
	}
}

func TestExtremaRejectFactAsEvent(t *testing.T) {
	for _, name := range []string{"min", "max"} {
		contract := fmt.Sprintf("spec: tract/0.1\nscope: work\nfacts:\n  mode: {from: input, path: value}\ninvariants:\n  - id: check\n    assert: '%s(mode, value) == 1'\n", name)
		if _, err := ParseContract([]byte(contract)); err == nil || !strings.Contains(err.Error(), "also a declared fact") {
			t.Fatalf("%s: expected fact collision, got %v", name, err)
		}
	}
}

func TestBuiltinNamesAreReservedAndParse(t *testing.T) {
	expressions := map[string]string{
		"exists": "exists(ev)", "count": "count(ev)", "field": "field(ev, value)",
		"any": "any(ev, true)", "followed_by": "any(ev, followed_by(ev, 1))",
		"sum": "sum(ev, value)", "min": "min(ev, value)", "max": "max(ev, value)",
		"abs": "abs(-1)", "contains": "contains('a', 'a')", "failed": "failed(ev)",
	}
	if len(expressions) != len(builtinNames) {
		t.Fatalf("builtin test cases and reserved names differ")
	}
	for name, expression := range expressions {
		if !builtinNames[name] || !reservedName(name) {
			t.Errorf("%s is not a reserved built-in", name)
		}
		contract := fmt.Sprintf("spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    assert: %q\n", expression)
		if _, err := ParseContract([]byte(contract)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	file, err := goparser.ParseFile(gotoken.NewFileSet(), "expr.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		function, ok := node.(*ast.FuncDecl)
		if !ok || function.Name.Name != "parsePrimary" {
			return true
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			statement, ok := node.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			tag, ok := statement.Tag.(*ast.Ident)
			if !ok || tag.Name != "name" {
				return true
			}
			for _, clause := range statement.Body.List {
				for _, expression := range clause.(*ast.CaseClause).List {
					literal, ok := expression.(*ast.BasicLit)
					if !ok || literal.Kind != gotoken.STRING {
						continue
					}
					name, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatal(err)
					}
					if name != "true" && name != "false" && name != "null" {
						found[name] = true
					}
				}
			}
			return false
		})
		return false
	})
	for name := range found {
		if !builtinNames[name] {
			t.Errorf("parser function %q is not reserved", name)
		}
	}
	for name := range builtinNames {
		if !found[name] {
			t.Errorf("reserved built-in %q is absent from parser", name)
		}
	}
}
