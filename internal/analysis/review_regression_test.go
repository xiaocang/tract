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
	// Assert isolates the expression: no requires that would themselves need a
	// closed scope to prove an absence.
	plain := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Invariants: []checker.Invariant{{
			ID:     "i1",
			Assert: "field(order.recorded, total) == 1",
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
		Invariants: []checker.Invariant{{
			ID:     "i1",
			Assert: "sum(order.line, amount) > 0",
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

// An assert invariant is one of the eight primitives; reporting an empty
// Prim hid that from every consumer of the model.
func TestAssertPrimitiveIsRecognized(t *testing.T) {
	c := load(t, "../../examples/order.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, cd := range deps.Checks {
		if cd.Kind != "invariant" {
			continue
		}
		if cd.Prim == "" {
			t.Errorf("invariant %q has no primitive", cd.ID)
		}
	}
	seen := map[string]bool{}
	for _, cd := range deps.Checks {
		seen[cd.Prim] = true
	}
	if !seen["assert"] {
		t.Errorf("expected an assert primitive among %v", seen)
	}
}

// preserve compares two occurrences and their data; it never consults the scope
// close, so claiming otherwise sent readers looking for evidence they do not use.
func TestPreserveDoesNotNeedClosure(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "settings.save",
		Invariants: []checker.Invariant{{
			ID:       "keep",
			Preserve: []string{"enabled"},
			From:     "settings.before",
			To:       "settings.after",
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if deps.Checks[0].NeedsClosure {
		t.Error("preserve does not consult the scope close")
	}
}

// A missing required event is only provably missing in a closed scope: the
// checker routes that through absenceUncertain, so requires depends on closure
// just as forbids does.
func TestRequiresNeedsClosureForAbsence(t *testing.T) {
	rule := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Rules: []checker.Rule{{ID: "r1", When: "exists(order.line)", Requires: []string{"order.rejected"}}},
	}
	deps, err := AnalyzeContract(rule)
	if err != nil {
		t.Fatal(err)
	}
	if !deps.Checks[0].NeedsClosure {
		t.Error("a rule with requires needs a closed scope to prove the absence")
	}

	inv := &checker.Contract{
		Spec:       checker.ContractSpec,
		Scope:      "s",
		Invariants: []checker.Invariant{{ID: "i1", Requires: []string{"order.rejected"}}},
	}
	deps, err = AnalyzeContract(inv)
	if err != nil {
		t.Fatal(err)
	}
	if !deps.Checks[0].NeedsClosure {
		t.Error("a requires invariant needs a closed scope to prove the absence")
	}
}

// A field read inside any(...) is attributable to the bound event without any
// evidence, so dropping it left the model silently incomplete.
func TestBoundOccurrenceFieldsAreAttributed(t *testing.T) {
	c := load(t, "../../examples/order.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ check, event, path string }{
		{"reject_unknown_item", "order.line", "catalog_found"},
		{"retry_transient_charge_once", "payment.attempt", "status"},
	}
	for _, w := range want {
		found := false
		for _, cd := range deps.Checks {
			if cd.ID == w.check && hasField(cd.Deps, w.event, w.path) {
				found = true
			}
		}
		if !found {
			t.Errorf("check %q missing bound field %s.%s", w.check, w.event, w.path)
		}
	}
}

// Inside on_error the filter reads the error object of the trigger event, which
// only the primitive knows. Left unattributed, an err.* read vanished from the
// model entirely.
func TestOnErrorFilterErrFieldsAreAttributed(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Invariants: []checker.Invariant{{
			ID:       "i1",
			OnError:  "request",
			When:     "err.status == 503",
			Requires: []string{"retry"},
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	cd := deps.Checks[0]
	found := false
	for _, d := range cd.Deps {
		if d.Kind == DepField && d.Event == "request" && strings.Join(d.Path, ".") == "status" && d.ErrObject {
			found = true
		}
	}
	if !found {
		t.Fatalf("err.status not attributed to the trigger event; got %v", cd.Deps)
	}
}

// evalPreserve reads each operand as one literal top-level key, so a key that
// contains a dot stays a single segment. Splitting it described a different
// field from the one actually compared.
func TestPreserveKeysAreLiteral(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "settings.save",
		Invariants: []checker.Invariant{{
			ID:       "keep",
			Preserve: []string{"config.version"},
			From:     "settings.before",
			To:       "settings.after",
		}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range deps.Checks[0].Deps {
		if d.Kind != DepField || d.Event != "settings.before" {
			continue
		}
		if len(d.Path) == 1 && d.Path[0] == "config.version" {
			found = true
		} else {
			t.Errorf("preserve key reported as %v, want one literal segment", d.Path)
		}
	}
	if !found {
		t.Fatalf("literal preserve key missing; got %v", deps.Checks[0].Deps)
	}
}

// The predicate summary must name the predicate a dependency came from, not the
// predicate it was found in.
func TestPredicateSummaryKeepsReferencedNames(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Predicates: checker.PredicateBindings{
			"p_outer": "p_inner",
			"p_inner": "exists(order.line)",
		},
		Rules: []checker.Rule{{ID: "r1", When: "p_outer", Requires: []string{"order.rejected"}}},
	}
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	var refs []string
	for _, d := range deps.Predicates {
		if d.Kind == DepPredicate {
			refs = append(refs, d.Name)
		}
	}
	if !containsStr(refs, "p_inner") {
		t.Fatalf("p_outer's reference to p_inner lost in the predicate summary: %v", refs)
	}
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// A whole-data read (`it.data != null`) depends on more than the event existing,
// so it must not be reported as a bare event dependency.
func TestWholeDataReadIsReported(t *testing.T) {
	c := load(t, "testdata/whole-data.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range deps.Checks[0].Deps {
		if d.Kind == DepField && d.Event == "request" && len(d.Path) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("whole-data read missing from the model: %v", deps.Checks[0].Deps)
	}
}

// A literal key containing a dot and a nested path of the same spelling are two
// different fields. Merging them would silently drop one of the reads.
func TestPathSegmentsAreNotMergedAcrossSpellings(t *testing.T) {
	c := load(t, "testdata/dotted-key.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	var literal, nested bool
	for _, cd := range deps.Checks {
		for _, d := range cd.Deps {
			if d.Kind != DepField || d.Event != "settings.before" {
				continue
			}
			switch {
			case len(d.Path) == 1 && d.Path[0] == "config.version":
				literal = true
			case len(d.Path) == 2 && d.Path[0] == "config" && d.Path[1] == "version":
				nested = true
			}
		}
	}
	if !literal || !nested {
		t.Fatalf("expected both the literal key and the nested path; literal=%v nested=%v", literal, nested)
	}
}

// evalOnError reads the trigger's error object for every occurrence and skips
// the ones where it is nil, so that object is a dependency even when the filter
// never mentions it.
func TestOnErrorDependsOnTheTriggerErrorObject(t *testing.T) {
	c := &checker.Contract{
		Spec:  checker.ContractSpec,
		Scope: "s",
		Invariants: []checker.Invariant{{
			ID: "i1", OnError: "request", Requires: []string{"retry"},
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
	t.Fatalf("trigger error object not reported: %v", deps.Checks[0].Deps)
}
