package checker

import (
	"encoding/json"
	"strings"
	"testing"
)

// These cover the four holes found in review: a read that merges two occurrences
// with different outcomes, a read of an absent event, a bound read that lost its
// event, and a read attributed to the wrong check. The first two live here; the
// other two need the dependency model and live in internal/analysis.

func probeRepoT(t *testing.T, contract, evidence string, opts Options) *Report {
	t.Helper()
	rep, err := CheckWithOptions(mustParse(t, contract), mustEvidence(t, expandMeta("${META}"+evidence)), opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// An event can appear more than once and the key can be there in one occurrence
// and not in another. Merging them would report the read as failed or succeeded
// depending on which came first.
func TestProbeKeepsBothOutcomesOfOneField(t *testing.T) {
	const c = `
spec: tract/0.1
scope: work
rules:
  - id: r
    when: "any(req, it.data.ready)"
    requires: [done]
`
	const body = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r1","trace_id":"ta","scope_id":"a","seq":2,"name":"req","kind":"emit","data":{"other":1},"parent_id":"a"}
{"type":"event","id":"r2","trace_id":"ta","scope_id":"a","seq":3,"name":"req","kind":"emit","data":{"ready":true},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":4,"name":"done","kind":"emit","parent_id":"a"}
`
	rep := probeRepoT(t, c, body, Options{ObserveDeps: true})
	var sawFound, sawMissing bool
	for _, r := range rep.Observed {
		if r.Event == "req" && len(r.Path) == 1 && r.Path[0] == "ready" {
			if r.Found {
				sawFound = true
			} else {
				sawMissing = true
			}
		}
	}
	if !sawFound || !sawMissing {
		t.Fatalf("one field read in two occurrences must be recorded twice, one per outcome; found=%v missing=%v in %+v",
			sawFound, sawMissing, rep.Observed)
	}
}

func TestProbeKeepsDataAndErrorPathsDistinct(t *testing.T) {
	sink := &probeSink{}
	sink.add(ObservedRead{Kind: ReadField, Event: "req", Path: []string{"code"}, Err: true})
	sink.add(ObservedRead{Kind: ReadField, Event: "req", Path: []string{"err", "code"}})
	if len(sink.observed()) != 2 {
		t.Fatalf("distinct error and data reads collapsed: %+v", sink.observed())
	}
}

// A field read on an event that never appeared is still a read: the rule did look.
// Recording nothing made an INSUF verdict show an empty observed set.
func TestProbeRecordsReadOfAbsentEvent(t *testing.T) {
	const c = `
spec: tract/0.1
scope: work
rules:
  - id: r
    when: "field(req, status) == 'ok'"
    requires: [done]
`
	const body = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":2,"name":"done","kind":"emit","parent_id":"a"}
`
	rep := probeRepoT(t, c, body, Options{ObserveDeps: true})
	for _, r := range rep.Observed {
		if r.Event == "req" && len(r.Path) == 1 && r.Path[0] == "status" && !r.Found {
			return
		}
	}
	t.Fatalf("a read of a missing event was not recorded: %+v", rep.Observed)
}

// A read inside any(...) must name the occurrence's event. With an empty event it
// could not be attributed, and every dependency decided inside a predicate stayed
// static.
func TestProbeAttributesBoundReadsToTheirEvent(t *testing.T) {
	const c = `
spec: tract/0.1
scope: work
rules:
  - id: r
    when: "any(req, it.data.ready)"
    requires: [done]
`
	const body = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"r1","trace_id":"ta","scope_id":"a","seq":2,"name":"req","kind":"emit","data":{"ready":true},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":3,"name":"done","kind":"emit","parent_id":"a"}
`
	rep := probeRepoT(t, c, body, Options{ObserveDeps: true})
	for _, r := range rep.Observed {
		if r.Event == "" && len(r.Path) > 0 && r.Path[0] == "it" {
			t.Fatalf("a bound read kept the raw `it...` path instead of its event: %+v", r)
		}
	}
	var attributed bool
	for _, r := range rep.Observed {
		if r.Event == "req" && len(r.Path) == 1 && r.Path[0] == "ready" && r.Found {
			attributed = true
		}
	}
	if !attributed {
		t.Fatalf("the bound read was not attributed to event req: %+v", rep.Observed)
	}
}

// Every read names the check that made it; without that, marking is per contract
// and a check that never read a value would be told it did.
func TestProbeRecordsTheCheckThatRead(t *testing.T) {
	rep := probeRepoT(t, `
spec: tract/0.1
scope: work
rules:
  - id: one
    when: "field(a.b, k) == 1"
    requires: [done]
  - id: two
    when: "field(c.d, k) == 1"
    requires: [done]
`, `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"ab","trace_id":"ta","scope_id":"a","seq":2,"name":"a.b","kind":"emit","data":{"k":2},"parent_id":"a"}
{"type":"event","id":"cd","trace_id":"ta","scope_id":"a","seq":3,"name":"c.d","kind":"emit","data":{"k":2},"parent_id":"a"}
{"type":"event","id":"d1","trace_id":"ta","scope_id":"a","seq":4,"name":"done","kind":"emit","parent_id":"a"}
`, Options{ObserveDeps: true})
	seen := map[string]bool{}
	for _, r := range rep.Observed {
		seen[r.Check] = true
	}
	if !seen["one"] || !seen["two"] {
		t.Fatalf("each check must own its reads; saw %v in %+v", seen, rep.Observed)
	}
}

// A value read and an access are different facts, so the JSON must keep them
// apart without relying on wording: kind says which one it is, and a probe that
// is off leaves no trace at all.
func TestProbeSerialisesKindAndStaysAbsentWhenOff(t *testing.T) {
	const c = `
spec: tract/0.1
scope: work
invariants:
  - id: i
    assert: "exists(job.paid) && field(job.paid, total) > 0"
`
	const body = `
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p1","trace_id":"ta","scope_id":"a","seq":2,"name":"job.paid","kind":"emit","data":{"total":5},"parent_id":"a"}
`
	on := probeRepoT(t, c, body, Options{ObserveDeps: true})
	raw, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Observed []map[string]any `json:"observed"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]bool{}
	for _, r := range decoded.Observed {
		if k, ok := r["kind"].(string); ok {
			kinds[k] = true
		}
	}
	if !kinds["event"] || !kinds["field"] {
		t.Fatalf("an existence question and a field read must be distinguishable in JSON; kinds=%v", kinds)
	}

	off := probeRepoT(t, c, body, Options{})
	rawOff, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawOff), "observed") {
		t.Fatalf("a probe that was not asked for left a trace: %s", rawOff)
	}
}
