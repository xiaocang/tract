package checker

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// The `when` micro-syntax. Deliberately closed: no function calls beyond
// exists()/count(), no scripting, so that verdicts are reproducible.
//
//	expr    := or
//	or      := and ('||' and)*
//	and     := cmp ('&&' cmp)*
//	cmp     := unary [('==' | '!=' | '>=' | '<=' | '>' | '<' | 'in') unary]
//	unary   := '!' unary | primary
//	primary := '(' expr ')' | 'exists' '(' name ')' | 'count' '(' name ')' | operand
//	operand := literal | path
//	path    := ident ('.' ident)*
//
// A path names an event and then fields inside its data: `cache.lookup.hit`
// means the `hit` field of the event named `cache.lookup`. Because event names
// themselves contain dots, resolution takes the longest prefix that matches an
// event present in the subtree.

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

type evalCtx struct {
	sub      *Subtree
	err      map[string]any // err object of the event an on_error prerequisite refers to
	degraded map[string]bool
}

type litNode struct{ v any }

func (n litNode) eval(*evalCtx) (any, resolve) { return n.v, resolveFound }

type pathNode struct{ segs []string }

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
	lv, lSt := n.l.eval(c)
	rv, rSt := n.r.eval(c)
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

type existsNode struct{ name string }

func (n existsNode) eval(c *evalCtx) (any, resolve) {
	if len(c.sub.named(n.name)) > 0 {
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
	return json.Number(strconv.Itoa(len(c.sub.named(n.name)))), resolveFound
}

func evalBool(n node, c *evalCtx) (bool, resolve) {
	v, st := n.eval(c)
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

// numeric converts a JSON number to an exact rational. Never float64: two
// integers above 2^53 differ but collapse to the same float, which would let a
// value-preservation invariant pass on changed data.
func numeric(v any) (*big.Rat, bool) {
	switch x := v.(type) {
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
		case c >= '0' && c <= '9' || (c == '-' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9'):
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

// ---- parser ----

type parser struct {
	toks []token
	pos  int
}

func parseWhen(s string) (node, error) {
	toks, err := tokenize(s)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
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

func (p *parser) parseOr() (node, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		if _, ok := p.acceptOp("||"); !ok {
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
		if _, ok := p.acceptOp("&&"); !ok {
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
	l, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	if op, ok := p.acceptOp("==", "!=", ">=", "<=", ">", "<", "in"); ok {
		r, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return cmpNode{op: op, l: l, r: r}, nil
	}
	return l, nil
}

func (p *parser) parseUnary() (node, error) {
	if _, ok := p.acceptOp("!"); ok {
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
			if p.peek().kind != tokLParen {
				return nil, fmt.Errorf("%s requires '('", name)
			}
			p.next()
			arg := p.next()
			if arg.kind != tokIdent {
				return nil, fmt.Errorf("%s requires an event name", name)
			}
			if p.peek().kind != tokRParen {
				return nil, fmt.Errorf("missing ')' after %s(%s", name, arg.text)
			}
			p.next()
			if name == "exists" {
				return existsNode{arg.text}, nil
			}
			return countNode{arg.text}, nil
		}
		p.next()
		return pathNode{segs: strings.Split(name, ".")}, nil
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}

// describeNode names a node kind for error messages.
func describeNode(n node) string {
	switch x := n.(type) {
	case existsNode:
		return fmt.Sprintf("exists(%s)", x.name)
	case countNode:
		return fmt.Sprintf("count(%s)", x.name)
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
	// `err.<field>` refers to the error object of the event a primitive is about.
	if n.segs[0] == "err" {
		if c.err == nil {
			return nil, resolveMissing
		}
		if len(n.segs) == 1 {
			return c.err, resolveFound
		}
		return walk(c.err, n.segs[1:])
	}
	// Longest event-name prefix that actually occurs in this subtree.
	for cut := len(n.segs); cut >= 1; cut-- {
		name := strings.Join(n.segs[:cut], ".")
		events := c.sub.named(name)
		if len(events) == 0 {
			continue
		}
		if c.degraded[name] {
			return nil, resolveMissing
		}
		if cut == len(n.segs) {
			// The whole path is an event name; its presence is the value.
			return true, resolveFound
		}
		return agreedField(events, n.segs[cut:])
	}
	return nil, resolveMissing
}

// agreedField reads one field out of every event that shares a name. When the
// same event name occurs more than once with different values, the field has no
// single meaning for the run and the answer is ambiguous rather than "whatever
// the last event said".
func agreedField(events []*Event, path []string) (any, resolve) {
	var first any
	haveFirst := false
	for i, e := range events {
		v, st := walk(e.Data, path)
		if st != resolveFound {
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
