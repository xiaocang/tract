package checker

import (
	"fmt"
	"testing"
)

// The dependency model has to follow the evaluator, not our reading of it. Five
// review rounds of "the model missed one more kind of evidence" is what this
// file exists to stop.
//
// For each syntax node it builds a minimal contract that is decidable and
// passing, perturbs the evidence along one dimension (drop an event, drop a
// field, move an occurrence in time, empty an error object) and re-checks. If
// the verdict moves, the model must contain a dependency that covers that
// dimension. A dependency the model never emits cannot pass this, and a wasted
// dependency is caught by the exact-list goldens.

const behaviourScope = "probe.scope"

type perturbation struct {
	name   string
	apply  func([]*Event) []*Event
	covers func(ExprDep) bool
}

type depCase struct {
	expr  string
	base  []*Event
	probe []perturbation
}

func ev(seq int64, name string, data map[string]any) *Event {
	return &Event{ID: fmt.Sprintf("%s-%d", name, seq), Seq: seq, Name: name, Kind: "emit", Data: data}
}

func withErr(e *Event, err map[string]any) *Event {
	c := *e
	c.Err = err
	return &c
}

// verdictOf runs one expression in a closed scope holding probe.done and returns
// the verdict for the rule under test.
func verdictOf(t *testing.T, expr string, events []*Event) Status {
	t.Helper()
	c := &Contract{
		Spec:  ContractSpec,
		Scope: behaviourScope,
		Rules: []Rule{{ID: "under_test", When: expr, Requires: []string{"probe.done"}}},
	}
	base := append([]*Event{}, events...)
	base = append(base, ev(900, "probe.done", nil))
	root := &Event{ID: "root", Name: behaviourScope, Kind: "scope", Seq: 0}
	evd := &Evidence{Subtrees: []*Subtree{{
		ScopeID: behaviourScope,
		Root:    root,
		Events:  base,
		Close:   &Close{ScopeID: behaviourScope, Complete: true},
	}}}
	rep, err := Check(c, evd)
	if err != nil {
		t.Fatalf("Check(%q): %v", expr, err)
	}
	for _, v := range rep.Rules {
		if v.ID == "under_test" {
			return v.Status
		}
	}
	t.Fatalf("no verdict for %q", expr)
	return ""
}

func copyEvents(in []*Event) []*Event {
	out := make([]*Event, 0, len(in))
	for _, e := range in {
		c := *e
		out = append(out, &c)
	}
	return out
}

func dropEvent(name string) func([]*Event) []*Event {
	return func(in []*Event) []*Event {
		out := make([]*Event, 0, len(in))
		for _, e := range copyEvents(in) {
			if e.Name != name {
				out = append(out, e)
			}
		}
		return out
	}
}

func dropField(name string, path ...string) func([]*Event) []*Event {
	return func(in []*Event) []*Event {
		out := copyEvents(in)
		for _, e := range out {
			if e.Name != name || len(e.Data) == 0 {
				continue
			}
			cur := e.Data
			for i, seg := range path {
				if i == len(path)-1 {
					delete(cur, seg)
					break
				}
				next, ok := cur[seg].(map[string]any)
				if !ok {
					break
				}
				cur = next
			}
		}
		return out
	}
}

func emptyErr(name string) func([]*Event) []*Event {
	return func(in []*Event) []*Event {
		out := copyEvents(in)
		for _, e := range out {
			if e.Name == name {
				e.Err = nil
			}
		}
		return out
	}
}

func swapSeq(a, b int64) func([]*Event) []*Event {
	return func(in []*Event) []*Event {
		out := copyEvents(in)
		for _, e := range out {
			switch e.Seq {
			case a:
				e.Seq = b
			case b:
				e.Seq = a
			}
		}
		return out
	}
}

func coversEvent(name string) func(ExprDep) bool {
	return func(d ExprDep) bool { return d.Event == name }
}

func coversField(name string, path ...string) func(ExprDep) bool {
	return func(d ExprDep) bool {
		if d.Event != name || d.ErrObject || len(d.Path) < len(path) {
			return false
		}
		for i := range path {
			if d.Path[i] != path[i] {
				return false
			}
		}
		return true
	}
}

func coversErrObject(name string) func(ExprDep) bool {
	return func(d ExprDep) bool { return d.Event == name && d.ErrObject }
}

func coversOrderingOf(names ...string) func(ExprDep) bool {
	return func(d ExprDep) bool {
		if d.Kind != ExprDepOrdering {
			return false
		}
		for _, n := range names {
			if d.Event == n {
				return true
			}
		}
		return false
	}
}

func TestExprDepsFollowTheEvaluator(t *testing.T) {
	line := func(seq int64, amount float64, extra map[string]any) *Event {
		data := map[string]any{"amount": amount}
		for k, v := range extra {
			data[k] = v
		}
		return ev(seq, "order.line", data)
	}
	cases := []depCase{
		{
			expr: `field(order.recorded, total) > 0`,
			base: []*Event{ev(1, "order.recorded", map[string]any{"total": 5})},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("order.recorded"), covers: coversEvent("order.recorded")},
				{name: "drop the field", apply: dropField("order.recorded", "total"), covers: coversField("order.recorded", "total")},
			},
		},
		{
			expr: `sum(order.line, amount) > 10`,
			base: []*Event{line(1, 6, nil), line(2, 6, nil)},
			probe: []perturbation{
				{name: "drop one occurrence", apply: dropEvent("order.line"), covers: coversEvent("order.line")},
				{name: "drop the summed field", apply: dropField("order.line", "amount"), covers: coversField("order.line", "amount")},
			},
		},
		{
			expr: `max(order.line, amount) > 5`,
			base: []*Event{line(1, 9, nil)},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("order.line"), covers: coversEvent("order.line")},
				{name: "drop the compared field", apply: dropField("order.line", "amount"), covers: coversField("order.line", "amount")},
			},
		},
		{
			expr: `exists(order.line)`,
			base: []*Event{line(1, 1, nil)},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("order.line"), covers: coversEvent("order.line")},
			},
		},
		{
			expr: `count(order.line) > 1`,
			base: []*Event{line(1, 1, nil), line(2, 1, nil)},
			probe: []perturbation{
				{name: "drop one occurrence", apply: dropEvent("order.line"), covers: coversEvent("order.line")},
			},
		},
		{
			expr: `any(order.line, it.data.catalog_found)`,
			base: []*Event{line(1, 1, map[string]any{"catalog_found": true})},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("order.line"), covers: coversEvent("order.line")},
				{name: "drop the bound field", apply: dropField("order.line", "catalog_found"), covers: coversField("order.line", "catalog_found")},
			},
		},
		{
			expr: `any(request, it.data != null)`,
			base: []*Event{ev(1, "request", map[string]any{"id": 1})},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("request"), covers: coversEvent("request")},
			},
		},
		{
			expr: `any(request, it.err.status == 503)`,
			base: []*Event{withErr(ev(1, "request", nil), map[string]any{"status": 503})},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("request"), covers: coversEvent("request")},
				{name: "empty the error object", apply: emptyErr("request"), covers: coversErrObject("request")},
			},
		},
		{
			expr: `failed(request)`,
			base: []*Event{withErr(ev(1, "request", nil), map[string]any{"status": 503})},
			probe: []perturbation{
				{name: "drop the event", apply: dropEvent("request"), covers: coversEvent("request")},
				{name: "empty the error object", apply: emptyErr("request"), covers: coversErrObject("request")},
			},
		},
		{
			// The window followed_by counts depends on where the anchor sits, so
			// moving the anchor earlier must change the verdict -- and the model
			// must say the anchor's order matters.
			expr: `any(request, followed_by(response, 1))`,
			base: []*Event{ev(1, "request", nil), ev(2, "response", nil)},
			probe: []perturbation{
				{name: "move the anchor after the response", apply: swapSeq(1, 2), covers: coversOrderingOf("request")},
				{name: "drop the counted event", apply: dropEvent("response"), covers: coversEvent("response")},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			base := verdictOf(t, tc.expr, tc.base)
			if base != Pass {
				t.Fatalf("base evidence must be decidable and passing, got %s", base)
			}
			deps, err := ExprDeps(tc.expr, nil, nil)
			if err != nil {
				t.Fatalf("ExprDeps: %v", err)
			}
			for _, p := range tc.probe {
				moved := verdictOf(t, tc.expr, p.apply(tc.base))
				if moved == base {
					t.Fatalf("%s: verdict did not move (%s); the probe proves nothing", p.name, moved)
				}
				covered := false
				for _, d := range deps {
					if p.covers(d) {
						covered = true
						break
					}
				}
				if !covered {
					t.Errorf("%s changes the verdict (%s -> %s) but no dependency covers it; model: %v",
						p.name, base, moved, deps)
				}
			}
		})
	}
}
