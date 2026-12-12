package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

// The reason the probe exists: a dependency the verdict really turned on must end
// up observed. On the flagship example the rule that decided PASS reads
// payment.attempt.status inside any(...), and before the bound-read fix that
// dependency stayed static while the contract claimed it was never used.
func TestObservedMarksTheDependencyThatDecidedTheVerdict(t *testing.T) {
	c, err := checker.LoadContract("../../examples/order.tract.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := checker.LoadEvidence("../../examples/order-all.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := checker.CheckWithOptions(c, ev, checker.Options{ObserveDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Observed) == 0 {
		t.Fatal("the run recorded no reads")
	}
	deps, err := AnalyzeObserved(c, rep.Observed)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"payment.attempt.status":   false, // decided PASS inside any(...)
		"order.line.catalog_found": false, // decided the rejection inside any(...)
		"order.line.amount":        false, // read by sum(...) inside an assertion
	}
	for _, ch := range deps.Checks {
		for _, d := range ch.Deps {
			if d.Kind != DepField {
				continue
			}
			key := d.String()
			if _, ok := want[key]; !ok {
				continue
			}
			want[key] = true
			if d.Origin != OriginObserved {
				t.Fatalf("%s/%s stayed %q although the verdict read it", ch.ID, key, d.Origin)
			}
		}
	}
	for k, seen := range want {
		if !seen {
			t.Fatalf("dependency %s is no longer declared by the example; the assertion proved nothing", k)
		}
	}
	// Absence-shaped dependencies are accessed too: requires/forbids asked whether
	// the event happened. They read no value, so they must be recorded as an access
	// (ReadEvent) and never as a value read.
	for _, ch := range deps.Checks {
		if ch.ID != "reject_unknown_item" {
			continue
		}
		for _, d := range ch.Deps {
			if d.Kind == DepEvent && (d.Event == "order.rejected" || d.Event == "payment.attempt") {
				if d.Origin != OriginObserved {
					t.Fatalf("absence-shaped dependency %s/%s = %q; the check did ask whether it happened", ch.ID, d.String(), d.Origin)
				}
			}
		}
	}
	for _, r := range rep.Observed {
		if r.Event == "order.rejected" && r.Kind != checker.ReadEvent {
			t.Fatalf("order.rejected was recorded as %+v; requires asks whether it happened, not about a field", r)
		}
	}

}

// This evaluator has no expression-level short-circuit: orNode.eval evaluates both
// sides and then decides. So both branches were accessed, and recording both is
// the honest answer under "accessed". What must never be claimed is that the
// verdict depended on them - that is the wording guard, not a data question.
//
// The test pins the behaviour so a future short-circuit cannot silently change
// what "accessed" means.
func TestObservedMarksEveryBranchTheEvaluatorRan(t *testing.T) {
	deps, rep := analyzeInline(t, `spec: tract/0.1
scope: work
rules:
  - id: r
    when: 'field(job.attempt, status) == "no" || any(job.attempt, followed_by(job.done, 1))'
    requires: [fin]
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"j1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.attempt","kind":"emit","data":{"status":"no"},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":3,"name":"job.done","kind":"emit","parent_id":"a"}
{"type":"event","id":"f1","trace_id":"ta","scope_id":"a","seq":4,"name":"fin","kind":"emit","parent_id":"a"}
`)
	want := map[string]Origin{
		"field:job.attempt.status": OriginObserved,
		// Evaluated, so accessed, although the left branch already decided `||`.
		"order:job.done": OriginObserved,
	}
	for _, ch := range deps.Checks {
		for _, d := range ch.Deps {
			var k string
			switch d.Kind {
			case DepField:
				k = "field:" + d.String()
			case DepOrdering:
				k = "order:" + d.Event
			default:
				continue
			}
			if want[k] != "" && d.Origin != want[k] {
				t.Errorf("%s origin = %q, want %q (observed: %+v)", k, d.Origin, want[k], rep.Observed)
			}
		}
	}
}

// Existence is an access even though no value is read: the judgement asked
// whether the event happened.
func TestObservedMarksAnExistenceQuestion(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: "exists(job.paid)"
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.paid","kind":"emit","parent_id":"a"}
`)
	assertOrigin(t, deps, DepEvent, "job.paid", nil, OriginObserved)
}

// An absent event that FAILED a requires is the most misleading case: the
// judgement happened, and the answer was "it is not there".
func TestObservedMarksAnAbsenceThatFailedTheCheck(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    requires: [job.refunded]
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
`)
	assertOrigin(t, deps, DepEvent, "job.refunded", nil, OriginObserved)
}

// A bare dotted path is read without the evidence saying which part is the event,
// so it is marked as accessed but keeps its ambiguity: it must not be rendered as
// a plain yes.
func TestObservedMarksABarePathAsAccessedAndKeepsItsDoubt(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: "job.paid.total > 0"
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.paid","kind":"emit","data":{"total":5},"parent_id":"a"}
`)
	for _, ch := range deps.Checks {
		for _, d := range ch.Deps {
			if d.Kind != DepUnresolved {
				continue
			}
			if d.Origin != OriginObserved {
				t.Fatalf("bare path %s was read but stayed %q", d.String(), d.Origin)
			}
			if d.Ambiguity == "" {
				t.Fatalf("bare path %s lost its ambiguity", d.String())
			}
			return
		}
	}
	t.Fatal("no unresolved dependency was produced")
}

func TestOrderingIsNotMarkedByAnEarlierFieldRead(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    when: 'field(job.attempt, status) == "no"'
    assert: 'any(job.attempt, followed_by(job.attempt, 2))'
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"j1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.attempt","kind":"emit","data":{"status":"yes"},"parent_id":"a"}
`)
	assertOrigin(t, deps, DepField, "job.attempt", []string{"status"}, OriginObserved)
	assertOrigin(t, deps, DepOrdering, "job.attempt", nil, OriginStatic)
}

func TestOrderingMarksBothAnchorAndTarget(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: 'any(job.req, followed_by(job.done, 1))'
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.req","kind":"emit","parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":3,"name":"job.done","kind":"emit","parent_id":"a"}
`)
	assertOrigin(t, deps, DepOrdering, "job.req", nil, OriginObserved)
	assertOrigin(t, deps, DepOrdering, "job.done", nil, OriginObserved)
	assertOrigin(t, deps, DepEvent, "job.req", nil, OriginObserved)
}

func TestAnyRecordsMissingCandidateEvent(t *testing.T) {
	deps, report := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: 'any(job.req, it.data.ready)'
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
`)
	assertOrigin(t, deps, DepEvent, "job.req", nil, OriginObserved)
	assertOrigin(t, deps, DepField, "job.req", []string{"ready"}, OriginStatic)
	for _, read := range report.Observed {
		if read.Event == "job.req" && read.Kind == checker.ReadEvent && !read.Found {
			return
		}
	}
	t.Fatalf("missing candidate was not recorded: %+v", report.Observed)
}

func TestObservedDistinguishesErrorObjectFromDataNamedErr(t *testing.T) {
	deps := []Dependency{
		{Kind: DepField, Event: "req", Path: []string{"code"}, ErrObject: true, Origin: OriginStatic},
		{Kind: DepField, Event: "req", Path: []string{"err", "code"}, Origin: OriginStatic},
	}
	ObserveIn(deps, []checker.ObservedRead{{Kind: checker.ReadField, Event: "req", Path: []string{"code"}, Err: true}})
	if deps[0].Origin != OriginObserved || deps[1].Origin != OriginStatic {
		t.Fatalf("error-object read was confused with data: %+v", deps)
	}
}

func TestBarePathRecordsRuntimeAttribution(t *testing.T) {
	const contract = `spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: "job.paid.total > 0"
`
	const root = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
`
	for _, tc := range []struct {
		name, events, attribution string
		found                     bool
	}{
		{"missing event", "", "unresolved", false},
		{"missing field", `{"type":"event","id":"p","trace_id":"ta","scope_id":"a","seq":2,"name":"job.paid","kind":"emit","data":{},"parent_id":"a"}` + "\n", "resolved", false},
		{"field found", `{"type":"event","id":"p","trace_id":"ta","scope_id":"a","seq":2,"name":"job.paid","kind":"emit","data":{"total":5},"parent_id":"a"}` + "\n", "resolved", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, rep := analyzeInline(t, contract, root+tc.events)
			assertOrigin(t, deps, DepUnresolved, "", []string{"job", "paid", "total"}, OriginObserved)
			for _, read := range rep.Observed {
				if read.Event == "" && strings.Join(read.Path, ".") == "job.paid.total" {
					if read.Attribution != tc.attribution || read.Found != tc.found {
						t.Fatalf("bare read = %+v, want attribution %s found %v", read, tc.attribution, tc.found)
					}
					return
				}
			}
			t.Fatalf("bare read missing: %+v", rep.Observed)
		})
	}
}

func TestInvariantPrimitiveAccesses(t *testing.T) {
	const evidence = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.req","kind":"emit","data":{"id":1},"parent_id":"a"}
{"type":"event","id":"r2","trace_id":"ta","scope_id":"a","seq":3,"name":"job.req","kind":"emit","data":{"id":1},"parent_id":"a"}
{"type":"event","id":"done","trace_id":"ta","scope_id":"a","seq":4,"name":"job.done","kind":"emit","data":{"id":1},"parent_id":"a"}
{"type":"event","id":"spawn","trace_id":"ta","scope_id":"a","seq":5,"name":"job.spawn","kind":"spawn","parent_id":"a"}
{"type":"event","id":"child","trace_id":"ta","scope_id":"a","seq":6,"name":"job.child","kind":"emit","parent_id":"spawn"}
`
	for _, tc := range []struct {
		name, invariant string
		dependencies    []struct {
			kind   DepKind
			event  string
			path   []string
			origin Origin
		}
	}{
		{"count", "count: job.req\n    bound: '<= 1'", []struct {
			kind   DepKind
			event  string
			path   []string
			origin Origin
		}{{DepEvent, "job.req", nil, OriginObserved}}},
		{"precedes", "precedes: [job.done, job.spawn]", []struct {
			kind   DepKind
			event  string
			path   []string
			origin Origin
		}{{DepOrdering, "job.done", nil, OriginObserved}, {DepOrdering, "job.spawn", nil, OriginObserved}}},
		{"preserve", "preserve: [id]\n    from: job.done\n    to: job.req", []struct {
			kind   DepKind
			event  string
			path   []string
			origin Origin
		}{{DepEvent, "job.done", nil, OriginObserved}, {DepEvent, "job.req", nil, OriginObserved}, {DepField, "job.done", []string{"id"}, OriginStatic}, {DepField, "job.req", []string{"id"}, OriginStatic}}},
		{"async", "async_from: job.spawn\n    target: job.child", []struct {
			kind   DepKind
			event  string
			path   []string
			origin Origin
		}{{DepEvent, "job.spawn", nil, OriginObserved}, {DepEvent, "job.child", nil, OriginObserved}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, _ := analyzeInline(t, "spec: tract/0.1\nscope: work\ninvariants:\n  - id: i\n    "+tc.invariant+"\n", evidence)
			for _, dep := range tc.dependencies {
				assertOrigin(t, deps, dep.kind, dep.event, dep.path, dep.origin)
			}
		})
	}
}

func TestPreserveRecordsOnlyFieldsActuallyRead(t *testing.T) {
	deps, _ := analyzeInline(t, `spec: tract/0.1
scope: work
invariants:
  - id: i
    preserve: [id]
    from: job.req
    to: job.done
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r","trace_id":"ta","scope_id":"a","seq":2,"name":"job.req","kind":"emit","data":{"id":1},"parent_id":"a"}
{"type":"event","id":"d","trace_id":"ta","scope_id":"a","seq":3,"name":"job.done","kind":"emit","data":{},"parent_id":"a"}
`)
	assertOrigin(t, deps, DepField, "job.req", []string{"id"}, OriginObserved)
	assertOrigin(t, deps, DepField, "job.done", []string{"id"}, OriginObserved)
}

func TestOnErrorAttributesFilterAndOrdering(t *testing.T) {
	const contract = `spec: tract/0.1
scope: work
invariants:
  - id: i
    on_error: job.req
    when: 'err.status == 503'
    requires: [job.retry]
`
	for _, tc := range []struct {
		name, status string
		order        Origin
	}{
		{"matched", "503", OriginObserved},
		{"not matched", "400", OriginStatic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, report := analyzeInline(t, contract, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r","trace_id":"ta","scope_id":"a","seq":2,"name":"job.req","kind":"emit","err":{"status":`+tc.status+`},"parent_id":"a"}
`)
			assertOrigin(t, deps, DepField, "job.req", []string{"status"}, OriginObserved)
			assertOrigin(t, deps, DepOrdering, "job.retry", nil, tc.order)
			for _, read := range report.Observed {
				if read.Event == "job.req" && read.Err && strings.Join(read.Path, ".") == "status" && read.Found {
					return
				}
			}
			t.Fatalf("error filter read not attributed: %+v", report.Observed)
		})
	}
}

func assertOrigin(t *testing.T, deps *ContractDeps, kind DepKind, event string, path []string, want Origin) {
	t.Helper()
	for _, ch := range deps.Checks {
		for _, d := range ch.Deps {
			if d.Kind != kind || d.Event != event {
				continue
			}
			if len(path) > 0 && strings.Join(d.Path, ".") != strings.Join(path, ".") {
				continue
			}
			if d.Origin != want {
				t.Fatalf("%s/%s origin = %q, want %q", ch.ID, d.String(), d.Origin, want)
			}
			return
		}
	}
	t.Fatalf("no %s dependency on %s was produced", kind, event)
}

// analyzeInline parses a contract and evidence pair, runs the probe, and returns
// the observed dependency model plus the report carrying the raw reads.
func analyzeInline(t *testing.T, contract, body string) (*ContractDeps, *checker.Report) {
	t.Helper()
	c, err := checker.ParseContract([]byte(contract))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ev.jsonl")
	lines := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"x","sdk":"test/0.1","ts":0}
` + body + `{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, err := checker.LoadEvidence(path)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := checker.CheckWithOptions(c, ev, checker.Options{ObserveDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	deps, err := AnalyzeObserved(c, rep.Observed)
	if err != nil {
		t.Fatal(err)
	}
	return deps, rep
}
