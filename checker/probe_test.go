package checker

import (
	"encoding/json"
	"testing"
)

// The probe is a bypass: it may record what the run read, and it must not change
// anything else. These tests hold both halves, and the second half is the one
// that can actually fail in a way a golden file would miss.

// probeCases matter: a guard that only runs where every read succeeds cannot
// notice a probe that leaks on a failed read. Checked, not assumed: the example
// fixtures happen to record only successful reads (hello/insuf decides on an
// absent EVENT, which reads nothing), so the cases below add a contract whose
// field read really fails and one whose fact event is missing.
//
// The cases add a contract whose field read really fails, one whose fact event is
// missing, and one whose bare-path read inside any(...) fails. Each was checked by
// rewriting its node to answer anyway; the bare-path one only turns the guard red
// when the leaked value is a bool, because evalBool rejects anything else - an
// earlier attempt at that mutation returned a string and looked like a toothless
// hook rather than a bad experiment.
type probeCase struct {
	name string
	run  func(*testing.T, Options) *Report
}

const missingFieldContract = `
spec: tract/0.1
scope: job.process
rules:
  - id: r
    when: "field(route.select, hit) == true"
    requires: [job.complete]
`

func missingFieldReport(t *testing.T, opts Options) *Report {
	t.Helper()
	c := mustParse(t, missingFieldContract)
	ev := mustEvidence(t, scoped(closedOK,
		`{"type":"event","id":"route.select-1","kind":"emit","scope_id":"s1","trace_id":"t1","name":"route.select","seq":1,"data":{"other":1}}`,
		`{"type":"event","id":"job.complete-2","kind":"emit","scope_id":"s1","trace_id":"t1","name":"job.complete","seq":2}`))
	rep, err := CheckWithOptions(c, ev, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

const absentFactContract = `
spec: tract/0.1
scope: work
facts:
  enabled: {from: input, path: ready}
invariants:
  - id: check
    assert: "enabled == true"
`

// absentFactReport reads a declared fact whose event never appeared, which is the
// other way a read can fail: the event is missing entirely, not just the key.
func absentFactReport(t *testing.T, opts Options) *Report {
	t.Helper()
	c := mustParse(t, absentFactContract)
	ev := mustEvidence(t, expandMeta(`${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
`))
	rep, err := CheckWithOptions(c, ev, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

const failedPathContract = `
spec: tract/0.1
scope: work
rules:
  - id: r
    when: "any(probe, it.data.ok)"
    requires: [done]
`

// failedPathReport reads a key that is absent inside a predicate, so the bare path
// read itself fails rather than the event being absent.
func failedPathReport(t *testing.T, opts Options) *Report {
	t.Helper()
	c := mustParse(t, failedPathContract)
	ev := mustEvidence(t, expandMeta(`${META}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p1","trace_id":"ta","scope_id":"a","seq":2,"name":"probe","kind":"emit","data":{"other":1},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":3,"name":"done","kind":"emit","parent_id":"a"}
`))
	rep, err := CheckWithOptions(c, ev, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

var probeCases = []probeCase{
	{"order", func(t *testing.T, o Options) *Report {
		return reportFor(t, "../examples/order.tract.yaml", "../examples/order-all.jsonl", o)
	}},
	{"self-check", func(t *testing.T, o Options) *Report {
		return reportFor(t, "../examples/self-check.tract.yaml", "../examples/self-check-all.jsonl", o)
	}},
	{"hello-pass", func(t *testing.T, o Options) *Report {
		return reportFor(t, "../examples/hello/hello.tract.yaml", "../examples/hello/pass.jsonl", o)
	}},
	{"hello-fail", func(t *testing.T, o Options) *Report {
		return reportFor(t, "../examples/hello/hello.tract.yaml", "../examples/hello/fail.jsonl", o)
	}},
	{"hello-insuf", func(t *testing.T, o Options) *Report {
		return reportFor(t, "../examples/hello/hello.tract.yaml", "../examples/hello/insuf.jsonl", o)
	}},
	{"failed-field-read", missingFieldReport},
	{"absent-fact-event", absentFactReport},
	{"failed-path-read", failedPathReport},
}

func reportFor(t *testing.T, contract, evidence string, opts Options) *Report {
	t.Helper()
	c, err := LoadContract(contract)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := LoadEvidence(evidence)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := CheckWithOptions(c, ev, opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func multiShapeReport(t *testing.T, opts Options) *Report {
	t.Helper()
	return reportFor(t, "../examples/order.tract.yaml", "../examples/order-all.jsonl", opts)
}

func TestProbeIsOffByDefault(t *testing.T) {
	if got := multiShapeReport(t, Options{}).Observed; got != nil {
		t.Fatalf("a caller that did not ask for observation got %d reads; the bypass must be free and silent by default", len(got))
	}
}

func TestProbeRecordsWhatTheRunRead(t *testing.T) {
	rep := multiShapeReport(t, Options{ObserveDeps: true})
	if len(rep.Observed) == 0 {
		t.Fatal("ObserveDeps was set and nothing was recorded: the hook is not on the read path")
	}
	// Every read names where it looked, and which check looked. A record with no
	// check can only be attributed to the contract as a whole, which is not enough
	// to mark one check's dependency as used.
	for _, r := range rep.Observed {
		if r.Event == "" && len(r.Path) == 0 {
			t.Fatalf("a recorded read names neither an event nor a path: %+v", r)
		}
		if r.Check == "" {
			t.Fatalf("a recorded read names no check: %+v", r)
		}
	}
}

// TestProbeChangesNothingButItsOwnField is the guard the whole task rests on: it
// compares the serialised report with and without the probe. If the probe ever
// feeds a value back into an answer, this fails, because a verdict, a reason or
// a diagnostic would move.
func TestProbeChangesNothingButItsOwnField(t *testing.T) {
	for _, fx := range probeCases {
		for _, showValues := range []bool{false, true} {
			plain := fx.run(t, Options{ShowValues: showValues})
			probed := fx.run(t, Options{ShowValues: showValues, ObserveDeps: true})

			a, err := json.Marshal(plain)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(probed)
			if err != nil {
				t.Fatal(err)
			}
			if fx.name == "order" && !showValues && string(a) == string(b) {
				t.Fatalf("showValues=%v: the probe produced an identical report, so it recorded nothing", showValues)
			}

			// Remove the one field the probe is allowed to add, then require the two
			// to be byte-identical: "only this field changed" is stronger than "the
			// verdicts match", which would not notice a changed reason or diagnostic.
			var m map[string]json.RawMessage
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			delete(m, "observed")
			rebuilt, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			var want map[string]json.RawMessage
			if err := json.Unmarshal(a, &want); err != nil {
				t.Fatal(err)
			}
			wantBytes, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			if string(rebuilt) != string(wantBytes) {
				t.Fatalf("%s showValues=%v: the probe changed more than Report.Observed\n without probe: %s\n with probe:    %s", fx.name, showValues, wantBytes, rebuilt)
			}
		}
	}
}

// TestProbeIsDeterministic guards against map iteration order leaking into the
// recorded list: the report is shipped to CI logs, so two runs of the same input
// must produce the same bytes.
func TestProbeIsDeterministic(t *testing.T) {
	first, err := json.Marshal(multiShapeReport(t, Options{ObserveDeps: true}))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		next, err := json.Marshal(multiShapeReport(t, Options{ObserveDeps: true}))
		if err != nil {
			t.Fatal(err)
		}
		if string(first) != string(next) {
			t.Fatalf("run %d differs from the first run:\n%s\n%s", i+2, first, next)
		}
	}
}

// TestProbeCoversEveryReadKind: a hook that is only on some read sites would still
// pass the tests above, because they never say which reads must appear. This one
// asserts the three kinds are all recorded on a contract that uses them.
func TestProbeCoversEveryReadKind(t *testing.T) {
	c, err := LoadContract("../examples/self-check.tract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := LoadEvidence("../examples/self-check-all.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := CheckWithOptions(c, ev, Options{ObserveDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	var sawEvent, sawPath bool
	for _, r := range rep.Observed {
		if r.Event != "" && len(r.Path) > 0 {
			sawEvent = true
		}
		if r.Event == "" && len(r.Path) > 0 {
			sawPath = true
		}
	}
	if !sawEvent {
		t.Error("no read of an event field was recorded: the field read hook is missing")
	}
	if !sawPath {
		t.Error("no bare path read was recorded: the path hook is missing")
	}
}

// TestProbeSurvivesNestedEvaluation: predicates are evaluated in a child context.
// If the child does not carry the probe, reads inside a predicate go unrecorded
// and a caller would conclude those dependencies were never used.
func TestProbeSurvivesNestedEvaluation(t *testing.T) {
	c, err := LoadContract("../examples/order.tract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := LoadEvidence("../examples/order-all.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := CheckWithOptions(c, ev, Options{ObserveDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	// A predicate reads its bound occurrence as `it.data...` / `it.err...`, which
	// only exists inside the child context the predicate is evaluated in. Such a
	// read must be attributed to the occurrence's EVENT: recording it with an
	// empty event made it impossible to mark any dependency, and the whole
	// predicate-internal half of a contract stayed static.
	var boundData, boundErr bool
	for _, r := range rep.Observed {
		if r.Event == "order.line" && !r.Err && len(r.Path) > 0 {
			boundData = true
		}
		if r.Event == "payment.attempt" && r.Err {
			boundErr = true
		}
	}
	if !boundData {
		t.Errorf("no it.data read was attributed to its occurrence's event: %+v", rep.Observed)
	}
	if !boundErr {
		t.Errorf("no it.err read was attributed to its occurrence's event: %+v", rep.Observed)
	}
}
