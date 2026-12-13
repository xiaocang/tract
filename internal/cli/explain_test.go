package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/analysis"
)

func TestExplainDryRunAndObserved(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "contract.yaml", plainContract)
	evidence := writeFile(t, dir, "evidence.jsonl", serviceEvidence)

	var output bytes.Buffer
	code, err := Run([]string{"check", "--dry-run", "--explain", "--format", "json", contract}, &output)
	if code != 0 || err != nil {
		t.Fatalf("dry run: code=%d err=%v", code, err)
	}
	var static analysis.ContractDeps
	if err := json.Unmarshal(output.Bytes(), &static); err != nil || len(static.Checks) != 1 || static.Checks[0].ID != "has_open" {
		t.Fatalf("static dependencies: %s, %v", output.String(), err)
	}
	output.Reset()
	code, err = Run([]string{"check", contract, evidence, "--explain", "--format", "json"}, &output)
	if code != 0 || err != nil {
		t.Fatalf("check: code=%d err=%v", code, err)
	}
	var document checkDocument
	if err := json.Unmarshal(output.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Evidence) != 1 || len(document.Evidence[0].Explanations) != 1 || len(document.Evidence[0].Explanations[0].Observed) == 0 {
		t.Fatalf("missing observed explanation: %s", output.String())
	}
	foundObserved := false
	for _, dep := range document.Evidence[0].Explanations[0].Dependencies.Checks[0].Deps {
		foundObserved = foundObserved || (dep.Event == "cart.open" && dep.Origin == analysis.OriginObserved)
	}
	if !foundObserved {
		t.Fatalf("event read was not marked observed: %s", output.String())
	}
	output.Reset()
	code, err = Run([]string{"check", "--dry-run", "--format", "json", contract}, &output)
	if code != 0 || err != nil || !strings.Contains(output.String(), `"valid": true`) {
		t.Fatalf("dry run JSON: code=%d err=%v output=%s", code, err, output.String())
	}
}

func TestExplainSeparatesScopes(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "contract.yaml", `spec: tract/0.1
scope: order.flow
invariants:
  - id: conditional
    when: 'exists(activate)'
    requires: [cart.open]
`)
	evidence := writeFile(t, dir, "evidence.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s1","trace_id":"t","scope_id":"s1","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"a","parent_id":"s1","trace_id":"t","scope_id":"s1","seq":2,"name":"activate","kind":"emit"}
{"type":"event","id":"b","parent_id":"s1","trace_id":"t","scope_id":"s1","seq":3,"name":"cart.open","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s1","complete":true,"pending_async":0}
{"type":"event","id":"s2","trace_id":"t","scope_id":"s2","seq":1,"name":"order.flow","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s2","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--explain", "--format", "json"}, &output)
	if err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v output=%s", code, err, output.String())
	}
	var document checkDocument
	if err := json.Unmarshal(output.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	scopes := document.Evidence[0].Explanations
	if len(scopes) != 2 {
		t.Fatalf("expected two scopes: %s", output.String())
	}
	for _, scope := range scopes {
		for _, dep := range scope.Dependencies.Checks[0].Deps {
			if dep.Event != "cart.open" || dep.Kind != analysis.DepEvent {
				continue
			}
			want := analysis.OriginStatic
			if scope.Scope == "s1" {
				want = analysis.OriginObserved
			}
			if dep.Origin != want {
				t.Fatalf("scope %s: origin=%s want=%s", scope.Scope, dep.Origin, want)
			}
			goto nextScope
		}
		t.Fatalf("scope %s: missing cart.open dependency", scope.Scope)
	nextScope:
	}
}

func TestExplainKeepsUnresolvedPaths(t *testing.T) {
	contract := writeFile(t, t.TempDir(), "contract.yaml", `spec: tract/0.1
scope: order.flow
invariants:
  - id: check_path
    assert: 'mystery.payload.value == true'
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", "--dry-run", "--explain", "--format", "json", contract}, &output)
	if code != 0 || err != nil {
		t.Fatalf("dry run: code=%d err=%v", code, err)
	}
	var deps analysis.ContractDeps
	if err := json.Unmarshal(output.Bytes(), &deps); err != nil || len(deps.Unresolved) == 0 {
		t.Fatalf("unresolved path disappeared: %s err=%v", output.String(), err)
	}
}

func TestDryRunRejectsEvidenceOnlyFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--dry-run", "contract", "evidence"},
		{"--dry-run", "contract", "--svg", "out.svg"},
		{"--dry-run", "contract", "--src-hygiene", "strict"},
		{"--dry-run", "contract", "--show-values"},
	} {
		if _, err := parseCheckArgs(args); err == nil {
			t.Fatalf("accepted incompatible arguments: %v", args)
		}
	}
}

func TestDiagnosticOrder(t *testing.T) {
	report := &checker.Report{Rules: []checker.Verdict{{Diagnostics: []checker.Diagnostic{
		{ScopeID: "s2", Event: "e", Path: []string{"a"}},
		{ScopeID: "s1", Event: "e", Path: []string{"z"}},
		{ScopeID: "s1", Event: "e", Path: []string{"a"}},
	}}}}
	sortDiagnostics(report)
	diagnostics := report.Rules[0].Diagnostics
	if diagnostics[0].ScopeID != "s1" || diagnostics[0].Path[0] != "a" || diagnostics[1].Path[0] != "z" || diagnostics[2].ScopeID != "s2" {
		t.Fatalf("unexpected diagnostic order: %+v", diagnostics)
	}
}

func TestDialectFailureHasNarrative(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "contract.yaml", sugarContract)
	evidence := writeFile(t, dir, "evidence.jsonl", strings.Replace(serviceEvidence, `"seq":2,"name":"cart.open"`, `"seq":4,"name":"cart.open"`, 1))
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--dialect-dir", sugarDialectDir(t)}, &output)
	if err != nil || code != 1 || !strings.Contains(output.String(), "[ORDER_VIOLATED]") || !strings.Contains(output.String(), "open_before_pay") {
		t.Fatalf("narrative: code=%d err=%v output=%s", code, err, output.String())
	}
	missing := writeFile(t, dir, "missing.jsonl", strings.Replace(serviceEvidence, `{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit","src":{"file":"web/cart.ts","line":12,"func":"Cart.open"}}`+"\n", "", 1))
	output.Reset()
	code, err = Run([]string{"check", contract, missing, "--dialect-dir", sugarDialectDir(t)}, &output)
	if err != nil || code != 2 || !strings.Contains(output.String(), "INSUF open_before_pay") || !strings.Contains(output.String(), "[EVENT_NO_ORDER]") {
		t.Fatalf("insufficient evidence narrative: code=%d err=%v output=%s", code, err, output.String())
	}
}
