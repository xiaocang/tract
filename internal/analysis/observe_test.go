package analysis

import (
	"encoding/json"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestObserveInMarksOnlyWhatWasRead(t *testing.T) {
	deps := []Dependency{
		{Kind: DepEvent, Event: "cache.lookup", Origin: OriginStatic},
		{Kind: DepEvent, Event: "cache.write", Origin: OriginStatic},
		{Kind: DepField, Event: "cache.lookup", Path: []string{"hit"}, Origin: OriginStatic},
		{Kind: DepField, Event: "cache.lookup", Path: []string{"rate"}, Origin: OriginStatic},
	}
	reads := []checker.ObservedRead{
		{Kind: checker.ReadField, Event: "cache.lookup", Path: []string{"hit"}, Found: true},
	}
	ObserveIn(deps, reads)

	want := map[string]Origin{
		"event:cache.lookup":                              OriginObserved,
		"event:cache.write":                               OriginStatic,
		fieldKey("cache.lookup", []string{"hit"}, false):  OriginObserved,
		fieldKey("cache.lookup", []string{"rate"}, false): OriginStatic,
	}
	for _, d := range deps {
		var k string
		if d.Kind == DepEvent {
			k = "event:" + d.Event
		} else {
			k = fieldKey(d.Event, d.Path, d.ErrObject)
		}
		if got := want[k]; got != d.Origin {
			t.Errorf("%s origin = %q, want %q", k, d.Origin, got)
		}
	}
}

// A run that read nothing must leave every dependency static: turning a whole
// scope "observed" because one read happened would make the field meaningless.
func TestObserveInWithoutReadsChangesNothing(t *testing.T) {
	deps := []Dependency{{Kind: DepEvent, Event: "a", Origin: OriginStatic}}
	ObserveIn(deps, nil)
	if deps[0].Origin != OriginStatic {
		t.Fatalf("origin became %q with no reads", deps[0].Origin)
	}
}

// The function must never invent or drop dependencies: it marks, nothing else.
func TestObserveInKeepsTheDependencySet(t *testing.T) {
	deps := []Dependency{{Kind: DepEvent, Event: "a", Origin: OriginStatic}}
	reads := []checker.ObservedRead{{Kind: checker.ReadField, Event: "zzz", Path: []string{"x"}}}
	ObserveIn(deps, reads)
	if len(deps) != 1 {
		t.Fatalf("dependency count changed to %d", len(deps))
	}
	if deps[0].Origin != OriginStatic {
		t.Fatalf("a read of an unrelated event marked %q as observed", deps[0].Event)
	}
}

// AnalyzeObserved must not add or drop dependencies: the static model is the
// contract's, and observation only relabels what the run used.
func TestAnalyzeObservedKeepsTheStaticSet(t *testing.T) {
	c, err := checker.ParseContract([]byte(`spec: tract/0.1
scope: work
facts:
  enabled: {from: input, path: ready}
invariants:
  - id: check
    assert: "field(probe, ok) == enabled"
`))
	if err != nil {
		t.Fatal(err)
	}
	static, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := AnalyzeObserved(c, []checker.ObservedRead{
		{Kind: checker.ReadField, Check: "check", Event: "probe", Path: []string{"ok"}, Found: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(observed.Checks) != len(static.Checks) || len(observed.Facts) != len(static.Facts) {
		t.Fatalf("shape changed: checks %d/%d facts %d/%d",
			len(observed.Checks), len(static.Checks), len(observed.Facts), len(static.Facts))
	}
	var marked, kept int
	for i, ch := range observed.Checks {
		for j, d := range ch.Deps {
			switch d.Origin {
			case OriginObserved:
				marked++
			case OriginStatic:
				kept++
			}
			if static.Checks[i].Deps[j].Kind != d.Kind {
				t.Fatalf("dependency %d of check %s changed kind", j, ch.ID)
			}
		}
	}
	if marked == 0 {
		t.Error("nothing was marked observed although probe.ok was read")
	}
	if kept == 0 {
		t.Error("every dependency became observed: a dependency the run did not read must stay static")
	}
}

// TestAnalyzeObservedChangesOnlyOrigin: m-FatFish's acceptance rule was that when
// the probe is on, exactly one field may move. Comparing the whole model with
// every Origin blanked is stronger than comparing counts: a changed event, path
// or predicate chain would also fail.
func TestAnalyzeObservedChangesOnlyOrigin(t *testing.T) {
	c, err := checker.ParseContract([]byte(`spec: tract/0.1
scope: work
facts:
  enabled: {from: input, path: ready}
predicates:
  gate: "enabled == true"
rules:
  - id: r
    when: gate
    requires: [done]
`))
	if err != nil {
		t.Fatal(err)
	}
	static, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := AnalyzeObserved(c, []checker.ObservedRead{
		{Kind: checker.ReadField, Check: "r", Event: "input", Path: []string{"ready"}, Found: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var strip func(any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, val := range x {
				if k == "Origin" {
					continue
				}
				out[k] = strip(val)
			}
			return out
		case []any:
			out := make([]any, len(x))
			for i, val := range x {
				out[i] = strip(val)
			}
			return out
		default:
			return v
		}
	}
	raw := func(d *ContractDeps) any {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return strip(v)
	}
	a, _ := json.Marshal(raw(static))
	b, _ := json.Marshal(raw(observed))
	if string(a) != string(b) {
		t.Fatalf("observation changed more than Origin\nstatic:   %s\nobserved: %s", a, b)
	}
	// And it must have changed something, or the test proves nothing.
	ab, _ := json.Marshal(static)
	bb, _ := json.Marshal(observed)
	if string(ab) == string(bb) {
		t.Fatal("nothing was marked observed, so the stripped comparison was vacuous")
	}
}
