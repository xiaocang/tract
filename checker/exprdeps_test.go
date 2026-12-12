package checker

import (
	"reflect"
	"testing"
)

// One golden per syntax node. The dependency rules are written node by node, so
// a node that stops contributing a dependency (or contributes the wrong kind)
// has to fail here instead of waiting for a reviewer to notice the absence.
func TestExprDepsGolden(t *testing.T) {
	field := func(event string, path ...string) ExprDep {
		return ExprDep{Kind: ExprDepField, Event: event, Path: path}
	}
	event := func(name string, closure bool) ExprDep {
		return ExprDep{Kind: ExprDepEvent, Event: name, NeedsClosure: closure}
	}
	cases := []struct {
		name string
		expr string
		want []ExprDep
	}{
		{
			name: "field",
			expr: `field(order.recorded, total) > 0`,
			want: []ExprDep{field("order.recorded", "total")},
		},
		{
			name: "sum",
			expr: `sum(order.line, amount) > 0`,
			want: []ExprDep{{Kind: ExprDepField, Event: "order.line", Path: []string{"amount"}, NeedsClosure: true}},
		},
		{
			name: "extrema",
			expr: `max(order.line, amount) > 0`,
			want: []ExprDep{{Kind: ExprDepField, Event: "order.line", Path: []string{"amount"}, NeedsClosure: true}},
		},
		{
			name: "exists",
			expr: `exists(order.line)`,
			want: []ExprDep{event("order.line", true)},
		},
		{
			name: "count",
			expr: `count(order.line) > 1`,
			want: []ExprDep{event("order.line", true)},
		},
		{
			name: "any_with_field",
			expr: `any(order.line, it.data.catalog_found)`,
			want: []ExprDep{event("order.line", true), field("order.line", "catalog_found")},
		},
		{
			name: "any_with_whole_data",
			expr: `any(request, it.data != null)`,
			want: []ExprDep{event("request", true), field("request")},
		},
		{
			name: "any_with_whole_error",
			expr: `any(request, it.err != null)`,
			want: []ExprDep{event("request", true), {Kind: ExprDepField, Event: "request", ErrObject: true}},
		},
		{
			name: "failed_expands_to_whole_error",
			expr: `failed(request)`,
			want: []ExprDep{event("request", true), {Kind: ExprDepField, Event: "request", ErrObject: true}},
		},
		{
			name: "any_with_error_field",
			expr: `any(request, it.err.status == 503)`,
			want: []ExprDep{event("request", true), {Kind: ExprDepField, Event: "request", Path: []string{"status"}, ErrObject: true}},
		},
		{
			name: "followed_by",
			expr: `any(order.line, followed_by(order.line, 2))`,
			want: []ExprDep{
				event("order.line", true),
				{Kind: ExprDepOrdering, Event: "order.line", NeedsClosure: true},
			},
		},
		{
			name: "bare_path",
			expr: `order.response.body != ""`,
			want: []ExprDep{{Kind: ExprDepBarePath, Path: []string{"order", "response", "body"}}},
		},
		{
			name: "contains_keeps_operands",
			expr: `contains(field(order.response, body), 'x')`,
			want: []ExprDep{field("order.response", "body")},
		},
		{
			name: "abs_of_field",
			expr: `abs(field(order.line, amount)) > 1`,
			want: []ExprDep{field("order.line", "amount")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ExprDeps(tc.expr, nil, nil)
			if err != nil {
				t.Fatalf("ExprDeps(%q): %v", tc.expr, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ExprDeps(%q)\n got: %#v\nwant: %#v", tc.expr, got, tc.want)
			}
		})
	}
}

// A declared predicate is reported by name only; expansion is the caller's job,
// otherwise a diamond-shaped predicate graph would be walked repeatedly.
func TestExprDepsPredicateIsByName(t *testing.T) {
	facts := FactBindings{"hit": {From: "cache.lookup", Path: "hit"}}
	preds := PredicateBindings{"p_hot": "hit == true"}
	got, err := ExprDeps(`p_hot`, facts, preds)
	if err != nil {
		t.Fatal(err)
	}
	want := []ExprDep{{Kind: ExprDepPredicate, Name: "p_hot"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

// A declared fact is reported as a fact dependency carrying the bound event and
// path, because the fact's own declaration is what names them.
func TestExprDepsFactCarriesBinding(t *testing.T) {
	facts := FactBindings{"hit": {From: "cache.lookup", Path: "hit"}}
	got, err := ExprDeps(`hit == true`, facts, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []ExprDep{{Kind: ExprDepFact, Event: "cache.lookup", Path: []string{"hit"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}
