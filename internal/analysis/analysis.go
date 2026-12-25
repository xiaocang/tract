// Package analysis builds a static dependency model of a tract contract.
//
// It is a read-only layer on top of checker: it never changes a verdict, never
// mutates the *checker.Contract it is given, and keeps no state between calls.
// The checker package stays the only owner of the eight primitives and the
// three-valued decision; this package only answers "what does this contract
// need from the evidence".
package analysis

import (
	"fmt"
	"sort"
	"strings"

	"github.com/xiaocang/tract/checker"
)

// DepKind classifies one dependency. The set is intentionally small; each kind
// corresponds to something an evidence file can or cannot supply.
type DepKind string

const (
	// DepEvent needs the named event to occur at all.
	DepEvent DepKind = "event"
	// DepField needs one field inside the named event's data.
	DepField DepKind = "field"
	// DepFact needs a declared fact (exactly one occurrence of its event).
	DepFact DepKind = "fact"
	// DepPredicate names a declared predicate referenced by the expression.
	DepPredicate DepKind = "predicate"
	// DepClosure means the primitive cannot decide without a reliable scope
	// close: "absent" is unprovable in an unterminated scope.
	DepClosure DepKind = "closure"
	// DepOrdering needs sequence order between occurrences.
	DepOrdering DepKind = "ordering"
	// DepUnresolved is a bare dotted path whose event-name attribution needs the
	// event names in the evidence. It is reported, never dropped.
	DepUnresolved DepKind = "unresolved"
)

// Origin separates "the contract mentions this" from "this run used it".
type Origin string

const (
	// OriginStatic comes from the contract alone and needs no evidence.
	OriginStatic Origin = "static"
	// OriginObserved is set by Observe when the run actually referenced it.
	OriginObserved Origin = "observed"
)

// Dependency is one thing a check needs.
type Dependency struct {
	Kind   DepKind  `json:"kind"`
	Event  string   `json:"event,omitempty"` // DepEvent / DepField / DepFact / DepOrdering
	Path   []string `json:"path,omitempty"`  // DepField / DepFact / DepUnresolved
	Name   string   `json:"name,omitempty"`  // DepFact / DepPredicate
	Via    []string `json:"via,omitempty"`   // predicate chain this dependency arrived through, if any
	Origin Origin   `json:"origin"`
	// ErrObject marks a field read from the event's error object rather than its
	// data.
	ErrObject bool `json:"err_object,omitempty"`
	// NeedsClosure is true when the operator behind this dependency consults the
	// scope's completion.
	NeedsClosure bool `json:"needs_closure,omitempty"`
	// Ambiguity is non-empty when the attribution itself is uncertain. A reader
	// must treat this as information, not as an error: a contract written
	// against events named "a.b" is genuinely ambiguous without evidence.
	Ambiguity string `json:"ambiguity,omitempty"`
}

// depKindRank gives each kind a fixed ordinal. Output order must not depend on
// the English spelling of these names: renaming a kind would otherwise silently
// reorder every list. The table is asserted by tests, so adding a kind is a
// deliberate act, and reordering them is caught.
func depKindRank(k DepKind) int {
	switch k {
	case DepEvent:
		return 0
	case DepField:
		return 1
	case DepFact:
		return 2
	case DepPredicate:
		return 3
	case DepClosure:
		return 4
	case DepOrdering:
		return 5
	case DepUnresolved:
		return 6
	}
	return 99
}

// String renders a dependency the way it appears in a contract.
func (d Dependency) String() string {
	switch d.Kind {
	case DepField, DepFact:
		return d.Event + "." + strings.Join(d.Path, ".")
	case DepPredicate:
		return d.Name
	case DepUnresolved:
		return strings.Join(d.Path, ".")
	case DepClosure:
		return "scope closure"
	default:
		return d.Event
	}
}

// CheckDeps is one rule's or invariant's dependency set.
type CheckDeps struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "rule" | "invariant" | "scenario_coverage"
	// Prim identifies an invariant primitive, rule, or scenario coverage gate.
	Prim string `json:"primitive"`
	// NeedsClosure is true when this check cannot decide in an unterminated
	// scope. That is true for the absence-shaped primitives, and also for any
	// check whose expressions use an operator that counts occurrences or needs
	// the scope to be complete (exists, count, any, followed_by, sum, extrema).
	NeedsClosure bool         `json:"needs_closure"`
	Deps         []Dependency `json:"deps"`
}

// UnresolvedRef names a bare path whose event attribution needs evidence.
type UnresolvedRef struct {
	CheckID string   `json:"check_id"`
	Path    []string `json:"path"`
	Via     []string `json:"via,omitempty"`
}

// ContractDeps is the whole contract's dependency model.
type ContractDeps struct {
	Scope      string       `json:"scope"`
	Checks     []CheckDeps  `json:"checks"`
	Facts      []Dependency `json:"facts"`
	Predicates []Dependency `json:"predicates"`
	// ByEvent maps an event name to the check ids that depend on it.
	ByEvent map[string][]string `json:"by_event"`
	// Unresolved lists bare paths that cannot be attributed without evidence.
	// Its presence is the signal that a dependency list is incomplete by
	// construction rather than by bug.
	Unresolved []UnresolvedRef `json:"unresolved"`
}

// AnalyzeContract builds the static dependency model.
//
// It is pure: the *checker.Contract is only read, and two calls with equal input
// produce equal output. Nothing is cached across calls.
func AnalyzeContract(c *checker.Contract) (*ContractDeps, error) {
	if c == nil {
		return nil, fmt.Errorf("contract is required")
	}
	out := &ContractDeps{Scope: c.Scope, ByEvent: map[string][]string{}}

	factDeps, err := factDependencies(c)
	if err != nil {
		return nil, err
	}
	out.Facts = factDeps

	predDeps, err := predicateDependencies(c)
	if err != nil {
		return nil, err
	}
	out.Predicates = predDeps

	if scenarios := c.ScenarioCoverage; scenarios != nil {
		deps := []Dependency{{Kind: DepClosure, Origin: OriginStatic, NeedsClosure: true}}
		addOperand := func(operand checker.Fact) {
			deps = append(deps, Dependency{
				Kind: DepField, Event: operand.From, Path: splitPath(operand.Path), Origin: OriginStatic, NeedsClosure: true,
			})
		}
		addOperand(scenarios.Discriminator)
		for _, comparison := range scenarios.Comparisons {
			addOperand(comparison.Expected)
			addOperand(comparison.Observed)
		}
		out.Checks = append(out.Checks, CheckDeps{
			ID: checker.ScenarioCoverageID, Kind: checker.ScenarioCoverageKind, Prim: checker.ScenarioCoverageKind,
			NeedsClosure: true, Deps: mergeDeps(deps),
		})
	}
	for _, r := range c.Rules {
		cd, err := ruleDeps(c, r)
		if err != nil {
			return nil, err
		}
		out.Checks = append(out.Checks, cd)
	}
	for _, inv := range c.Invariants {
		cd, err := invariantDeps(c, inv)
		if err != nil {
			return nil, err
		}
		out.Checks = append(out.Checks, cd)
	}

	sort.SliceStable(out.Checks, func(i, j int) bool { return out.Checks[i].ID < out.Checks[j].ID })
	for _, cd := range out.Checks {
		for _, d := range cd.Deps {
			// The reverse index is an event-name index: predicate references and
			// unresolved paths carry no event and must not create an "" entry.
			if d.Event != "" {
				out.ByEvent[d.Event] = append(out.ByEvent[d.Event], cd.ID)
			}
			if d.Kind == DepUnresolved {
				out.Unresolved = append(out.Unresolved, UnresolvedRef{CheckID: cd.ID, Path: d.Path, Via: d.Via})
			}
		}
	}
	for name := range out.ByEvent {
		ids := out.ByEvent[name]
		sort.Strings(ids)
		out.ByEvent[name] = dedupeStrings(ids)
	}
	sort.SliceStable(out.Unresolved, func(i, j int) bool {
		if out.Unresolved[i].CheckID != out.Unresolved[j].CheckID {
			return out.Unresolved[i].CheckID < out.Unresolved[j].CheckID
		}
		return strings.Join(out.Unresolved[i].Path, ".") < strings.Join(out.Unresolved[j].Path, ".")
	})
	return out, nil
}

func factDependencies(c *checker.Contract) ([]Dependency, error) {
	names := make([]string, 0, len(c.Facts))
	for name := range c.Facts {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Dependency, 0, len(names))
	for _, name := range names {
		f := c.Facts[name]
		if strings.TrimSpace(f.From) == "" {
			return nil, fmt.Errorf("fact %q: from must not be blank", name)
		}
		out = append(out, Dependency{
			Kind:   DepFact,
			Name:   name,
			Event:  f.From,
			Path:   splitPath(f.Path),
			Origin: OriginStatic,
		})
	}
	return out, nil
}

// predicateDependencies reports each predicate's own dependencies, so a reader
// can say "rule r1 needs p1" and "p1 needs these events" as separate facts.
func predicateDependencies(c *checker.Contract) ([]Dependency, error) {
	names := make([]string, 0, len(c.Predicates))
	for name := range c.Predicates {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Dependency, 0, len(names))
	for _, name := range names {
		deps, err := exprDeps(c, c.Predicates[name], []string{name})
		if err != nil {
			return nil, err
		}
		// The owning predicate is already first in Via (passed above); overwriting
		// Name here would rename a nested predicate reference after its owner.
		out = append(out, deps...)
	}
	return out, nil
}

func ruleDeps(c *checker.Contract, r checker.Rule) (CheckDeps, error) {
	cd := CheckDeps{ID: r.ID, Kind: "rule", Prim: "rule"}
	needsClosure := false
	if strings.TrimSpace(r.When) != "" {
		deps, err := exprDeps(c, r.When, nil)
		if err != nil {
			return cd, fmt.Errorf("rule %q: %w", r.ID, err)
		}
		cd.Deps = append(cd.Deps, deps...)
		needsClosure = needsClosure || exprNeedsClosure(r.When, c)
	}
	// requires/forbids name events directly; forbids is an absence claim.
	for _, name := range r.Requires {
		cd.Deps = append(cd.Deps, Dependency{Kind: DepEvent, Event: name, Origin: OriginStatic})
		// "required event never appeared" is only provable in a closed scope.
		needsClosure = true
	}
	for _, name := range r.Forbids {
		cd.Deps = append(cd.Deps, Dependency{Kind: DepEvent, Event: name, Origin: OriginStatic})
		needsClosure = true
	}
	cd.NeedsClosure = needsClosure
	cd.Deps = mergeDeps(cd.Deps)
	return cd, nil
}

func invariantDeps(c *checker.Contract, inv checker.Invariant) (CheckDeps, error) {
	cd := CheckDeps{ID: inv.ID, Kind: "invariant"}
	prim, events, fields, needsClosure := invariantPrimitive(inv)
	cd.Prim = prim
	cd.NeedsClosure = needsClosure

	for _, name := range events {
		cd.Deps = append(cd.Deps, Dependency{Kind: DepEvent, Event: name, Origin: OriginStatic})
	}
	cd.Deps = append(cd.Deps, fields...)
	errEvent := ""
	if prim == "on_error" {
		errEvent = inv.OnError
	}
	for _, expr := range []struct{ label, src string }{
		{"when", inv.When},
		{"assert", inv.Assert},
	} {
		if strings.TrimSpace(expr.src) == "" {
			continue
		}
		deps, err := exprDepsBound(c, expr.src, nil, checker.ExprBinding{Error: errEvent})
		if err != nil {
			return cd, fmt.Errorf("invariant %q %s: %w", inv.ID, expr.label, err)
		}
		cd.Deps = append(cd.Deps, deps...)
		if exprNeedsClosure(expr.src, c) {
			cd.NeedsClosure = true
		}
	}
	cd.Deps = mergeDeps(cd.Deps)
	return cd, nil
}

// invariantPrimitive reports the primitive, the events it names directly, the
// field dependencies it implies, and whether it needs a reliable scope close.
//
// The primitive is selected in the same order the checker uses: on_error first,
// because a contract may carry requires/forbids alongside an error trigger and
// the checker deliberately does not let those lists select the primitive.
//
// Three operands are not event names, and treating them as such would invent
// dependencies: preserve lists data keys read from both endpoints, count names
// one event, and async_from names a spawn event plus the event it must father.
func invariantPrimitive(inv checker.Invariant) (prim string, events []string, fields []Dependency, needsClosure bool) {
	var orderings []string
	defer func() {
		for _, name := range orderings {
			if strings.TrimSpace(name) == "" {
				continue
			}
			fields = append(fields, Dependency{
				Kind:   DepOrdering,
				Event:  name,
				Origin: OriginStatic,
			})
		}
	}()
	event := func(name string) {
		if strings.TrimSpace(name) != "" {
			events = append(events, name)
		}
	}
	field := func(eventName, key string) {
		if strings.TrimSpace(eventName) == "" || strings.TrimSpace(key) == "" {
			return
		}
		fields = append(fields, Dependency{
			Kind:  DepField,
			Event: eventName,
			// evalPreserve reads the operand as one literal top-level key
			// (walk(f.Data, []string{field})), so a key containing a dot is not
			// a nested path and must not be split.
			Path:   []string{key},
			Origin: OriginStatic,
		})
	}

	switch {
	case inv.OnError != "":
		// The error event triggers it; requires must follow, forbids must not.
		// Absence after the error needs a closed scope for every forbids entry.
		event(inv.OnError)
		for _, name := range inv.Requires {
			event(name)
		}
		for _, name := range inv.Forbids {
			event(name)
		}
		// Both operands answer through absenceUncertain: the required event must
		// be shown to follow the error, and the forbidden one to be absent after
		// it. Neither is provable in an open scope.
		// evalOnError reads every trigger occurrence's Err and skips the ones where
		// it is nil, so the trigger's error object is a dependency even when the
		// filter never names it.
		if strings.TrimSpace(inv.OnError) != "" {
			fields = append(fields, Dependency{
				Kind:      DepField,
				Event:     inv.OnError,
				Origin:    OriginStatic,
				ErrObject: true,
			})
		}
		// evalOnError compares sequence numbers: the trigger is the anchor
		// (hasAfter(..., t.Seq)) and every requires/forbids name is judged
		// relative to it, so the order of all of them is evidence.
		orderings = append(orderings, inv.OnError)
		orderings = append(orderings, inv.Requires...)
		orderings = append(orderings, inv.Forbids...)
		return "on_error", events, fields, true
	case inv.AsyncFrom != "":
		event(inv.AsyncFrom)
		event(inv.Target)
		return "async_from", events, fields, true
	case inv.Assert != "":
		// The assertion is an expression; whether it needs a closed scope is
		// decided by the operators inside it, not by the primitive.
		return "assert", events, fields, false
	case len(inv.Requires) > 0:
		for _, name := range inv.Requires {
			event(name)
		}
		// A missing required event is only provably missing in a closed scope:
		// the checker routes that answer through absenceUncertain.
		return "requires", events, fields, true
	case len(inv.Forbids) > 0:
		for _, name := range inv.Forbids {
			event(name)
		}
		return "forbids", events, fields, true
	case len(inv.Preserve) > 0 || inv.From != "":
		event(inv.From)
		event(inv.To)
		for _, key := range inv.Preserve {
			field(inv.From, key)
			field(inv.To, key)
		}
		// evalPreserve compares the two occurrences and their data; it never
		// consults the scope close.
		return "preserve", events, fields, false
	case len(inv.Precedes) > 0:
		// evalPrecedes compares Seq values, so this check needs order, not just
		// presence -- the same evidence an ordering expression needs.
		for _, name := range inv.Precedes {
			orderings = append(orderings, name)
		}
		return "precedes", events, fields, false
	case inv.Count != "":
		event(inv.Count)
		return "count", events, fields, true
	}
	return "", nil, nil, false
}

// exprDeps asks the checker for one expression's dependencies and expands the
// predicates it names, so a check's list is transitively complete with the
// predicate chain recorded in Via.
func exprDeps(c *checker.Contract, expr string, via []string) ([]Dependency, error) {
	return exprDepsBound(c, expr, via, checker.ExprBinding{})
}

// exprDepsBound is exprDeps with a binding for `err.*` paths.
func exprDepsBound(c *checker.Contract, expr string, via []string, bind checker.ExprBinding) ([]Dependency, error) {
	raw, err := checker.ExprDepsBound(expr, c.Facts, c.Predicates, bind)
	if err != nil {
		return nil, err
	}
	out := make([]Dependency, 0, len(raw))
	for _, d := range raw {
		kind := DepKind(d.Kind)
		dep := Dependency{
			Kind:         kind,
			Event:        d.Event,
			Path:         d.Path,
			Name:         d.Name,
			Via:          append([]string{}, via...),
			Origin:       OriginStatic,
			NeedsClosure: d.NeedsClosure,
			ErrObject:    d.ErrObject,
		}
		if string(d.Kind) == string(checker.ExprDepBarePath) {
			dep.Kind = DepUnresolved
			dep.Ambiguity = "a dotted path may name an event or a field of a shorter event; resolving it needs the event names in the evidence"
		}
		out = append(out, dep)
		if string(d.Kind) != string(checker.ExprDepPredicate) {
			continue
		}
		// Expand one level per recursion, carrying the chain. Predicate cycles
		// are already rejected by the checker, so the chain always terminates;
		// the guard keeps a malformed contract from looping here.
		if containsString(via, d.Name) {
			continue
		}
		nested, err := exprDepsBound(c, c.Predicates[d.Name], append(append([]string{}, via...), d.Name), bind)
		if err != nil {
			return nil, err
		}
		out = append(out, nested...)
	}
	return out, nil
}

// exprNeedsClosure reports whether an expression uses an operator that consults
// the scope's completion. The answer comes from the checker, which knows which
// node produced each dependency: a plain field read does not need the close, and
// sum over the same field does.
func exprNeedsClosure(expr string, c *checker.Contract) bool {
	raw, err := checker.ExprDeps(expr, c.Facts, c.Predicates)
	if err != nil {
		return false
	}
	for _, d := range raw {
		if d.NeedsClosure {
			return true
		}
		if string(d.Kind) == string(checker.ExprDepPredicate) && exprNeedsClosure(c.Predicates[d.Name], c) {
			return true
		}
	}
	return false
}

// mergeDeps dedupes and sorts a dependency list so output order never depends on
// map iteration or on the order the contract happens to be written in.
func mergeDeps(deps []Dependency) []Dependency {
	seen := map[string]bool{}
	out := make([]Dependency, 0, len(deps))
	for _, d := range deps {
		key := strings.Join([]string{
			string(d.Kind), d.Event, fmt.Sprintf("%q", d.Path), d.Name, strings.Join(d.Via, ">"),
			fmt.Sprintf("%t", d.NeedsClosure), fmt.Sprintf("%t", d.ErrObject),
		}, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool { return CompareDependencies(out[i], out[j]) < 0 })
	return out
}

// CompareDependencies defines the one order dependencies are ever listed in:
// kind by its fixed rank, then event, then field path, then name, then the
// predicate chain. It is exported so tests assert the same order the package
// emits instead of keeping a second copy that can drift.
func CompareDependencies(a, b Dependency) int {
	if a.Kind != b.Kind {
		return compareInt(depKindRank(a.Kind), depKindRank(b.Kind))
	}
	if a.Event != b.Event {
		return strings.Compare(a.Event, b.Event)
	}
	// %q keeps segment boundaries: "config.version" and ["config","version"]
	// must not compare equal.
	if p, q := fmt.Sprintf("%q", a.Path), fmt.Sprintf("%q", b.Path); p != q {
		return strings.Compare(p, q)
	}
	if a.Name != b.Name {
		return strings.Compare(a.Name, b.Name)
	}
	return strings.Compare(strings.Join(a.Via, ">"), strings.Join(b.Via, ">"))
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func splitPath(p string) []string {
	p = strings.TrimSpace(p)
	if p == "" {
		return nil
	}
	return strings.Split(p, ".")
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func dedupeStrings(list []string) []string {
	out := list[:0]
	prev := ""
	for i, v := range list {
		if i > 0 && v == prev {
			continue
		}
		out = append(out, v)
		prev = v
	}
	return out
}
