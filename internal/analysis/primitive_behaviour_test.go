package analysis

import (
	"testing"

	"github.com/xiaocang/tract/checker"
)

// Expression nodes get the same treatment in the checker package: build a
// decidable passing case, perturb one dimension of the evidence, and require the
// model to name that dimension when the verdict moves. Primitive-level checks
// live here because only the analysis layer knows what a primitive implies.

func verdictOfContract(t *testing.T, c *checker.Contract, events []*checker.Event) checker.Status {
	t.Helper()
	root := &checker.Event{ID: "root", Name: c.Scope, Kind: "scope"}
	evd := &checker.Evidence{Subtrees: []*checker.Subtree{{
		ScopeID: c.Scope,
		Root:    root,
		Events:  events,
		Close:   &checker.Close{ScopeID: c.Scope, Complete: true},
	}}}
	rep, err := checker.Check(c, evd)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	for _, v := range rep.Rules {
		return v.Status
	}
	t.Fatal("no verdicts")
	return ""
}

func seqEvents(pairs ...any) []*checker.Event {
	var out []*checker.Event
	for i := 0; i < len(pairs); i += 2 {
		name := pairs[i].(string)
		seq := int64(pairs[i+1].(int))
		out = append(out, &checker.Event{ID: name, Name: name, Seq: seq, Kind: "emit"})
	}
	return out
}

// on_error judges every requires name relative to the trigger's sequence, so
// swapping them must change the verdict and the model must say order matters.
func TestOnErrorModelCoversOrdering(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "retry.op",
		Invariants: []checker.Invariant{{
			ID: "retried", OnError: "request", Requires: []string{"retry.attempt"},
		}},
	}
	passing := seqEvents("request", 1, "retry.attempt", 2)
	passing[0].Err = map[string]any{"status": 503}
	reversed := seqEvents("request", 2, "retry.attempt", 1)
	reversed[0].Err = map[string]any{"status": 503}

	if got := verdictOfContract(t, c, passing); got != checker.Pass {
		t.Fatalf("base evidence must pass, got %s", got)
	}
	if got := verdictOfContract(t, c, reversed); got == checker.Pass {
		t.Fatalf("reversing the two events must change the verdict, still %s", got)
	}

	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deps.Checks[0].Deps {
		if d.Kind == DepOrdering && d.Event == "request" {
			return
		}
	}
	t.Fatalf("the verdict depends on request's order but the model has no ordering dependency for it: %v", deps.Checks[0].Deps)
}

// The trigger's error object decides whether the invariant is exercised at all.
func TestOnErrorModelCoversTriggerErrorObject(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "retry.op",
		Invariants: []checker.Invariant{{
			ID: "retried", OnError: "request", Requires: []string{"retry.attempt"},
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deps.Checks[0].Deps {
		if d.Kind == DepField && d.Event == "request" && d.ErrObject {
			return
		}
	}
	t.Fatalf("trigger error object missing: %v", deps.Checks[0].Deps)
}
