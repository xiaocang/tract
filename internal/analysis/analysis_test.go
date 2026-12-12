package analysis

import (
	"reflect"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func load(t *testing.T, path string) *checker.Contract {
	t.Helper()
	c, err := checker.LoadContract(path)
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	return c
}

// TestAnalyzeOrderContract pins the model for a real example: a rule whose
// `when` is a bare path, an invariant with field/aggregate expressions.
func TestAnalyzeOrderContract(t *testing.T) {
	c := load(t, "../../examples/order.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if deps.Scope != "order.process" {
		t.Fatalf("scope = %q", deps.Scope)
	}
	if len(deps.Checks) != 4 {
		t.Fatalf("checks = %d, want 4 (1 rule + 3 invariants)", len(deps.Checks))
	}

	byID := map[string]CheckDeps{}
	for _, cd := range deps.Checks {
		byID[cd.ID] = cd
	}

	rule, ok := byID["reject_unknown_item"]
	if !ok {
		t.Fatal("missing rule reject_unknown_item")
	}
	// forbids makes "absent is unprovable" reachable.
	if !rule.NeedsClosure {
		t.Error("rule with forbids must need closure")
	}
	for _, want := range []struct {
		kind  DepKind
		event string
	}{
		{DepEvent, "order.line"},
		{DepEvent, "order.rejected"},
		{DepEvent, "payment.attempt"},
	} {
		if !hasDep(rule.Deps, want.kind, want.event) {
			t.Errorf("rule missing %s %s; got %v", want.kind, want.event, rule.Deps)
		}
	}

	inv, ok := byID["keep_total_consistent"]
	if !ok {
		t.Fatal("missing invariant keep_total_consistent")
	}
	for _, want := range []struct{ event, path string }{
		{"order.recorded", "total"},
		{"order.line", "amount"},
		{"discount.applied", "amount"},
	} {
		if !hasField(inv.Deps, want.event, want.path) {
			t.Errorf("invariant missing field %s.%s; got %v", want.event, want.path, inv.Deps)
		}
	}
	if !inv.NeedsClosure {
		t.Error("invariant using exists/sum must need closure")
	}
}

// TestPurity checks the two properties the acceptance pass looks for: no
// mutation of the input and no state carried between calls.
func TestPurity(t *testing.T) {
	c := load(t, "../../examples/order.tract.yaml")
	before := deepCopyContract(c)

	first, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	second, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("two calls with the same input disagree")
	}
	if !reflect.DeepEqual(c, before) {
		t.Error("AnalyzeContract mutated its input contract")
	}

	// A result cached by object identity would satisfy both checks above:
	// the second call would hit the cache, agree with itself, and leave the
	// input untouched. Changing the input in place must change the answer.
	c.Rules[0].When = `exists(some.other.event)`
	third, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(first, third) {
		t.Error("result did not follow an in-place change to the input: a cross-call cache is in play")
	}
}

// TestDepKindOrder pins the ordinal table itself, not a rendered order. Renaming
// a kind must not move it in the output, and reordering the table must fail here.
func TestDepKindOrder(t *testing.T) {
	want := []struct {
		kind DepKind
		rank int
	}{
		{DepEvent, 0},
		{DepField, 1},
		{DepFact, 2},
		{DepPredicate, 3},
		{DepClosure, 4},
		{DepOrdering, 5},
		{DepUnresolved, 6},
	}
	for _, w := range want {
		if got := depKindRank(w.kind); got != w.rank {
			t.Errorf("depKindRank(%q) = %d, want %d", w.kind, got, w.rank)
		}
	}
	// Sorting must follow the table, not the spelling.
	deps := mergeDeps([]Dependency{
		{Kind: DepUnresolved, Path: []string{"a.b"}},
		{Kind: DepEvent, Event: "z.event"},
		{Kind: DepField, Event: "a.event", Path: []string{"f"}},
		{Kind: DepPredicate, Name: "p"},
	})
	for i := 1; i < len(deps); i++ {
		if depKindRank(deps[i-1].Kind) > depKindRank(deps[i].Kind) {
			t.Fatalf("deps not ordered by rank at %d: %v then %v", i, deps[i-1].Kind, deps[i].Kind)
		}
	}
}

// TestDeterminism checks the ordering rule: dependencies and checks are sorted,
// so output never depends on map iteration.
func TestDeterminism(t *testing.T) {
	c := load(t, "../../examples/order.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, cd := range deps.Checks {
		for i := 1; i < len(cd.Deps); i++ {
			if compareDeps(cd.Deps[i-1], cd.Deps[i]) > 0 {
				t.Fatalf("check %s deps out of order at %d: %v then %v", cd.ID, i, cd.Deps[i-1], cd.Deps[i])
			}
		}
	}
	for i := 1; i < len(deps.Checks); i++ {
		if deps.Checks[i-1].ID >= deps.Checks[i].ID {
			t.Fatalf("checks out of order: %q then %q", deps.Checks[i-1].ID, deps.Checks[i].ID)
		}
	}
}

// TestBarePathIsReportedNotDropped is the core promise of P1-1: a dotted path
// whose attribution needs evidence shows up as unresolved.
func TestBarePathIsReportedNotDropped(t *testing.T) {
	c := load(t, "testdata/bare-path.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps.Unresolved) == 0 {
		t.Fatal("bare path was dropped: Unresolved is empty")
	}
	found := false
	for _, u := range deps.Unresolved {
		if strings.Join(u.Path, ".") == "order.response.body" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bare path order.response.body missing from Unresolved: %v", deps.Unresolved)
	}
	// It must also appear in the check's own dependency list, kind unresolved.
	cd := deps.Checks[0]
	if !hasDep(cd.Deps, DepUnresolved, "") {
		t.Fatalf("check deps missing the unresolved entry: %v", cd.Deps)
	}
	for _, d := range cd.Deps {
		if d.Kind == DepUnresolved && d.Ambiguity == "" {
			t.Error("unresolved dependency must carry an explanation in Ambiguity")
		}
	}
}

// TestPredicateTransitive covers the Via chain: a rule that references a
// predicate must also carry what the predicate needs, marked with the chain.
func TestPredicateTransitive(t *testing.T) {
	c := load(t, "testdata/predicates.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	var via []Dependency
	for _, cd := range deps.Checks {
		if cd.ID != "r1" {
			continue
		}
		for _, d := range cd.Deps {
			if len(d.Via) > 0 {
				via = append(via, d)
			}
		}
	}
	if len(via) == 0 {
		t.Fatal("no dependency carried a precedence chain")
	}
	ok := false
	for _, d := range via {
		if d.Event == "payout.settled" && len(d.Via) >= 1 {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("expected payout.settled through a predicate, got %v", via)
	}
	if len(deps.Predicates) == 0 {
		t.Error("predicates section must report each predicate's own dependencies")
	}
}

func hasDep(deps []Dependency, kind DepKind, event string) bool {
	for _, d := range deps {
		if d.Kind == kind && (event == "" || d.Event == event) {
			return true
		}
	}
	return false
}

func hasField(deps []Dependency, event, path string) bool {
	for _, d := range deps {
		if d.Kind == DepField && d.Event == event && strings.Join(d.Path, ".") == path {
			return true
		}
	}
	return false
}

func compareDeps(a, b Dependency) int {
	if a.Kind != b.Kind {
		return strings.Compare(string(a.Kind), string(b.Kind))
	}
	if a.Event != b.Event {
		return strings.Compare(a.Event, b.Event)
	}
	if p, q := strings.Join(a.Path, "."), strings.Join(b.Path, "."); p != q {
		return strings.Compare(p, q)
	}
	if a.Name != b.Name {
		return strings.Compare(a.Name, b.Name)
	}
	return strings.Compare(strings.Join(a.Via, ">"), strings.Join(b.Via, ">"))
}

func deepCopyContract(c *checker.Contract) *checker.Contract {
	out := *c
	// Preserve nil-vs-empty: a nil map and an empty map are different values for
	// reflect.DeepEqual, and a copy that turns one into the other would make the
	// no-mutation check fail for the wrong reason.
	if c.Facts != nil {
		out.Facts = make(checker.FactBindings, len(c.Facts))
		for k, v := range c.Facts {
			out.Facts[k] = v
		}
	}
	if c.Predicates != nil {
		out.Predicates = make(checker.PredicateBindings, len(c.Predicates))
		for k, v := range c.Predicates {
			out.Predicates[k] = v
		}
	}
	out.Rules = append([]checker.Rule{}, c.Rules...)
	out.Invariants = append([]checker.Invariant{}, c.Invariants...)
	return &out
}
