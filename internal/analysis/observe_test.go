package analysis

import (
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
		{Event: "cache.lookup", Path: []string{"hit"}, Found: true},
	}
	ObserveIn(deps, reads)

	want := map[string]Origin{
		"event:cache.lookup":                       OriginObserved,
		"event:cache.write":                        OriginStatic,
		fieldKey("cache.lookup", []string{"hit"}):  OriginObserved,
		fieldKey("cache.lookup", []string{"rate"}): OriginStatic,
	}
	for _, d := range deps {
		var k string
		if d.Kind == DepEvent {
			k = "event:" + d.Event
		} else {
			k = fieldKey(d.Event, d.Path)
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
	reads := []checker.ObservedRead{{Event: "zzz", Path: []string{"x"}}}
	ObserveIn(deps, reads)
	if len(deps) != 1 {
		t.Fatalf("dependency count changed to %d", len(deps))
	}
	if deps[0].Origin != OriginStatic {
		t.Fatalf("a read of an unrelated event marked %q as observed", deps[0].Event)
	}
}
