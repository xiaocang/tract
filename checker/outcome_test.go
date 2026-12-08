package checker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// twoBranchContract selects a branch per scope. Under hit_policy: first the two
// branches are mutually exclusive, so every scope must record exactly one of
// "evaluated" and "not_matched" and never both.
const twoBranchContract = `spec: tract/0.1
scope: job.process
rules:
  - id: fast
    when: "route.select.hit == true"
    requires: [job.complete]
  - id: slow
    when: "route.select.hit == false"
    requires: [job.complete]
  - id: fast_again
    when: "route.select.hit == true"
    requires: [job.complete]
`

const twoBranchEvidence = `${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"a_sel","trace_id":"ta","scope_id":"a","seq":2,"name":"route.select","kind":"emit","data":{"hit":true},"parent_id":"a"}
{"type":"event","id":"a_done","trace_id":"ta","scope_id":"a","seq":3,"name":"job.complete","kind":"emit","parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"b_sel","trace_id":"tb","scope_id":"b","seq":2,"name":"route.select","kind":"emit","data":{"hit":false},"parent_id":"b"}
{"type":"event","id":"b_done","trace_id":"tb","scope_id":"b","seq":3,"name":"job.complete","kind":"emit","parent_id":"b"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`

// The literal ${META} keeps the fixture readable; expand it before parsing.
func expandMeta(s string) string {
	return strings.Replace(s, "${META}", meta, 1)
}

func outcomeFor(t *testing.T, v Verdict, scopeID string) ScopeOutcome {
	t.Helper()
	for _, o := range v.Scopes {
		if o.ScopeID == scopeID {
			return o
		}
	}
	t.Fatalf("%s: no outcome for scope %q in %+v", v.ID, scopeID, v.Scopes)
	return ScopeOutcome{}
}

func expectOutcomeRefs(t *testing.T, o ScopeOutcome, want ...EventRef) {
	t.Helper()
	if !slices.Equal(o.Events, want) {
		t.Fatalf("scope %s events = %+v, want %+v", o.ScopeID, o.Events, want)
	}
}

func TestRuleOutcomesDistinguishNotMatchedFromPreempted(t *testing.T) {
	c := mustParse(t, twoBranchContract)
	rep, err := Check(c, mustEvidence(t, expandMeta(twoBranchEvidence)))
	if err != nil {
		t.Fatal(err)
	}
	// fast_again is preempted in every scope it could have matched, so its own
	// verdict is INSUF and the aggregate exit code follows it, not the passing
	// branches.
	if rep.Code != 2 {
		t.Fatalf("code=%d rules=%+v, want INSUF from the preempted branch", rep.Code, rep.Rules)
	}

	fast := outcomeFor(t, rep.Rules[0], "a")
	if fast.State != StateEvaluated || fast.Status != Pass {
		t.Fatalf("fast/a = %+v, want evaluated PASS", fast)
	}
	expectOutcomeRefs(t, fast,
		EventRef{ID: "a_sel", Name: "route.select", Role: "when"},
		EventRef{ID: "a_done", Name: "job.complete", Role: "required"},
	)
	// `when` is readable and false: the branch was not checked here, which is
	// not the same as the branch passing.
	slow := outcomeFor(t, rep.Rules[1], "a")
	if slow.State != StateNotMatched || slow.Status != "" {
		t.Fatalf("slow/a = %+v, want not_matched with no status", slow)
	}
	expectOutcomeRefs(t, slow, EventRef{ID: "a_sel", Name: "route.select", Role: "when"})
	// `when` held, but hit_policy: first had already selected `fast`.
	again := outcomeFor(t, rep.Rules[2], "a")
	if again.State != StatePreempted || again.Status != "" {
		t.Fatalf("fast_again/a = %+v, want preempted with no status", again)
	}
	expectOutcomeRefs(t, again, EventRef{ID: "a_sel", Name: "route.select", Role: "when"})

	if got := outcomeFor(t, rep.Rules[1], "b"); got.State != StateEvaluated || got.Status != Pass {
		t.Fatalf("slow/b = %+v, want evaluated PASS", got)
	}
	if got := outcomeFor(t, rep.Rules[0], "b"); got.State != StateNotMatched {
		t.Fatalf("fast/b = %+v, want not_matched", got)
	}
}

// unevaluableContract's `when` reads a field the evidence never recorded, so
// the branch cannot be decided either way.
const unevaluableContract = `spec: tract/0.1
scope: job.process
rules:
  - id: needs_route
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`

const unevaluableEvidence = `${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"a_sel","trace_id":"ta","scope_id":"a","seq":2,"name":"route.select","kind":"emit","parent_id":"a"}
{"type":"event","id":"a_done","trace_id":"ta","scope_id":"a","seq":3,"name":"job.complete","kind":"emit","parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
`

func TestRuleOutcomeReportsUnevaluableWhen(t *testing.T) {
	c := mustParse(t, unevaluableContract)
	rep, err := Check(c, mustEvidence(t, expandMeta(unevaluableEvidence)))
	if err != nil {
		t.Fatal(err)
	}
	got := outcomeFor(t, rep.Rules[0], "a")
	if got.State != StateUnevaluable || got.Status != "" {
		t.Fatalf("outcome = %+v, want unevaluable with no status", got)
	}
	if !strings.Contains(got.Reason, "missing data") {
		t.Fatalf("reason = %q, want the missing-data explanation", got.Reason)
	}
	expectOutcomeRefs(t, got, EventRef{ID: "a_sel", Name: "route.select", Role: "when"})
}

// oneCountContract's count bound holds in one scope and breaks in the other, so
// the aggregate FAIL must not hide the scope that passed.
const oneCountContract = `spec: tract/0.1
scope: job.process
invariants:
  - id: at_most_one
    count: job.complete
    bound: "<= 1"
`

const oneCountEvidence = `${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"a1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.complete","kind":"emit","parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"job.process","kind":"scope"}
{"type":"event","id":"b1","trace_id":"tb","scope_id":"b","seq":2,"name":"job.complete","kind":"emit","parent_id":"b"}
{"type":"event","id":"b2","trace_id":"tb","scope_id":"b","seq":3,"name":"job.complete","kind":"emit","parent_id":"b"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`

func TestInvariantOutcomesRecordEveryScope(t *testing.T) {
	c := mustParse(t, oneCountContract)
	rep, err := Check(c, mustEvidence(t, expandMeta(oneCountEvidence)))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Code != 1 {
		t.Fatalf("code=%d, want FAIL from the second scope", rep.Code)
	}
	if got := outcomeFor(t, rep.Rules[0], "a"); got.State != StateEvaluated || got.Status != Pass {
		t.Fatalf("a = %+v, want evaluated PASS", got)
	}
	bad := outcomeFor(t, rep.Rules[0], "b")
	if bad.State != StateEvaluated || bad.Status != Fail {
		t.Fatalf("b = %+v, want evaluated FAIL", bad)
	}
	if !strings.Contains(bad.Reason, "bound is <= 1") {
		t.Fatalf("reason = %q, want the count violation", bad.Reason)
	}
	if len(bad.Events) != 2 {
		t.Fatalf("events = %+v, want the two counted events", bad.Events)
	}
}

func TestOutcomeOnErrorRefsAndUnmatched(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: retry
    on_error: request
    when: "err.retry == true and exists(policy)"
    requires: [done]
    forbids: [drop]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"early","trace_id":"t","scope_id":"s","seq":2,"name":"drop","kind":"emit","parent_id":"s"}
{"type":"event","id":"skip","trace_id":"t","scope_id":"s","seq":3,"name":"request","kind":"emit","err":{"retry":false},"parent_id":"s"}
{"type":"event","id":"trigger","trace_id":"t","scope_id":"s","seq":4,"name":"request","kind":"emit","err":{"retry":true},"parent_id":"s"}
{"type":"event","id":"done","trace_id":"t","scope_id":"s","seq":5,"name":"done","kind":"emit","parent_id":"s"}
{"type":"event","id":"policy","trace_id":"t","scope_id":"s","seq":6,"name":"policy","kind":"emit","parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
{"type":"event","id":"other","trace_id":"u","scope_id":"other","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"u","scope_id":"other","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	o := outcomeFor(t, r.Rules[0], "s")
	if o.Status != Pass {
		t.Fatalf("unexpected matched outcome: %+v", o)
	}
	expectOutcomeRefs(t, o,
		EventRef{ID: "trigger", Name: "request", Role: "error"},
		EventRef{ID: "done", Name: "done", Role: "required"},
		EventRef{ID: "skip", Name: "request", Role: "when"},
		EventRef{ID: "policy", Name: "policy", Role: "when"},
		EventRef{ID: "trigger", Name: "request", Role: "when"},
	)
	if o := outcomeFor(t, r.Rules[0], "other"); o.State != StateNotMatched || o.Status != "" {
		t.Fatalf("unexpected unmatched outcome: %+v", o)
	}
}

func TestOutcomeAsyncFailingTarget(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: lineage
    async_from: spawn
    target: done
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p","trace_id":"t","scope_id":"s","seq":2,"name":"spawn","kind":"spawn","parent_id":"s"}
{"type":"event","id":"good","trace_id":"t","scope_id":"s","seq":3,"name":"done","kind":"emit","parent_id":"p"}
{"type":"event","id":"bad","trace_id":"t","scope_id":"s","seq":4,"name":"done","kind":"emit","parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	o := outcomeFor(t, r.Rules[0], "s")
	if o.Status != Fail || len(o.Events) != 1 || o.Events[0].ID != "bad" || o.Events[0].Role != "target" {
		t.Fatalf("unexpected outcome: %+v", o)
	}
}

func TestOutcomeUniqueFailPrecedesUncertainty(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
hit_policy: unique
rules:
  - id: first
    when: "true"
    requires: [missing]
  - id: second
    when: "true"
    requires: [missing]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range r.Rules {
		if o := outcomeFor(t, v, "s"); v.Status != Fail || o.Status != Fail {
			t.Fatalf("verdict=%+v outcome=%+v", v, o)
		}
	}
}

func TestOutcomeUniqueConflictOnUnmatchedRule(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
hit_policy: unique
rules:
  - id: first
    when: "true"
    requires: [done]
  - id: second
    when: "true"
    requires: [done]
  - id: third
    when: "false"
    requires: [done]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"d","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit","parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range r.Rules {
		o := outcomeFor(t, v, "s")
		if v.Status != Fail || len(v.Violations) != 1 || o.PolicyViolation == nil || *o.PolicyViolation != v.Violations[0] {
			t.Fatalf("%s: verdict=%+v outcome=%+v", v.ID, v, o)
		}
		if v.ID == "third" && (o.State != StateNotMatched || o.Status != "") {
			t.Fatalf("unmatched branch lost its state: %+v", o)
		}
		data, err := json.Marshal(o)
		if err != nil || !strings.Contains(string(data), `"policy_violation"`) {
			t.Fatalf("policy conflict missing from JSON: %s (%v)", data, err)
		}
	}
}

func TestOutcomeDegradedDoesNotHideScopeFailure(t *testing.T) {
	c := mustParse(t, oneCountContract)
	ev := strings.Replace(expandMeta(oneCountEvidence), meta, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["job.complete"]}`, 1)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	if a, b := outcomeFor(t, r.Rules[0], "a"), outcomeFor(t, r.Rules[0], "b"); r.Rules[0].Status != Fail || a.Status != Insuf || b.Status != Fail {
		t.Fatalf("verdict=%+v a=%+v b=%+v", r.Rules[0], a, b)
	}
}

func TestOutcomeOnErrorUnknownFilterAndJSONCompatibility(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: retry
    on_error: request
    when: "err.retry == true"
    requires: [done]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":2,"name":"request","kind":"emit","err":{"other":true},"parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	o := outcomeFor(t, r.Rules[0], "s")
	if r.Rules[0].Status != Insuf || o.State != StateUnevaluable || o.Status != "" {
		t.Fatalf("verdict=%+v outcome=%+v", r.Rules[0], o)
	}
	expectOutcomeRefs(t, o, EventRef{ID: "e", Name: "request", Role: "when"})
	data, err := json.Marshal(r.Rules[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"scopes"`) {
		t.Fatalf("scope outcomes missing from JSON: %s", data)
	}
}

func TestOutcomeOnErrorNoTriggerRetainsScopes(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: retry
    on_error: request
    requires: [done]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	if o := outcomeFor(t, r.Rules[0], "s"); r.Rules[0].Status != Insuf || o.State != StateNotMatched {
		t.Fatalf("verdict=%+v outcome=%+v", r.Rules[0], o)
	}
}

func TestOutcomeInvariantUnknownCondition(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: check
    when: "field(input, ready) == true"
    count: done
    bound: "<= 1"
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	o := outcomeFor(t, r.Rules[0], "s")
	if r.Rules[0].Status != Insuf || o.State != StateUnevaluable || o.Status != "" {
		t.Fatalf("verdict=%+v outcome=%+v", r.Rules[0], o)
	}
}

func TestOutcomeAnyReferencesFirstMatchAndItsSuccessors(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
rules:
  - id: recovered
    when: "any(request, it.data.retry == true and followed_by(retry, 2))"
    forbids: [drop]
`)
	ev := mustEvidence(t, expandMeta(`${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"early","trace_id":"ta","scope_id":"a","seq":2,"name":"retry","kind":"emit","parent_id":"a"}
{"type":"event","id":"nonmatch","trace_id":"ta","scope_id":"a","seq":3,"name":"request","kind":"emit","data":{"retry":false},"parent_id":"a"}
{"type":"event","id":"unknown","trace_id":"ta","scope_id":"a","seq":4,"name":"request","kind":"emit","parent_id":"a"}
{"type":"event","id":"match","trace_id":"ta","scope_id":"a","seq":5,"name":"request","kind":"emit","data":{"retry":true},"parent_id":"a"}
{"type":"event","id":"later_match","trace_id":"ta","scope_id":"a","seq":6,"name":"request","kind":"emit","data":{"retry":true},"parent_id":"a"}
{"type":"event","id":"first_retry","trace_id":"ta","scope_id":"a","seq":7,"name":"retry","kind":"emit","parent_id":"a"}
{"type":"event","id":"second_retry","trace_id":"ta","scope_id":"a","seq":8,"name":"retry","kind":"emit","parent_id":"a"}
{"type":"event","id":"extra_retry","trace_id":"ta","scope_id":"a","seq":9,"name":"retry","kind":"emit","parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b_request","trace_id":"tb","scope_id":"b","seq":2,"name":"request","kind":"emit","data":{"retry":true},"parent_id":"b"}
{"type":"event","id":"b_retry","trace_id":"tb","scope_id":"b","seq":3,"name":"retry","kind":"emit","parent_id":"b"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
{"type":"event","id":"c","trace_id":"tc","scope_id":"c","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"c_request","trace_id":"tc","scope_id":"c","seq":2,"name":"request","kind":"emit","data":{"retry":true},"parent_id":"c"}
`))
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	v := rep.Rules[0]
	if v.Status != Insuf || rep.Code != 2 {
		t.Fatalf("code = %d, verdict = %+v, want INSUF from the open scope", rep.Code, v)
	}
	a := outcomeFor(t, v, "a")
	if a.State != StateEvaluated || a.Status != Pass {
		t.Fatalf("a = %+v, want evaluated PASS", a)
	}
	expectOutcomeRefs(t, a,
		EventRef{ID: "match", Name: "request", Role: "when"},
		EventRef{ID: "first_retry", Name: "retry", Role: "when"},
		EventRef{ID: "second_retry", Name: "retry", Role: "when"},
	)
	b := outcomeFor(t, v, "b")
	if b.State != StateNotMatched || b.Status != "" {
		t.Fatalf("b = %+v, want not_matched", b)
	}
	expectOutcomeRefs(t, b)
	cOutcome := outcomeFor(t, v, "c")
	if cOutcome.State != StateUnevaluable || cOutcome.Status != "" {
		t.Fatalf("c = %+v, want unevaluable", cOutcome)
	}
	expectOutcomeRefs(t, cOutcome)
}

func TestOutcomeAssertOperandReferences(t *testing.T) {
	ev := mustEvidence(t, expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"coarse","trace_id":"t","scope_id":"s","seq":2,"name":"metrics","kind":"emit","data":{"sample":{"value":99}},"parent_id":"s"}
{"type":"event","id":"low","trace_id":"t","scope_id":"s","seq":3,"name":"metrics.sample","kind":"emit","data":{"value":2},"parent_id":"s"}
{"type":"event","id":"high","trace_id":"t","scope_id":"s","seq":4,"name":"metrics.sample","kind":"emit","data":{"value":8},"parent_id":"s"}
{"type":"event","id":"last","trace_id":"t","scope_id":"s","seq":5,"name":"metrics.sample","kind":"emit","data":{"value":8},"parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`))
	coarse := EventRef{ID: "coarse", Name: "metrics", Role: "assert"}
	low := EventRef{ID: "low", Name: "metrics.sample", Role: "assert"}
	high := EventRef{ID: "high", Name: "metrics.sample", Role: "assert"}
	last := EventRef{ID: "last", Name: "metrics.sample", Role: "assert"}
	for _, tt := range []struct {
		name, expr string
		status     Status
		code       int
		refs       []EventRef
	}{
		{"legacy path uses longest name", "metrics.sample.value == 2", Insuf, 2, []EventRef{low, high}},
		{"legacy presence", "metrics.sample", Pass, 0, []EventRef{low, high, last}},
		{"explicit field on false assertion", "field(metrics, sample.value) == 2", Fail, 1, []EventRef{coarse}},
		{"missing field in observed event", "field(metrics, missing) == true", Insuf, 2, []EventRef{coarse}},
		{"unique source required for fact", "sample_value == 2", Insuf, 2, []EventRef{low, high, last}},
		{"zero count and successful presence", "count(absent) == 0 and exists(metrics.sample)", Pass, 0, []EventRef{low, high, last}},
		{"absence", "not exists(absent)", Pass, 0, nil},
		{"count of recorded events", "count(metrics.sample) == 3", Pass, 0, []EventRef{low, high, last}},
		{"sum of recorded values", "sum(metrics.sample, value) == 18", Pass, 0, []EventRef{low, high, last}},
		{"min of recorded values", "min(metrics.sample, value) == 2", Pass, 0, []EventRef{low, high, last}},
		{"max of recorded values with a tie", "max(metrics.sample, value) == 8", Pass, 0, []EventRef{low, high, last}},
		{"numeric read stops at first missing value", "sum(metrics.sample, missing) == 0", Insuf, 2, []EventRef{low}},
		{"closed-world false any", "not any(metrics.sample, it.data.value == 9)", Pass, 0, nil},
		{"false decides three-valued and", "field(metrics, missing) == 1 and metrics.sample == false", Fail, 1, []EventRef{coarse, low, high, last}},
		{"true decides three-valued or", "field(metrics, missing) == 1 or metrics.sample", Pass, 0, []EventRef{coarse, low, high, last}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &Contract{
				Spec:       ContractSpec,
				Scope:      "work",
				Facts:      FactBindings{"sample_value": {From: "metrics.sample", Path: "value"}},
				Invariants: []Invariant{{ID: "check", Assert: tt.expr}},
			}
			rep, err := Check(c, ev)
			if err != nil {
				t.Fatal(err)
			}
			v := rep.Rules[0]
			o := outcomeFor(t, v, "s")
			if rep.Code != tt.code || v.Status != tt.status || o.Status != tt.status || o.State != StateEvaluated {
				t.Fatalf("code = %d, status = %s, scope = %+v, want evaluated %s and code %d", rep.Code, v.Status, o, tt.status, tt.code)
			}
			expectOutcomeRefs(t, o, tt.refs...)
		})
	}
}

func TestOutcomePredicateMemoKeepsReferencesLocalToMatchingCandidatesAndScopes(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
facts:
  enabled: {from: input, path: ready}
predicates:
  gate: "enabled == true"
  shared: "gate and gate"
invariants:
  - id: check
    when: shared
    assert: "any(probe, it.data.ok and any(attempt, it.data.ok and shared)) and shared"
`)
	ev := mustEvidence(t, expandMeta(`${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a_input","trace_id":"ta","scope_id":"a","seq":2,"name":"input","kind":"emit","data":{"ready":true},"parent_id":"a"}
{"type":"event","id":"a_skip","trace_id":"ta","scope_id":"a","seq":3,"name":"probe","kind":"emit","data":{"ok":false},"parent_id":"a"}
{"type":"event","id":"a_probe","trace_id":"ta","scope_id":"a","seq":4,"name":"probe","kind":"emit","data":{"ok":true},"parent_id":"a"}
{"type":"event","id":"a_bad_attempt","trace_id":"ta","scope_id":"a","seq":5,"name":"attempt","kind":"emit","data":{"ok":false},"parent_id":"a"}
{"type":"event","id":"a_attempt","trace_id":"ta","scope_id":"a","seq":6,"name":"attempt","kind":"emit","data":{"ok":true},"parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b_input","trace_id":"tb","scope_id":"b","seq":2,"name":"input","kind":"emit","data":{"ready":true},"parent_id":"b"}
{"type":"event","id":"b_probe","trace_id":"tb","scope_id":"b","seq":3,"name":"probe","kind":"emit","data":{"ok":false},"parent_id":"b"}
{"type":"event","id":"b_attempt","trace_id":"tb","scope_id":"b","seq":4,"name":"attempt","kind":"emit","data":{"ok":true},"parent_id":"b"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`))
	rep, err := Check(c, ev)
	if err != nil {
		t.Fatal(err)
	}
	v := rep.Rules[0]
	if v.Status != Fail || rep.Code != 1 || len(v.Violations) != 1 || v.Violations[0].ScopeID != "b" {
		t.Fatalf("code = %d, verdict = %+v, want one violation in scope b", rep.Code, v)
	}
	a := outcomeFor(t, v, "a")
	if a.Status != Pass || a.TraceID != "ta" {
		t.Fatalf("a = %+v, want PASS on trace ta", a)
	}
	expectOutcomeRefs(t, a,
		EventRef{ID: "a_input", Name: "input", Role: "when"},
		EventRef{ID: "a_probe", Name: "probe", Role: "assert"},
		EventRef{ID: "a_attempt", Name: "attempt", Role: "assert"},
		EventRef{ID: "a_input", Name: "input", Role: "assert"},
	)
	b := outcomeFor(t, v, "b")
	if b.Status != Fail || b.TraceID != "tb" {
		t.Fatalf("b = %+v, want FAIL on trace tb", b)
	}
	expectOutcomeRefs(t, b,
		EventRef{ID: "b_input", Name: "input", Role: "when"},
		EventRef{ID: "b_input", Name: "input", Role: "assert"},
	)
}

// TestOutcomeOnErrorCollectsFollowUpsOnceAcrossTriggers pins the reference set
// for a scope with several errors: the first error's follow-ups already cover
// the later ones, so each follow-up is named once and each error still lists
// itself in sequence order.
func TestOutcomeOnErrorCollectsFollowUpsOnceAcrossTriggers(t *testing.T) {
	c := mustParse(t, `spec: tract/0.1
scope: work
invariants:
  - id: retry
    on_error: request
    requires: [done]
    forbids: [drop]
`)
	ev := expandMeta(`${META}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"first","trace_id":"t","scope_id":"s","seq":2,"name":"request","kind":"emit","err":{"retry":true},"parent_id":"s"}
{"type":"event","id":"done1","trace_id":"t","scope_id":"s","seq":3,"name":"done","kind":"emit","parent_id":"s"}
{"type":"event","id":"second","trace_id":"t","scope_id":"s","seq":4,"name":"request","kind":"emit","err":{"retry":true},"parent_id":"s"}
{"type":"event","id":"done2","trace_id":"t","scope_id":"s","seq":5,"name":"done","kind":"emit","parent_id":"s"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	r, err := Check(c, mustEvidence(t, ev))
	if err != nil {
		t.Fatal(err)
	}
	o := outcomeFor(t, r.Rules[0], "s")
	expectOutcomeRefs(t, o,
		EventRef{ID: "first", Name: "request", Role: "error"},
		EventRef{ID: "done1", Name: "done", Role: "required"},
		EventRef{ID: "done2", Name: "done", Role: "required"},
		EventRef{ID: "second", Name: "request", Role: "error"},
	)
}

// TestHasAfterUsesSequenceOrder pins the assumption the follow-up check rests
// on: the events arrive in sequence order, so only the last one can be later
// than a given sequence.
func TestHasAfterUsesSequenceOrder(t *testing.T) {
	events := []*Event{{Seq: 2}, {Seq: 4}, {Seq: 7}}
	if !hasAfter(events, 4) {
		t.Fatal("expected a later event after seq 4")
	}
	if !hasAfter(events, 1) {
		t.Fatal("expected a later event after seq 1")
	}
	if hasAfter(events, 7) {
		t.Fatal("nothing follows the last event")
	}
	if hasAfter(nil, 1) {
		t.Fatal("no events cannot follow anything")
	}
}
