package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	for _, flag := range []string{"-version", "--version"} {
		var output bytes.Buffer
		code, err := Run([]string{flag}, &output)
		if err != nil || code != 0 || output.String() != Version+"\n" {
			t.Fatalf("Run(%q) returned code %d, error %v, output %q", flag, code, err, output.String())
		}
	}
	var output bytes.Buffer
	if code, err := Run([]string{"-version", "extra"}, &output); code != 3 || err == nil {
		t.Fatalf("version with extra argument returned code %d, error %v", code, err)
	}
}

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
	if err := os.WriteFile(spec, []byte("spec: tract/0.1\nscope: work\ninvariants:\n  - id: no_bad\n    forbids: [bad]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(evidence, []byte("{\"type\":\"meta\",\"spec\":\"tract-evidence/0.1\",\"run_id\":\"r\",\"sdk\":\"test\",\"ts\":0}\n{\"type\":\"event\",\"id\":\"s\",\"trace_id\":\"t\",\"scope_id\":\"s\",\"seq\":1,\"name\":\"work\",\"kind\":\"scope\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"check", spec, evidence}, &output)
	if err != nil || code != 2 || !strings.Contains(output.String(), "scope s has 1 events but no close record") || !strings.Contains(output.String(), "check that the evidence producer emits a close record") || !strings.Contains(output.String(), "missing_closure: 1") {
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
	if err := os.WriteFile(path, []byte("spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: vague\n    description: \"When a request arrives, handle it properly.\"\n"), 0600); err != nil {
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

func TestLintExitCodes(t *testing.T) {
	dir := t.TempDir()
	warnPath := filepath.Join(dir, "warn.behavior.yaml")
	if err := os.WriteFile(warnPath, []byte("spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: leaky\n    description: \"When a request arrives, the service MUST write to Redis.\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code, err := Run([]string{"lint", warnPath}, &out); err != nil || code != 0 {
		t.Fatalf("non-strict warning: code=%d err=%v out=%s", code, err, out.String())
	}
	out.Reset()
	if code, err := Run([]string{"lint", "--strict", warnPath}, &out); err != nil || code != 1 {
		t.Fatalf("strict warning: code=%d err=%v out=%s", code, err, out.String())
	}
	dupPath := filepath.Join(dir, "dup.behavior.yaml")
	if err := os.WriteFile(dupPath, []byte("spec: tract-behavior/0.1\nspec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code, err := Run([]string{"lint", dupPath}, &out); err == nil || code != 3 {
		t.Fatalf("duplicate key: code=%d err=%v out=%s", code, err, out.String())
	}
}

func TestCheckRejectsMalformedContractsWithExit3(t *testing.T) {
	dir := t.TempDir()
	validEvidence := filepath.Join("..", "..", "examples", "self-check-all.jsonl")
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"legacy header", "tract: '0.1'\nscope: tract.run\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"unknown invariant key", "spec: tract/0.1\nscope: tract.run\ninvariants:\n  - id: a\n    requires: [x]\n    bogus: 1\n"},
		{"extra document", "spec: tract/0.1\nscope: tract.run\ninvariants:\n  - id: a\n    requires: [x]\n---\nscope: other\n"},
		{"bad bound", "spec: tract/0.1\nscope: tract.run\ninvariants:\n  - id: a\n    count: x\n    bound: '<= -1'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			code, err := Run([]string{"check", p, validEvidence}, &out)
			if err == nil || code != 3 {
				t.Fatalf("code=%d err=%v out=%s, want exit 3 and error", code, err, out.String())
			}
		})
	}
}

// behavior_ref is inert until someone writes it: an executable contract without
// the field must keep producing exactly the lint output it produces today.
func TestLintOnExecutableContractWithoutBehaviorRefIsUnchanged(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "self-check.tract.yaml")
	var output bytes.Buffer
	code, err := Run([]string{"lint", path}, &output)
	if err != nil || code != 1 {
		t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
	}
	// The findings an executable contract has always produced: two unknown root
	// fields plus the spec and kind mismatches. The number is pinned so that a
	// future change to reference handling cannot quietly rewrite this output.
	if got := strings.Count(output.String(), "ERROR"); got != 4 {
		t.Fatalf("want 4 findings, got %d: %s", got, output.String())
	}
	if strings.Contains(output.String(), "behavior-ref") {
		t.Fatalf("a contract without behavior_ref produced a reference finding: %s", output.String())
	}
}

func TestLintResolvesBehaviorRefsInExecutableContract(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "order.behavior.yaml"), []byte("spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: reject_unknown_item\n    description: \"When an item is unknown, the service MUST reject it.\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	contract := filepath.Join(dir, "order.tract.yaml")
	if err := os.WriteFile(contract, []byte("spec: tract/0.1\nscope: order.process\nbehavior_ref:\n  - order.behavior.yaml#no_such_rule\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"lint", contract}, &output)
	if err != nil || code != 1 {
		t.Fatalf("Run returned code %d, error %v; output %s", code, err, output.String())
	}
	for _, want := range []string{"behavior-ref-missing", "no_such_rule", "order.behavior.yaml", "line 4"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("output does not mention %q: %s", want, output.String())
		}
	}
	// The contract is valid apart from the reference, so it must not also be
	// reported as an unknown-field or spec-mismatch contract.
	for _, unwanted := range []string{"unknown root field", "contract spec must be"} {
		if strings.Contains(output.String(), unwanted) {
			t.Errorf("output still reports %q: %s", unwanted, output.String())
		}
	}
}
