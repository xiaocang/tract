package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckDryRun(t *testing.T) {
	dir := t.TempDir()
	valid := writeFile(t, dir, "valid.tract.yaml", jsonContract)
	invalid := writeFile(t, dir, "invalid.tract.yaml", "spec: [\n")
	unknown := writeFile(t, dir, "unknown.tract.yaml", "spec: tract/0.1\nscope: work\nrules:\n  - id: r\n    when: 'true'\n    unknown: [x]\n")
	empty := writeFile(t, dir, "empty.tract.yaml", "spec: tract/0.1\nscope: work\nrules:\n  - id: r\n    when: 'true'\n    requires: []\n    forbids: []\n")
	for _, tc := range []struct {
		name string
		path string
		code int
	}{
		{"valid", valid, 0},
		{"invalid YAML", invalid, 3},
		{"unknown field", unknown, 3},
		{"empty rule", empty, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			code, err := Run([]string{"check", "--dry-run", tc.path}, &output)
			if code != tc.code || (err != nil) != (tc.code != 0) {
				t.Fatalf("code=%d err=%v", code, err)
			}
			if err != nil && !strings.Contains(err.Error(), tc.path) {
				t.Fatalf("error does not identify contract: %v", err)
			}
			if tc.name == "empty rule" && !strings.Contains(err.Error(), "line 4:") {
				t.Fatalf("error does not identify rule line: %v", err)
			}
			if strings.Contains(output.String(), "PASS") || strings.Contains(output.String(), "FAIL") {
				t.Fatalf("dry run produced a verdict: %s", output.String())
			}
		})
	}
}

func TestCheckDryRunWithDialect(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "self-check", "contracts", "check-pipeline.tract.yaml")
	dialects := filepath.Join("..", "..", "examples", "self-check", "dialects")
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, "--dry-run", "--dialect-dir", dialects}, &output); code != 0 || err != nil {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contract, "--dry-run", "--dialect-dir", filepath.Join(t.TempDir(), "missing")}, &output); code != 3 || err == nil {
		t.Fatalf("missing dialect directory: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contract, "--dry-run", "--src-hygiene", "strict"}, &output); code != 3 || err == nil {
		t.Fatalf("dry run with source hygiene: code=%d err=%v", code, err)
	}
}

func TestCheckDryRunDuplicateIDLines(t *testing.T) {
	contract := writeFile(t, t.TempDir(), "duplicate.tract.yaml", "spec: tract/0.1\nscope: work\nrules:\n  - id: same\n    when: 'true'\n    requires: [a]\ninvariants:\n  - id: same\n    requires: [b]\n")
	code, err := Run([]string{"check", "--dry-run", contract}, &bytes.Buffer{})
	if code != 3 || err == nil || !strings.Contains(err.Error(), "line 8:") || !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestCheckDryRunDialectSemanticErrorLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		expr string
	}{
		{"when", "    when: 'exists()'\n    bound: '<= 1'\n"},
		{"bound", "    when: 'true'\n    bound: '<= nope'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "spec: tract/0.1\nscope: order.flow\ndialect: service\ninvariants:\n  - id: rate_cap\n    count: pay.submit\n" + tc.expr
			contract := writeFile(t, t.TempDir(), "dialect.tract.yaml", body)
			code, err := Run([]string{"check", "--dry-run", contract}, &bytes.Buffer{})
			if code != 3 || err == nil || !strings.Contains(err.Error(), "line 5:") {
				t.Fatalf("code=%d err=%v", code, err)
			}
		})
	}
}
