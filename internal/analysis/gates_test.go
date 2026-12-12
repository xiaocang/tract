package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/dialect"
)

// Gate A: every event name a real run referenced must already be in the static
// dependency set.
//
// It is a strict-superset claim, not an equality claim: the static set may name
// events this run happened not to use.
func TestGateA_RuntimeRefsSubsetOfStatic(t *testing.T) {
	cases := []struct{ contract, evidence string }{
		{"../../examples/order.tract.yaml", "../../examples/order-all.jsonl"},
		{"../../examples/self-check.tract.yaml", "../../examples/self-check-all.jsonl"},
		{"../../examples/self-check.tract.yaml", "../../examples/self-check-pass-only.jsonl"},
		{"../../examples/hello/hello.tract.yaml", "../../examples/hello/pass.jsonl"},
	}
	legacyCovered := 0
	for _, tc := range cases {
		c, err := checker.LoadContract(tc.contract)
		if err != nil {
			t.Fatalf("%s: %v", tc.contract, err)
		}
		ev, err := checker.LoadEvidence(tc.evidence)
		if err != nil {
			t.Fatalf("%s: %v", tc.evidence, err)
		}
		static, err := checker.ReferencedEvents(c, ev.Subtrees)
		if err != nil {
			t.Fatal(err)
		}
		report, err := checker.Check(c, ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range report.Rules {
			for _, sc := range v.Scopes {
				for _, ref := range sc.Events {
					if !static[ref.Name] {
						t.Errorf("%s: runtime referenced %q but the static set does not contain it",
							tc.contract, ref.Name)
					}
				}
			}
		}
		// Tooth: without evidence the set must differ for at least one fixture,
		// otherwise this gate is guarding an empty class of contracts.
		withoutEvidence, err := checker.ReferencedEvents(c, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(withoutEvidence) != len(static) {
			legacyCovered++
		}
	}
	if legacyCovered == 0 {
		t.Fatal("no fixture exercises the bare-path class: the runtime-subset gate proves nothing")
	}
}

// Gate B: an incomplete dependency list must change shape, not just get shorter.
//
// Positive: a contract with a bare path reports it under Unresolved.
// Negative: a contract with no bare path reports an empty Unresolved *while*
// still listing field dependencies, so a stub that always returns nothing fails
// the positive case and cannot pass by being empty.
//
// The evidence-aware half of this gate ("a bare path that does resolve is not
// listed as unresolved") belongs to the CLI layer: the static model never sees
// evidence, so it cannot answer that question at all.
func TestGateB_UnresolvedShape(t *testing.T) {
	bare := load(t, "testdata/bare-path.tract.yaml")
	bareDeps, err := AnalyzeContract(bare)
	if err != nil {
		t.Fatal(err)
	}
	if len(bareDeps.Unresolved) == 0 {
		t.Fatal("positive case: bare path contract reported no unresolved paths")
	}

	fields := load(t, "../../examples/order.tract.yaml")
	fieldDeps, err := AnalyzeContract(fields)
	if err != nil {
		t.Fatal(err)
	}
	if len(fieldDeps.Unresolved) != 0 {
		t.Fatalf("negative case: contract without bare paths reported %v", fieldDeps.Unresolved)
	}
	// The negative case must be non-empty in a different dimension, otherwise an
	// empty-everything implementation would pass it.
	hasField := false
	for _, cd := range fieldDeps.Checks {
		for _, d := range cd.Deps {
			if d.Kind == DepField {
				hasField = true
			}
		}
	}
	if !hasField {
		t.Fatal("negative case has no field dependencies: emptiness proves nothing")
	}
}

// Gate C: every field path the contract declares has an entry in the model.
//
// This is static completeness only. It says nothing about whether the path
// resolves in any particular evidence — that is a runtime question, answered by
// the verdict and (from P1-2 on) by diagnostics.
func TestGateC_FieldPathsComplete(t *testing.T) {
	for _, path := range contractFiles(t) {
		// Load the way the CLI does, so dialect-sugar contracts are covered too:
		// skipping them would quietly shrink the gate's scope.
		c, err := loadWithDialect(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		deps, err := AnalyzeContract(c)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		have := map[string]bool{}
		for _, cd := range deps.Checks {
			for _, d := range cd.Deps {
				if d.Kind == DepField || d.Kind == DepFact {
					have[d.Event+"\x00"+strings.Join(d.Path, ".")] = true
				}
			}
		}
		// What the contract declares, read through the same narrow API the model
		// is built from, so the comparison is not circular with AnalyzeContract.
		for _, want := range declaredFieldPaths(t, c) {
			if !have[want] {
				t.Errorf("%s: field path %q declared but missing from the dependency model", path, want)
			}
		}
	}
}

// TestAmbiguousPrefixNeedsEvidence is the Q2 fixture: one contract, two evidence
// files, and the event-name attribution flips between them. That is why
// Dependency.Ambiguity is a first-class output rather than an error path.
func TestAmbiguousPrefixNeedsEvidence(t *testing.T) {
	c := load(t, "testdata/ambiguous-prefix.tract.yaml")
	short, err := checker.LoadEvidence("testdata/ambiguous-prefix-short.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	long, err := checker.LoadEvidence("testdata/ambiguous-prefix-long.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	shortRefs, err := checker.ReferencedEvents(c, short.Subtrees)
	if err != nil {
		t.Fatal(err)
	}
	longRefs, err := checker.ReferencedEvents(c, long.Subtrees)
	if err != nil {
		t.Fatal(err)
	}
	if !shortRefs["cache.a"] || shortRefs["cache.a.b"] {
		t.Errorf("with only cache.a present, expected attribution to cache.a; got %v", shortRefs)
	}
	if !longRefs["cache.a.b"] {
		t.Errorf("with cache.a.b present, expected attribution to cache.a.b; got %v", longRefs)
	}
	// And the static model, which has no evidence, reports it instead of guessing.
	deps, err := AnalyzeContract(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps.Unresolved) == 0 {
		t.Fatal("static model guessed an attribution instead of reporting the ambiguity")
	}
}

// siblingDialectDir reports a directory next to the contract that holds dialect
// YAML, or "" when there is none. The examples use both "local" and "dialects",
// so the check looks for any sibling directory containing YAML rather than
// hard-coding one name.
func siblingDialectDir(path string) string {
	// Dialect directories sit either next to the contract or one level up
	// (examples/self-check/contracts/*.yaml with examples/self-check/dialects/).
	for _, base := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path))} {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			// Only directory named for dialects: a sibling "contracts" directory
			// also holds YAML and would be misread as a dialect set.
			name := strings.ToLower(e.Name())
			if !strings.Contains(name, "dialect") && name != "local" {
				continue
			}
			dir := filepath.Join(base, e.Name())
			files, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, f := range files {
				if !f.IsDir() && (strings.HasSuffix(f.Name(), ".yaml") || strings.HasSuffix(f.Name(), ".yml")) {
					return dir
				}
			}
		}
	}
	return ""
}

func declaredFieldPaths(t *testing.T, c *checker.Contract) []string {
	t.Helper()
	var out []string
	add := func(event, path string) {
		if event == "" || path == "" {
			return
		}
		out = append(out, event+"\x00"+path)
	}
	for _, r := range c.Rules {
		for _, dep := range mustExprDeps(t, c, r.When) {
			if dep.Kind == checker.ExprDepField || dep.Kind == checker.ExprDepFact {
				add(dep.Event, strings.Join(dep.Path, "."))
			}
		}
	}
	for _, inv := range c.Invariants {
		for _, expr := range []string{inv.When, inv.Assert} {
			for _, dep := range mustExprDeps(t, c, expr) {
				if dep.Kind == checker.ExprDepField || dep.Kind == checker.ExprDepFact {
					add(dep.Event, strings.Join(dep.Path, "."))
				}
			}
		}
	}
	// A predicate's own field reads must reach the model too, because a check
	// that references the predicate depends on them transitively.
	for _, src := range c.Predicates {
		for _, dep := range mustExprDeps(t, c, src) {
			if dep.Kind == checker.ExprDepField || dep.Kind == checker.ExprDepFact {
				add(dep.Event, strings.Join(dep.Path, "."))
			}
		}
	}
	for _, f := range c.Facts {
		add(f.From, f.Path)
	}
	return out
}

func mustExprDeps(t *testing.T, c *checker.Contract, expr string) []checker.ExprDep {
	t.Helper()
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	deps, err := checker.ExprDeps(expr, c.Facts, c.Predicates)
	if err != nil {
		t.Fatalf("ExprDeps(%q): %v", expr, err)
	}
	return deps
}

func contractFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, root := range []string{"../../examples", "testdata"} {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, ".tract.yaml") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if len(files) == 0 {
		t.Fatal("no contracts found: the gate would pass vacuously")
	}
	return files
}

// loadWithDialect expands dialect sugar before parsing, matching what
// `tract check` does. Without this a sugar contract fails to parse and would
// have to be skipped, which would silently narrow gate C.
func loadWithDialect(path string) (*checker.Contract, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	needs, err := dialect.HasDialectMeta(data)
	if err != nil {
		return nil, err
	}
	if !needs {
		return checker.ParseContract(data)
	}
	// A contract may name a dialect that ships next to it (the CLI's
	// --dialect-dir). Look for a sibling "local" directory and load it, so the
	// gate covers those contracts instead of skipping them.
	set, err := dialect.Load(siblingDialectDir(path))
	if err != nil {
		return nil, err
	}
	expanded, lines, err := checker.ExpandInvariantGroups(data)
	if err != nil {
		return nil, err
	}
	result, err := dialect.Desugar(expanded, set)
	if err != nil {
		return nil, checker.RemapContractLines(err, lines)
	}
	return checker.ParseContract(result.Data)
}
