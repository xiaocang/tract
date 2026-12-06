package checker

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type primitiveKind int

const (
	primRequires primitiveKind = iota + 1
	primForbids
	primPrecedes
	primPreserve
	primCount
	primOnError
	primAsyncFrom
	primAssert
)

type exprRefs struct {
	staticEvents []string
	legacyPaths  [][]string
	hasOccur     bool
}

type preparedRule struct {
	id       string
	when     string
	whenAST  node
	requires []string
	forbids  []string
	refs     exprRefs
}

type preparedInvariant struct {
	id         string
	kind       primitiveKind
	when       string
	whenAST    node
	requires   []string
	forbids    []string
	precedes   [2]string
	preserve   []string
	from       string
	to         string
	count      string
	boundOp    string
	boundVal   int
	onError    string
	asyncFrom  string
	target     string
	assertExpr string
	assertAST  node
	refs       exprRefs
}

type preparedContract struct {
	scope      string
	hitPolicy  string
	rules      []preparedRule
	invariants []preparedInvariant
}

// Check runs the contract against one evidence file.
//
// Every rule and invariant gets exactly one verdict. The verdict is never
// "probably": when the evidence cannot decide (no matching subtree, missing
// close, missing field, an event appearing more than once so ordering is
// ambiguous) the answer is INSUF and the reason says which of those it was.
func Check(c *Contract, ev *Evidence) (*Report, error) {
	if c == nil || ev == nil {
		return nil, fmt.Errorf("contract and evidence are required")
	}
	pc, err := prepareContract(c)
	if err != nil {
		return nil, err
	}
	for _, s := range ev.Subtrees {
		if s != nil && s.Close != nil && s.Close.PendingAsync < 0 {
			return nil, fmt.Errorf("scope %q: close.pending_async must be a non-negative integer", s.ScopeID)
		}
	}

	rep := &Report{Scope: pc.scope}
	subs := selectSubtrees(pc.scope, ev)
	rep.Scopes = len(subs)
	for _, s := range subs {
		rep.Events += len(s.Events)
		if s.Close == nil {
			rep.ClosureMissing = append(rep.ClosureMissing, s.ScopeID)
		}
	}

	if len(subs) == 0 {
		for _, r := range pc.rules {
			rep.Rules = append(rep.Rules, Verdict{
				ID: r.id, Kind: "rule", Status: Insuf,
				Reason: fmt.Sprintf("scope %q never appeared in the evidence", pc.scope),
			})
		}
		for _, inv := range pc.invariants {
			rep.Rules = append(rep.Rules, Verdict{
				ID: inv.id, Kind: "invariant", Status: Insuf,
				Reason: fmt.Sprintf("scope %q never appeared in the evidence", pc.scope),
			})
		}
		rep.Code = rep.exitCode()
		return rep, nil
	}

	degraded := map[string]bool{}
	if ev.Meta != nil {
		for _, name := range ev.Meta.Degraded {
			degraded[name] = true
		}
	}
	indices := make([]*subtreeIndex, len(subs))
	indexFor := func(i int) *subtreeIndex {
		if indices[i] == nil {
			indices[i] = newSubtreeIndex(subs[i])
		}
		return indices[i]
	}
	rep.Rules = append(rep.Rules, checkRules(pc, subs, degraded, indexFor)...)
	for _, inv := range pc.invariants {
		rep.Rules = append(rep.Rules, checkInvariant(inv, subs, degraded, indexFor))
	}
	applyDegraded(pc, ev, subs, rep)
	rep.Code = rep.exitCode()
	return rep, nil
}

func validID(s string) bool {
	if len(s) == 0 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func checkNameSlice(owner, field string, items []string) ([]string, error) {
	if items == nil {
		return nil, nil
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s: %s must not be empty", owner, field)
	}
	out := make([]string, len(items))
	for i, item := range items {
		if strings.TrimSpace(item) == "" {
			return nil, fmt.Errorf("%s: %s[%d] must not be blank", owner, field, i)
		}
		out[i] = item
	}
	return out, nil
}

func checkScalarBlank(owner, field, val string) error {
	if val != "" && strings.TrimSpace(val) == "" {
		return fmt.Errorf("%s: %s must not be blank", owner, field)
	}
	return nil
}

func prepareFacts(bindings FactBindings) (map[string]factNode, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(bindings))
	for name := range bindings {
		names = append(names, name)
	}
	sort.Strings(names)
	facts := make(map[string]factNode, len(names))
	for _, name := range names {
		if !validID(name) {
			return nil, fmt.Errorf("invalid fact name %q", name)
		}
		if reservedName(name) {
			return nil, fmt.Errorf("fact name %q is reserved", name)
		}
		binding := bindings[name]
		if strings.TrimSpace(binding.From) == "" {
			return nil, fmt.Errorf("fact %q: from must not be blank", name)
		}
		if !validDottedName(binding.Path) {
			return nil, fmt.Errorf("fact %q: invalid path %q", name, binding.Path)
		}
		facts[name] = factNode{event: binding.From, path: strings.Split(binding.Path, ".")}
	}
	return facts, nil
}

// reservedName reports whether a fact or predicate name would collide with an
// operator, literal, binding or built-in function of the expression syntax.
var builtinNames = map[string]bool{
	"exists": true, "count": true, "field": true, "any": true,
	"followed_by": true, "sum": true, "min": true, "max": true,
	"abs": true, "contains": true, "failed": true,
}

func reservedName(name string) bool {
	if builtinNames[name] {
		return true
	}
	switch name {
	case "and", "or", "not", "in", "true", "false", "null", "it", "err":
		return true
	}
	return false
}

// preparePredicates checks predicate names and compiles every declared
// predicate, used or not, so a broken or cyclic definition always fails the
// contract instead of lying dormant until something references it.
func preparePredicates(bindings PredicateBindings, facts map[string]factNode) (*predicateResolver, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(bindings))
	for name := range bindings {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !validID(name) {
			return nil, fmt.Errorf("invalid predicate name %q", name)
		}
		if reservedName(name) {
			return nil, fmt.Errorf("predicate name %q is reserved", name)
		}
		if _, clash := facts[name]; clash {
			return nil, fmt.Errorf("predicate %q is also a declared fact; rename one of them", name)
		}
		if strings.TrimSpace(bindings[name]) == "" {
			return nil, fmt.Errorf("predicate %q: expression must not be blank", name)
		}
	}
	r := &predicateResolver{
		src:   map[string]string(bindings),
		facts: facts,
		done:  make(map[string]predicateNode, len(names)),
	}
	for _, name := range names {
		if _, err := r.resolve(name); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func prepareContract(c *Contract) (*preparedContract, error) {
	if c == nil {
		return nil, fmt.Errorf("contract is required")
	}
	if c.Spec != ContractSpec {
		return nil, fmt.Errorf("unsupported contract spec %q (want %q)", c.Spec, ContractSpec)
	}
	if strings.TrimSpace(c.Scope) == "" {
		return nil, fmt.Errorf("contract has no scope")
	}
	if len(c.Rules) == 0 && len(c.Invariants) == 0 {
		return nil, fmt.Errorf("contract %q has neither rules nor invariants", c.Scope)
	}
	hitPolicy := c.HitPolicy
	if hitPolicy == "" {
		hitPolicy = "first"
	}
	switch hitPolicy {
	case "first", "unique":
	default:
		return nil, fmt.Errorf("unknown hit_policy %q", c.HitPolicy)
	}

	facts, err := prepareFacts(c.Facts)
	if err != nil {
		return nil, err
	}
	preds, err := preparePredicates(c.Predicates, facts)
	if err != nil {
		return nil, err
	}
	pc := &preparedContract{
		scope:      c.Scope,
		hitPolicy:  hitPolicy,
		rules:      make([]preparedRule, 0, len(c.Rules)),
		invariants: make([]preparedInvariant, 0, len(c.Invariants)),
	}
	seen := map[string]string{}

	for _, r := range c.Rules {
		if !validID(r.ID) {
			return nil, fmt.Errorf("invalid rule id %q; use a lowercase letter followed by lowercase letters, digits, or underscores", r.ID)
		}
		if prev, dup := seen[r.ID]; dup {
			return nil, fmt.Errorf("duplicate id %q (also a %s); give each rule and invariant a unique id", r.ID, prev)
		}
		seen[r.ID] = "rule"
		owner := fmt.Sprintf("rule %q", r.ID)
		if strings.TrimSpace(r.When) == "" {
			return nil, fmt.Errorf("%s: requires a non-empty when condition", owner)
		}
		reqs, err := checkNameSlice(owner, "requires", r.Requires)
		if err != nil {
			return nil, err
		}
		forbs, err := checkNameSlice(owner, "forbids", r.Forbids)
		if err != nil {
			return nil, err
		}
		if len(reqs) == 0 && len(forbs) == 0 {
			return nil, fmt.Errorf("%s needs requires or forbids", owner)
		}
		whenAST, err := parseWhen(r.When, facts, preds)
		if err != nil {
			return nil, fmt.Errorf("%s: invalid when: %w", owner, err)
		}
		if err := validateExprBindings(whenAST, false, false); err != nil {
			return nil, fmt.Errorf("%s: invalid when: %w", owner, err)
		}
		pc.rules = append(pc.rules, preparedRule{
			id:       r.ID,
			when:     r.When,
			whenAST:  whenAST,
			requires: reqs,
			forbids:  forbs,
			refs:     collectExprRefs(whenAST),
		})
	}

	for _, inv := range c.Invariants {
		if !validID(inv.ID) {
			return nil, fmt.Errorf("invalid invariant id %q; use a lowercase letter followed by lowercase letters, digits, or underscores", inv.ID)
		}
		if prev, dup := seen[inv.ID]; dup {
			return nil, fmt.Errorf("duplicate id %q (also a %s); give each rule and invariant a unique id", inv.ID, prev)
		}
		seen[inv.ID] = "invariant"
		owner := fmt.Sprintf("invariant %q", inv.ID)

		for _, sf := range []struct{ k, v string }{
			{"when", inv.When},
			{"from", inv.From},
			{"to", inv.To},
			{"count", inv.Count},
			{"bound", inv.Bound},
			{"on_error", inv.OnError},
			{"async_from", inv.AsyncFrom},
			{"target", inv.Target},
			{"assert", inv.Assert},
		} {
			if err := checkScalarBlank(owner, sf.k, sf.v); err != nil {
				return nil, err
			}
		}

		reqs, err := checkNameSlice(owner, "requires", inv.Requires)
		if err != nil {
			return nil, err
		}
		forbs, err := checkNameSlice(owner, "forbids", inv.Forbids)
		if err != nil {
			return nil, err
		}
		precedes, err := checkNameSlice(owner, "precedes", inv.Precedes)
		if err != nil {
			return nil, err
		}
		preserve, err := checkNameSlice(owner, "preserve", inv.Preserve)
		if err != nil {
			return nil, err
		}

		var kind primitiveKind
		countPrim := 0
		if len(precedes) > 0 {
			kind = primPrecedes
			countPrim++
		}
		if len(preserve) > 0 {
			kind = primPreserve
			countPrim++
		}
		if inv.Count != "" {
			kind = primCount
			countPrim++
		}
		if inv.OnError != "" {
			kind = primOnError
			countPrim++
		}
		if inv.AsyncFrom != "" {
			kind = primAsyncFrom
			countPrim++
		}
		if inv.Assert != "" {
			kind = primAssert
			countPrim++
		}
		if inv.OnError == "" {
			if len(reqs) > 0 {
				kind = primRequires
				countPrim++
			}
			if len(forbs) > 0 {
				kind = primForbids
				countPrim++
			}
		}
		if countPrim != 1 {
			return nil, fmt.Errorf("%s must use exactly one primitive, found %d", owner, countPrim)
		}

		pi := preparedInvariant{
			id:   inv.ID,
			kind: kind,
			when: inv.When,
		}

		// Reject foreign operands and validate required operands for the selected primitive.
		rejectForeign := func(name string, present bool) error {
			if present {
				return fmt.Errorf("%s: operand %q is not valid for this primitive", owner, name)
			}
			return nil
		}

		switch kind {
		case primRequires:
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			pi.requires = reqs

		case primForbids:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			pi.forbids = forbs

		case primPrecedes:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			if len(precedes) != 2 {
				return nil, fmt.Errorf("%s: precedes requires exactly 2 events, got %d", owner, len(precedes))
			}
			pi.precedes = [2]string{precedes[0], precedes[1]}

		case primPreserve:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			if inv.From == "" || inv.To == "" {
				return nil, fmt.Errorf("%s: preserve requires from and to", owner)
			}
			pi.preserve = preserve
			pi.from = inv.From
			pi.to = inv.To

		case primCount:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			if inv.Bound == "" {
				return nil, fmt.Errorf("%s: count requires bound", owner)
			}
			op, boundVal, err := parseBound(inv.Bound)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", owner, err)
			}
			pi.count = inv.Count
			pi.boundOp = op
			pi.boundVal = boundVal

		case primOnError:
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			if len(reqs) == 0 && len(forbs) == 0 {
				return nil, fmt.Errorf("%s: on_error needs requires or forbids", owner)
			}
			pi.onError = inv.OnError
			pi.requires = reqs
			pi.forbids = forbs

		case primAsyncFrom:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if inv.Target == "" {
				return nil, fmt.Errorf("%s: async_from requires target", owner)
			}
			pi.asyncFrom = inv.AsyncFrom
			pi.target = inv.Target

		case primAssert:
			if err := rejectForeign("requires", len(reqs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("forbids", len(forbs) > 0); err != nil {
				return nil, err
			}
			if err := rejectForeign("from", inv.From != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("to", inv.To != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("bound", inv.Bound != ""); err != nil {
				return nil, err
			}
			if err := rejectForeign("target", inv.Target != ""); err != nil {
				return nil, err
			}
			assertAST, err := parseWhen(inv.Assert, facts, preds)
			if err != nil {
				return nil, fmt.Errorf("%s: invalid assert: %w", owner, err)
			}
			if err := validateExprBindings(assertAST, false, false); err != nil {
				return nil, fmt.Errorf("%s: invalid assert: %w", owner, err)
			}
			pi.assertExpr = inv.Assert
			pi.assertAST = assertAST
			pi.refs = collectExprRefs(assertAST)
		}

		if inv.When != "" {
			whenAST, err := parseWhen(inv.When, facts, preds)
			if err != nil {
				return nil, fmt.Errorf("%s: invalid when: %w", owner, err)
			}
			if err := validateExprBindings(whenAST, kind == primOnError, false); err != nil {
				return nil, fmt.Errorf("%s: invalid when: %w", owner, err)
			}
			pi.whenAST = whenAST
			whenRefs := collectExprRefs(whenAST)
			pi.refs.staticEvents = append(pi.refs.staticEvents, whenRefs.staticEvents...)
			pi.refs.legacyPaths = append(pi.refs.legacyPaths, whenRefs.legacyPaths...)
			pi.refs.hasOccur = pi.refs.hasOccur || whenRefs.hasOccur
		}

		pc.invariants = append(pc.invariants, pi)
	}
	return pc, nil
}

// selectSubtrees returns the subtrees whose root is the contract's scope.
func selectSubtrees(scope string, ev *Evidence) []*Subtree {
	var out []*Subtree
	for _, s := range ev.Subtrees {
		if s != nil && s.Root != nil && s.Root.Name == scope {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TraceID != out[j].TraceID {
			return out[i].TraceID < out[j].TraceID
		}
		return out[i].ScopeID < out[j].ScopeID
	})
	return out
}

// violation records that one scope broke a check. Every fail path names its
// scope, so a caller never has to guess which scope a verdict came from.
func violation(sub *Subtree, format string, args ...any) Violation {
	return Violation{ScopeID: sub.ScopeID, TraceID: sub.TraceID, Reason: fmt.Sprintf(format, args...)}
}

// reasons joins the per-scope messages of one verdict into its summary line.
func reasons(vs []Violation) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = v.Reason
	}
	return strings.Join(out, "; ")
}

// ---- rules ----

func checkRules(pc *preparedContract, subs []*Subtree, degraded map[string]bool, indexFor func(int) *subtreeIndex) []Verdict {
	unique := pc.hitPolicy == "unique"
	firstWins := !unique // "first" is the default policy
	type acc struct {
		fails     []Violation
		insufs    []string
		matched   int
		preempted int // matched the condition but an earlier branch short-circuited it
		firstSub  *Subtree
	}
	agg := make(map[string]*acc, len(pc.rules))
	byID := make(map[string]preparedRule, len(pc.rules))
	for _, r := range pc.rules {
		agg[r.id] = &acc{}
		byID[r.id] = r
	}

	var uniqueViolations []Violation
	for subIdx, sub := range subs {
		var hits []string
		earlierUnknown := false
		for _, r := range pc.rules {
			var idx *subtreeIndex
			if r.refs.hasOccur {
				idx = indexFor(subIdx)
			}
			ok, st := ruleMatches(r, sub, idx, degraded)
			if firstWins && len(hits) > 0 {
				if st == resolveFound && ok {
					agg[r.id].preempted++
				}
				continue
			}
			switch st {
			case resolveAmbiguous:
				agg[r.id].insufs = append(agg[r.id].insufs,
					fmt.Sprintf("scope %s: when %q could not be evaluated (ambiguous data)", sub.ScopeID, r.when))
				earlierUnknown = true
				continue
			case resolveMissing:
				agg[r.id].insufs = append(agg[r.id].insufs,
					fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, r.when))
				earlierUnknown = true
				continue
			}
			if ok {
				if firstWins && earlierUnknown && len(hits) == 0 {
					agg[r.id].insufs = append(agg[r.id].insufs,
						fmt.Sprintf("scope %s: an earlier rule could not be evaluated", sub.ScopeID))
					continue
				}
				hits = append(hits, r.id)
			}
		}

		if unique && len(hits) > 1 {
			uniqueViolations = append(uniqueViolations, violation(sub,
				"scope %s matched %d rules under hit_policy: unique: %s",
				sub.ScopeID, len(hits), strings.Join(hits, ", ")))
		}

		// hit_policy: first - the first matching branch is the only one that
		// applies to this subtree. Later matches are not evaluated; they keep
		// an INSUF verdict rather than a pass they never earned.
		evaluated := hits
		if firstWins && len(hits) > 1 {
			evaluated = hits[:1]
			for _, id := range hits[1:] {
				agg[id].preempted++
			}
		}

		for _, id := range evaluated {
			r := byID[id]
			a := agg[id]
			a.matched++
			if a.firstSub == nil {
				a.firstSub = sub
			}
			// requires/forbids are judged over the whole scope, not only after
			// the trigger point: a missing required event or a forbidden one
			// anywhere in the run means this branch's guarantee did not hold.
			for _, name := range r.requires {
				if len(sub.named(name)) == 0 {
					v := violation(sub, "scope %s: required event %q never appeared", sub.ScopeID, name)
					if why := absenceUncertain(sub, name, degraded); why != "" {
						a.insufs = append(a.insufs, v.Reason+"; "+why)
					} else {
						a.fails = append(a.fails, v)
					}
				}
			}
			for _, name := range r.forbids {
				if len(sub.named(name)) > 0 {
					a.fails = append(a.fails, violation(sub, "scope %s: forbidden event %q appeared",
						sub.ScopeID, name))
				} else if !sub.Closed() {
					a.insufs = append(a.insufs, fmt.Sprintf("scope %s: cannot prove %q absent - %s",
						sub.ScopeID, name, sub.closureProblem()))
				}
			}
		}
	}

	out := make([]Verdict, 0, len(pc.rules))
	for _, r := range pc.rules {
		a := agg[r.id]
		v := Verdict{ID: r.id, Kind: "rule"}
		if a.firstSub != nil {
			v.TraceID, v.ScopeID = a.firstSub.TraceID, a.firstSub.ScopeID
		}
		// A uniqueness conflict fails every rule, so it leads the list while the
		// rule keeps whatever requirement violations it collected itself.
		fails := a.fails
		if len(uniqueViolations) > 0 {
			fails = make([]Violation, 0, len(uniqueViolations)+len(a.fails))
			fails = append(append(fails, uniqueViolations...), a.fails...)
		}
		switch {
		case len(fails) > 0:
			v.Status = Fail
			v.Reason = reasons(fails)
			v.Violations = fails
			v.TraceID, v.ScopeID = fails[0].TraceID, fails[0].ScopeID
		case a.matched == 0 && a.preempted > 0:
			v.Status = Insuf
			v.Reason = "not covered: an earlier branch matched this scope under hit_policy: first"
		case a.matched == 0:
			v.Status = Insuf
			if len(a.insufs) > 0 {
				v.Reason = strings.Join(a.insufs, "; ")
			} else {
				v.Reason = fmt.Sprintf("no scope subtree matched when %q", r.when)
			}
		case len(a.insufs) > 0:
			v.Status = Insuf
			v.Reason = strings.Join(a.insufs, "; ")
		default:
			v.Status = Pass
			v.Reason = fmt.Sprintf("%d matching subtree(s) satisfied the branch", a.matched)
		}
		out = append(out, v)
	}
	return out
}

// ruleMatches evaluates one rule's pre-parsed condition in one subtree.
func ruleMatches(r preparedRule, sub *Subtree, idx *subtreeIndex, degraded map[string]bool) (bool, resolve) {
	return evalBool(r.whenAST, &evalCtx{sub: sub, idx: idx, degraded: degraded, preds: map[string]predicateResult{}})
}

// hasAfter reports whether the named event occurred strictly after seq.
func hasAfter(sub *Subtree, name string, after int64) bool {
	for _, e := range sub.named(name) {
		if e.Seq > after {
			return true
		}
	}
	return false
}

func absenceUncertain(sub *Subtree, name string, degraded map[string]bool) string {
	if degraded[name] {
		return fmt.Sprintf("instrumentation for %q was reported degraded", name)
	}
	if !sub.Closed() {
		return sub.closureProblem()
	}
	return ""
}

// ---- invariants ----

func checkInvariant(inv preparedInvariant, subs []*Subtree, degraded map[string]bool, indexFor func(int) *subtreeIndex) Verdict {
	v := Verdict{ID: inv.id, Kind: "invariant"}

	var fails []Violation
	var insufs []string
	considered := 0
	onErrorExercised := false
	for subIdx, sub := range subs {
		var idx *subtreeIndex
		if inv.refs.hasOccur {
			idx = indexFor(subIdx)
		}
		// on_error's `when` is evaluated per error event inside evalOnError, not
		// here: at subtree level there is no error object to read err.<field> from.
		if inv.whenAST != nil && inv.kind != primOnError {
			ok, st := evalBool(inv.whenAST, &evalCtx{sub: sub, idx: idx, degraded: degraded, preds: map[string]predicateResult{}})
			if st == resolveAmbiguous {
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q could not be evaluated (ambiguous data)", sub.ScopeID, inv.when))
				continue
			}
			if st != resolveFound {
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, inv.when))
				continue
			}
			if !ok {
				continue
			}
		}
		considered++
		if v.ScopeID == "" {
			v.TraceID, v.ScopeID = sub.TraceID, sub.ScopeID
		}
		switch inv.kind {
		case primPrecedes:
			f, i := evalPrecedes(sub, inv)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case primPreserve:
			f, i := evalPreserve(sub, inv)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case primCount:
			f, i := evalCount(sub, inv, degraded)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case primOnError:
			f, i, exercised := evalOnError(sub, idx, inv, degraded)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
			onErrorExercised = onErrorExercised || exercised
		case primAsyncFrom:
			f, i := evalAsyncFrom(sub, Invariant{AsyncFrom: inv.asyncFrom, Target: inv.target}, degraded)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case primRequires:
			for _, name := range inv.requires {
				if len(sub.named(name)) == 0 {
					v := violation(sub, "scope %s: required event %q missing", sub.ScopeID, name)
					if why := absenceUncertain(sub, name, degraded); why != "" {
						insufs = append(insufs, v.Reason+"; "+why)
					} else {
						fails = append(fails, v)
					}
				}
			}
		case primForbids:
			for _, name := range inv.forbids {
				if len(sub.named(name)) > 0 {
					fails = append(fails, violation(sub, "scope %s: forbidden event %q present", sub.ScopeID, name))
				} else if !sub.Closed() {
					insufs = append(insufs, fmt.Sprintf("scope %s: cannot prove %q absent - %s",
						sub.ScopeID, name, sub.closureProblem()))
				}
			}
		case primAssert:
			ok, st := evalBool(inv.assertAST, &evalCtx{sub: sub, idx: idx, degraded: degraded, preds: map[string]predicateResult{}})
			switch {
			case st == resolveAmbiguous:
				insufs = append(insufs, fmt.Sprintf("scope %s: assert %q could not be evaluated (ambiguous data)", sub.ScopeID, inv.assertExpr))
			case st != resolveFound:
				insufs = append(insufs, fmt.Sprintf("scope %s: assert %q could not be evaluated (missing or non-boolean data)", sub.ScopeID, inv.assertExpr))
			case !ok:
				fails = append(fails, violation(sub, "scope %s: assert %q evaluated to false", sub.ScopeID, inv.assertExpr))
			}
		}
	}

	// on_error is judged across the whole batch, not per subtree: the spec's
	// INSUF condition is "the target event never carried err != null anywhere in
	// the batch". A subtree where the error never happened is not a gap if
	// another subtree exercised it.
	if inv.kind == primOnError && !onErrorExercised && len(insufs) == 0 {
		return Verdict{
			ID: inv.id, Kind: "invariant", Status: Insuf, TraceID: v.TraceID, ScopeID: v.ScopeID,
			Reason: fmt.Sprintf("%q never carried an error matching when %q anywhere in this run", inv.onError, inv.when),
		}
	}

	if considered == 0 && len(insufs) == 0 {
		v.Status = Insuf
		if inv.when != "" {
			v.Reason = fmt.Sprintf("no scope subtree matched when %q", inv.when)
		} else {
			v.Reason = "no scope subtree was evaluable"
		}
		return v
	}
	switch {
	case len(fails) > 0:
		v.Status = Fail
		v.Reason = reasons(fails)
		v.Violations = fails
		v.TraceID, v.ScopeID = fails[0].TraceID, fails[0].ScopeID
	case len(insufs) > 0:
		v.Status = Insuf
		v.Reason = strings.Join(insufs, "; ")
	default:
		v.Status = Pass
	}
	return v
}

func evalPrecedes(sub *Subtree, inv preparedInvariant) (fails []Violation, insufs []string) {
	a, b := inv.precedes[0], inv.precedes[1]
	as, bs := sub.named(a), sub.named(b)
	if len(as) == 0 || len(bs) == 0 {
		missing := a
		if len(as) > 0 {
			missing = b
		}
		return nil, []string{fmt.Sprintf("scope %s: %q did not occur, ordering is unprovable", sub.ScopeID, missing)}
	}
	if len(as) > 1 || len(bs) > 1 {
		return nil, []string{fmt.Sprintf("scope %s: %q(%d)/%q(%d) occur more than once, ordering is ambiguous",
			sub.ScopeID, a, len(as), b, len(bs))}
	}
	if as[0].Seq >= bs[0].Seq {
		return []Violation{violation(sub, "scope %s: %q (seq %d) did not precede %q (seq %d)",
			sub.ScopeID, a, as[0].Seq, b, bs[0].Seq)}, nil
	}
	return nil, nil
}

func evalPreserve(sub *Subtree, inv preparedInvariant) (fails []Violation, insufs []string) {
	froms, tos := sub.named(inv.from), sub.named(inv.to)
	if len(froms) == 0 || len(tos) == 0 {
		which := inv.from
		if len(froms) > 0 {
			which = inv.to
		}
		return nil, []string{fmt.Sprintf("scope %s: %q did not occur, preservation is unprovable", sub.ScopeID, which)}
	}
	if len(froms) > 1 || len(tos) > 1 {
		return nil, []string{fmt.Sprintf("scope %s: %q/%q occur more than once, preservation target is ambiguous",
			sub.ScopeID, inv.from, inv.to)}
	}
	f, t := froms[0], tos[0]
	for _, field := range inv.preserve {
		fv, fst := walk(f.Data, []string{field})
		tv, tst := walk(t.Data, []string{field})
		fok, tok := fst == resolveFound, tst == resolveFound
		if !fok || !tok {
			side := inv.from
			if fok {
				side = inv.to
			}
			insufs = append(insufs, fmt.Sprintf("scope %s: field %q missing from %q data (key absent, not null)",
				sub.ScopeID, field, side))
			continue
		}
		if !equalValues(fv, tv) {
			fails = append(fails, violation(sub, "scope %s: field %q changed between %q and %q (%v -> %v)",
				sub.ScopeID, field, inv.from, inv.to, fv, tv))
		}
	}
	return fails, insufs
}

func evalCount(sub *Subtree, inv preparedInvariant, degraded map[string]bool) (fails []Violation, insufs []string) {
	op, bound := inv.boundOp, inv.boundVal
	n := len(sub.named(inv.count))
	closed := sub.Closed()
	report := func() Violation {
		return violation(sub, "scope %s: %q emitted %d times, bound is %s %d", sub.ScopeID, inv.count, n, op, bound)
	}

	// Too many events is a violation no matter what happens later: the run can
	// only grow. Too few might still be satisfied by events after the current
	// close record, so an unfinished scope leaves those cases INSUF.
	switch op {
	case "<=":
		if n > bound {
			return []Violation{report()}, nil
		}
	case "<":
		if n >= bound {
			return []Violation{report()}, nil
		}
	case ">=":
		if n < bound {
			if why := absenceUncertain(sub, inv.count, degraded); why != "" {
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	case ">":
		if n <= bound {
			if why := absenceUncertain(sub, inv.count, degraded); why != "" {
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	case "==":
		if n > bound {
			return []Violation{report()}, nil
		}
		if n < bound {
			if why := absenceUncertain(sub, inv.count, degraded); why != "" {
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	}
	if !closed {
		// The spec's INSUF condition for count is the closure state itself, not
		// the current number: an unfinished run may still emit more.
		return nil, []string{fmt.Sprintf("scope %s: count of %q cannot be final - %s",
			sub.ScopeID, inv.count, sub.closureProblem())}
	}
	return nil, nil
}

func parseBound(s string) (string, int, error) {
	trimmed := strings.TrimSpace(s)
	for _, op := range []string{"==", "<=", ">=", "<", ">"} {
		if strings.HasPrefix(trimmed, op) {
			rest := strings.TrimSpace(trimmed[len(op):])
			if rest == "" {
				return "", 0, fmt.Errorf("bad bound %q: missing count", s)
			}
			for i := 0; i < len(rest); i++ {
				if rest[i] < '0' || rest[i] > '9' {
					return "", 0, fmt.Errorf("bad bound %q: expected non-negative integer", s)
				}
			}
			n, err := strconv.Atoi(rest)
			if err != nil {
				return "", 0, fmt.Errorf("bad bound %q: %w", s, err)
			}
			return op, n, nil
		}
	}
	return "", 0, fmt.Errorf("bound %q has no comparison operator", s)
}

func evalOnError(sub *Subtree, idx *subtreeIndex, inv preparedInvariant, degraded map[string]bool) (fails []Violation, insufs []string, exercised bool) {
	var triggers []*Event
	for _, e := range sub.named(inv.onError) {
		if e.Err == nil {
			continue
		}
		if inv.whenAST != nil {
			ok, st := evalBool(inv.whenAST, &evalCtx{sub: sub, idx: idx, err: e.Err, degraded: degraded, preds: map[string]predicateResult{}})
			if st != resolveFound {
				// The filter cannot be read for this error, so whether it
				// required a retry is unknown. Treating it as "did not match"
				// would let an unreadable error slip past the invariant.
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q could not be evaluated for one %q error event (%s); whether a retry was required is unknown",
					sub.ScopeID, inv.when, inv.onError, resolveLabel(st)))
				continue
			}
			if !ok {
				continue
			}
		}
		triggers = append(triggers, e)
	}
	if len(triggers) == 0 {
		return nil, insufs, false
	}
	for _, t := range triggers {
		for _, name := range inv.requires {
			if !hasAfter(sub, name, t.Seq) {
				v := violation(sub, "scope %s: %q failed with an error but %q never followed", sub.ScopeID, inv.onError, name)
				if why := absenceUncertain(sub, name, degraded); why != "" {
					insufs = append(insufs, v.Reason+"; "+why)
				} else {
					fails = append(fails, v)
				}
			}
		}
		for _, name := range inv.forbids {
			if hasAfter(sub, name, t.Seq) {
				fails = append(fails, violation(sub, "scope %s: %q failed with an error but forbidden %q followed",
					sub.ScopeID, inv.onError, name))
			} else if !sub.Closed() {
				insufs = append(insufs, fmt.Sprintf("scope %s: cannot prove %q absent after the error - %s",
					sub.ScopeID, name, sub.closureProblem()))
			}
		}
	}
	return fails, insufs, true
}

func resolveLabel(st resolve) string {
	if st == resolveAmbiguous {
		return "ambiguous data"
	}
	return "missing data"
}

func evalAsyncFrom(sub *Subtree, inv Invariant, degraded map[string]bool) (fails []Violation, insufs []string) {
	targets := sub.named(inv.Target)
	if len(targets) == 0 {
		return nil, []string{fmt.Sprintf("scope %s: %q never appeared, async lineage is unprovable", sub.ScopeID, inv.Target)}
	}
	if !sub.Closed() {
		return nil, []string{fmt.Sprintf("scope %s: cannot prove %q lineage - %s", sub.ScopeID, inv.Target, sub.closureProblem())}
	}
	if degraded[inv.AsyncFrom] {
		return nil, []string{fmt.Sprintf("scope %s: instrumentation for %q was reported degraded", sub.ScopeID, inv.AsyncFrom)}
	}
	if degraded[inv.Target] {
		return nil, []string{fmt.Sprintf("scope %s: instrumentation for %q was reported degraded", sub.ScopeID, inv.Target)}
	}
	spawns := map[string]bool{}
	for _, e := range sub.named(inv.AsyncFrom) {
		if e.Kind == "spawn" && e.ID != "" {
			spawns[e.ID] = true
		}
	}
	for _, t := range targets {
		if t.ParentID == "" || !spawns[t.ParentID] {
			return []Violation{violation(sub, "scope %s: %q event %q has no parent_id of a %q spawn",
				sub.ScopeID, inv.Target, t.ID, inv.AsyncFrom)}, nil
		}
	}
	return nil, nil
}

// applyDegraded downgrades verdicts that depend on an event whose
// instrumentation was reported as degraded. An already-decided FAIL is kept:
// a violation that was actually observed stays a violation.
// ReferencedEvents returns the set of event names referenced by the contract
// (including its scope root name, rules, invariants, facts, predicates, and
// legacy dotted paths resolved against the provided subtrees).
func ReferencedEvents(c *Contract, subs []*Subtree) (map[string]bool, error) {
	pc, err := prepareContract(c)
	if err != nil {
		return nil, err
	}
	byRule := contractRuleRefs(pc, subs)
	out := map[string]bool{pc.scope: true}
	for _, names := range byRule {
		for _, name := range names {
			out[name] = true
		}
	}
	return out, nil
}

func contractRuleRefs(pc *preparedContract, subs []*Subtree) map[string][]string {
	subKnowns := make([]map[string]bool, len(subs))
	for i, sub := range subs {
		if sub == nil {
			continue
		}
		m := make(map[string]bool, len(sub.Events))
		for _, e := range sub.Events {
			if e != nil {
				m[e.Name] = true
			}
		}
		subKnowns[i] = m
	}

	resolveRefs := func(base []string, er exprRefs) []string {
		seen := map[string]bool{}
		var out []string
		add := func(name string) {
			if name == "" || seen[name] {
				return
			}
			seen[name] = true
			out = append(out, name)
		}
		for _, name := range base {
			add(name)
		}
		for _, name := range er.staticEvents {
			add(name)
		}
		for _, segs := range er.legacyPaths {
			for _, known := range subKnowns {
				for cut := len(segs); cut >= 1; cut-- {
					name := strings.Join(segs[:cut], ".")
					if known[name] {
						add(name)
						break
					}
				}
			}
		}
		sort.Strings(out)
		return out
	}

	refs := make(map[string][]string, len(pc.rules)+len(pc.invariants))
	for _, r := range pc.rules {
		base := append(append([]string{}, r.requires...), r.forbids...)
		refs[r.id] = resolveRefs(base, r.refs)
	}
	for _, inv := range pc.invariants {
		var base []string
		base = append(base, inv.requires...)
		base = append(base, inv.forbids...)
		if inv.kind == primPrecedes {
			base = append(base, inv.precedes[0], inv.precedes[1])
		}
		if inv.from != "" {
			base = append(base, inv.from)
		}
		if inv.to != "" {
			base = append(base, inv.to)
		}
		if inv.count != "" {
			base = append(base, inv.count)
		}
		if inv.onError != "" {
			base = append(base, inv.onError)
		}
		if inv.asyncFrom != "" {
			base = append(base, inv.asyncFrom)
		}
		if inv.target != "" {
			base = append(base, inv.target)
		}
		refs[inv.id] = resolveRefs(base, inv.refs)
	}
	return refs
}

func applyDegraded(pc *preparedContract, ev *Evidence, subs []*Subtree, rep *Report) {
	if ev.Meta == nil || len(ev.Meta.Degraded) == 0 {
		return
	}
	degraded := map[string]bool{}
	for _, name := range ev.Meta.Degraded {
		degraded[name] = true
	}
	refs := contractRuleRefs(pc, subs)

	for i := range rep.Rules {
		v := &rep.Rules[i]
		if v.Status == Fail {
			continue
		}
		for _, name := range refs[v.ID] {
			if degraded[name] {
				msg := fmt.Sprintf("verdict depends on %q, whose instrumentation was reported degraded in meta", name)
				if v.Status == Insuf && v.Reason != "" {
					v.Reason = v.Reason + "; " + msg
				} else {
					v.Reason = msg
				}
				v.Status = Insuf
				break
			}
		}
	}
}

func collectExprRefs(n node) exprRefs {
	var refs exprRefs
	if n == nil {
		return refs
	}
	walkExprRefs(n, &refs, map[string]bool{})
	return refs
}

// walkExprRefs collects the events an expression depends on, descending into
// referenced predicates (each once) so meta.degraded reaches through them.
func walkExprRefs(n node, refs *exprRefs, seenPreds map[string]bool) {
	walk := func(child node) { walkExprRefs(child, refs, seenPreds) }
	switch x := n.(type) {
	case predicateNode:
		if seenPreds[x.name] {
			return
		}
		seenPreds[x.name] = true
		walk(x.expr)
	case existsNode:
		refs.staticEvents = append(refs.staticEvents, x.name)
	case countNode:
		refs.staticEvents = append(refs.staticEvents, x.name)
	case factNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
	case fieldNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
	case sumNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
	case extremaNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
	case absNode:
		walk(x.value)
	case anyNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
		walk(x.pred)
	case followedByNode:
		refs.hasOccur = true
		refs.staticEvents = append(refs.staticEvents, x.event)
	case containsNode:
		walk(x.text)
		walk(x.fragment)
	case addNode:
		walk(x.l)
		walk(x.r)
	case pathNode:
		if len(x.segs) > 0 && x.segs[0] != "err" && x.segs[0] != "it" {
			refs.legacyPaths = append(refs.legacyPaths, x.segs)
		}
	case notNode:
		walk(x.x)
	case andNode:
		walk(x.l)
		walk(x.r)
	case orNode:
		walk(x.l)
		walk(x.r)
	case cmpNode:
		walk(x.l)
		walk(x.r)
	}
}
