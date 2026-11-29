package checker

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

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
	if err := validate(c); err != nil {
		return nil, err
	}

	rep := &Report{Scope: c.Scope}
	subs := selectSubtrees(c.Scope, ev)
	rep.Scopes = len(subs)
	for _, s := range subs {
		rep.Events += len(s.Events)
		if s.Close == nil {
			rep.ClosureMissing = append(rep.ClosureMissing, s.ScopeID)
		}
	}

	if len(subs) == 0 {
		for _, r := range c.Rules {
			rep.Rules = append(rep.Rules, Verdict{
				ID: r.ID, Kind: "rule", Status: Insuf,
				Reason: fmt.Sprintf("scope %q never appeared in the evidence", c.Scope),
			})
		}
		for _, inv := range c.Invariants {
			rep.Rules = append(rep.Rules, Verdict{
				ID: inv.ID, Kind: "invariant", Status: Insuf,
				Reason: fmt.Sprintf("scope %q never appeared in the evidence", c.Scope),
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
	rep.Rules = append(rep.Rules, checkRules(c, subs, degraded)...)
	for _, inv := range c.Invariants {
		rep.Rules = append(rep.Rules, checkInvariant(c, inv, subs, degraded))
	}
	applyDegraded(c, ev, subs, rep)
	rep.Code = rep.exitCode()
	return rep, nil
}

func validate(c *Contract) error {
	if c.Scope == "" {
		return fmt.Errorf("contract has no scope")
	}
	if c.Tract != "" && c.Tract != "0.1" {
		return fmt.Errorf("unsupported tract version %q", c.Tract)
	}
	if len(c.Rules) == 0 && len(c.Invariants) == 0 {
		return fmt.Errorf("contract %q has neither rules nor invariants", c.Scope)
	}
	switch c.HitPolicy {
	case "", "first", "unique":
	default:
		return fmt.Errorf("unknown hit_policy %q", c.HitPolicy)
	}
	seen := map[string]string{}
	for _, r := range c.Rules {
		if r.ID == "" {
			return fmt.Errorf("rule without id")
		}
		if prev, dup := seen[r.ID]; dup {
			return fmt.Errorf("duplicate id %q (also a %s)", r.ID, prev)
		}
		seen[r.ID] = "rule"
		if len(r.Requires) == 0 && len(r.Forbids) == 0 {
			return fmt.Errorf("rule %q needs requires or forbids", r.ID)
		}
		// A condition the checker cannot parse is invalid input, not thin
		// evidence: leaving it to the evaluation path would report INSUF (exit 2)
		// for a contract that is simply wrong.
		if r.When != "" {
			if _, err := parseWhen(r.When); err != nil {
				return fmt.Errorf("rule %q: invalid when: %w", r.ID, err)
			}
		}
	}
	for _, inv := range c.Invariants {
		if inv.ID == "" {
			return fmt.Errorf("invariant without id")
		}
		if prev, dup := seen[inv.ID]; dup {
			return fmt.Errorf("duplicate id %q (also a %s)", inv.ID, prev)
		}
		seen[inv.ID] = "invariant"
		if n := primitivesOf(inv); n != 1 {
			return fmt.Errorf("invariant %q must use exactly one primitive, found %d", inv.ID, n)
		}
		if inv.Precedes != nil || inv.Preserve != nil || inv.Count != "" || inv.AsyncFrom != "" {
			if len(inv.Requires) > 0 || len(inv.Forbids) > 0 {
				return fmt.Errorf("invariant %q: requires/forbids only belong to on_error, not to that primitive", inv.ID)
			}
		}
		if inv.OnError != "" && len(inv.Requires) == 0 && len(inv.Forbids) == 0 {
			return fmt.Errorf("invariant %q: on_error needs requires or forbids", inv.ID)
		}
		if inv.When != "" {
			if _, err := parseWhen(inv.When); err != nil {
				return fmt.Errorf("invariant %q: invalid when: %w", inv.ID, err)
			}
		}
	}
	return nil
}

// selectSubtrees returns the subtrees whose root is the contract's scope.
func selectSubtrees(scope string, ev *Evidence) []*Subtree {
	var out []*Subtree
	for _, s := range ev.Subtrees {
		if s.Root != nil && s.Root.Name == scope {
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

// primitivesOf counts how many of the seven primitives an invariant uses.
// `requires`/`forbids` are operands of on_error when on_error is present, and
// of nothing else otherwise, so they only count as a primitive on their own.
func primitivesOf(inv Invariant) int {
	n := 0
	if len(inv.Precedes) > 0 {
		n++
	}
	if len(inv.Preserve) > 0 {
		n++
	}
	if inv.Count != "" {
		n++
	}
	if inv.OnError != "" {
		n++
	}
	if inv.AsyncFrom != "" {
		n++
	}
	if inv.OnError == "" {
		if len(inv.Requires) > 0 {
			n++
		}
		if len(inv.Forbids) > 0 {
			n++
		}
	}
	return n
}

// ---- rules ----

func checkRules(c *Contract, subs []*Subtree, degraded map[string]bool) []Verdict {
	unique := c.HitPolicy == "unique"
	firstWins := !unique // "first" is the default policy
	type acc struct {
		fails     []string
		insufs    []string
		matched   int
		preempted int // matched the condition but a earlier branch short-circuited it
		firstSub  *Subtree
	}
	agg := make(map[string]*acc, len(c.Rules))
	for _, r := range c.Rules {
		agg[r.ID] = &acc{}
	}

	uniqueViolation := ""
	for _, sub := range subs {
		var hits []string
		earlierUnknown := false
		for _, r := range c.Rules {
			ok, st, err := ruleMatches(r, sub, degraded)
			if firstWins && len(hits) > 0 {
				if err == nil && st == resolveFound && ok {
					agg[r.ID].preempted++
				}
				continue
			}
			if err != nil {
				agg[r.ID].insufs = append(agg[r.ID].insufs, fmt.Sprintf("invalid when %q: %v", r.When, err))
				earlierUnknown = true
				continue
			}
			switch st {
			case resolveAmbiguous:
				agg[r.ID].insufs = append(agg[r.ID].insufs,
					fmt.Sprintf("scope %s: when %q is ambiguous - %q occurs more than once with different values",
						sub.ScopeID, r.When, ambiguousName(r.When, sub)))
				earlierUnknown = true
				continue
			case resolveMissing:
				agg[r.ID].insufs = append(agg[r.ID].insufs,
					fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, r.When))
				earlierUnknown = true
				continue
			}
			if ok {
				if firstWins && earlierUnknown && len(hits) == 0 {
					agg[r.ID].insufs = append(agg[r.ID].insufs,
						fmt.Sprintf("scope %s: an earlier rule could not be evaluated", sub.ScopeID))
					continue
				}
				hits = append(hits, r.ID)
			}
		}

		if unique && len(hits) > 1 && uniqueViolation == "" {
			uniqueViolation = fmt.Sprintf("scope %s matched %d rules under hit_policy: unique: %s",
				sub.ScopeID, len(hits), strings.Join(hits, ", "))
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
			r := ruleByID(c, id)
			if r == nil {
				continue
			}
			a := agg[id]
			a.matched++
			if a.firstSub == nil {
				a.firstSub = sub
			}
			// requires/forbids are judged over the whole scope, not only after
			// the trigger point: a missing required event or a forbidden one
			// anywhere in the run means this branch's guarantee did not hold.
			for _, name := range r.Requires {
				if len(sub.named(name)) == 0 {
					reason := fmt.Sprintf("scope %s: required event %q never appeared", sub.ScopeID, name)
					if why := absenceUncertain(sub, name, degraded); why != "" {
						a.insufs = append(a.insufs, reason+"; "+why)
					} else {
						a.fails = append(a.fails, reason)
					}
				}
			}
			for _, name := range r.Forbids {
				// Forbids is judged over the whole scope, not only after the
				// trigger: a forbidden event anywhere in the run means the
				// branch's guarantee did not hold. Erring this way turns a
				// borderline case into a visible FAIL rather than a silent PASS.
				if len(sub.named(name)) > 0 {
					a.fails = append(a.fails, fmt.Sprintf("scope %s: forbidden event %q appeared",
						sub.ScopeID, name))
				} else if !sub.Closed() {
					a.insufs = append(a.insufs, fmt.Sprintf("scope %s: cannot prove %q absent - %s",
						sub.ScopeID, name, sub.closureProblem()))
				}
			}
		}
	}

	out := make([]Verdict, 0, len(c.Rules))
	for _, r := range c.Rules {
		a := agg[r.ID]
		v := Verdict{ID: r.ID, Kind: "rule"}
		if a.firstSub != nil {
			v.TraceID, v.ScopeID = a.firstSub.TraceID, a.firstSub.ScopeID
		}
		switch {
		case uniqueViolation != "":
			v.Status = Fail
			v.Reason = uniqueViolation
		case len(a.fails) > 0:
			v.Status = Fail
			v.Reason = strings.Join(a.fails, "; ")
		case a.matched == 0 && a.preempted > 0:
			v.Status = Insuf
			v.Reason = "not covered: an earlier branch matched this scope under hit_policy: first"
		case a.matched == 0:
			v.Status = Insuf
			if len(a.insufs) > 0 {
				v.Reason = strings.Join(a.insufs, "; ")
			} else {
				v.Reason = fmt.Sprintf("no scope subtree matched when %q", r.When)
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

// ruleMatches evaluates one rule's condition in one subtree.
func ruleMatches(r Rule, sub *Subtree, degraded map[string]bool) (bool, resolve, error) {
	if r.When == "" {
		return true, resolveFound, nil
	}
	expr, err := parseWhen(r.When)
	if err != nil {
		return false, resolveMissing, err
	}
	ok, st := evalBool(expr, &evalCtx{sub: sub, degraded: degraded})
	return ok, st, nil
}

func ruleByID(c *Contract, id string) *Rule {
	for i := range c.Rules {
		if c.Rules[i].ID == id {
			return &c.Rules[i]
		}
	}
	return nil
}

// ambiguousName names the event whose repeated occurrences disagree, for the
// reason string only.
func ambiguousName(when string, sub *Subtree) string {
	expr, err := parseWhen(when)
	if err != nil {
		return ""
	}
	for _, p := range collectPaths(expr) {
		if len(p.segs) == 0 || p.segs[0] == "err" {
			continue
		}
		for cut := len(p.segs); cut >= 1; cut-- {
			name := strings.Join(p.segs[:cut], ".")
			if len(sub.named(name)) > 1 {
				return name
			}
		}
	}
	return ""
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

func checkInvariant(c *Contract, inv Invariant, subs []*Subtree, degraded map[string]bool) Verdict {
	v := Verdict{ID: inv.ID, Kind: "invariant"}

	expr, err := inv.whenExpr()
	if err != nil {
		v.Status = Insuf
		v.Reason = err.Error()
		return v
	}

	var fails, insufs []string
	considered := 0
	onErrorExercised := false
	for _, sub := range subs {
		// on_error's `when` is evaluated per error event inside evalOnError, not
		// here: at subtree level there is no error object to read err.<field> from.
		if expr != nil && inv.OnError == "" {
			ok, st := evalBool(expr, &evalCtx{sub: sub, degraded: degraded})
			if st == resolveAmbiguous {
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q is ambiguous - %q occurs more than once with different values",
					sub.ScopeID, inv.When, ambiguousName(inv.When, sub)))
				continue
			}
			if st != resolveFound {
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q could not be evaluated (missing data)", sub.ScopeID, inv.When))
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
		switch {
		case len(inv.Precedes) > 0:
			f, i := evalPrecedes(sub, inv)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case len(inv.Preserve) > 0:
			f, i := evalPreserve(sub, inv)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case inv.Count != "":
			f, i := evalCount(sub, inv, degraded)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case inv.OnError != "":
			f, i, exercised := evalOnError(sub, inv, degraded)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
			onErrorExercised = onErrorExercised || exercised
		case inv.AsyncFrom != "":
			f, i := evalAsyncFrom(sub, inv)
			fails = append(fails, f...)
			insufs = append(insufs, i...)
		case len(inv.Requires) > 0:
			for _, name := range inv.Requires {
				if len(sub.named(name)) == 0 {
					reason := fmt.Sprintf("scope %s: required event %q missing", sub.ScopeID, name)
					if why := absenceUncertain(sub, name, degraded); why != "" {
						insufs = append(insufs, reason+"; "+why)
					} else {
						fails = append(fails, reason)
					}
				}
			}
		case len(inv.Forbids) > 0:
			for _, name := range inv.Forbids {
				if len(sub.named(name)) > 0 {
					fails = append(fails, fmt.Sprintf("scope %s: forbidden event %q present", sub.ScopeID, name))
				} else if !sub.Closed() {
					insufs = append(insufs, fmt.Sprintf("scope %s: cannot prove %q absent - %s",
						sub.ScopeID, name, sub.closureProblem()))
				}
			}
		}
	}

	// on_error is judged across the whole batch, not per subtree: the spec's
	// INSUF condition is "the target event never carried err != null anywhere in
	// the batch". A subtree
	// where the error never happened is not a gap if another subtree exercised it.
	if inv.OnError != "" && !onErrorExercised {
		return Verdict{
			ID: inv.ID, Kind: "invariant", Status: Insuf, TraceID: v.TraceID, ScopeID: v.ScopeID,
			Reason: fmt.Sprintf("%q never carried an error matching when %q anywhere in this run", inv.OnError, inv.When),
		}
	}

	if considered == 0 && len(insufs) == 0 {
		v.Status = Insuf
		if inv.When != "" {
			v.Reason = fmt.Sprintf("no scope subtree matched when %q", inv.When)
		} else {
			v.Reason = "no scope subtree was evaluable"
		}
		return v
	}
	switch {
	case len(fails) > 0:
		v.Status = Fail
		v.Reason = strings.Join(fails, "; ")
	case len(insufs) > 0:
		v.Status = Insuf
		v.Reason = strings.Join(insufs, "; ")
	default:
		v.Status = Pass
	}
	return v
}

func (inv Invariant) whenExpr() (node, error) {
	if inv.When == "" {
		return nil, nil
	}
	n, err := parseWhen(inv.When)
	if err != nil {
		return nil, fmt.Errorf("invalid when %q: %w", inv.When, err)
	}
	return n, nil
}

func evalPrecedes(sub *Subtree, inv Invariant) (fails, insufs []string) {
	if len(inv.Precedes) != 2 {
		return nil, []string{fmt.Sprintf("scope %s: precedes needs exactly two event names, got %d", sub.ScopeID, len(inv.Precedes))}
	}
	a, b := inv.Precedes[0], inv.Precedes[1]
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
		return []string{fmt.Sprintf("scope %s: %q (seq %d) did not precede %q (seq %d)",
			sub.ScopeID, a, as[0].Seq, b, bs[0].Seq)}, nil
	}
	return nil, nil
}

func evalPreserve(sub *Subtree, inv Invariant) (fails, insufs []string) {
	if inv.From == "" || inv.To == "" {
		return nil, []string{fmt.Sprintf("scope %s: preserve needs from and to", sub.ScopeID)}
	}
	froms, tos := sub.named(inv.From), sub.named(inv.To)
	if len(froms) == 0 || len(tos) == 0 {
		which := inv.From
		if len(froms) > 0 {
			which = inv.To
		}
		return nil, []string{fmt.Sprintf("scope %s: %q did not occur, preservation is unprovable", sub.ScopeID, which)}
	}
	if len(froms) > 1 || len(tos) > 1 {
		return nil, []string{fmt.Sprintf("scope %s: %q/%q occur more than once, preservation target is ambiguous",
			sub.ScopeID, inv.From, inv.To)}
	}
	f, t := froms[0], tos[0]
	for _, field := range inv.Preserve {
		fv, fst := walk(f.Data, []string{field})
		tv, tst := walk(t.Data, []string{field})
		fok, tok := fst == resolveFound, tst == resolveFound
		if !fok || !tok {
			side := inv.From
			if fok {
				side = inv.To
			}
			insufs = append(insufs, fmt.Sprintf("scope %s: field %q missing from %q data (key absent, not null)",
				sub.ScopeID, field, side))
			continue
		}
		if !equalValues(fv, tv) {
			fails = append(fails, fmt.Sprintf("scope %s: field %q changed between %q and %q (%v -> %v)",
				sub.ScopeID, field, inv.From, inv.To, fv, tv))
		}
	}
	return fails, insufs
}

func evalCount(sub *Subtree, inv Invariant, degraded map[string]bool) (fails, insufs []string) {
	op, bound, err := parseBound(inv.Bound)
	if err != nil {
		return nil, []string{fmt.Sprintf("scope %s: %v", sub.ScopeID, err)}
	}
	n := len(sub.named(inv.Count))
	closed := sub.Closed()
	report := func() string {
		return fmt.Sprintf("scope %s: %q emitted %d times, bound is %s %d", sub.ScopeID, inv.Count, n, op, bound)
	}

	// Too many events is a violation no matter what happens later: the run can
	// only grow. Too few might still be satisfied by events after the current
	// close record, so an unfinished scope leaves those cases INSUF.
	switch op {
	case "<=":
		if n > bound {
			return []string{report()}, nil
		}
	case "<":
		if n >= bound {
			return []string{report()}, nil
		}
	case ">=":
		if n < bound {
			if why := absenceUncertain(sub, inv.Count, degraded); why != "" {
				return nil, []string{fmt.Sprintf("%s; %s", report(), why)}
			}
			return []string{report()}, nil
		}
	case ">":
		if n <= bound {
			if why := absenceUncertain(sub, inv.Count, degraded); why != "" {
				return nil, []string{fmt.Sprintf("%s; %s", report(), why)}
			}
			return []string{report()}, nil
		}
	case "==":
		if n > bound {
			return []string{report()}, nil
		}
		if n < bound {
			if why := absenceUncertain(sub, inv.Count, degraded); why != "" {
				return nil, []string{fmt.Sprintf("%s; %s", report(), why)}
			}
			return []string{report()}, nil
		}
	}
	if !closed {
		// The spec's INSUF condition for count is the closure state itself, not
		// the current number: an unfinished run may still emit more.
		return nil, []string{fmt.Sprintf("scope %s: count of %q cannot be final - %s",
			sub.ScopeID, inv.Count, sub.closureProblem())}
	}
	return nil, nil
}

func parseBound(s string) (string, int, error) {
	s = strings.TrimSpace(s)
	for _, op := range []string{"==", "<=", ">=", "<", ">"} {
		if strings.HasPrefix(s, op) {
			n, err := strconv.Atoi(strings.TrimSpace(s[len(op):]))
			if err != nil {
				return "", 0, fmt.Errorf("bad bound %q", s)
			}
			return op, n, nil
		}
	}
	return "", 0, fmt.Errorf("bound %q has no comparison operator", s)
}

func evalOnError(sub *Subtree, inv Invariant, degraded map[string]bool) (fails, insufs []string, exercised bool) {
	var expr node
	if inv.When != "" {
		e, err := parseWhen(inv.When)
		if err != nil {
			return nil, []string{fmt.Sprintf("scope %s: invalid when %q: %v", sub.ScopeID, inv.When, err)}, false
		}
		expr = e
	}
	var triggers []*Event
	for _, e := range sub.named(inv.OnError) {
		if e.Err == nil {
			continue
		}
		if expr != nil {
			ok, st := evalBool(expr, &evalCtx{sub: sub, err: e.Err, degraded: degraded})
			if st != resolveFound {
				// The filter cannot be read for this error, so whether it
				// required a retry is unknown. Treating it as "did not match"
				// would let an unreadable error slip past the invariant.
				insufs = append(insufs, fmt.Sprintf("scope %s: when %q could not be evaluated for one %q error event (%s); whether a retry was required is unknown",
					sub.ScopeID, inv.When, inv.OnError, resolveLabel(st)))
				continue
			}
			if !ok {
				continue
			}
		}
		triggers = append(triggers, e)
	}
	if len(triggers) == 0 {
		return nil, nil, false
	}
	for _, t := range triggers {
		for _, name := range inv.Requires {
			if !hasAfter(sub, name, t.Seq) {
				reason := fmt.Sprintf("scope %s: %q failed with an error but %q never followed", sub.ScopeID, inv.OnError, name)
				if why := absenceUncertain(sub, name, degraded); why != "" {
					insufs = append(insufs, reason+"; "+why)
				} else {
					fails = append(fails, reason)
				}
			}
		}
		for _, name := range inv.Forbids {
			if hasAfter(sub, name, t.Seq) {
				fails = append(fails, fmt.Sprintf("scope %s: %q failed with an error but forbidden %q followed",
					sub.ScopeID, inv.OnError, name))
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
		return "ambiguous values"
	}
	return "missing data"
}

func evalAsyncFrom(sub *Subtree, inv Invariant) (fails, insufs []string) {
	var spawns []*Event
	for _, e := range sub.named(inv.AsyncFrom) {
		if e.Kind == "spawn" {
			spawns = append(spawns, e)
		}
	}
	targets := sub.named(inv.Target)
	if len(targets) == 0 {
		return nil, []string{fmt.Sprintf("scope %s: %q never appeared, async lineage is unprovable", sub.ScopeID, inv.Target)}
	}
	if len(spawns) == 0 {
		return nil, []string{fmt.Sprintf("scope %s: no %q spawn event, so %q cannot be attributed",
			sub.ScopeID, inv.AsyncFrom, inv.Target)}
	}
	for _, t := range targets {
		matched := false
		for _, s := range spawns {
			if t.ParentID != "" && t.ParentID == s.ID {
				matched = true
				break
			}
		}
		if !matched {
			if !sub.Closed() {
				return nil, []string{fmt.Sprintf("scope %s: %q event %q cannot be attributed and %s",
					sub.ScopeID, inv.Target, t.ID, sub.closureProblem())}
			}
			return nil, []string{fmt.Sprintf("scope %s: %q event %q has no parent_id of a %q spawn (orphan event)",
				sub.ScopeID, inv.Target, t.ID, inv.AsyncFrom)}
		}
	}
	return nil, nil
}

// applyDegraded downgrades verdicts that depend on an event whose
// instrumentation was reported as degraded. An already-decided FAIL is kept:
// a violation that was actually observed stays a violation.
func applyDegraded(c *Contract, ev *Evidence, subs []*Subtree, rep *Report) {
	if ev.Meta == nil || len(ev.Meta.Degraded) == 0 {
		return
	}
	degraded := map[string]bool{}
	for _, name := range ev.Meta.Degraded {
		degraded[name] = true
	}
	known := map[string]bool{}
	for _, sub := range subs {
		for _, e := range sub.Events {
			known[e.Name] = true
		}
	}
	refs := map[string][]string{}
	for _, r := range c.Rules {
		refs[r.ID] = append(append([]string{}, r.Requires...), r.Forbids...)
		refs[r.ID] = append(refs[r.ID], whenRefs(r.When, known)...)
	}
	for _, inv := range c.Invariants {
		refs[inv.ID] = invRefs(inv, known)
	}
	for i := range rep.Rules {
		v := &rep.Rules[i]
		if v.Status == Fail {
			continue
		}
		for _, name := range refs[v.ID] {
			if degraded[name] {
				v.Status = Insuf
				v.Reason = fmt.Sprintf("verdict depends on %q, whose instrumentation was reported degraded in meta", name)
				break
			}
		}
	}
}

func invRefs(inv Invariant, known map[string]bool) []string {
	out := append([]string{}, inv.Requires...)
	out = append(out, inv.Forbids...)
	out = append(out, inv.Precedes...)
	if inv.From != "" {
		out = append(out, inv.From)
	}
	if inv.To != "" {
		out = append(out, inv.To)
	}
	if inv.Count != "" {
		out = append(out, inv.Count)
	}
	if inv.OnError != "" {
		out = append(out, inv.OnError)
	}
	if inv.AsyncFrom != "" {
		out = append(out, inv.AsyncFrom)
	}
	if inv.Target != "" {
		out = append(out, inv.Target)
	}
	return append(out, whenRefs(inv.When, known)...)
}

// whenRefs finds the event names a when expression reads. Each path is
// resolved the same way the evaluator resolves it - longest matching event-name
// prefix - so `cache.lookup.hit` reports `cache.lookup`, not `cache`.
func whenRefs(when string, known map[string]bool) []string {
	if when == "" {
		return nil
	}
	n, err := parseWhen(when)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	// exists(x) and count(x) name an event by its full name, and that name is a
	// dependency even when the event never appeared: "it never happened" is
	// exactly the conclusion that degraded instrumentation invalidates.
	for _, name := range whenFuncArgs(n) {
		seen[name] = true
		out = append(out, name)
	}
	for _, p := range collectPaths(n) {
		if len(p.segs) == 0 || p.segs[0] == "err" {
			continue
		}
		for cut := len(p.segs); cut >= 1; cut-- {
			name := strings.Join(p.segs[:cut], ".")
			if known[name] {
				if !seen[name] {
					seen[name] = true
					out = append(out, name)
				}
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// whenFuncArgs collects the event names passed to exists()/count().
func whenFuncArgs(n node) []string {
	switch x := n.(type) {
	case existsNode:
		return []string{x.name}
	case countNode:
		return []string{x.name}
	case notNode:
		return whenFuncArgs(x.x)
	case andNode:
		return append(whenFuncArgs(x.l), whenFuncArgs(x.r)...)
	case orNode:
		return append(whenFuncArgs(x.l), whenFuncArgs(x.r)...)
	case cmpNode:
		return append(whenFuncArgs(x.l), whenFuncArgs(x.r)...)
	}
	return nil
}

func collectPaths(n node) []pathNode {
	switch x := n.(type) {
	case pathNode:
		return []pathNode{x}
	case notNode:
		return collectPaths(x.x)
	case andNode:
		return append(collectPaths(x.l), collectPaths(x.r)...)
	case orNode:
		return append(collectPaths(x.l), collectPaths(x.r)...)
	case cmpNode:
		return append(collectPaths(x.l), collectPaths(x.r)...)
	}
	return nil
}
