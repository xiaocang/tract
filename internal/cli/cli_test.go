package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamples(t *testing.T) {
	examples := filepath.Join("..", "..", "examples")
	for _, test := range []struct {
		name string
		code int
	}{
		{"self-check-all.jsonl", 0},
		{"self-check-pass-only.jsonl", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			code, err := Run([]string{"check", filepath.Join(examples, "self-check.tract.yaml"), filepath.Join(examples, test.name)}, &output)
			if err != nil || code != test.code {
				t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
			}
			if !strings.Contains(output.String(), "missing_closure: 0") {
				t.Fatalf("missing closure summary: %s", output.String())
			}
		})
	}
}

func TestMissingClosureDiagnostic(t *testing.T) {
	dir := t.TempDir()
	spec := filepath.Join(dir, "contract.yaml")
	evidence := filepath.Join(dir, "evidence.jsonl")
	if err := os.WriteFile(spec, []byte("tract: 0.1\nscope: work\ninvariants:\n  - id: no_bad\n    forbids: [bad]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidence, []byte("{\"type\":\"meta\",\"spec\":\"tract-evidence/0.1\",\"run_id\":\"r\",\"sdk\":\"test\",\"ts\":0}\n{\"type\":\"event\",\"id\":\"s\",\"trace_id\":\"t\",\"scope_id\":\"s\",\"seq\":1,\"name\":\"work\",\"kind\":\"scope\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"check", spec, evidence}, &output)
	if err != nil || code != 2 || !strings.Contains(output.String(), "scope s has 1 events but no close record") || !strings.Contains(output.String(), "missing_closure: 1") {
		t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
	}
}

func TestInvalidInputExitCode(t *testing.T) {
	var output bytes.Buffer
	code, err := Run([]string{"check", "missing.yaml", "missing.jsonl"}, &output)
	if err == nil || code != 3 {
		t.Fatalf("Run returned code %d, error %v; want an error and code 3", code, err)
	}
}

func TestLintCommand(t *testing.T) {
	examples := filepath.Join("..", "..", "examples")
	var output bytes.Buffer
	code, err := Run([]string{"lint", filepath.Join(examples, "order.behavior.yaml")}, &output)
	if err != nil || code != 0 {
		t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
	}
	if !strings.Contains(output.String(), "4 rule(s), 0 error(s), 0 warning(s)") {
		t.Fatalf("lint summary: %s", output.String())
	}
}

func TestLintCommandFailsOnErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "contract.yaml")
	if err := os.WriteFile(path, []byte("kind: behavior\nrules:\n  - id: vague\n    description: \"When a request arrives, handle it properly.\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"lint", path}, &output)
	if err != nil || code != 1 {
		t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
	}
	if !strings.Contains(output.String(), "ERROR") {
		t.Fatalf("lint output: %s", output.String())
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"check", "one"}, {"lint"}, {"lint", "missing.yaml"}} {
		var output bytes.Buffer
		if code, err := Run(args, &output); code != 3 || err == nil {
			t.Fatalf("Run(%v) returned code %d, error %v; want code 3 and an error", args, code, err)
		}
	}
}
