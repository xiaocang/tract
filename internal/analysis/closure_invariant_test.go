package analysis

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/xiaocang/tract/checker"
)

// The eight primitives, whatever a new one is called. Keeping this list next to
// the invariant test means adding a primitive without classifying it fails here.
var knownPrimitives = map[string]bool{
	"rule": true, "requires": true, "forbids": true, "precedes": true,
	"preserve": true, "count": true, "on_error": true, "async_from": true,
	"assert": true,
}

// Every check must be classified. An empty or unknown Prim means a primitive was
// added to the checker and never taught to this model -- the origin of several
// bugs in review.
func TestEveryCheckHasAKnownPrimitive(t *testing.T) {
	for _, path := range contractFiles(t) {
		c, err := LoadContractFile(path, siblingDialectDir(path))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		deps, err := AnalyzeContract(c)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, cd := range deps.Checks {
			if cd.Prim == "" {
				t.Errorf("%s: check %q has no primitive", path, cd.ID)
			} else if !knownPrimitives[cd.Prim] {
				t.Errorf("%s: check %q has unknown primitive %q", path, cd.ID, cd.Prim)
			}
		}
	}
}

// NeedsClosure must match what the checker actually does, not what we believe it
// does. Each case below is a contract whose only possible source of INSUF is an
// unterminated scope: the run is deliberately left without a close record. If the
// verdict is INSUF, the primitive consulted the scope's completion; if it decided
// PASS or FAIL, it did not.
//
// This is the invariant that keeps the field honest. NeedsClosure has no consumer
// yet, so a wrong value could otherwise sit there until the CLI starts printing it.
func TestNeedsClosureMatchesCheckerBehaviour(t *testing.T) {
	cases := []struct {
		name     string
		contract *checker.Contract
		evidence []map[string]any
	}{
		{
			name: "rule_requires",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Rules: []checker.Rule{{
				ID: "r1", When: "field(order.line, amount) > 0", Requires: []string{"order.rejected"},
			}}},
			evidence: []map[string]any{event("order.line", 2, map[string]any{"amount": 5})},
		},
		{
			name: "rule_forbids",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Rules: []checker.Rule{{
				ID: "r1", When: "field(order.line, amount) > 0", Forbids: []string{"order.rejected"},
			}}},
			evidence: []map[string]any{event("order.line", 2, map[string]any{"amount": 5})},
		},
		{
			name: "invariant_requires",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Requires: []string{"order.rejected"},
			}}},
			evidence: []map[string]any{},
		},
		{
			name: "invariant_forbids",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Forbids: []string{"order.rejected"},
			}}},
			evidence: []map[string]any{},
		},
		{
			name: "invariant_precedes",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Precedes: []string{"order.line", "order.recorded"},
			}}},
			// Wrong order, so the answer is FAIL without any need for a close.
			evidence: []map[string]any{
				event("order.recorded", 2, nil),
				event("order.line", 3, map[string]any{"amount": 1}),
			},
		},
		{
			name: "invariant_preserve",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Preserve: []string{"enabled"}, From: "settings.before", To: "settings.after",
			}}},
			evidence: []map[string]any{
				event("settings.before", 2, map[string]any{"enabled": true}),
				event("settings.after", 3, map[string]any{"enabled": true}),
			},
		},
		{
			name: "invariant_count",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Count: "order.line", Bound: "<= 1",
			}}},
			// One occurrence satisfies the bound, so the only thing left to decide
			// is whether the count is final -- which an open scope cannot answer.
			// (Two occurrences would fail outright, and a FAIL is decidable without
			// a close, so that evidence would prove nothing.)
			evidence: []map[string]any{
				event("order.line", 2, nil),
			},
		},
		{
			name: "invariant_on_error",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", OnError: "request", Requires: []string{"retry"},
			}}},
			evidence: []map[string]any{errorEvent("request", 2)},
		},
		{
			name: "invariant_async_from",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", AsyncFrom: "job.spawn", Target: "job.done",
			}}},
			evidence: []map[string]any{
				spawnEvent("job.spawn", 2),
				childEvent("job.done", 3, "spawn-1"),
			},
		},
		{
			name: "invariant_assert",
			contract: &checker.Contract{Spec: checker.ContractSpec, Scope: "s", Invariants: []checker.Invariant{{
				ID: "i1", Assert: "field(order.recorded, total) > 0",
			}}},
			evidence: []map[string]any{event("order.recorded", 2, map[string]any{"total": 5})},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deps, err := AnalyzeContract(tc.contract)
			if err != nil {
				t.Fatal(err)
			}
			if len(deps.Checks) != 1 {
				t.Fatalf("expected one check, got %d", len(deps.Checks))
			}
			modelSays := deps.Checks[0].NeedsClosure

			// An unterminated scope: every event is present, but no close record.
			path := writeEvidence(t, tc.name, append([]map[string]any{scopeEvent(2)}, tc.evidence...))
			ev, err := checker.LoadEvidence(path)
			if err != nil {
				t.Fatalf("load evidence: %v", err)
			}
			report, err := checker.Check(tc.contract, ev)
			if err != nil {
				t.Fatalf("check: %v", err)
			}
			if len(report.Rules) != 1 {
				t.Fatalf("expected one verdict, got %d", len(report.Rules))
			}
			status := report.Rules[0].Status
			behaviourSays := status == checker.Insuf

			if modelSays != behaviourSays {
				t.Fatalf("the model and the checker disagree about needing a closed scope: "+
					"model NeedsClosure=%v, checker verdict=%s in an open scope (%v)",
					modelSays, status, report.Rules[0].Reason)
			}
		})
	}
}

func scopeEvent(seq int) map[string]any {
	return map[string]any{
		"type": "event", "id": "s", "seq": seq, "name": "s", "kind": "scope",
		"trace_id": "t1", "scope_id": "s",
	}
}

func event(name string, seq int, data map[string]any) map[string]any {
	e := map[string]any{
		"type": "event", "id": fmt.Sprintf("%s-%d", name, seq), "seq": seq, "name": name, "kind": "emit",
		"trace_id": "t1", "scope_id": "s",
	}
	if data != nil {
		e["data"] = data
	}
	return e
}

func errorEvent(name string, seq int) map[string]any {
	e := event(name, seq, nil)
	e["err"] = map[string]any{"message": "boom"}
	return e
}

func spawnEvent(name string, seq int) map[string]any {
	e := event(name, seq, nil)
	e["kind"] = "spawn"
	return e
}

func childEvent(name string, seq int, parent string) map[string]any {
	e := event(name, seq, nil)
	e["parent_id"] = parent
	return e
}

// writeEvidence writes one evidence file with a meta line and no close record.
func writeEvidence(t *testing.T, name string, lines []map[string]any) string {
	t.Helper()
	rows := []map[string]any{{
		"type": "meta", "spec": "tract-evidence/0.1", "run_id": name, "sdk": "test/0.1", "ts": 0,
	}}
	rows = append(rows, lines...)
	path := filepath.Join(t.TempDir(), name+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, row := range rows {
		if err := enc.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	return path
}
