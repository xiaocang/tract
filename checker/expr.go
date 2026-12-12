package checker

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
)

// The shared `when` / `assert` micro-syntax. Deliberately closed: no arbitrary
// function calls or scripting, so verdicts are reproducible.
//
//	expr    := or
//	or      := and (('||' | 'or') and)*
//	and     := cmp (('&&' | 'and') cmp)*
//	cmp     := add [('==' | '!=' | '>=' | '<=' | '>' | '<' | 'in') add]
//	add     := unary (('+' | '-') unary)*
//	unary   := ('!' | 'not') unary | primary
//	primary := '(' expr ')'
//	         | 'exists' '(' name ')'
//	         | 'count' '(' name ')'
//	         | 'field' '(' name ',' name ')'
//	         | 'any' '(' name ',' expr ')'
//	         | 'followed_by' '(' name ',' posint ')'
//	         | 'sum' '(' name ',' name ')'
//	         | 'contains' '(' expr ',' expr ')'
//	         | 'failed' '(' name (',' name)* ')'
//	         | operand
//	operand := literal | path
//	path    := ident ('.' ident)*
//
// A bare path names an event and then fields inside its data: `cache.lookup.hit`
// means the `hit` field of the event named `cache.lookup`. Because event names
// themselves contain dots, resolution takes the longest prefix that matches an
// event present in the subtree.
//
// `failed(e1, e2, ...)` is shorthand for `any(e1, it.err != null) or
// any(e2, it.err != null) or ...`; the parser expands it to exactly that tree.
//
// A bare identifier that names a declared fact or predicate is that binding,
// never an event path. A predicate is a named, scope-level boolean expression:
// it is evaluated against the current scope even when referenced inside
// any(...) or on_error.when, so `it` and `err` never leak into it.

// resolve is the three-valued outcome of reading one value out of the evidence.
// A path is not a boolean: the difference between "the field says false" and
// "the field is not there" (or is there twice with different values) is exactly
// what INSUF exists to preserve.
type resolve int

const (
	resolveFound resolve = iota
	resolveMissing
	resolveAmbiguous
)

type node interface {
	eval(*evalCtx) (any, resolve)
}

type subtreeIndex struct {
	byName map[string][]*Event
}

func newSubtreeIndex(sub *Subtree) *subtreeIndex {
	byName := make(map[string][]*Event)
	unsorted := make(map[string]bool)
	for _, e := range sub.Events {
		list := byName[e.Name]
		if len(list) > 0 && list[len(list)-1].Seq > e.Seq {
			unsorted[e.Name] = true
		}
		byName[e.Name] = append(list, e)
	}
	for name := range unsorted {
		list := byName[name]
		sort.Slice(list, func(i, j int) bool { return list[i].Seq < list[j].Seq })
	}
	return &subtreeIndex{byName: byName}
}

type evalCtx struct {
	sub      *Subtree
	idx      *subtreeIndex
	err      map[string]any // err object of the event an on_error prerequisite refers to
	errEvent *Event         // event supplying err in an on_error filter
	it       *Event         // bound occurrence inside an any(...) predicate
	degraded map[string]bool
	preds    map[string]predicateResult // per-scope memo; nil disables memoization
	groups   map[string]*eventGroup     // per-scope event sets, so a repeated reference stays cheap
	trace    *exprTrace
	// probe records what was read, for a caller that wants to know which
	// dependencies this run really used. Nil means nobody is listening; it is
	// never read back into an answer.
	probe *probeSink
	// check and scopeID say which check is being evaluated, so a recorded read
	// can be attributed to one check rather than to the whole contract.
	check   string
	scopeID string
	// causes records why a value could not be read, so the verdict can name the
	// cause instead of only saying "missing or ambiguous data". It never changes
	// what is returned.
	causes *causeSink
}

type predicateResult struct {
	v     bool
	st    resolve
	group *eventGroup
}

// exprTrace keeps the events a predicate referenced, in the order they were
// first referenced, and lets a tentative any candidate be rolled back without
// affecting its caller.
//
// An event set that is referenced as a whole - the events of one name, or the
// events a memoized predicate already collected - is stored as one group entry,
// so referring to it again costs no more than a single event does. The groups
// are expanded and de-duplicated when the references are produced.
type exprTrace struct {
	entries []traceEntry
}

type traceEntry struct {
	event *Event
	group *eventGroup
}

// eventGroup is a set of events a predicate or an event name contributed as a
// whole. Referring to it again costs one entry, and a set that is referred to
// many times is expanded once.
type eventGroup struct{ events []*Event }

func (t *exprTrace) add(events ...*Event) {
	if t == nil {
		return
	}
	for _, e := range events {
		t.entries = append(t.entries, traceEntry{event: e})
	}
}

func (t *exprTrace) addGroup(g *eventGroup) {
	if t == nil || g == nil || len(g.events) == 0 {
		return
	}
	t.entries = append(t.entries, traceEntry{group: g})
}

func (t *exprTrace) mark() int {
	if t == nil {
		return 0
	}
	return len(t.entries)
}

func (t *exprTrace) rollback(mark int) {
	if t == nil {
		return
	}
	t.entries = t.entries[:mark]
}

// events lists the referenced events once each, in reference order. An event
// with no id cannot be pointed at, so it is left out.
func (t *exprTrace) events() []*Event {
	if t == nil {
		return nil
	}
	seen := make(map[string]bool, len(t.entries))
	expanded := make(map[*eventGroup]bool, len(t.entries))
	var out []*Event
	addOne := func(e *Event) {
		if e == nil || e.ID == "" || seen[e.ID] {
			return
		}
		seen[e.ID] = true
		out = append(out, e)
	}
	for _, entry := range t.entries {
		if g := entry.group; g != nil {
			if expanded[g] {
				continue
			}
			expanded[g] = true
			for _, e := range g.events {
				addOne(e)
			}
			continue
		}
		addOne(entry.event)
	}
	return out
}

func (t *exprTrace) appendRefs(refs []EventRef, role string) []EventRef {
	for _, e := range t.events() {
		refs = append(refs, EventRef{ID: e.ID, Name: e.Name, Role: role})
	}
	return refs
}

// groupFor returns the events of one name as a set that can be referred to
// again cheaply: the set is interned on the context, so a trace entry for it is
// one entry however many events it names.
func (c *evalCtx) groupFor(name string) *eventGroup {
	if g, ok := c.groups[name]; ok {
		return g
	}
	g := &eventGroup{events: c.named(name)}
	if c.groups == nil {
		c.groups = make(map[string]*eventGroup)
	}
	c.groups[name] = g
	return g
}

func (c *evalCtx) named(name string) []*Event {
	if c.idx != nil {
		return c.idx.byName[name]
	}
	return c.sub.named(name)
}

type litNode struct{ v any }

func (n litNode) eval(*evalCtx) (any, resolve) { return n.v, resolveFound }

type pathNode struct{ segs []string }

// A fact requires exactly one occurrence, even when repeated values agree.
type factNode struct {
	event string
	path  []string
}

func (n factNode) eval(c *evalCtx) (any, resolve) {
	if c.degraded[n.event] {
		return nil, resolveMissing
	}
	events := c.named(n.event)
	c.trace.addGroup(c.groupFor(n.event))
	switch len(events) {
	case 0:
		c.observe(ReadField, n.event, n.path, false, false)
		return nil, resolveMissing
	case 1:
		v, st := walk(events[0].Data, n.path)
		c.observe(ReadField, n.event, n.path, st == resolveFound, false)
		return v, st
	default:
		c.observe(ReadField, n.event, n.path, false, false)
		return nil, resolveAmbiguous
	}
}

// predicateNode is a reference to a declared predicate. Its value depends only
// on the scope, so one evaluation per scope is enough: without the memo a
// diamond-shaped predicate DAG would be re-evaluated exponentially often.
type predicateNode struct {
	name string
	expr node
}

func (n predicateNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil {
		return nil, resolveMissing
	}
	if r, ok := c.preds[n.name]; ok {
		c.trace.addGroup(r.group)
		return predicateValue(r)
	}
	var trace exprTrace
	// The predicate's own evaluation records why a value could not be read, so it
	// must reach the same sink: a field(..) inside a predicate has the same cause
	// as the identical inline expression.
	scope := evalCtx{sub: c.sub, idx: c.idx, degraded: c.degraded, preds: c.preds, causes: c.causes, probe: c.probe, check: c.check, scopeID: c.scopeID}
	if c.trace != nil {
		scope.trace = &trace
	}
	v, st := evalBool(n.expr, &scope)
	r := predicateResult{v: v, st: st, group: &eventGroup{events: trace.events()}}
	if c.preds != nil {
		c.preds[n.name] = r
	}
	c.trace.addGroup(r.group)
	return predicateValue(r)
}

func predicateValue(r predicateResult) (any, resolve) {
	if r.st != resolveFound {
		return nil, r.st
	}
	return r.v, resolveFound
}

type notNode struct{ x node }

func (n notNode) eval(c *evalCtx) (any, resolve) {
	v, st := evalBool(n.x, c)
	if st != resolveFound {
		return nil, st
	}
	return !v, resolveFound
}

type andNode struct{ l, r node }

func (n andNode) eval(c *evalCtx) (any, resolve) {
	lv, lSt := evalBool(n.l, c)
	rv, rSt := evalBool(n.r, c)
	// A definite false decides && regardless of what the other side could not read.
	if lSt == resolveFound && !lv {
		return false, resolveFound
	}
	if rSt == resolveFound && !rv {
		return false, resolveFound
	}
	if lSt == resolveFound && rSt == resolveFound {
		return lv && rv, resolveFound
	}
	if lSt == resolveAmbiguous || rSt == resolveAmbiguous {
		return nil, resolveAmbiguous
	}
	return nil, resolveMissing
}

type orNode struct{ l, r node }

func (n orNode) eval(c *evalCtx) (any, resolve) {
	lv, lSt := evalBool(n.l, c)
	rv, rSt := evalBool(n.r, c)
	// Symmetrically, a definite true decides ||.
	if lSt == resolveFound && lv {
		return true, resolveFound
	}
	if rSt == resolveFound && rv {
		return true, resolveFound
	}
	if lSt == resolveFound && rSt == resolveFound {
		return false, resolveFound
	}
	if lSt == resolveAmbiguous || rSt == resolveAmbiguous {
		return nil, resolveAmbiguous
	}
	return nil, resolveMissing
}

type cmpNode struct {
	op   string
	l, r node
}

func (n cmpNode) eval(c *evalCtx) (any, resolve) {
	lv, lSt := evalNode(n.l, c)
	rv, rSt := evalNode(n.r, c)
	if lSt != resolveFound {
		return nil, lSt
	}
	if rSt != resolveFound {
		return nil, rSt
	}
	res, ok := compare(n.op, lv, rv)
	if !ok {
		// A comparison the syntax allows but the values do not support (e.g.
		// ordering two strings) is unreadable evidence, not false.
		return nil, resolveMissing
	}
	return res, resolveFound
}

type addNode struct {
	op   string
	l, r node
}

func (n addNode) eval(c *evalCtx) (any, resolve) {
	lv, lSt := evalNode(n.l, c)
	if lSt != resolveFound {
		return nil, lSt
	}
	rv, rSt := evalNode(n.r, c)
	if rSt != resolveFound {
		return nil, rSt
	}
	ln, lok := numeric(lv)
	rn, rok := numeric(rv)
	if !lok || !rok {
		return nil, resolveMissing
	}
	res := new(big.Rat)
	if n.op == "+" {
		res.Add(ln, rn)
	} else {
		res.Sub(ln, rn)
	}
	return res, resolveFound
}

type existsNode struct{ name string }

func (n existsNode) eval(c *evalCtx) (any, resolve) {
	// Existence is an event-level question: no field is read, but the judgement
	// did consult whether the event happened, which is a different record from not
	// looking at all.
	events := c.named(n.name)
	c.observe(ReadEvent, n.name, nil, len(events) > 0, false)
	if len(events) > 0 {
		c.trace.addGroup(c.groupFor(n.name))
		return true, resolveFound
	}
	if !c.sub.Closed() || c.degraded[n.name] {
		return nil, resolveMissing
	}
	return false, resolveFound
}

type countNode struct{ name string }

func (n countNode) eval(c *evalCtx) (any, resolve) {
	if !c.sub.Closed() || c.degraded[n.name] {
		return nil, resolveMissing
	}
	events := c.named(n.name)
	c.observe(ReadEvent, n.name, nil, true, false)
	c.trace.addGroup(c.groupFor(n.name))
	return json.Number(strconv.Itoa(len(events))), resolveFound
}

type fieldNode struct {
	event string
	path  []string
}

func (n fieldNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil || c.degraded[n.event] {
		c.observe(ReadField, n.event, n.path, false, false)
		return nil, resolveMissing
	}
	events := c.named(n.event)
	if len(events) == 0 {
		// The event never appeared. agreedField is never reached, so the read has
		// to be recorded here or a rule that failed on a missing event would show
		// an empty observed set - it did look.
		c.observe(ReadField, n.event, n.path, false, false)
		return nil, resolveMissing
	}
	return agreedField(events, n.path, c.trace, c, n.event)
}

type anyNode struct {
	event string
	pred  node
}

func (n anyNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil {
		return nil, resolveMissing
	}
	events := c.named(n.event)
	c.observe(ReadEvent, n.event, nil, len(events) > 0, false)
	hadMissing := false
	hadAmbiguous := false
	child := *c
	mark := c.trace.mark()
	for _, e := range events {
		c.trace.add(e)
		child.it = e
		ok, st := evalBool(n.pred, &child)
		if st == resolveFound && ok {
			// A matching occurrence decides the whole any(...); evalNode drops the
			// causes of everything recorded beneath this node.
			return true, resolveFound
		}
		c.trace.rollback(mark)
		if st == resolveAmbiguous {
			hadAmbiguous = true
		} else if st == resolveMissing {
			hadMissing = true
		}
	}
	if hadAmbiguous {
		return nil, resolveAmbiguous
	}
	if hadMissing || !c.sub.Closed() || c.degraded[n.event] {
		return nil, resolveMissing
	}
	return false, resolveFound
}

type followedByNode struct {
	event string
	min   int
}

func (n followedByNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil || c.it == nil {
		return nil, resolveMissing
	}
	events := c.named(n.event)
	first := sort.Search(len(events), func(i int) bool {
		return events[i].Seq > c.it.Seq
	})
	events = events[first:]
	// A followed_by judgement consults the event's occurrences. Recording it with
	// ReadOrder keeps it apart from having read a field of the same event: inside
	// a short-circuited expression only one of the two actually ran.
	c.observe(ReadOrder, n.event, nil, len(events) >= n.min, false)
	c.observe(ReadOrder, c.it.Name, nil, true, false)
	if len(events) >= n.min {
		c.trace.addGroup(&eventGroup{events: events[:n.min]})
		return true, resolveFound
	}
	c.trace.addGroup(&eventGroup{events: events})
	if !c.sub.Closed() || c.degraded[n.event] {
		return nil, resolveMissing
	}
	return false, resolveFound
}

type sumNode struct {
	event string
	path  []string
}

func (n sumNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil || !c.sub.Closed() || c.degraded[n.event] {
		return nil, resolveMissing
	}
	total := new(big.Rat)
	for _, e := range c.named(n.event) {
		c.trace.add(e)
		v, st := walk(e.Data, n.path)
		// Aggregate operators read each occurrence's field themselves instead of
		// going through agreedField, so they have to record it here: without this
		// a sum(...) that decided the verdict left its field dependency static.
		c.observe(ReadField, n.event, n.path, st == resolveFound, false)
		if st != resolveFound {
			return nil, resolveMissing
		}
		r, ok := numeric(v)
		if !ok {
			return nil, resolveMissing
		}
		total.Add(total, r)
	}
	return total, resolveFound
}

type extremaNode struct {
	op    string
	event string
	path  []string
}

func (n extremaNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil || !c.sub.Closed() || c.degraded[n.event] {
		return nil, resolveMissing
	}
	var result *big.Rat
	for _, event := range c.named(n.event) {
		c.trace.add(event)
		value, status := walk(event.Data, n.path)
		c.observe(ReadField, n.event, n.path, status == resolveFound, false)
		if status != resolveFound {
			return nil, resolveMissing
		}
		number, ok := numeric(value)
		if !ok {
			return nil, resolveMissing
		}
		if result == nil || (n.op == "min" && number.Cmp(result) < 0) || (n.op == "max" && number.Cmp(result) > 0) {
			result = number
		}
	}
	if result == nil {
		return nil, resolveMissing
	}
	return result, resolveFound
}

type absNode struct{ value node }

func (n absNode) eval(c *evalCtx) (any, resolve) {
	value, status := evalNode(n.value, c)
	if status != resolveFound {
		return nil, status
	}
	number, ok := numeric(value)
	if !ok {
		return nil, resolveMissing
	}
	return new(big.Rat).Abs(number), resolveFound
}

type containsNode struct {
	text, fragment node
}

func (n containsNode) eval(c *evalCtx) (any, resolve) {
	tv, tSt := evalNode(n.text, c)
	if tSt != resolveFound {
		return nil, tSt
	}
	fv, fSt := evalNode(n.fragment, c)
	if fSt != resolveFound {
		return nil, fSt
	}
	ts, tok := tv.(string)
	fs, fok := fv.(string)
	if !tok || !fok {
		return nil, resolveMissing
	}
	return strings.Contains(ts, fs), resolveFound
}

// evalNode is the one place a node's eval is called. A node that reaches a
// definite result drops every cause recorded beneath it: what a decided
// subexpression could not read did not change its result, so reporting it would
// blame evidence that was not the blocker. Doing this here, instead of at each
// composition site, is what keeps `&&`, `||`, any(...) and predicates from each
// having to remember the rule -- and from disagreeing about it.
func evalNode(n node, c *evalCtx) (any, resolve) {
	mark := c.causeMark()
	v, st := n.eval(c)
	if st == resolveFound {
		c.causeRollback(mark)
	}
	return v, st
}

func evalBool(n node, c *evalCtx) (bool, resolve) {
	v, st := evalNode(n, c)
	if st != resolveFound {
		return false, st
	}
	b, isBool := v.(bool)
	if !isBool {
		return false, resolveMissing // a non-boolean in boolean position is unreadable
	}
	return b, resolveFound
}

// compare implements the closed comparison set. Ordering is numeric only;
// equality also works for strings, bools and null.
func compare(op string, l, r any) (bool, bool) {
	switch op {
	case "in":
		list, ok := r.([]any)
		if !ok {
			return false, false
		}
		for _, item := range list {
			if equalValues(l, item) {
				return true, true
			}
		}
		return false, true
	case "==":
		return equalValues(l, r), true
	case "!=":
		return !equalValues(l, r), true
	}
	ln, lok := numeric(l)
	rn, rok := numeric(r)
	if !lok || !rok {
		return false, false
	}
	cmp := ln.Cmp(rn)
	switch op {
	case ">":
		return cmp > 0, true
	case ">=":
		return cmp >= 0, true
	case "<":
		return cmp < 0, true
	case "<=":
		return cmp <= 0, true
	}
	return false, false
}

// numeric converts a JSON number or exact rational to *big.Rat. Never float64:
// two integers above 2^53 differ but collapse to the same float, which would
// let a value-preservation invariant pass on changed data.
func numeric(v any) (*big.Rat, bool) {
	switch x := v.(type) {
	case *big.Rat:
		if x == nil {
			return nil, false
		}
		return x, true
	case json.Number:
		r, ok := new(big.Rat).SetString(x.String())
		return r, ok
	case float64:
		r, ok := new(big.Rat).SetString(strconv.FormatFloat(x, 'g', -1, 64))
		return r, ok
	case float32:
		r, ok := new(big.Rat).SetString(strconv.FormatFloat(float64(x), 'g', -1, 32))
		return r, ok
	case int:
		return new(big.Rat).SetInt64(int64(x)), true
	case int64:
		return new(big.Rat).SetInt64(x), true
	case string:
		return nil, false
	}
	return nil, false
}

func equalValues(l, r any) bool {
	if ln, lok := numeric(l); lok {
		rn, rok := numeric(r)
		return rok && ln.Cmp(rn) == 0
	}
	return deepEqual(l, r)
}

func deepEqual(a, b any) bool {
	if _, ok := numeric(a); ok {
		return equalValues(a, b)
	}
	switch av := a.(type) {
	case nil:
		return b == nil
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !deepEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, v := range av {
			bvv, exists := bv[k]
			if !exists || !deepEqual(v, bvv) {
				return false
			}
		}
		return true
	}
	return false
}

// ---- tokenizer ----

type tokKind int

const (
	tokEOF tokKind = iota
	tokIdent
	tokNumber
	tokString
	tokOp
	tokLParen
	tokRParen
	tokLBracket
	tokRBracket
	tokComma
)

type token struct {
	kind tokKind
	text string
}

func tokenize(s string) ([]token, error) {
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			out = append(out, token{tokLParen, "("})
			i++
		case c == ')':
			out = append(out, token{tokRParen, ")"})
			i++
		case c == '[':
			out = append(out, token{tokLBracket, "["})
			i++
		case c == ']':
			out = append(out, token{tokRBracket, "]"})
			i++
		case c == ',':
			out = append(out, token{tokComma, ","})
			i++
		case c == '+' || c == '-':
			out = append(out, token{tokOp, string(c)})
			i++
		case c == '\'' || c == '"':
			j := i + 1
			for j < len(s) && s[j] != c {
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string in %q", s)
			}
			out = append(out, token{tokString, s[i+1 : j]})
			i = j + 1
		case c == '=' || c == '!' || c == '<' || c == '>' || c == '&' || c == '|':
			two := ""
			if i+1 < len(s) {
				two = s[i : i+2]
			}
			switch two {
			case "==", "!=", ">=", "<=", "&&", "||":
				out = append(out, token{tokOp, two})
				i += 2
				continue
			}
			if c == '=' || c == '&' || c == '|' {
				return nil, fmt.Errorf("unexpected %q in %q", string(c), s)
			}
			out = append(out, token{tokOp, string(c)})
			i++
		case c >= '0' && c <= '9':
			j := i + 1
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.') {
				j++
			}
			out = append(out, token{tokNumber, s[i:j]})
			i = j
		case isIdentStart(c):
			j := i + 1
			for j < len(s) && isIdentPart(s[j]) {
				j++
			}
			out = append(out, token{tokIdent, s[i:j]})
			i = j
		default:
			return nil, fmt.Errorf("unexpected character %q in %q", string(c), s)
		}
	}
	out = append(out, token{tokEOF, ""})
	return out, nil
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9' || c == '.'
}

func validDottedName(s string) bool {
	for {
		seg, rest, more := strings.Cut(s, ".")
		if seg == "" || !isIdentStart(seg[0]) {
			return false
		}
		for i := 1; i < len(seg); i++ {
			c := seg[i]
			if !(isIdentStart(c) || (c >= '0' && c <= '9')) {
				return false
			}
		}
		if !more {
			return true
		}
		s = rest
	}
}

// ---- parser ----

type parser struct {
	toks  []token
	pos   int
	facts map[string]factNode
	preds *predicateResolver
}

func parseWhen(s string, facts map[string]factNode, preds *predicateResolver) (node, error) {
	toks, err := tokenize(s)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks, facts: facts, preds: preds}
	n, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("trailing input at %q", p.peek().text)
	}
	return n, nil
}

func (p *parser) peek() token { return p.toks[p.pos] }

func (p *parser) next() token {
	t := p.toks[p.pos]
	if t.kind != tokEOF {
		p.pos++
	}
	return t
}

func (p *parser) acceptOp(ops ...string) (string, bool) {
	t := p.peek()
	if t.kind != tokOp && t.kind != tokIdent {
		return "", false
	}
	for _, op := range ops {
		if t.text == op {
			p.next()
			return op, true
		}
	}
	return "", false
}

func (p *parser) expect(kind tokKind, desc string) (token, error) {
	t := p.next()
	if t.kind != kind {
		return t, fmt.Errorf("expected %s, got %q", desc, t.text)
	}
	return t, nil
}

func (p *parser) expectDottedName(fn, argName string) (string, error) {
	t := p.next()
	if t.kind != tokIdent || !validDottedName(t.text) {
		return "", fmt.Errorf("%s requires a valid %s, got %q", fn, argName, t.text)
	}
	if argName == "event name" {
		if _, shadowed := p.facts[t.text]; shadowed {
			return "", fmt.Errorf("%s: event name %q is also a declared fact; rename one of them", fn, t.text)
		}
		if p.preds.has(t.text) {
			return "", fmt.Errorf("%s: event name %q is also a declared predicate; rename one of them", fn, t.text)
		}
	}
	return t.text, nil
}

func (p *parser) parseOr() (node, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		if _, ok := p.acceptOp("||", "or"); !ok {
			return l, nil
		}
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = orNode{l, r}
	}
}

func (p *parser) parseAnd() (node, error) {
	l, err := p.parseCmp()
	if err != nil {
		return nil, err
	}
	for {
		if _, ok := p.acceptOp("&&", "and"); !ok {
			return l, nil
		}
		r, err := p.parseCmp()
		if err != nil {
			return nil, err
		}
		l = andNode{l, r}
	}
}

func (p *parser) parseCmp() (node, error) {
	l, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	if op, ok := p.acceptOp("==", "!=", ">=", "<=", ">", "<", "in"); ok {
		r, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		return cmpNode{op: op, l: l, r: r}, nil
	}
	return l, nil
}

func (p *parser) parseAdd() (node, error) {
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.acceptOp("+", "-")
		if !ok {
			return l, nil
		}
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l = addNode{op: op, l: l, r: r}
	}
}

// After 'not', a word operator with a right operand is infix: `not and true`.
// Without that operand the word can itself name an event, as in `not and`.
func (p *parser) isPrefixNot() bool {
	if p.peek() != (token{tokIdent, "not"}) {
		return false
	}
	i := p.pos + 1
	next := p.toks[i]
	// Consecutive operator words alternate between names and operators.
	// `not or false` starts with the event; `not or or false` negates `or`.
	expectOperand := true
	for next == (token{tokIdent, "and"}) || next == (token{tokIdent, "or"}) {
		expectOperand = !expectOperand
		i++
		next = p.toks[i]
	}
	if i == p.pos+1 {
		return next != (token{tokIdent, "in"}) && next != (token{tokOp, "-"}) && startsOperand(next)
	}
	if next == (token{tokIdent, "in"}) && startsOperand(p.toks[i+1]) {
		return !expectOperand // membership follows a completed operand
	}
	return expectOperand == startsOperand(next)
}

func startsOperand(t token) bool {
	switch t.kind {
	case tokIdent, tokLParen, tokString, tokNumber, tokLBracket:
		return true
	case tokOp:
		return t.text == "!" || t.text == "-"
	}
	return false
}

func (p *parser) parseUnary() (node, error) {
	if p.peek() == (token{tokOp, "!"}) || p.isPrefixNot() {
		p.next()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return notNode{x}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (node, error) {
	t := p.peek()
	switch t.kind {
	case tokLParen:
		p.next()
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("missing ')'")
		}
		p.next()
		return n, nil
	case tokString:
		p.next()
		return litNode{t.text}, nil
	case tokOp:
		if t.text == "-" {
			p.next()
			num := p.peek()
			if num.kind != tokNumber {
				return nil, fmt.Errorf("unary '-' requires a numeric literal, got %q", num.text)
			}
			p.next()
			signed := "-" + num.text
			if _, ok := new(big.Rat).SetString(signed); !ok {
				return nil, fmt.Errorf("bad number %q", signed)
			}
			return litNode{json.Number(signed)}, nil
		}
	case tokNumber:
		p.next()
		// Keep the literal's exact text: parsing to float64 here would silently
		// round integers beyond 2^53 before they ever reach a comparison.
		if _, ok := new(big.Rat).SetString(t.text); !ok {
			return nil, fmt.Errorf("bad number %q", t.text)
		}
		return litNode{json.Number(t.text)}, nil
	case tokLBracket:
		p.next()
		var items []any
		for {
			if p.peek().kind == tokRBracket {
				p.next()
				break
			}
			item, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			// Only literals may appear in a list. Evaluating anything else here
			// would need an event context the list does not have: exists(x) and
			// count(x) dereference the subtree, so `true in [exists(x)]` used to
			// crash the process instead of reporting bad input.
			lit, ok := item.(litNode)
			if !ok {
				return nil, fmt.Errorf("list items must be literals, got %s", describeNode(item))
			}
			items = append(items, lit.v)
			if p.peek().kind == tokComma {
				p.next()
				continue
			}
			if p.peek().kind != tokRBracket {
				return nil, fmt.Errorf("expected ',' or ']'")
			}
		}
		return litNode{items}, nil
	case tokIdent:
		name := t.text
		switch name {
		case "true":
			p.next()
			return litNode{true}, nil
		case "false":
			p.next()
			return litNode{false}, nil
		case "null":
			p.next()
			return litNode{nil}, nil
		case "exists", "count":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			evName, err := p.expectDottedName(name, "event name")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			if name == "exists" {
				return existsNode{evName}, nil
			}
			return countNode{evName}, nil
		case "field", "sum", "min", "max":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			evName, err := p.expectDottedName(name, "event name")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokComma, "','"); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			pathStr, err := p.expectDottedName(name, "field path")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			segs := strings.Split(pathStr, ".")
			if name == "field" {
				return fieldNode{event: evName, path: segs}, nil
			}
			if name == "sum" {
				return sumNode{event: evName, path: segs}, nil
			}
			return extremaNode{op: name, event: evName, path: segs}, nil
		case "abs":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("abs: %w", err)
			}
			value, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("abs: %w", err)
			}
			return absNode{value: value}, nil
		case "any":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("any: %w", err)
			}
			evName, err := p.expectDottedName("any", "event name")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokComma, "','"); err != nil {
				return nil, fmt.Errorf("any: %w", err)
			}
			pred, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("any: %w", err)
			}
			return anyNode{event: evName, pred: pred}, nil
		case "followed_by":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("followed_by: %w", err)
			}
			evName, err := p.expectDottedName("followed_by", "event name")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokComma, "','"); err != nil {
				return nil, fmt.Errorf("followed_by: %w", err)
			}
			minTok := p.next()
			if minTok.kind != tokNumber {
				return nil, fmt.Errorf("followed_by requires a positive integer minimum, got %q", minTok.text)
			}
			for i := range len(minTok.text) {
				if minTok.text[i] < '0' || minTok.text[i] > '9' {
					return nil, fmt.Errorf("followed_by requires a positive integer minimum, got %q", minTok.text)
				}
			}
			minVal, err := strconv.Atoi(minTok.text)
			if err != nil || minVal <= 0 {
				return nil, fmt.Errorf("followed_by requires a positive integer minimum, got %q", minTok.text)
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("followed_by: %w", err)
			}
			return followedByNode{event: evName, min: minVal}, nil
		case "contains":
			p.next()
			if _, err := p.expect(tokLParen, "'('"); err != nil {
				return nil, fmt.Errorf("contains: %w", err)
			}
			textExpr, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokComma, "','"); err != nil {
				return nil, fmt.Errorf("contains: %w", err)
			}
			fragExpr, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, fmt.Errorf("contains: %w", err)
			}
			return containsNode{text: textExpr, fragment: fragExpr}, nil
		case "failed":
			p.next()
			return p.parseFailed()
		}
		if fact, ok := p.facts[name]; ok {
			p.next()
			return fact, nil
		}
		if p.preds.has(name) {
			p.next()
			return p.preds.resolve(name)
		}
		if !validDottedName(name) {
			return nil, fmt.Errorf("invalid path %q", name)
		}
		p.next()
		return pathNode{segs: strings.Split(name, ".")}, nil
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}

// parseFailed parses the argument list of failed(...) after the keyword and
// expands it into the equivalent any(e, it.err != null) disjunction, so the
// evaluator and the degraded-dependency walk need no new node kind.
func (p *parser) parseFailed() (node, error) {
	if _, err := p.expect(tokLParen, "'('"); err != nil {
		return nil, fmt.Errorf("failed: %w", err)
	}
	if p.peek().kind == tokRParen {
		return nil, fmt.Errorf("failed requires at least one event name")
	}
	var out node
	for {
		evName, err := p.expectDottedName("failed", "event name")
		if err != nil {
			return nil, err
		}
		n := anyNode{event: evName, pred: cmpNode{op: "!=", l: pathNode{segs: []string{"it", "err"}}, r: litNode{nil}}}
		if out == nil {
			out = n
		} else {
			out = orNode{out, n}
		}
		t := p.next()
		switch t.kind {
		case tokComma:
			continue
		case tokRParen:
			return out, nil
		default:
			return nil, fmt.Errorf("failed: expected ',' or ')', got %q", t.text)
		}
	}
}

// predicateResolver compiles the contract's named predicates on demand, so a
// predicate may reference another regardless of declaration order. A reference
// back into the chain being compiled is a cycle and fails the contract.
type predicateResolver struct {
	src   map[string]string
	facts map[string]factNode
	done  map[string]predicateNode
	stack []string
}

// predicateError carries the innermost predicate an error belongs to, so a
// failure deep in a reference chain is not re-wrapped by every caller.
type predicateError struct {
	name string
	err  error
}

func (e *predicateError) Error() string { return fmt.Sprintf("predicate %q: %v", e.name, e.err) }
func (e *predicateError) Unwrap() error { return e.err }

func (r *predicateResolver) has(name string) bool {
	if r == nil {
		return false
	}
	_, ok := r.src[name]
	return ok
}

func (r *predicateResolver) resolve(name string) (node, error) {
	if n, ok := r.done[name]; ok {
		return n, nil
	}
	for i, open := range r.stack {
		if open == name {
			chain := append(append([]string{}, r.stack[i:]...), name)
			return nil, &predicateError{name: name, err: fmt.Errorf("reference cycle %s", strings.Join(chain, " -> "))}
		}
	}
	r.stack = append(r.stack, name)
	defer func() { r.stack = r.stack[:len(r.stack)-1] }()

	ast, err := parseWhen(r.src[name], r.facts, r)
	if err == nil {
		// A predicate is scope-level: it, err and followed_by only make sense
		// with an occurrence or error object the predicate does not have.
		err = validateExprBindings(ast, false, false)
	}
	if err != nil {
		var pe *predicateError
		if errors.As(err, &pe) {
			return nil, err
		}
		return nil, &predicateError{name: name, err: err}
	}
	n := predicateNode{name: name, expr: ast}
	r.done[name] = n
	return n, nil
}

// validateExprBindings checks that `it.data`/`it.err` and `followed_by` only
// appear inside an `any(...)` predicate, and that `err`/`err.*` only appear in
// `on_error.when`.
func validateExprBindings(n node, allowErr, inAny bool) error {
	if n == nil {
		return nil
	}
	switch x := n.(type) {
	case pathNode:
		if len(x.segs) > 0 && x.segs[0] == "it" {
			if !inAny {
				return fmt.Errorf("%q is only valid inside any(...)", strings.Join(x.segs, "."))
			}
			if len(x.segs) < 2 || (x.segs[1] != "data" && x.segs[1] != "err") {
				return fmt.Errorf("invalid occurrence path %q: must be it.data or it.err", strings.Join(x.segs, "."))
			}
		}
		if len(x.segs) > 0 && x.segs[0] == "err" && !allowErr {
			return fmt.Errorf("%q is only valid in on_error.when", strings.Join(x.segs, "."))
		}
	case followedByNode:
		if !inAny {
			return fmt.Errorf("followed_by(%s, %d) is only valid inside any(...)", x.event, x.min)
		}
	case anyNode:
		return validateExprBindings(x.pred, allowErr, true)
	case predicateNode:
		return nil // validated as a scope-level expression when it was compiled
	case absNode:
		return validateExprBindings(x.value, allowErr, inAny)
	case notNode:
		return validateExprBindings(x.x, allowErr, inAny)
	case andNode:
		if err := validateExprBindings(x.l, allowErr, inAny); err != nil {
			return err
		}
		return validateExprBindings(x.r, allowErr, inAny)
	case orNode:
		if err := validateExprBindings(x.l, allowErr, inAny); err != nil {
			return err
		}
		return validateExprBindings(x.r, allowErr, inAny)
	case cmpNode:
		if err := validateExprBindings(x.l, allowErr, inAny); err != nil {
			return err
		}
		return validateExprBindings(x.r, allowErr, inAny)
	case addNode:
		if err := validateExprBindings(x.l, allowErr, inAny); err != nil {
			return err
		}
		return validateExprBindings(x.r, allowErr, inAny)
	case containsNode:
		if err := validateExprBindings(x.text, allowErr, inAny); err != nil {
			return err
		}
		return validateExprBindings(x.fragment, allowErr, inAny)
	}
	return nil
}

// describeNode names a node kind for error messages.
func describeNode(n node) string {
	switch x := n.(type) {
	case existsNode:
		return fmt.Sprintf("exists(%s)", x.name)
	case countNode:
		return fmt.Sprintf("count(%s)", x.name)
	case fieldNode:
		return fmt.Sprintf("field(%s, %s)", x.event, strings.Join(x.path, "."))
	case sumNode:
		return fmt.Sprintf("sum(%s, %s)", x.event, strings.Join(x.path, "."))
	case extremaNode:
		return fmt.Sprintf("%s(%s, %s)", x.op, x.event, strings.Join(x.path, "."))
	case absNode:
		return "abs(...)"
	case anyNode:
		return fmt.Sprintf("any(%s, ...)", x.event)
	case followedByNode:
		return fmt.Sprintf("followed_by(%s, %d)", x.event, x.min)
	case containsNode:
		return "contains(...)"
	case predicateNode:
		return x.name
	case addNode:
		return fmt.Sprintf("a %s expression", x.op)
	case pathNode:
		return strings.Join(x.segs, ".")
	case notNode:
		return "!" + describeNode(x.x)
	case andNode:
		return "a && expression"
	case orNode:
		return "an || expression"
	case cmpNode:
		return fmt.Sprintf("a %s comparison", x.op)
	}
	return "a non-literal expression"
}

// ---- path resolution ----

func (n pathNode) eval(c *evalCtx) (any, resolve) {
	if c == nil || c.sub == nil {
		return nil, resolveMissing
	}
	v, st := n.read(c)
	// A bound read names the occurrence's event: recording it with an empty event
	// made it impossible to attribute, so every dependency decided inside any(...)
	// stayed static.
	if len(n.segs) >= 2 && n.segs[0] == "it" && c.it != nil {
		switch n.segs[1] {
		case "data":
			c.observe(ReadField, c.it.Name, n.segs[2:], st == resolveFound, false)
		case "err":
			c.observe(ReadField, c.it.Name, n.segs[2:], st == resolveFound, true)
		}
	} else if n.segs[0] == "err" && c.errEvent != nil {
		c.observe(ReadField, c.errEvent.Name, n.segs[1:], st == resolveFound, true)
	} else if c.probe != nil {
		attribution := "unresolved"
		for cut := len(n.segs); cut >= 1; cut-- {
			if len(c.named(strings.Join(n.segs[:cut], "."))) > 0 {
				attribution = "resolved"
				break
			}
		}
		c.observeBare(n.segs, st == resolveFound, attribution)
	}
	return v, st
}

// read is pathNode.eval without the probe hook: the hook must be applied on
// every path out of the function, including the ones below.
func (n pathNode) read(c *evalCtx) (any, resolve) {
	// `it.data` / `it.err` refer to the bound occurrence inside `any(...)`.
	if n.segs[0] == "it" {
		if c.it == nil || len(n.segs) < 2 {
			return nil, resolveMissing
		}
		switch n.segs[1] {
		case "data":
			if len(n.segs) == 2 {
				if c.it.Data == nil {
					return nil, resolveFound
				}
				return c.it.Data, resolveFound
			}
			return walk(c.it.Data, n.segs[2:])
		case "err":
			if len(n.segs) == 2 {
				if c.it.Err == nil {
					return nil, resolveFound
				}
				return c.it.Err, resolveFound
			}
			return walk(c.it.Err, n.segs[2:])
		default:
			return nil, resolveMissing
		}
	}
	// `err.<field>` refers to the error object of the event a primitive is about.
	if n.segs[0] == "err" {
		if c.err == nil {
			return nil, resolveMissing
		}
		if c.errEvent != nil {
			c.trace.add(c.errEvent)
		}
		if len(n.segs) == 1 {
			return c.err, resolveFound
		}
		return walk(c.err, n.segs[1:])
	}
	// Longest event-name prefix that actually occurs in this subtree.
	for cut := len(n.segs); cut >= 1; cut-- {
		name := strings.Join(n.segs[:cut], ".")
		events := c.named(name)
		if len(events) == 0 {
			continue
		}
		if c.degraded[name] {
			return nil, resolveMissing
		}
		if cut == len(n.segs) {
			c.trace.addGroup(c.groupFor(name))
			// The whole path is an event name; its presence is the value.
			return true, resolveFound
		}
		return agreedField(events, n.segs[cut:], c.trace, c, name)
	}
	return nil, resolveMissing
}

// agreedField reads one field out of every event that shares a name. When the
// same event name occurs more than once with different values, the field has no
// single meaning for the run and the answer is ambiguous rather than "whatever
// the last event said".
func agreedField(events []*Event, path []string, trace *exprTrace, c *evalCtx, name string) (any, resolve) {
	value, outcome := agreedFieldValue(events, path, trace, c, name)
	c.observe(ReadField, name, path, outcome == resolveFound, false)
	return value, outcome
}

// agreedFieldValue is agreedField without the probe hook, so the hook is applied
// once no matter which branch decides the outcome.
func agreedFieldValue(events []*Event, path []string, trace *exprTrace, c *evalCtx, name string) (any, resolve) {
	var first any
	haveFirst := false
	for i, e := range events {
		trace.add(e)
		v, st := walk(e.Data, path)
		if st != resolveFound {
			// The key is not there for every occurrence. With one occurrence that
			// is plainly a missing field; with several, the field's value cannot
			// be agreed on, and saying which occurrence lacks it is the useful
			// part.
			c.reportCauseFor(cause{
				code:  CodeFieldMissing,
				event: name,
				path:  append([]string{}, path...),
				observed: &Observed{
					Missing: true,
				},
			}, events)
			if len(events) == 1 {
				return nil, st
			}
			return nil, resolveAmbiguous
		}
		if i == 0 {
			first, haveFirst = v, true
			continue
		}
		if !deepEqual(first, v) {
			c.reportCauseFor(cause{
				code:  CodeValueDisagrees,
				event: name,
				path:  append([]string{}, path...),
				observed: &Observed{
					Values: []any{first, v},
				},
			}, events)
			return nil, resolveAmbiguous
		}
	}
	if !haveFirst {
		return nil, resolveMissing
	}
	return first, resolveFound
}

func walk(m map[string]any, segs []string) (any, resolve) {
	if m == nil {
		return nil, resolveMissing
	}
	var cur any = map[string]any(m)
	for _, s := range segs {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, resolveMissing
		}
		v, exists := mm[s]
		if !exists {
			return nil, resolveMissing
		}
		cur = v
	}
	return cur, resolveFound
}
