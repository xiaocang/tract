package analysis

import (
	"strings"
	"testing"
)

// Structural invariants for the whole model. Each review round found a different
// way for a dependency to be well-formed-looking but wrong, so this asserts the
// shape once for every contract we ship instead of one case at a time.
func TestDependenciesAreWellFormed(t *testing.T) {
	for _, path := range contractFiles(t) {
		c, err := LoadContractFile(path, siblingDialectDir(path))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		deps, err := AnalyzeContract(c)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, cd := range deps.Checks {
			for _, d := range cd.Deps {
				switch d.Kind {
				case DepEvent, DepField, DepFact, DepOrdering:
					if strings.TrimSpace(d.Event) == "" {
						t.Errorf("%s: check %q has a %s dependency with no event", path, cd.ID, d.Kind)
					}
				case DepPredicate:
					if strings.TrimSpace(d.Name) == "" {
						t.Errorf("%s: check %q has a predicate dependency with no name", path, cd.ID)
					}
				case DepUnresolved:
					if len(d.Path) == 0 || strings.TrimSpace(strings.Join(d.Path, ".")) == "" {
						t.Errorf("%s: check %q has an unresolved dependency with no path", path, cd.ID)
					}
					if d.Ambiguity == "" {
						t.Errorf("%s: check %q has an unresolved dependency with no explanation", path, cd.ID)
					}
				}
			}
		}
		// The reverse index is keyed by event name; an empty key means something
		// without an event was filed as one.
		for name, ids := range deps.ByEvent {
			if strings.TrimSpace(name) == "" {
				t.Errorf("%s: reverse index has an empty event key, grouping %v", path, ids)
			}
			if len(ids) == 0 {
				t.Errorf("%s: reverse index entry %q lists no checks", path, name)
			}
		}
	}
}

// precedes compares sequence numbers, so it must ask for ordering evidence and
// not merely for the two events to exist.
func TestPrecedesEmitsOrderingDependency(t *testing.T) {
	c := load(t, "testdata/precedes.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	cd := deps.Checks[0]
	if cd.Prim != "precedes" {
		t.Fatalf("prim = %q", cd.Prim)
	}
	ordering := 0
	for _, d := range cd.Deps {
		if d.Kind == DepOrdering {
			ordering++
		}
	}
	if ordering != 2 {
		t.Fatalf("expected an ordering dependency per operand, got %d in %v", ordering, cd.Deps)
	}
}

// failed(x) expands to any(x, it.err != null): the whole error object is read, so
// the dependency cannot look identical to exists(x).
func TestFailedExpressionNeedsTheErrorObject(t *testing.T) {
	c := load(t, "testdata/failed-expr.tract.yaml")
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, cd := range deps.Checks {
		for _, d := range cd.Deps {
			if d.Event == "request" && d.ErrObject {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("failed(request) reported no error-object dependency: %v", deps.Checks[0].Deps)
	}
}
