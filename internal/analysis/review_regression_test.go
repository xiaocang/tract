package analysis

import (
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

// These cases pin the four operand and closure mistakes a review of the first
// version found. Each one produced a dependency list that looked plausible and
// was wrong, so each gets a test that fails on the old behaviour.

// on_error carries a requires/forbids list for "what must (not) follow the
// error". The checker deliberately does not let those lists select the
// primitive, so neither may this model.
func TestOnErrorKeepsTriggerAndOperands(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "retry.op",
		Invariants: []checker.Invariant{{
			ID:       "retry_once",
			OnError:  "request",
			Requires: []string{"retry"},
			Forbids:  []string{"give_up"},
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	cd := deps.Checks[0]
	if cd.Prim != "on_error" {
		t.Fatalf("prim = %q, want on_error", cd.Prim)
	}
	for _, want := range []string{"request", "retry", "give_up"} {
		if !hasDep(cd.Deps, DepEvent, want) {
			t.Errorf("on_error missing event %q; got %v", want, cd.Deps)
		}
	}
	if !cd.NeedsClosure {
		t.Error("on_error with forbids needs a closed scope to prove absence")
	}
	if got := deps.ByEvent["request"]; len(got) == 0 {
		t.Error("trigger event missing from the reverse index")
	}
}

// preserve lists data keys, not events. Reporting them as events invented
// dependencies that no evidence could satisfy, and hid the fields actually read.
func TestPreserveUsesEndpointsAndFields(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "settings.save",
		Invariants: []checker.Invariant{{
			ID:       "keep",
			Preserve: []string{"enabled", "threshold"},
			From:     "settings.before",
			To:       "settings.after",
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	cd := deps.Checks[0]
	if cd.Prim != "preserve" {
		t.Fatalf("prim = %q, want preserve", cd.Prim)
	}
	for _, bogus := range []string{"enabled", "threshold"} {
		if hasDep(cd.Deps, DepEvent, bogus) {
			t.Errorf("%q is a data key, not an event, but it was reported as an event dependency", bogus)
		}
		if _, ok := deps.ByEvent[bogus]; ok {
			t.Errorf("%q leaked into the reverse index", bogus)
		}
	}
	for _, want := range []struct{ event, path string }{
		{"settings.before", "enabled"},
		{"settings.after", "enabled"},
		{"settings.before", "threshold"},
		{"settings.after", "threshold"},
	} {
		if !hasField(cd.Deps, want.event, want.path) {
			t.Errorf("missing field %s.%s; got %v", want.event, want.path, cd.Deps)
		}
	}
}

// A plain field read resolves in an open scope; an aggregate over the same field
// does not. Kind alone cannot tell them apart, so the closure answer has to come
// from the operator that produced the dependency.
func TestFieldReadIsNotClosureDependent(t *testing.T) {
	plain := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Rules: []checker.Rule{{
			ID:       "r1",
			When:     "field(order.recorded, total) == 1",
			Requires: []string{"order.rejected"},
		}},
	}
	deps, err := AnalyzeContract(plain)
	if err != nil {
		t.Fatal(err)
	}
	if deps.Checks[0].NeedsClosure {
		t.Error("a plain field read does not consult the scope close")
	}

	agg := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Rules: []checker.Rule{{
			ID:       "r1",
			When:     "sum(order.line, amount) > 0",
			Requires: []string{"order.rejected"},
		}},
	}
	deps, err = AnalyzeContract(agg)
	if err != nil {
		t.Fatal(err)
	}
	if !deps.Checks[0].NeedsClosure {
		t.Error("sum aggregates over every occurrence, so it needs the close")
	}
}

// A predicate that reaches another predicate must keep both names: dropping them
// makes the nested dependency anonymous, and two of them collapse into one.
func TestNestedPredicatesKeepNames(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Predicates: checker.PredicateBindings{
			"p_outer": "p_mid",
			"p_mid":   "p_inner",
			"p_inner": "exists(order.line)",
		},
		Rules: []checker.Rule{{
			ID:       "r1",
			When:     "p_outer",
			Requires: []string{"order.rejected"},
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	cd := deps.Checks[0]
	named := map[string]bool{}
	for _, d := range cd.Deps {
		if d.Kind == DepPredicate {
			named[d.Name] = true
			if d.Name == "" {
				t.Errorf("predicate dependency with an empty name: %v", cd.Deps)
			}
			if d.String() == "" {
				t.Error("predicate dependency renders as an empty string")
			}
		}
	}
	for _, want := range []string{"p_outer", "p_mid", "p_inner"} {
		if !named[want] {
			t.Errorf("predicate %q lost from the dependency list: %v", want, cd.Deps)
		}
	}
	// The innermost event must arrive too, with a chain that names it.
	foundChain := false
	for _, d := range cd.Deps {
		if d.Event == "order.line" && strings.Join(d.Via, ">") != "" {
			foundChain = true
		}
	}
	if !foundChain {
		t.Errorf("expected order.line through the predicate chain; got %v", cd.Deps)
	}
}
