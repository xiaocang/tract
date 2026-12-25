package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckRequiresScenarioCoverageOnRequest(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	evidence := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	for _, args := range [][]string{
		{"check", contract, evidence},
		{"check", "--dry-run", contract},
		{"check", "--contract", contract, "--evidence", evidence},
	} {
		var output bytes.Buffer
		code, err := Run(args, &output)
		if code != 0 || err != nil {
			t.Fatalf("legacy check %v: exit %d, error %v, output %q", args, code, err, output.String())
		}
		output.Reset()
		code, err = Run(append(args, "--require-scenario-coverage"), &output)
		if code != 3 || err == nil || !strings.Contains(err.Error(), "needs a scenario_coverage declaration") {
			t.Fatalf("required declaration for %v: exit %d, error %v, output %q", args, code, err, output.String())
		}
	}
}

func TestCheckReportsScenarioCoverageInCLIFormats(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "coverage.tract.yaml", `
spec: tract/0.1
scope: fixture.run
scenario_coverage:
  expected: [a, b]
  discriminator: {from: fixture.identity, path: id}
invariants:
  - id: ends_well
    requires: [fixture.done]
`)
	evidence := writeFile(t, dir, "partial.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"run","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"t","scope_id":"a","seq":1,"name":"fixture.run","kind":"scope"}
{"type":"event","id":"id","trace_id":"t","scope_id":"a","seq":2,"name":"fixture.identity","kind":"emit","data":{"id":"a"}}
{"type":"event","id":"done","trace_id":"t","scope_id":"a","seq":3,"name":"fixture.done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"a","complete":true,"pending_async":0}
`)
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{
			[]string{"check", contract, evidence},
			[]string{"INSUF scenario-coverage", `expected scenario "b" was not recorded`},
		},
		{
			[]string{"check", contract, evidence, "--format", "tree"},
			[]string{"INSUF scenario-coverage", `expected scenario "b" was not recorded`},
		},
		{
			[]string{"check", contract, evidence, "--format", "json", "--explain"},
			[]string{`"code": "SCENARIO_MISSING"`, `"event": "fixture.identity"`, `"origin": "observed"`},
		},
		{
			[]string{"check", "--contract", contract, "--evidence", evidence, "--format", "json"},
			[]string{`"code":"SCENARIO_MISSING"`, `"code":"SCENARIO_GATE_BLOCKED"`},
		},
	} {
		var output bytes.Buffer
		code, err := Run(tc.args, &output)
		if code != 2 || err != nil {
			t.Fatalf("check %v: exit %d, error %v, output %q", tc.args, code, err, output.String())
		}
		for _, want := range tc.want {
			if !strings.Contains(output.String(), want) {
				t.Errorf("check %v: expected %q in %s", tc.args, want, output.String())
			}
		}
	}
}

func TestBehaviorCoverageIncludesScenarioVerdict(t *testing.T) {
	dir := t.TempDir()
	behavior := writeFile(t, dir, "behavior.yaml", `
spec: tract-behavior/0.1
kind: behavior
rules:
  - id: response
    description: The system MUST return the expected response.
`)
	contract := writeFile(t, dir, "coverage.tract.yaml", `
spec: tract/0.1
scope: fixture.run
behavior_ref: [behavior.yaml#response]
scenario_coverage:
  expected: [a]
  discriminator: {from: fixture.identity, path: id}
  comparisons:
    - expected: {from: fixture.expected, path: value}
      observed: {from: fixture.actual, path: value}
invariants:
  - id: completes
    requires: [fixture.actual]
`)
	const complete = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"run","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"t","scope_id":"a","seq":1,"name":"fixture.run","kind":"scope"}
{"type":"event","id":"id","trace_id":"t","scope_id":"a","seq":2,"name":"fixture.identity","kind":"emit","data":{"id":"a"}}
{"type":"event","id":"expected","trace_id":"t","scope_id":"a","seq":3,"name":"fixture.expected","kind":"emit","data":{"value":42}}
{"type":"event","id":"actual","trace_id":"t","scope_id":"a","seq":4,"name":"fixture.actual","kind":"emit","data":{"value":42}}
{"type":"close","trace_id":"t","scope_id":"a","complete":true,"pending_async":0}
`
	for _, tc := range []struct {
		name, evidence, want string
		code                 int
	}{
		{"complete", complete, "VERIFIED", 0},
		{"wrong type", strings.Replace(complete, `"fixture.actual","kind":"emit","data":{"value":42}`, `"fixture.actual","kind":"emit","data":{"value":"42"}`, 1), "VIOLATED", 1},
		{"missing operand", strings.Replace(complete, `"fixture.actual","kind":"emit","data":{"value":42}`, `"fixture.actual","kind":"emit","data":{}`, 1), "INSUFFICIENT", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			evidence := writeFile(t, t.TempDir(), "run.jsonl", tc.evidence)
			var output bytes.Buffer
			code, err := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", evidence}, &output)
			if code != tc.code || err != nil {
				t.Fatalf("want exit %d, got %d/%v\n%s", tc.code, code, err, output.String())
			}
			var document coverageDocument
			if err := json.Unmarshal(output.Bytes(), &document); err != nil {
				t.Fatal(err)
			}
			if len(document.Behaviors) != 1 || string(document.Behaviors[0].State) != tc.want {
				t.Fatalf("want state %s, got %s", tc.want, output.String())
			}
		})
	}
}
