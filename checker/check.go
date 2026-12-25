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
	scenarios  *preparedScenarioCoverage
}

// Check runs the contract against one evidence file.
//
// Every rule and invariant gets exactly one verdict. The verdict is never
// "probably": when the evidence cannot decide (no matching subtree, missing
// close, missing field, an event appearing more than once so ordering is
// ambiguous) the answer is INSUF and the reason says which of those it was.
func Check(c *Contract, ev *Evidence) (*Report, error) {
	return CheckWithOptions(c, ev, Options{})
}

// Options controls how much of what was observed ends up in the report.
type Options struct {
	// ShowValues fills Diagnostic.Observed with the values that were read. It is
	// off by default: those values come from the business data under test, and a
	// report is often shipped to a CI log.
	ShowValues bool
	// ObserveDeps records which declared values the run actually read, in
	// Report.Observed. Off by default: it costs an allocation per run and is only
	// wanted by callers that compare static dependencies with the ones used.
	ObserveDeps bool
}

// CheckWithOptions is Check with the report's detail level chosen by the caller.
func CheckWithOptions(c *Contract, ev *Evidence, opts Options) (*Report, error) {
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

	var probe *probeSink
	if opts.ObserveDeps {
		probe = &probeSink{}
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

	if len(subs) == 0 && pc.scenarios == nil {
		// An absent scope is distinct from a missing event in a selected scope.
		msg := fmt.Sprintf("scope %q never appeared in the evidence", pc.scope)
		rep.Rules = appendUnverifiedChecks(rep.Rules, pc, Diagnostic{Code: CodeScopeAbsent, Event: pc.scope, Message: msg})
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
	if pc.scenarios != nil {
		scenarios := pc.scenarios.check(subs, degraded, indexFor, opts, probe)
		rep.Rules = append(rep.Rules, scenarios)
		if scenarios.Status != Pass {
			rep.Rules = appendUnverifiedChecks(rep.Rules, pc, Diagnostic{
				Code: CodeScenarioGateBlocked, Message: "scenario coverage must pass before evaluating rules and invariants",
			})
			rep.Code = rep.exitCode()
			rep.Observed = probe.observed()
			return rep, nil
		}
	}
	rep.Rules = append(rep.Rules, checkRules(pc, subs, degraded, indexFor, opts, probe)...)
	for _, inv := range pc.invariants {
		rep.Rules = append(rep.Rules, checkInvariant(inv, subs, degraded, indexFor, opts, probe))
	}
	applyDegraded(pc, ev, subs, rep)
	rep.Code = rep.exitCode()
	rep.Observed = probe.observed()
	return rep, nil
}

// appendUnverifiedChecks retains the declared check IDs in the report when a
// prerequisite leaves those checks unevaluable.
func appendUnverifiedChecks(verdicts []Verdict, pc *preparedContract, diagnostic Diagnostic) []Verdict {
	unverified := func(id, kind string) Verdict {
		return Verdict{ID: id, Kind: kind, Status: Insuf, Reason: diagnostic.Message, Diagnostics: []Diagnostic{diagnostic}}
	}
	for _, r := range pc.rules {
		verdicts = append(verdicts, unverified(r.id, "rule"))
	}
	for _, inv := range pc.invariants {
		verdicts = append(verdicts, unverified(inv.id, "invariant"))
	}
	return verdicts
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
		fact, err := prepareFact(fmt.Sprintf("fact %q", name), bindings[name])
		if err != nil {
			return nil, err
		}
		facts[name] = fact
	}
	return facts, nil
}

func prepareFact(label string, binding Fact) (factNode, error) {
	if strings.TrimSpace(binding.From) == "" {
		return factNode{}, fmt.Errorf("%s: from must not be blank", label)
	}
	if !validDottedName(binding.Path) {
		return factNode{}, fmt.Errorf("%s: invalid path %q", label, binding.Path)
	}
	return factNode{event: binding.From, path: strings.Split(binding.Path, ".")}, nil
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
	scenarios, err := prepareScenarioCoverage(c.ScenarioCoverage)
	if err != nil {
		return nil, err
	}
	pc := &preparedContract{
		scenarios:  scenarios,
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

func checkRules(pc *preparedContract, subs []*Subtree, degraded map[string]bool, indexFor func(int) *subtreeIndex, opts Options, probe *probeSink) []Verdict {
	unique := pc.hitPolicy == "unique"
	firstWins := !unique // "first" is the default policy
	type acc struct {
		fails     []Violation
		insufs    []string
		matched   int
		preempted int // matched the condition but an earlier branch short-circuited it
		firstSub  *Subtree
		outcomes  []*ScopeOutcome
		diags     *causeSink
	}
	agg := make(map[string]*acc, len(pc.rules))
	byID := make(map[string]preparedRule, len(pc.rules))
	for _, r := range pc.rules {
		agg[r.id] = &acc{diags: newCauseSink(opts)}
		byID[r.id] = r
	}
	var uniqueViolations []Violation
	// outcome returns the outcome record for one rule in one subtree, creating
	// it on first use. Recording happens where the aggregate accumulators are
	// appended, so a scope's outcome and the aggregate verdict can never
	// disagree about what happened in that scope.
	outcome := func(id string, subIdx int) *ScopeOutcome {
		a := agg[id]
		if a.outcomes == nil {
			a.outcomes = make([]*ScopeOutcome, len(subs))
		}
		if a.outcomes[subIdx] == nil {
			a.outcomes[subIdx] = &ScopeOutcome{ScopeID: subs[subIdx].ScopeID, TraceID: subs[subIdx].TraceID}
		}
		return a.outcomes[subIdx]
	}
	insuf := func(id string, subIdx int, c cause) {
		agg[id].insufs = append(agg[id].insufs, c.message)
		agg[id].diags.add(c)
		out := outcome(id, subIdx)
		out.State = StateUnevaluable
		out.Reason = joinReason(out.Reason, c.message)
	}
	for subIdx, sub := range subs {
		var hits []string
		earlierUnknown := false
		ctx := evalCtx{sub: sub, degraded: degraded, preds: map[string]predicateResult{}, probe: probe, scopeID: sub.ScopeID}
		for _, r := range pc.rules {
			ctx.causes = agg[r.id].diags
			ctx.check = r.id
			ctx.idx = nil
			if r.refs.hasOccur {
				ctx.idx = indexFor(subIdx)
			}
			out := outcome(r.id, subIdx)
			before := len(agg[r.id].diags.list)
			ok, st := evalWithRefs(r.whenAST, ctx, out, "when")
			if firstWins && len(hits) > 0 {
				// The scope already has a winning branch, so this rule cannot
				// be judged here. A readable false `when` still says the branch
				// does not apply, which is more useful than "preempted"; an
				// unreadable one changes nothing, because preemption already
				// decided this scope.
				if st == resolveFound && !ok {
					if out.State == "" {
						out.State = StateNotMatched
					}
					continue
				}
				if st == resolveFound && ok {
					agg[r.id].preempted++
				}
				out.State = StatePreempted
				out.Reason = "not covered: an earlier branch matched this scope under hit_policy: first"
				continue
			}
			switch st {
			case resolveAmbiguous:
				// The expression reader names the real cause when it can (a missing
				// key, values that disagree), and the verdict's sentence is attached
				// to it. Only fall back to the generic code when it could not.
				msg := fmt.Sprintf("scope %s: when %q could not be evaluated (ambiguous data)", sub.ScopeID, r.when)
				attachReasonFragment(agg[r.id].diags, before, msg)
				insuf(r.id, subIdx, onlyIfSilent(agg[r.id].diags, before, cause{
					code: CodeExprAmbiguous, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: r.when,
					message: msg,
				}))
				earlierUnknown = true
				continue
			case resolveMissing:
				msg := fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, r.when)
				attachReasonFragment(agg[r.id].diags, before, msg)
				insuf(r.id, subIdx, onlyIfSilent(agg[r.id].diags, before, cause{
					code: CodeExprUnevaluable, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: r.when,
					message: msg,
				}))
				earlierUnknown = true
				continue
			}
			if !ok {
				// The condition was readable and false, so this scope is
				// recorded as unchecked rather than passed.
				if out.State == "" {
					out.State = StateNotMatched
				}
				continue
			}
			if firstWins && earlierUnknown && len(hits) == 0 {
				insuf(r.id, subIdx, cause{
					code: CodeExprUnevaluable, scopeID: sub.ScopeID, traceID: sub.TraceID,
					message: fmt.Sprintf("scope %s: an earlier rule could not be evaluated", sub.ScopeID),
				})
				continue
			}
			hits = append(hits, r.id)
		}

		if unique && len(hits) > 1 {
			conflict := violation(sub, "scope %s matched %d rules under hit_policy: unique: %s",
				sub.ScopeID, len(hits), strings.Join(hits, ", "))
			uniqueViolations = append(uniqueViolations, conflict)
			// A unique-policy conflict fails every rule's aggregate verdict.
			// Record it separately from each branch's own outcome.
			for _, r := range pc.rules {
				outcome(r.id, subIdx).PolicyViolation = &conflict
				agg[r.id].diags.add(cause{
					code: CodeHitPolicyConflict, scopeID: sub.ScopeID, traceID: sub.TraceID,
					message: conflict.Reason,
				})
			}
			for _, id := range hits {
				out := outcome(id, subIdx)
				out.State, out.Status = StateEvaluated, Fail
				out.Reason = joinReason(out.Reason, conflict.Reason)
			}
		}

		// Under first, hits contains only the selected branch.
		evaluated := hits

		for _, id := range evaluated {
			r := byID[id]
			a := agg[id]
			a.matched++
			out := outcome(id, subIdx)
			if out.State == "" {
				out.State, out.Status = StateEvaluated, Pass
			}
			if a.firstSub == nil {
				a.firstSub = sub
			}
			// requires/forbids are judged over the whole scope, not only after
			// the trigger point: a missing required event or a forbidden one
			// anywhere in the run means this branch's guarantee did not hold.
			for _, name := range r.requires {
				events := sub.named(name)
				// The judgement consulted whether the event happened; record the
				// access so an absent required event is not reported as "never
				// looked at", which reads like "unused".
				(&evalCtx{probe: probe, check: r.id, scopeID: sub.ScopeID}).observe(ReadEvent, name, nil, len(events) > 0, false)
				if len(events) == 0 {
					v := a.diags.failBecause(sub, CodeEventAbsent, name,
						"scope %s: required event %q never appeared", sub.ScopeID, name)
					if why, code := lookupUncertain(sub, name, degraded); why != "" {
						a.diags.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: why})
						a.insufs = append(a.insufs, v.Reason+"; "+why)
						if out.Status != Fail {
							out.Status = Insuf
						}
						out.Reason = joinReason(out.Reason, v.Reason+"; "+why)
					} else {
						a.fails = append(a.fails, v)
						out.Status = Fail
						out.Reason = joinReason(out.Reason, v.Reason)
					}
					continue
				}
				out.Events = append(out.Events, eventRefs(events, "required")...)
			}
			for _, name := range r.forbids {
				events := sub.named(name)
				(&evalCtx{probe: probe, check: r.id, scopeID: sub.ScopeID}).observe(ReadEvent, name, nil, len(events) > 0, false)
				if len(events) > 0 {
					v := a.diags.failBecause(sub, CodeEventUnexpected, name,
						"scope %s: forbidden event %q appeared", sub.ScopeID, name)
					a.fails = append(a.fails, v)
					out.Status = Fail
					out.Reason = joinReason(out.Reason, v.Reason)
					out.Events = append(out.Events, eventRefs(events, "forbidden")...)
				} else if !sub.Closed() {
					msg := fmt.Sprintf("scope %s: cannot prove %q absent - %s", sub.ScopeID, name, sub.closureProblem())
					a.diags.add(cause{
						code: CodeClosureUnreliable, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: msg,
					})
					a.insufs = append(a.insufs, msg)
					if out.Status != Fail {
						out.Status = Insuf
					}
					out.Reason = joinReason(out.Reason, msg)
				}
			}
		}
	}

	verdicts := make([]Verdict, 0, len(pc.rules))
	for _, r := range pc.rules {
		a := agg[r.id]
		v := Verdict{ID: r.id, Kind: "rule", Scopes: finalizeOutcomes(subs, a.outcomes)}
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
			a.diags.add(cause{code: CodeBranchPreempted, expr: r.when, message: v.Reason})
		case a.matched == 0:
			v.Status = Insuf
			if len(a.insufs) > 0 {
				v.Reason = strings.Join(a.insufs, "; ")
			} else {
				v.Reason = fmt.Sprintf("no scope subtree matched when %q", r.when)
				// The rule was never exercised; that is a different cause from a
				// missing scope, and a consumer needs to tell them apart.
				a.diags.add(cause{code: CodeConditionUnmet, expr: r.when, message: v.Reason})
			}
		case len(a.insufs) > 0:
			v.Status = Insuf
			v.Reason = strings.Join(a.insufs, "; ")
		default:
			v.Status = Pass
			v.Reason = fmt.Sprintf("%d matching subtree(s) satisfied the branch", a.matched)
		}
		v.Diagnostics = a.diags.diagnostics()
		verdicts = append(verdicts, v)
	}
	return verdicts
}

func evalWithRefs(expr node, ctx evalCtx, out *ScopeOutcome, role string) (bool, resolve) {
	var trace exprTrace
	ctx.trace = &trace
	ok, st := evalBool(expr, &ctx)
	out.Events = trace.appendRefs(out.Events, role)
	return ok, st
}

// hasAfter reports whether one of events happened strictly after seq. events
// must be in sequence order, which is how idx.byName holds them, so its last
// entry is the latest one and the answer is there.
func hasAfter(events []*Event, seq int64) bool {
	return len(events) > 0 && events[len(events)-1].Seq > seq
}

// ---- invariants ----

func checkInvariant(inv preparedInvariant, subs []*Subtree, degraded map[string]bool, indexFor func(int) *subtreeIndex, opts Options, probe *probeSink) Verdict {
	v := Verdict{ID: inv.id, Kind: "invariant"}

	var fails []Violation
	var insufs []string
	sink := newCauseSink(opts)
	considered := 0
	onErrorExercised := false
	outcomes := make([]*ScopeOutcome, len(subs))
	for subIdx, sub := range subs {
		var idx *subtreeIndex
		if inv.refs.hasOccur {
			idx = indexFor(subIdx)
		}
		out := &ScopeOutcome{ScopeID: sub.ScopeID, TraceID: sub.TraceID}
		outcomes[subIdx] = out
		ctx := evalCtx{sub: sub, idx: idx, degraded: degraded, preds: map[string]predicateResult{}, causes: sink, probe: probe, check: inv.id, scopeID: sub.ScopeID}
		// on_error's `when` is evaluated per error event inside evalOnError, not
		// here: at subtree level there is no error object to read err.<field> from.
		if inv.whenAST != nil && inv.kind != primOnError {
			before := len(sink.list)
			ok, st := evalWithRefs(inv.whenAST, ctx, out, "when")
			switch st {
			case resolveAmbiguous:
				msg := fmt.Sprintf("scope %s: when %q could not be evaluated (ambiguous data)", sub.ScopeID, inv.when)
				attachReasonFragment(sink, before, msg)
				sink.add(onlyIfSilent(sink, before, cause{code: CodeExprAmbiguous, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: inv.when, message: msg}))
				insufs = append(insufs, msg)
				out.State, out.Reason = StateUnevaluable, msg
				continue
			case resolveFound:
			default:
				msg := fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, inv.when)
				attachReasonFragment(sink, before, msg)
				sink.add(onlyIfSilent(sink, before, cause{code: CodeExprUnevaluable, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: inv.when, message: msg}))
				insufs = append(insufs, msg)
				out.State, out.Reason = StateUnevaluable, msg
				continue
			}
			if !ok {
				out.State = StateNotMatched
				continue
			}
		}
		considered++
		if v.ScopeID == "" {
			v.TraceID, v.ScopeID = sub.TraceID, sub.ScopeID
		}
		var f []Violation
		var i []string
		exercised := true
		switch inv.kind {
		case primPrecedes:
			f, i = evalPrecedes(sub, inv, sink, &ctx)
		case primPreserve:
			f, i = evalPreserve(sub, inv, sink, &ctx)
		case primCount:
			f, i = evalCount(sub, inv, degraded, sink, &ctx)
		case primOnError:
			f, i, exercised, out.Events = evalOnError(sub, idx, inv, degraded, sink, probe)
			onErrorExercised = onErrorExercised || exercised
		case primAsyncFrom:
			f, i = evalAsyncFrom(sub, Invariant{AsyncFrom: inv.asyncFrom, Target: inv.target}, degraded, sink, &ctx)
		case primRequires:
			for _, name := range inv.requires {
				// Whether the event happened is exactly what this judgement
				// consulted, so it is recorded as an access even when the answer is
				// "absent" - that absence may be what failed the check.
				present := len(sub.named(name)) > 0
				ctx.observe(ReadEvent, name, nil, present, false)
				if !present {
					rv := sink.failBecause(sub, CodeEventAbsent, name,
						"scope %s: required event %q missing", sub.ScopeID, name)
					if why, code := lookupUncertain(sub, name, degraded); why != "" {
						sink.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: why})
						i = append(i, rv.Reason+"; "+why)
					} else {
						f = append(f, rv)
					}
				}
			}
		case primForbids:
			for _, name := range inv.forbids {
				present := len(sub.named(name)) > 0
				ctx.observe(ReadEvent, name, nil, present, false)
				if present {
					f = append(f, sink.failBecause(sub, CodeEventUnexpected, name,
						"scope %s: forbidden event %q present", sub.ScopeID, name))
				} else if !sub.Closed() {
					msg := fmt.Sprintf("scope %s: cannot prove %q absent - %s",
						sub.ScopeID, name, sub.closureProblem())
					sink.add(cause{code: CodeClosureUnreliable, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: msg})
					i = append(i, msg)
				}
			}
		case primAssert:
			assertBefore := len(sink.list)
			ok, st := evalWithRefs(inv.assertAST, ctx, out, "assert")
			switch {
			case st == resolveAmbiguous:
				msg := fmt.Sprintf("scope %s: assert %q could not be evaluated (ambiguous data)", sub.ScopeID, inv.assertExpr)
				attachReasonFragment(sink, assertBefore, msg)
				sink.add(onlyIfSilent(sink, assertBefore, cause{code: CodeExprAmbiguous, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: inv.assertExpr, message: msg}))
				i = append(i, msg)
			case st != resolveFound:
				msg := fmt.Sprintf("scope %s: assert %q could not be evaluated (missing or non-boolean data)", sub.ScopeID, inv.assertExpr)
				attachReasonFragment(sink, assertBefore, msg)
				sink.add(onlyIfSilent(sink, assertBefore, cause{code: CodeExprUnevaluable, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: inv.assertExpr, message: msg}))
				i = append(i, msg)
			case !ok:
				msg := fmt.Sprintf("scope %s: assert %q evaluated to false", sub.ScopeID, inv.assertExpr)
				sink.add(cause{code: CodeAssertFalse, scopeID: sub.ScopeID, traceID: sub.TraceID, expr: inv.assertExpr, message: msg})
				f = append(f, Violation{ScopeID: sub.ScopeID, TraceID: sub.TraceID, Reason: msg})
			}
		}
		fails = append(fails, f...)
		insufs = append(insufs, i...)
		if inv.kind == primOnError && !exercised {
			if len(i) > 0 {
				out.State, out.Reason = StateUnevaluable, strings.Join(i, "; ")
			} else {
				out.State = StateNotMatched
			}
			continue
		}
		out.State = StateEvaluated
		switch {
		case len(f) > 0:
			out.Status, out.Reason = Fail, reasons(f)
		case len(i) > 0:
			out.Status, out.Reason = Insuf, strings.Join(i, "; ")
		default:
			out.Status = Pass
		}
		if inv.kind != primOnError {
			out.Events = append(out.Events, invariantEventRefs(inv, sub, out.Status)...)
		}
	}
	v.Scopes = finalizeOutcomes(subs, outcomes)

	// on_error is judged across the whole batch, not per subtree: the spec's
	// INSUF condition is "the target event never carried err != null anywhere in
	// the batch". A subtree where the error never happened is not a gap if
	// another subtree exercised it.
	if inv.kind == primOnError && !onErrorExercised && len(insufs) == 0 {
		v.Status = Insuf
		v.Reason = fmt.Sprintf("%q never carried an error matching when %q anywhere in this run", inv.onError, inv.when)
		// Distinguish "the event never happened" from "it happened with errors
		// this filter did not select": only the first is missing instrumentation.
		appeared := false
		for _, sub := range subs {
			if len(sub.named(inv.onError)) > 0 {
				appeared = true
				break
			}
		}
		code := CodeEventAbsent
		if appeared {
			code = CodeConditionUnmet
		}
		sink.add(cause{code: code, event: inv.onError, expr: inv.when, message: v.Reason})
		v.Diagnostics = sink.diagnostics()
		return v
	}

	if considered == 0 && len(insufs) == 0 {
		v.Status = Insuf
		if inv.when != "" {
			v.Reason = fmt.Sprintf("no scope subtree matched when %q", inv.when)
		} else {
			v.Reason = "no scope subtree was evaluable"
		}
		// The scope was there and judged; the check's own condition simply never
		// held. Saying the scope is absent would blame the instrumentation.
		sink.add(cause{code: CodeConditionUnmet, expr: inv.when, message: v.Reason})
		v.Diagnostics = sink.diagnostics()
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
	v.Diagnostics = sink.diagnostics()
	return v
}

func evalPrecedes(sub *Subtree, inv preparedInvariant, sink *causeSink, ctx *evalCtx) (fails []Violation, insufs []string) {
	a, b := inv.precedes[0], inv.precedes[1]
	as, bs := sub.named(a), sub.named(b)
	ctx.observe(ReadEvent, a, nil, len(as) > 0, false)
	ctx.observe(ReadEvent, b, nil, len(bs) > 0, false)
	if len(as) == 0 || len(bs) == 0 {
		missing := a
		if len(as) > 0 {
			missing = b
		}
		msg := fmt.Sprintf("scope %s: %q did not occur, ordering is unprovable", sub.ScopeID, missing)
		sink.add(cause{code: CodeEventNoOrder, scopeID: sub.ScopeID, traceID: sub.TraceID, event: missing, message: msg})
		return nil, []string{msg}
	}
	if len(as) > 1 || len(bs) > 1 {
		msg := fmt.Sprintf("scope %s: %q(%d)/%q(%d) occur more than once, ordering is ambiguous",
			sub.ScopeID, a, len(as), b, len(bs))
		// Name the side that actually repeats; blaming the single occurrence
		// sends a reader to the wrong event.
		for _, side := range []struct {
			name string
			n    int
		}{{a, len(as)}, {b, len(bs)}} {
			if side.n > 1 {
				sink.add(cause{code: CodeEventNotExactlyOnce, scopeID: sub.ScopeID, traceID: sub.TraceID, event: side.name, message: msg})
			}
		}
		return nil, []string{msg}
	}
	ctx.observe(ReadOrder, a, nil, true, false)
	ctx.observe(ReadOrder, b, nil, true, false)
	if as[0].Seq >= bs[0].Seq {
		return []Violation{sink.failBecause(sub, CodeOrderViolated, a,
			"scope %s: %q (seq %d) did not precede %q (seq %d)",
			sub.ScopeID, a, as[0].Seq, b, bs[0].Seq)}, nil
	}
	return nil, nil
}

func evalPreserve(sub *Subtree, inv preparedInvariant, sink *causeSink, ctx *evalCtx) (fails []Violation, insufs []string) {
	froms, tos := sub.named(inv.from), sub.named(inv.to)
	ctx.observe(ReadEvent, inv.from, nil, len(froms) > 0, false)
	ctx.observe(ReadEvent, inv.to, nil, len(tos) > 0, false)
	if len(froms) == 0 || len(tos) == 0 {
		which := inv.from
		if len(froms) > 0 {
			which = inv.to
		}
		msg := fmt.Sprintf("scope %s: %q did not occur, preservation is unprovable", sub.ScopeID, which)
		sink.add(cause{code: CodeEventNoOrder, scopeID: sub.ScopeID, traceID: sub.TraceID, event: which, message: msg})
		return nil, []string{msg}
	}
	if len(froms) > 1 || len(tos) > 1 {
		msg := fmt.Sprintf("scope %s: %q/%q occur more than once, preservation target is ambiguous",
			sub.ScopeID, inv.from, inv.to)
		for _, side := range []struct {
			name string
			n    int
		}{{inv.from, len(froms)}, {inv.to, len(tos)}} {
			if side.n > 1 {
				sink.add(cause{code: CodeEventNotExactlyOnce, scopeID: sub.ScopeID, traceID: sub.TraceID, event: side.name, message: msg})
			}
		}
		return nil, []string{msg}
	}
	f, t := froms[0], tos[0]
	for _, field := range inv.preserve {
		fv, fst := walk(f.Data, []string{field})
		tv, tst := walk(t.Data, []string{field})
		ctx.observe(ReadField, inv.from, []string{field}, fst == resolveFound, false)
		ctx.observe(ReadField, inv.to, []string{field}, tst == resolveFound, false)
		fok, tok := fst == resolveFound, tst == resolveFound
		if !fok || !tok {
			side := inv.from
			if fok {
				side = inv.to
			}
			msg := fmt.Sprintf("scope %s: field %q missing from %q data (key absent, not null)",
				sub.ScopeID, field, side)
			sink.add(cause{
				code: CodeFieldMissing, scopeID: sub.ScopeID, traceID: sub.TraceID,
				event: side, path: []string{field}, message: msg,
			})
			insufs = append(insufs, msg)
			continue
		}
		if !equalValues(fv, tv) {
			msg := fmt.Sprintf("scope %s: field %q changed between %q and %q (%v -> %v)",
				sub.ScopeID, field, inv.from, inv.to, fv, tv)
			if sink != nil {
				sink.add(cause{
					code: CodeValueChanged, scopeID: sub.ScopeID, traceID: sub.TraceID,
					event: inv.from, path: []string{field}, message: msg,
					observed: &Observed{Values: []any{fv, tv}},
				})
			}
			fails = append(fails, Violation{ScopeID: sub.ScopeID, TraceID: sub.TraceID, Reason: msg})
		}
	}
	return fails, insufs
}

func evalCount(sub *Subtree, inv preparedInvariant, degraded map[string]bool, sink *causeSink, ctx *evalCtx) (fails []Violation, insufs []string) {
	op, bound := inv.boundOp, inv.boundVal
	n := len(sub.named(inv.count))
	ctx.observe(ReadEvent, inv.count, nil, n > 0, false)
	closed := sub.Closed()
	report := func() Violation {
		return sink.failBecause(sub, CodeCountOutOfBound, inv.count,
			"scope %s: %q emitted %d times, bound is %s %d", sub.ScopeID, inv.count, n, op, bound)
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
			if why, code := lookupUncertain(sub, inv.count, degraded); why != "" {
				sink.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.count, message: why})
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	case ">":
		if n <= bound {
			if why, code := lookupUncertain(sub, inv.count, degraded); why != "" {
				sink.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.count, message: why})
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	case "==":
		if n > bound {
			return []Violation{report()}, nil
		}
		if n < bound {
			if why, code := lookupUncertain(sub, inv.count, degraded); why != "" {
				sink.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.count, message: why})
				return nil, []string{report().Reason + "; " + why}
			}
			return []Violation{report()}, nil
		}
	}
	if !closed {
		// The spec's INSUF condition for count is the closure state itself, not
		// the current number: an unfinished run may still emit more.
		msg := fmt.Sprintf("scope %s: count of %q cannot be final - %s",
			sub.ScopeID, inv.count, sub.closureProblem())
		sink.add(cause{code: CodeClosureUnreliable, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.count, message: msg})
		return nil, []string{msg}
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

func evalOnError(sub *Subtree, idx *subtreeIndex, inv preparedInvariant, degraded map[string]bool, sink *causeSink, probe *probeSink) (fails []Violation, insufs []string, exercised bool, refs []EventRef) {
	if idx == nil {
		idx = newSubtreeIndex(sub)
	}
	var triggers []*Event
	var trace exprTrace
	ctx := evalCtx{sub: sub, idx: idx, degraded: degraded, preds: map[string]predicateResult{}, trace: &trace, causes: sink, probe: probe, check: inv.id, scopeID: sub.ScopeID}
	ctx.observe(ReadEvent, inv.onError, nil, len(idx.byName[inv.onError]) > 0, false)
	for _, e := range idx.byName[inv.onError] {
		ctx.observe(ReadField, inv.onError, nil, e.Err != nil, true)
		if e.Err == nil {
			continue
		}
		if inv.whenAST != nil {
			ctx.err, ctx.errEvent = e.Err, e
			before := len(sink.list)
			ok, st := evalBool(inv.whenAST, &ctx)
			if st != resolveFound {
				// The filter cannot be read for this error, so whether it
				// required a retry is unknown. Treating it as "did not match"
				// would let an unreadable error slip past the invariant.
				msg := fmt.Sprintf("scope %s: when %q could not be evaluated for one %q error event (%s); whether a retry was required is unknown",
					sub.ScopeID, inv.when, inv.onError, resolveLabel(st))
				// The reader may already have named the cause (a missing key, values
				// that disagree); give it this sentence and skip the generic code.
				attachReasonFragment(sink, before, msg)
				sink.add(onlyIfSilent(sink, before, cause{
					code: CodeExprUnevaluable, scopeID: sub.ScopeID, traceID: sub.TraceID,
					event: inv.onError, expr: inv.when, message: msg,
				}))
				insufs = append(insufs, msg)
				continue
			}
			if !ok {
				continue
			}
		}
		triggers = append(triggers, e)
	}
	if len(triggers) == 0 {
		return nil, insufs, false, trace.appendRefs(nil, "when")
	}
	// triggers follows idx.byName, which is ordered by sequence, so the first
	// trigger's "what came after" set is a superset of every later trigger's.
	// Collect the references once for that reason; the checks below still run
	// for every trigger, and the set would discard the repeats anyway.
	refSet := newEventRefSet(nil)
	for ti, t := range triggers {
		refSet.add(t, "error")
		collect := ti == 0
		for _, name := range inv.requires {
			named := idx.byName[name]
			ctx.observe(ReadOrder, inv.onError, nil, true, false)
			ctx.observe(ReadOrder, name, nil, len(named) > 0, false)
			if collect {
				for _, e := range named {
					if e.Seq > t.Seq {
						refSet.add(e, "required")
					}
				}
			}
			if !hasAfter(named, t.Seq) {
				v := sink.failBecause(sub, CodeEventAbsent, name,
					"scope %s: %q failed with an error but %q never followed", sub.ScopeID, inv.onError, name)
				if why, code := lookupUncertain(sub, name, degraded); why != "" {
					sink.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: why})
					insufs = append(insufs, v.Reason+"; "+why)
				} else {
					fails = append(fails, v)
				}
			}
		}
		for _, name := range inv.forbids {
			named := idx.byName[name]
			ctx.observe(ReadOrder, inv.onError, nil, true, false)
			ctx.observe(ReadOrder, name, nil, len(named) > 0, false)
			if collect {
				for _, e := range named {
					if e.Seq > t.Seq {
						refSet.add(e, "forbidden")
					}
				}
			}
			if hasAfter(named, t.Seq) {
				fails = append(fails, sink.failBecause(sub, CodeEventUnexpected, name,
					"scope %s: %q failed with an error but forbidden %q followed",
					sub.ScopeID, inv.onError, name))
			} else if !sub.Closed() {
				msg := fmt.Sprintf("scope %s: cannot prove %q absent after the error - %s",
					sub.ScopeID, name, sub.closureProblem())
				sink.add(cause{code: CodeClosureUnreliable, scopeID: sub.ScopeID, traceID: sub.TraceID, event: name, message: msg})
				insufs = append(insufs, msg)
			}
		}
	}
	return fails, insufs, true, trace.appendRefs(refSet.refs, "when")
}

func resolveLabel(st resolve) string {
	if st == resolveAmbiguous {
		return "ambiguous data"
	}
	return "missing data"
}

func evalAsyncFrom(sub *Subtree, inv Invariant, degraded map[string]bool, sink *causeSink, ctx *evalCtx) (fails []Violation, insufs []string) {
	targets := sub.named(inv.Target)
	ctx.observe(ReadEvent, inv.Target, nil, len(targets) > 0, false)
	if len(targets) == 0 {
		msg := fmt.Sprintf("scope %s: %q never appeared, async lineage is unprovable", sub.ScopeID, inv.Target)
		sink.add(cause{code: CodeEventAbsent, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.Target, message: msg})
		return nil, []string{msg}
	}
	if !sub.Closed() {
		msg := fmt.Sprintf("scope %s: cannot prove %q lineage - %s", sub.ScopeID, inv.Target, sub.closureProblem())
		sink.add(cause{code: CodeClosureUnreliable, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.Target, message: msg})
		return nil, []string{msg}
	}
	if degraded[inv.AsyncFrom] {
		msg := fmt.Sprintf("scope %s: instrumentation for %q was reported degraded", sub.ScopeID, inv.AsyncFrom)
		sink.add(cause{code: CodeInstrumentationDegraded, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.AsyncFrom, message: msg})
		return nil, []string{msg}
	}
	if degraded[inv.Target] {
		msg := fmt.Sprintf("scope %s: instrumentation for %q was reported degraded", sub.ScopeID, inv.Target)
		sink.add(cause{code: CodeInstrumentationDegraded, scopeID: sub.ScopeID, traceID: sub.TraceID, event: inv.Target, message: msg})
		return nil, []string{msg}
	}
	spawns := map[string]bool{}
	sources := sub.named(inv.AsyncFrom)
	ctx.observe(ReadEvent, inv.AsyncFrom, nil, len(sources) > 0, false)
	for _, e := range sources {
		if e.Kind == "spawn" && e.ID != "" {
			spawns[e.ID] = true
		}
	}
	for _, t := range targets {
		if t.ParentID == "" || !spawns[t.ParentID] {
			return []Violation{sink.failBecause(sub, CodeLineageBroken, inv.Target,
				"scope %s: %q event %q has no parent_id of a %q spawn",
				sub.ScopeID, inv.Target, t.ID, inv.AsyncFrom)}, nil
		}
	}
	return nil, nil
}

// applyDegraded downgrades verdicts that depend on an event whose
// instrumentation was reported as degraded. An already-decided FAIL is kept:
// a violation that was actually observed stays a violation.
// ReferencedEvents returns the set of event names referenced by the contract
// (including its scope root name, scenario operands, rules, invariants, facts, predicates, and
// legacy dotted paths resolved against the provided subtrees).
func ReferencedEvents(c *Contract, subs []*Subtree) (map[string]bool, error) {
	pc, err := prepareContract(c)
	if err != nil {
		return nil, err
	}
	byRule := contractRuleRefs(pc, subs)
	out := map[string]bool{pc.scope: true}
	if pc.scenarios != nil {
		out[pc.scenarios.discriminator.event] = true
		for _, comparison := range pc.scenarios.comparisons {
			out[comparison.expected.event] = true
			out[comparison.observed.event] = true
		}
	}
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
		for _, name := range refs[v.ID] {
			if !degraded[name] {
				continue
			}
			msg := fmt.Sprintf("verdict depends on %q, whose instrumentation was reported degraded in meta", name)
			if !hasDiagnostic(v.Diagnostics, CodeInstrumentationDegraded, name) {
				v.Diagnostics = append(v.Diagnostics, Diagnostic{
					Code: CodeInstrumentationDegraded, Event: name, Message: msg,
				})
			}
			for j := range v.Scopes {
				out := &v.Scopes[j]
				if out.State == StateEvaluated && out.Status != Fail {
					out.Status = Insuf
					out.Reason = joinReason(out.Reason, msg)
				}
			}
			break
		}
		if v.Status == Fail {
			continue
		}
		for _, name := range refs[v.ID] {
			if degraded[name] {
				msg := fmt.Sprintf("verdict depends on %q, whose instrumentation was reported degraded in meta", name)
				// One downgrade, one diagnostic: the loop above may already have
				// recorded it for the same verdict.
				if !hasDiagnostic(v.Diagnostics, CodeInstrumentationDegraded, name) {
					v.Diagnostics = append(v.Diagnostics, Diagnostic{
						Code: CodeInstrumentationDegraded, Event: name, Message: msg,
					})
				}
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

// ---- per-scope outcomes ----

// eventRefs names every event in one role, keeping evidence order.
func eventRefs(events []*Event, role string) []EventRef {
	out := make([]EventRef, 0, len(events))
	for _, e := range events {
		if e != nil {
			out = append(out, EventRef{ID: e.ID, Name: e.Name, Role: role})
		}
	}
	return out
}

// eventRefSet collects outcome references in evidence order and skips repeats
// in constant time. An on_error invariant walks every trigger/follow-up pair it
// can see, so a linear duplicate scan made reference collection cubic in the
// number of events one scope names.
type eventRefSet struct {
	refs []EventRef
	seen map[EventRef]struct{}
}

func newEventRefSet(refs []EventRef) *eventRefSet {
	set := &eventRefSet{refs: refs}
	if len(refs) > 0 {
		set.seen = make(map[EventRef]struct{}, len(refs))
		for _, ref := range refs {
			set.seen[ref] = struct{}{}
		}
	}
	return set
}

// add appends event unless this role already names it.
func (set *eventRefSet) add(event *Event, role string) {
	if event == nil {
		return
	}
	ref := EventRef{ID: event.ID, Name: event.Name, Role: role}
	if set.seen == nil {
		set.seen = make(map[EventRef]struct{}, 8)
	}
	if _, ok := set.seen[ref]; ok {
		return
	}
	set.seen[ref] = struct{}{}
	set.refs = append(set.refs, ref)
}

// firstNamed is eventRefs for one event name, or nil when the event is absent.
func firstNamed(sub *Subtree, name, role string) []EventRef {
	if name == "" {
		return nil
	}
	return eventRefs(sub.named(name), role)
}

// invariantEventRefs lists the events an invariant's operands name, so a
// reader can jump from a passing or failing scope to the events it judged.
// Roles describe the operand, not the outcome: a "required" event is listed
// even when its absence is what failed the scope.
func invariantEventRefs(inv preparedInvariant, sub *Subtree, status Status) []EventRef {
	var out []EventRef
	switch inv.kind {
	case primPrecedes:
		out = append(out, firstNamed(sub, inv.precedes[0], "before")...)
		out = append(out, firstNamed(sub, inv.precedes[1], "after")...)
	case primPreserve:
		out = append(out, firstNamed(sub, inv.from, "from")...)
		out = append(out, firstNamed(sub, inv.to, "to")...)
	case primCount:
		out = append(out, firstNamed(sub, inv.count, "count")...)
	case primAsyncFrom:
		if status == Insuf {
			break
		}
		spawns := map[string]*Event{}
		for _, e := range sub.named(inv.asyncFrom) {
			if e.Kind == "spawn" && e.ID != "" {
				spawns[e.ID] = e
			}
		}
		refSet := newEventRefSet(out)
		for _, e := range sub.named(inv.target) {
			spawn := spawns[e.ParentID]
			if status == Fail && spawn != nil {
				continue
			}
			if spawn != nil {
				refSet.add(spawn, "spawn")
			}
			refSet.add(e, "target")
			if status == Fail {
				break
			}
		}
		out = refSet.refs
	case primRequires:
		for _, name := range inv.requires {
			out = append(out, firstNamed(sub, name, "required")...)
		}
	case primForbids:
		for _, name := range inv.forbids {
			out = append(out, firstNamed(sub, name, "forbidden")...)
		}
	}
	return out
}

// finalizeOutcomes drops scopes that were never considered, so a rule reports
// only the scopes it actually judged. Slots are kept in contract order so the
// result stays deterministic without a second sort.
func finalizeOutcomes(subs []*Subtree, outcomes []*ScopeOutcome) []ScopeOutcome {
	if len(outcomes) == 0 {
		return nil
	}
	out := make([]ScopeOutcome, 0, len(outcomes))
	for _, o := range outcomes {
		if o != nil {
			out = append(out, *o)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// joinReason appends one per-scope message to an outcome's reason without
// losing earlier ones.
func joinReason(current, next string) string {
	if current == "" {
		return next
	}
	if next == "" {
		return current
	}
	return current + "; " + next
}
