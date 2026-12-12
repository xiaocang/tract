package analysis

import (
	"os"
	"path/filepath"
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
	// The two absence-shaped dependencies must stay static: requires/forbids ask
	// whether an event happened, and read no value.
	for _, ch := range deps.Checks {
		for _, d := range ch.Deps {
			if d.Kind == DepEvent && (d.Event == "order.rejected" || d.Event == "payment.attempt") && ch.ID == "reject_unknown_item" {
				if d.Origin != OriginStatic {
					t.Fatalf("absence-shaped dependency %s/%s became %q", ch.ID, d.String(), d.Origin)
				}
			}
		}
	}

}

// A read made by one check says nothing about another: a check that never ran its
// expression must keep every dependency static, or "declared but unused" would be
// a lie for exactly the checks a reader most wants it for.
func TestObservedDoesNotMarkWhatAnotherCheckRead(t *testing.T) {
	c, err := checker.ParseContract([]byte(`spec: tract/0.1
scope: work
rules:
  - id: read_one
    when: "field(ev.a, k) == 1"
    requires: [done]
  - id: untouched
    when: "exists(never.happens)"
    requires: [other]
`))
	if err != nil {
		t.Fatal(err)
	}
	// Write evidence that matches the contract above rather than borrowing a
	// fixture whose event names differ.
	dir := t.TempDir()
	path := filepath.Join(dir, "ev.jsonl")
	lines := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"x","sdk":"test/0.1","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e1","trace_id":"ta","scope_id":"a","seq":2,"name":"ev.a","kind":"emit","data":{"k":1},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":3,"name":"done","kind":"emit","parent_id":"a"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
`
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ev2, err := checker.LoadEvidence(path)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := checker.CheckWithOptions(c, ev2, checker.Options{ObserveDeps: true})
	if err != nil {
		t.Fatal(err)
	}
	deps, err := AnalyzeObserved(c, rep.Observed)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range deps.Checks {
		if ch.ID != "untouched" {
			continue
		}
		for _, d := range ch.Deps {
			if d.Origin == OriginObserved {
				t.Fatalf("check %s did not evaluate its expression, yet dependency %s was marked observed", ch.ID, d.String())
			}
		}
		return
	}
	t.Fatal("check untouched not found in the dependency model")
}
