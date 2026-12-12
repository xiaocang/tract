package checker

import (
	"fmt"
	"strings"
)

// ExprDepKind classifies one thing an expression depends on.
//
// The kinds are deliberately narrow: they describe what the expression needs
// from the evidence, not how the verdict is computed. Analysis code (and the
// graph) reads them; nothing here takes part in a verdict.
type ExprDepKind string

const (
	// ExprDepEvent needs the named event to occur. exists/count/followed_by/any.
	ExprDepEvent ExprDepKind = "event"
	// ExprDepField needs one field inside the named event's data.
	ExprDepField ExprDepKind = "field"
	// ExprDepFact needs a declared fact, reported with its bound event and path.
	ExprDepFact ExprDepKind = "fact"
	// ExprDepPredicate names a declared predicate. Its own dependencies are a
	// separate entry, so a reader can tell "this rule needs p1" from "p1 needs
	// these events".
	ExprDepPredicate ExprDepKind = "predicate"
	// ExprDepOrdering needs sequence order between two occurrences.
	ExprDepOrdering ExprDepKind = "ordering"
	// ExprDepBarePath is a dotted path whose first segments could be either an
	// event name or a field of a shorter event name. Deciding which needs the
	// event names present in the evidence, so a dependency list built without
	// evidence must report it as unresolved instead of dropping it.
	ExprDepBarePath ExprDepKind = "bare_path"
)

// ExprDep is one dependency of one expression.
type ExprDep struct {
	Kind  ExprDepKind
	Event string   // ExprDepEvent/Field/Fact/Ordering
	Path  []string // ExprDepField/Fact/BarePath: the field segments below Event
	Name  string   // ExprDepPredicate
	// ErrObject marks a field read from the event's error object rather than from
	// its data. The path is the same shape; the location is not.
	ErrObject bool
	// NeedsClosure records whether the operator that produced this dependency
	// consults the scope's completion. exists/count/any/followed_by/sum/extrema
	// do (an absence or an aggregate is only provable in a closed scope);
	// field(...) and a declared fact do not. Kind alone cannot express this:
	// sum and field both read a field, but only one of them needs the close.
	NeedsClosure bool
}

// ExprBinding names the events that a bound path inside an expression refers to.
// `it.data.x` names a field of the occurrence bound by the enclosing any(...),
// which the traversal knows on its own; `err.x` names a field of the error object
// of the event a primitive is about, which only the caller knows.
type ExprBinding struct {
	// Error is the event whose error object `err.*` refers to. Empty means an
	// err path cannot be attributed.
	Error string
	// Occurrence is the event bound by the enclosing any(...). The traversal sets
	// it; callers leave it empty.
	Occurrence string
}

// ExprDeps reports what one expression depends on, without expanding the
// predicates it names. Descent into a predicate happens in the caller, so the
// result stays a flat statement about this expression alone.
//
// A bare dotted path is reported as ExprDepBarePath, never dropped: deciding
// whether `cache.a.b` names an event `cache.a.b` or a field `b` of event
// `cache.a` needs the set of event names in the evidence, which this function
// does not have.
func ExprDeps(expr string, facts FactBindings, predicates PredicateBindings) ([]ExprDep, error) {
	return ExprDepsBound(expr, facts, predicates, ExprBinding{})
}

// ExprDepsBound is ExprDeps with the caller-supplied binding for `err.*` paths.
func ExprDepsBound(expr string, facts FactBindings, predicates PredicateBindings, bind ExprBinding) ([]ExprDep, error) {
	factNodes, err := prepareFacts(facts)
	if err != nil {
		return nil, err
	}
	preds, err := preparePredicates(predicates, factNodes)
	if err != nil {
		return nil, err
	}
	n, err := parseWhen(expr, factNodes, preds)
	if err != nil {
		return nil, err
	}
	var deps []ExprDep
	collectExprDeps(n, &deps, bind)
	return dedupeDeps(deps), nil
}

func collectExprDeps(n node, deps *[]ExprDep, bind ExprBinding) {
	switch x := n.(type) {
	case existsNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepEvent, Event: x.name, NeedsClosure: true})
	case countNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepEvent, Event: x.name, NeedsClosure: true})
	case fieldNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepField, Event: x.event, Path: x.path})
	case factNode:
		// A fact requires exactly one occurrence of its event, so it is a
		// field-shaped dependency on a named binding.
		*deps = append(*deps, ExprDep{Kind: ExprDepFact, Event: x.event, Path: x.path})
	case predicateNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepPredicate, Name: x.name})
	case anyNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepEvent, Event: x.event, NeedsClosure: true})
		collectExprDeps(x.pred, deps, ExprBinding{Error: bind.Error, Occurrence: x.event})
	case followedByNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepOrdering, Event: x.event, NeedsClosure: true})
		// The counted window starts after the bound occurrence (eval compares
		// Seq against c.it.Seq), so moving the anchor moves the window: the
		// anchor's own order is evidence too.
		if bind.Occurrence != "" && bind.Occurrence != x.event {
			*deps = append(*deps, ExprDep{Kind: ExprDepOrdering, Event: bind.Occurrence})
		}
	case sumNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepField, Event: x.event, Path: x.path, NeedsClosure: true})
	case extremaNode:
		*deps = append(*deps, ExprDep{Kind: ExprDepField, Event: x.event, Path: x.path, NeedsClosure: true})
	case pathNode:
		if len(x.segs) == 0 {
			return
		}
		switch x.segs[0] {
		case "it":
			// `it.data.x` reads field x of the occurrence bound by the enclosing
			// any(...). The event is known here, so the field is attributable
			// without any evidence.
			if len(x.segs) >= 2 && bind.Occurrence != "" {
				switch x.segs[1] {
				case "data":
					// `it.data` alone reads the whole data object; `it.data.x`
					// reads one field. Both depend on more than the event's
					// presence, so both are reported.
					*deps = append(*deps, ExprDep{
						Kind:  ExprDepField,
						Event: bind.Occurrence,
						Path:  x.segs[2:],
					})
				case "err":
					// `it.err` alone reads the whole error object; `it.err.x` reads
					// one field of it. Both need the event, so both are reported --
					// `failed(request)` expands to `any(request, it.err != null)`
					// and must not look the same as `exists(request)`.
					*deps = append(*deps, ExprDep{
						Kind:      ExprDepField,
						Event:     bind.Occurrence,
						Path:      x.segs[2:],
						ErrObject: true,
					})
				}
			}
			return
		case "err":
			// `err.x` reads field x of the error object of the event the
			// primitive is about; only the caller can name that event.
			if len(x.segs) >= 2 && bind.Error != "" {
				*deps = append(*deps, ExprDep{Kind: ExprDepField, Event: bind.Error, Path: x.segs[1:], ErrObject: true})
			}
			return
		}
		*deps = append(*deps, ExprDep{Kind: ExprDepBarePath, Path: x.segs})
	case absNode:
		collectExprDeps(x.value, deps, bind)
	case containsNode:
		collectExprDeps(x.text, deps, bind)
		collectExprDeps(x.fragment, deps, bind)
	case notNode:
		collectExprDeps(x.x, deps, bind)
	case andNode:
		collectExprDeps(x.l, deps, bind)
		collectExprDeps(x.r, deps, bind)
	case orNode:
		collectExprDeps(x.l, deps, bind)
		collectExprDeps(x.r, deps, bind)
	case cmpNode:
		collectExprDeps(x.l, deps, bind)
		collectExprDeps(x.r, deps, bind)
	case addNode:
		collectExprDeps(x.l, deps, bind)
		collectExprDeps(x.r, deps, bind)
	}
}

// dedupeDeps removes repeats while keeping first-seen order, so a dependency
// list is stable and readable no matter how often an expression names it.
func dedupeDeps(deps []ExprDep) []ExprDep {
	seen := make(map[string]bool, len(deps))
	out := make([]ExprDep, 0, len(deps))
	for _, d := range deps {
		// %q renders the slice unambiguously: joining segments with a dot would
		// make the literal key "config.version" and the nested path
		// ["config","version"] collide.
		key := string(d.Kind) + "\x00" + d.Event + "\x00" + fmt.Sprintf("%q", d.Path) + "\x00" + d.Name
		if d.ErrObject {
			key += "\x00err"
		}
		if d.NeedsClosure {
			key += "\x00closure"
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		// An empty path means "no field below the event". Normalising it to nil
		// keeps the value comparable and stops a nil/empty distinction reaching
		// JSON as null versus [].
		if len(d.Path) == 0 {
			d.Path = nil
		}
		out = append(out, d)
	}
	return out
}

// String renders a dependency the way it reads in a contract, for diagnostics
// and for the human view. It is presentation only.
func (d ExprDep) String() string {
	switch d.Kind {
	case ExprDepBarePath:
		return strings.Join(d.Path, ".")
	case ExprDepPredicate:
		return d.Name
	case ExprDepField, ExprDepFact:
		return fmt.Sprintf("%s.%s", d.Event, strings.Join(d.Path, "."))
	default:
		return d.Event
	}
}
