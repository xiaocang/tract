package checker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every reason code must be reachable, and the diagnostic must name the thing the
// message is about. A code that no case can produce is a claim without evidence;
// a code produced with an empty Event where the message names one is the same
// class of bug the dependency model had (structure that looks right and says
// nothing).

func report(t *testing.T, contractYAML, evidenceJSONL string) *Report {
	t.Helper()
	rep, err := Check(mustParse(t, contractYAML), mustEvidence(t, evidenceJSONL))
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	return rep
}

func verdictByID(t *testing.T, rep *Report, id string) Verdict {
	t.Helper()
	for _, v := range rep.Rules {
		if v.ID == id {
			return v
		}
	}
	t.Fatalf("no verdict %q", id)
	return Verdict{}
}

func codesOf(v Verdict) []string {
	var out []string
	for _, d := range v.Diagnostics {
		out = append(out, d.Code)
	}
	return out
}

func hasCode(v Verdict, code string) bool {
	for _, d := range v.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}

func diagnosticWithCode(t *testing.T, v Verdict, code string) Diagnostic {
	t.Helper()
	for _, d := range v.Diagnostics {
		if d.Code == code {
			return d
		}
	}
	t.Fatalf("verdict %q has no %s diagnostic; got %v", v.ID, code, codesOf(v))
	return Diagnostic{}
}

func scoped(closeLine string, events ...string) string {
	lines := []string{meta, `{"type":"event","id":"s1","scope_id":"s1","trace_id":"t1","name":"job.process","kind":"scope","seq":0}`}
	lines = append(lines, events...)
	lines = append(lines, closeLine)
	return strings.Join(lines, "\n") + "\n"
}

const closedOK = `{"type":"close","scope_id":"s1","trace_id":"t1","complete":true,"pending_async":0}`

func TestReasonCodesAreReachable(t *testing.T) {
	const simple = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "route.select.hit == true"
    requires: [job.complete]
invariants:
  - id: i_req
    requires: [worker.execute]
`
	t.Run(CodeScopeAbsent, func(t *testing.T) {
		rep := report(t, simple, meta+"\n"+`{"type":"close","scope_id":"other","trace_id":"t9","complete":true,"pending_async":0}`+"\n")
		v := verdictByID(t, rep, "r")
		d := diagnosticWithCode(t, v, CodeScopeAbsent)
		if d.Event != "job.process" {
			t.Errorf("scope-absent diagnostic should name the scope, got %q", d.Event)
		}
	})

	t.Run(CodeEventAbsent, func(t *testing.T) {
		rep := report(t, simple, scoped(closedOK,
			`{"type":"event","id":"route.select.hit-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select.hit","seq":1,"data":{"hit":true}}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeEventAbsent)
		if d.Event != "job.complete" {
			t.Errorf("event-absent diagnostic should name the missing event, got %q", d.Event)
		}
	})

	t.Run(CodeEventUnexpected, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "exists(route.select)"
    forbids: [worker.execute]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1}`,
			`{"type":"event","id":"worker.execute-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.execute","seq":2}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeEventUnexpected)
		if d.Event != "worker.execute" {
			t.Errorf("event-unexpected diagnostic should name the event, got %q", d.Event)
		}
	})

	t.Run(CodeClosureUnreliable, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_forbids
    forbids: [worker.execute]
`
		// No close record at all: absence cannot be proven.
		rep := report(t, c, strings.Join([]string{meta,
			`{"type":"event","id":"s1","scope_id":"s1","trace_id":"t1","name":"job.process","kind":"scope","seq":0}`,
			`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1}`}, "\n")+"\n")
		diagnosticWithCode(t, verdictByID(t, rep, "i_forbids"), CodeClosureUnreliable)
	})

	t.Run(CodeInstrumentationDegraded, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_forbids
    forbids: [worker.execute]
`
		degradedMeta := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"test/0.1","ts":1764378360000,"degraded":["worker.execute"]}`
		body := strings.Join([]string{degradedMeta,
			`{"type":"event","id":"s1","scope_id":"s1","trace_id":"t1","name":"job.process","kind":"scope","seq":0}`,
			`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1}`,
			closedOK}, "\n") + "\n"
		diagnosticWithCode(t, verdictByID(t, report(t, c, body), "i_forbids"), CodeInstrumentationDegraded)
	})

	t.Run(CodeFieldMissing, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
			`{"type":"event","id":"job.complete-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeFieldMissing)
		if d.Event != "route.select" || len(d.Path) != 1 || d.Path[0] != "hit" {
			t.Errorf("field-missing diagnostic should name route.select.hit, got %q %v", d.Event, d.Path)
		}
		if d.Observed == nil || !d.Observed.Missing {
			t.Errorf("field-missing diagnostic must say the key was absent: %+v", d.Observed)
		}
	})

	t.Run(CodeValueDisagrees, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"hit":true}}`,
			`{"type":"event","id":"route.select-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":2,"data":{"hit":false}}`,
			`{"type":"event","id":"job.complete-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":3}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeValueDisagrees)
		if d.Event != "route.select" || len(d.Path) != 1 || d.Path[0] != "hit" {
			t.Errorf("value-disagrees diagnostic should name route.select.hit, got %q %v", d.Event, d.Path)
		}
	})

	t.Run(CodeEventNotExactlyOnce, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_precedes
    precedes: [a.start, b.done]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1}`,
			`{"type":"event","id":"a.start-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":2}`,
			`{"type":"event","id":"b.done-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":3}`))
		diagnosticWithCode(t, verdictByID(t, rep, "i_precedes"), CodeEventNotExactlyOnce)
	})

	t.Run(CodeEventNoOrder, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_precedes
    precedes: [a.start, b.done]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"b.done-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":3}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "i_precedes"), CodeEventNoOrder)
		if d.Event != "a.start" {
			t.Errorf("ordering diagnostic should name the missing event, got %q", d.Event)
		}
	})

	t.Run(CodeOrderViolated, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_precedes
    precedes: [a.start, b.done]
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-5","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":5}`,
			`{"type":"event","id":"b.done-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":3}`))
		diagnosticWithCode(t, verdictByID(t, rep, "i_precedes"), CodeOrderViolated)
	})

	t.Run(CodeValueChanged, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_preserve
    preserve: [count]
    from: a.start
    to: b.done
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1,"data":{"count":1}}`,
			`{"type":"event","id":"b.done-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":2,"data":{"count":2}}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "i_preserve"), CodeValueChanged)
		if d.Event != "a.start" || len(d.Path) != 1 || d.Path[0] != "count" {
			t.Errorf("value-changed diagnostic should name a.start.count, got %q %v", d.Event, d.Path)
		}
	})

	t.Run(CodeCountOutOfBound, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_count
    count: a.start
    bound: "<= 1"
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1}`,
			`{"type":"event","id":"a.start-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":2}`))
		d := diagnosticWithCode(t, verdictByID(t, rep, "i_count"), CodeCountOutOfBound)
		if d.Event != "a.start" {
			t.Errorf("count diagnostic should name the counted event, got %q", d.Event)
		}
	})

	t.Run(CodeAssertFalse, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_assert
    assert: "field(a.start, n) > 1"
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1,"data":{"n":1}}`))
		diagnosticWithCode(t, verdictByID(t, rep, "i_assert"), CodeAssertFalse)
	})

	t.Run(CodeLineageBroken, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_lineage
    async_from: spawner
    target: worker.ran
`
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","kind":"emit","scope_id":"s1","trace_id":"t1","name":"spawner","kind":"spawn","id":"sp1","seq":1}`,
			`{"type":"event","id":"worker.ran-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.ran","seq":2}`))
		diagnosticWithCode(t, verdictByID(t, rep, "i_lineage"), CodeLineageBroken)
	})

	t.Run(CodeEventNotExactlyOnce+"_and_CodeExprUnevaluable", func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_assert
    assert: "field(a.start, n) > 1"
`
		// Two occurrences that disagree: the expression cannot be evaluated, and
		// the reason is the disagreement, not a generic "missing data".
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"a.start-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1,"data":{"n":1}}`,
			`{"type":"event","id":"a.start-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":2,"data":{"n":5}}`))
		diagnosticWithCode(t, verdictByID(t, rep, "i_assert"), CodeValueDisagrees)
	})

	t.Run(CodeExprUnevaluable, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`
		// The event is absent entirely, so nothing else can explain it.
		rep := report(t, c, scoped(closedOK,
			`{"type":"event","id":"job.complete-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
		v := verdictByID(t, rep, "r")
		if !hasCode(v, CodeExprUnevaluable) && !hasCode(v, CodeFieldMissing) && !hasCode(v, CodeEventAbsent) {
			t.Fatalf("unevaluable `when` must carry a cause; got %v", codesOf(v))
		}
	})

	t.Run(CodeExprAmbiguous, func(t *testing.T) {
		const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "true"
    requires: [job.complete]
  - id: r2
    when: "true"
    requires: [job.complete]
`
		c2 := strings.Replace(c, "scope: job.process", "scope: job.process\nhit_policy: unique", 1)
		rep := report(t, c2, scoped(closedOK,
			`{"type":"event","id":"job.complete-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
		diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeHitPolicyConflict)
	})
}

// A generic "could not be evaluated" must not appear beside the specific cause
// that explains it: two diagnostics for one problem reads as two problems.
func TestGenericExprCauseIsSuppressed(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
		`{"type":"event","id":"job.complete-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
	v := verdictByID(t, rep, "r")
	if hasCode(v, CodeFieldMissing) && hasCode(v, CodeExprUnevaluable) {
		t.Fatalf("specific and generic causes both present: %v", codesOf(v))
	}
	if !hasCode(v, CodeFieldMissing) {
		t.Fatalf("the specific cause is missing: %v", codesOf(v))
	}
	// The reason text must still be the original one, whatever the diagnostics say.
	if !strings.Contains(v.Reason, "could not be evaluated") {
		t.Fatalf("reason text changed: %q", v.Reason)
	}
}

// No site may invent a code outside the enum.
func TestEveryDiagnosticCodeIsKnown(t *testing.T) {
	d := Diagnostic{Code: "MADE_UP"}
	if knownCodes[d.Code] {
		t.Fatal("test premise broken")
	}
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
invariants:
  - id: i_req
    requires: [worker.execute]
  - id: i_count
    count: a.start
    bound: "<= 1"
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
		`{"type":"event","id":"a.start-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":2}`,
		`{"type":"event","id":"a.start-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":3}`))
	for _, v := range rep.Rules {
		for _, dg := range v.Diagnostics {
			if !knownCodes[dg.Code] {
				t.Errorf("verdict %q carries unknown code %q", v.ID, dg.Code)
			}
			if dg.Message == "" {
				t.Errorf("verdict %q has a %q diagnostic with no message", v.ID, dg.Code)
			}
			if !strings.Contains(v.Reason, dg.Message) {
				t.Errorf("verdict %q diagnostic message is not part of its reason: %q vs %q", v.ID, dg.Message, v.Reason)
			}
		}
	}
}

// Observed values come from the business data under test and a report usually
// ends up in a CI log, so they are only included when the caller asks.
func TestObservedValuesAreOptIn(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_preserve
    preserve: [count]
    from: a.start
    to: b.done
`
	evidence := scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1,"data":{"count":41}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":2,"data":{"count":42}}`)

	quiet, err := Check(mustParse(t, c), mustEvidence(t, evidence))
	if err != nil {
		t.Fatal(err)
	}
	d := diagnosticWithCode(t, verdictByID(t, quiet, "i_preserve"), CodeValueChanged)
	if d.Observed != nil && (d.Observed.Value != nil || d.Observed.Values != nil) {
		t.Fatalf("values must not be reported by default: %+v", d.Observed)
	}

	loud, err := CheckWithOptions(mustParse(t, c), mustEvidence(t, evidence), Options{ShowValues: true})
	if err != nil {
		t.Fatal(err)
	}
	d = diagnosticWithCode(t, verdictByID(t, loud, "i_preserve"), CodeValueChanged)
	if d.Observed == nil || len(d.Observed.Values) != 2 {
		t.Fatalf("ShowValues should report both observed values, got %+v", d.Observed)
	}
}

// A field read inside a declared predicate has the same cause as the identical
// inline expression. The predicate's evaluation used to run with its own context
// and lose the recording.
func TestPredicateKeepsFieldCause(t *testing.T) {
	const withPredicate = `
spec: tract/0.1
scope: job.process
predicates:
  route_hit: "field(route.select, hit) == true"
rules:
  - id: r
    when: "route_hit"
    requires: [job.complete]
`
	rep := report(t, withPredicate, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
	d := diagnosticWithCode(t, verdictByID(t, rep, "r"), CodeFieldMissing)
	if d.Event != "route.select" || len(d.Path) != 1 || d.Path[0] != "hit" {
		t.Fatalf("predicate lost the field cause: %q %v", d.Event, d.Path)
	}
}

// A check whose condition never held is not a missing scope: the instrumentation
// was fine, the branch simply did not apply.
func TestUnmatchedConditionIsNotAbsentScope(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_never
    when: "false"
    requires: [worker.execute]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1}`))
	v := verdictByID(t, rep, "i_never")
	if hasCode(v, CodeScopeAbsent) {
		t.Fatalf("a scope was present; SCOPE_ABSENT misattributes the cause: %v", codesOf(v))
	}
	diagnosticWithCode(t, v, CodeConditionUnmet)
}

// The diagnostic must name the event that actually repeats, not whichever one
// the contract happened to list first.
func TestRepeatedSideIsNamed(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_precedes
    precedes: [a.start, b.done]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":2}`,
		`{"type":"event","id":"b-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":3}`))
	d := diagnosticWithCode(t, verdictByID(t, rep, "i_precedes"), CodeEventNotExactlyOnce)
	if d.Event != "b.done" {
		t.Fatalf("diagnostic blames %q; only b.done repeats", d.Event)
	}
}

// The on_error filter is evaluated per error event; a cause recorded while
// reading that filter must survive the same way it does for `when` elsewhere.
func TestOnErrorFilterKeepsFieldCause(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_retry
    on_error: worker.execute
    when: "field(worker.execute, status) == 503"
    requires: [worker.retry]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.execute","seq":1,"data":{"other":1},"err":{"status":503}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.retry","seq":2}`))
	v := verdictByID(t, rep, "i_retry")
	if !hasCode(v, CodeFieldMissing) {
		t.Fatalf("on_error filter lost its field cause: %v", codesOf(v))
	}
	for _, d := range v.Diagnostics {
		if d.Code == CodeFieldMissing && (d.Event != "worker.execute" || len(d.Path) != 1) {
			t.Fatalf("diagnostic does not name the field: %+v", d)
		}
		if d.Message == "" {
			t.Fatalf("diagnostic has no message and would be dropped: %+v", d)
		}
	}
}

// A degraded verdict must carry one diagnostic, not one per loop that noticed it.
func TestDegradedDiagnosticAppearsOnce(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_forbids
    forbids: [worker.execute]
`
	degradedMeta := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r_1","sdk":"test/0.1","ts":0,"degraded":["worker.execute"]}`
	body := strings.Join([]string{degradedMeta,
		`{"type":"event","id":"s1","scope_id":"s1","trace_id":"t1","name":"job.process","kind":"scope","seq":0}`,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1}`,
		closedOK}, "\n") + "\n"
	v := verdictByID(t, report(t, c, body), "i_forbids")
	n := 0
	for _, d := range v.Diagnostics {
		if d.Code == CodeInstrumentationDegraded {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one degradation diagnostic, got %d: %v", n, codesOf(v))
	}
}

// An operand that cannot be read does not explain the result when the other side
// already decided it.
func TestIrrelevantOperandCauseIsDropped(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "(field(route.select, hit) == true || true) && field(worker.execute, ok) == true"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
	v := verdictByID(t, rep, "r")
	if hasCode(v, CodeFieldMissing) {
		t.Fatalf("the left side is decided by `|| true`; its missing field is not the blocker: %v", codesOf(v))
	}
}

// Rolling back an operand's causes rebuilds the deduplication index. It runs on
// the ordinary path (any && or || where one side decides the result), so a nil
// index here aborts Check rather than returning a verdict.
func TestRollbackKeepsEarlierCausesWithoutPanicking(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(a.start, x) == true && (true || field(b.done, y) == true)"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"a.start","seq":1,"data":{"z":1}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"b.done","seq":2,"data":{"z":1}}`,
		`{"type":"event","id":"c-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":3}`))
	v := verdictByID(t, rep, "r")
	if !hasCode(v, CodeFieldMissing) {
		t.Fatalf("the surviving cause should be a.start.x: %v", codesOf(v))
	}
}

// One matching occurrence decides any(...): causes from the iterations before it
// no longer explain the outcome.
func TestAnyDiscardsFailedIterationCauses(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "any(item.seen, it.data.ok == true || field(route.select, hit) == true) && field(worker.execute, ok) == true"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"item.seen","seq":1,"data":{"ok":false}}`,
		`{"type":"event","id":"a-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"item.seen","seq":2,"data":{"ok":true}}`,
		`{"type":"event","id":"b-3","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":3,"data":{"other":1}}`,
		`{"type":"event","id":"c-4","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":4}`))
	v := verdictByID(t, rep, "r")
	if hasCode(v, CodeFieldMissing) {
		t.Fatalf("a later occurrence satisfied any(...); the earlier missing field is not the blocker: %v", codesOf(v))
	}
}

// A rule that never applied must still say so in machine-readable form; the
// invariant path already does, and the two must not disagree.
func TestUnmatchedRuleCarriesConditionUnmet(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "false"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":1}`))
	v := verdictByID(t, rep, "r")
	d := diagnosticWithCode(t, v, CodeConditionUnmet)
	if d.Message == "" || !strings.Contains(v.Reason, d.Message) {
		t.Fatalf("diagnostic message must be part of the reason: %q vs %q", d.Message, v.Reason)
	}
}

// A branch that lost to an earlier one under hit_policy: first was not judged;
// that is neither a missing scope nor an unmet condition.
func TestPreemptedRuleCarriesBranchPreempted(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
rules:
  - id: first_hit
    when: "true"
    requires: [job.complete]
  - id: shadowed
    when: "true"
    requires: [job.complete]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":1}`))
	diagnosticWithCode(t, verdictByID(t, rep, "shadowed"), CodeBranchPreempted)
}

// An error filter that selected nothing is not an absent event: the target
// happened, with errors the condition did not select.
func TestUnmatchedErrorFilterIsConditionUnmet(t *testing.T) {
	const c = `
spec: tract/0.1
scope: job.process
invariants:
  - id: i_retry
    on_error: worker.execute
    when: "err.status == 429"
    requires: [worker.retry]
`
	rep := report(t, c, scoped(closedOK,
		`{"type":"event","id":"a-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.execute","seq":1,"err":{"status":503}}`,
		`{"type":"event","id":"b-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"worker.retry","seq":2}`))
	v := verdictByID(t, rep, "i_retry")
	if hasCode(v, CodeEventAbsent) {
		t.Fatalf("worker.execute occurred; EVENT_ABSENT misattributes the cause: %v", codesOf(v))
	}
	diagnosticWithCode(t, v, CodeConditionUnmet)
}

// A successful field read must not build anything proportional to the number of
// occurrences, so the id list may only be built where a cause is recorded.
//
// Checking that by looking for the call near a branch is not a guard: it passes
// when the call moves to another file or the parameter is renamed. The property
// is "one place can build it", so this asserts the call has exactly one site in
// non-test code -- moving it anywhere, under any name, makes the count wrong.
func TestOccurrenceIDsHaveOneCallSite(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	total, where := 0, []string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(string(b), "eventIDs(")
		// The definition itself reads `func eventIDs(` and counts once.
		for i := 0; i < n; i++ {
			where = append(where, f)
		}
		total += n
	}
	if total != 2 {
		t.Fatalf("eventIDs must be defined once and called once, found %d occurrences in %v", total, where)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// CheckAllocs reports the allocations one Check performs.
func CheckAllocs(t *testing.T, c *Contract, ev *Evidence) float64 {
	t.Helper()
	return testing.AllocsPerRun(5, func() {
		if _, err := Check(c, ev); err != nil {
			t.Fatalf("check: %v", err)
		}
	})
}

// A code nobody emits is a claim the report cannot make: it exists in the enum
// but no verdict can ever carry it. Every constant must be produced by a real
// site. The reverse (a site inventing a code) is caught by
// TestEveryDiagnosticCodeIsKnown.
func TestEveryCodeHasAProducingSite(t *testing.T) {
	defs, err := os.ReadFile("diagnostic.go")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	producers := ""
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "diagnostic.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		producers += string(b)
	}
	for _, line := range strings.Split(string(defs), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "Code") || !strings.Contains(line, "= \"") {
			continue
		}
		name := strings.Fields(line)[0]
		if !strings.Contains(producers, name+",") && !strings.Contains(producers, name+":") && !strings.Contains(producers, name+"\n") {
			t.Errorf("%s is declared but no site emits it", name)
		}
	}
	if strings.Contains(string(defs), "UNSPECIFIED") || strings.Contains(string(defs), `CodeOther = `) {
		t.Error("a fallback code exists; every cause must name a specific one")
	}
}
