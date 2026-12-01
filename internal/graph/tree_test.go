package graph

import (
	"maps"
	"math"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func testScope(id string, specs ...*checker.Event) *checker.Subtree {
	root := &checker.Event{ID: id, ScopeID: id, Seq: 0, Name: "run", Kind: "scope"}
	for _, e := range specs {
		if e.ParentID == "@root" {
			e.ParentID = id
		}
		e.ScopeID = id
	}
	return &checker.Subtree{ScopeID: id, Root: root, Events: append([]*checker.Event{root}, specs...), Close: &checker.Close{Complete: true}}
}

func TestTrieMergesSharedPrefixesAndPreservesWeights(t *testing.T) {
	fixture := func(reverse bool) Input {
		mk := func(id string, events ...*checker.Event) *checker.Subtree { return testScope(id, events...) }
		three := []*checker.Event{
			{ID: "3m", ParentID: "@root", Seq: 1, Name: "mark", Kind: "emit"},
			{ID: "3a", ParentID: "3m", Seq: 3, Name: "a", Kind: "emit"},
			{ID: "3b", ParentID: "3m", Seq: 2, Name: "b", Kind: "emit"},
			{ID: "3c", ParentID: "3m", Seq: 4, Name: "a", Kind: "emit"},
		}
		if reverse {
			three = []*checker.Event{three[3], three[2], three[1], three[0]}
		}
		return Input{Path: "fixture", Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{
			mk("1", &checker.Event{ID: "1m", ParentID: "@root", Seq: 1, Name: "mark", Kind: "emit"}, &checker.Event{ID: "1a", ParentID: "1m", Seq: 2, Name: "a", Kind: "emit"}),
			mk("2", &checker.Event{ID: "2m", ParentID: "@root", Seq: 1, Name: "mark", Kind: "emit"}, &checker.Event{ID: "2a", ParentID: "2m", Seq: 2, Name: "a", Kind: "emit"}),
			mk("3", three...),
			mk("4", &checker.Event{ID: "4m", ParentID: "@root", Seq: 1, Name: "mark", Kind: "emit"}),
		}}}
	}
	assertTree := func(t *testing.T, forests [][]*flameNode) map[string]float64 {
		t.Helper()
		root := forests[0][0]
		if root.weight != 4 || len(root.scopes) != 4 {
			t.Fatalf("root: weight=%v scopes=%d", root.weight, len(root.scopes))
		}
		mark := root.children[0]
		if mark.name != "mark" || mark.weight != 4 || mark.self != 1 {
			t.Fatalf("mark: %+v", mark)
		}
		var a, b *flameNode
		for _, n := range mark.children {
			if n.name == "a" {
				a = n
			}
			if n.name == "b" {
				b = n
			}
		}
		if a == nil || b == nil || math.Abs(a.weight-8.0/3) > 1e-9 || a.events != 4 || len(a.scopes) != 3 {
			t.Fatalf("a: %+v", a)
		}
		if math.Abs(b.weight-1.0/3) > 1e-9 {
			t.Fatalf("b weight=%v", b.weight)
		}
		sortForest(forests[0])
		geometry := layoutForest(forests[0], 4, 0)
		widths := map[string]float64{}
		for _, g := range geometry {
			widths[g.node.name] = g.width
		}
		return widths
	}
	forests, _, err := buildTrees([]Input{fixture(false)})
	if err != nil {
		t.Fatal(err)
	}
	widths := assertTree(t, forests)
	if math.Abs(widths["a"]-976*2.0/3) > 1e-9 || math.Abs(widths["b"]-976.0/12) > 1e-9 {
		t.Fatalf("unexpected child widths: %v", widths)
	}
	if math.Abs(widths["mark"]-widths["a"]-widths["b"]-976.0/4) > 1e-9 {
		t.Fatalf("missing self interval: %v", widths)
	}
	reversed, _, err := buildTrees([]Input{fixture(true)})
	if err != nil {
		t.Fatal(err)
	}
	if got := assertTree(t, reversed); !maps.Equal(got, widths) {
		t.Fatalf("recording order changed layout: %v then %v", widths, got)
	}
	both, _, err := buildTrees([]Input{fixture(false), fixture(false)})
	if err != nil {
		t.Fatal(err)
	}
	for fileIndex, fileForests := range both {
		if len(fileForests) != 1 || fileForests[0].weight != 4 || len(fileForests[0].scopes) != 4 {
			t.Fatalf("file %d root aggregated across files: %+v", fileIndex, fileForests)
		}
	}
}

func TestNormalizeCutsCyclesAndMarksDetachedComponents(t *testing.T) {
	a := &checker.Event{ID: "a", Seq: 1, Name: "a", ParentID: "b"}
	b := &checker.Event{ID: "b", Seq: 2, Name: "b", ParentID: "a"}
	c := &checker.Event{ID: "c", Seq: 3, Name: "c", ParentID: "b"}
	s := &checker.Subtree{Root: &checker.Event{ID: "r", Name: "run"}, Events: []*checker.Event{c, b, a}}
	o := normalizeScope(s)
	ci := -1
	for i, event := range o.events {
		if event.ID == "c" {
			ci = i
		}
	}
	if ci < 0 || o.parents[ci] < 0 {
		t.Fatal("descendant unexpectedly detached")
	}
	cut := 0
	for i, p := range o.parents {
		if p < 0 && i != o.root {
			if o.events[i].ID == "a" {
				cut++
			}
		}
	}
	if cut != 1 {
		t.Fatalf("earliest cycle member was not cut: parents=%v", o.parents)
	}
	for i, e := range o.events {
		if e.ID == "a" || e.ID == "b" || e.ID == "c" {
			if !o.unresolved[i] {
				t.Fatalf("%s not unresolved", e.ID)
			}
		}
	}
}

func TestNormalizeIncludesExplicitRootAndIgnoresCrossScopeParent(t *testing.T) {
	root := &checker.Event{ID: "r", Name: "run", Kind: "scope"}
	child := &checker.Event{ID: "c", ParentID: "other", Name: "child"}
	o := normalizeScope(&checker.Subtree{Root: root, Events: []*checker.Event{child}})
	if o.root < 0 || len(o.events) != 2 {
		t.Fatalf("root not included: %+v", o)
	}
	ci := -1
	for i, e := range o.events {
		if e.ID == "c" {
			ci = i
		}
	}
	if ci < 0 || o.parents[ci] != -1 || !o.unresolved[ci] {
		t.Fatalf("external parent not detached: %+v", o)
	}
}

func TestSyntheticUnresolvedDoesNotMergeWithRealName(t *testing.T) {
	scope := testScope("s", &checker.Event{ID: "real", ParentID: "@root", Name: "(unresolved)", Kind: "emit", Seq: 1}, &checker.Event{ID: "orphan", ParentID: "missing", Name: "child", Kind: "emit", Seq: 2})
	forests, _, err := buildTrees([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}})
	if err != nil {
		t.Fatal(err)
	}
	root := forests[0][0]
	if len(root.children) != 2 {
		t.Fatalf("children=%+v", root.children)
	}
	var real, synthetic bool
	for _, node := range root.children {
		if node.synthetic == "unresolved" {
			synthetic = true
		}
		if node.name == "(unresolved)" && node.synthetic == "" {
			real = true
		}
	}
	if !real || !synthetic {
		t.Fatalf("real=%t synthetic=%t", real, synthetic)
	}
}

func TestRootlessScopeEventsRemainResolvableAndWeighted(t *testing.T) {
	head := &checker.Event{ID: "head", ParentID: "missing", Name: "head", Seq: 1}
	child := &checker.Event{ID: "child", ParentID: "head", Name: "child", Seq: 2}
	scope := &checker.Subtree{ScopeID: "rootless", Events: []*checker.Event{child, head}, Close: &checker.Close{Complete: true}}
	forests, scopes, err := buildTrees([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}})
	if err != nil {
		t.Fatal(err)
	}
	root := forests[0][0]
	if root.synthetic != "rootless" || root.weight != 1 || root.refs[0].event != -1 {
		t.Fatalf("rootless synthetic root = %+v", root)
	}
	unresolved := root.children[0]
	if unresolved.synthetic != "unresolved" || unresolved.weight != 1 {
		t.Fatalf("unresolved frame = %+v", unresolved)
	}
	if len(scopes[0]) != 1 || scopes[0][0].occurrence.root != -1 {
		t.Fatalf("normalized scope = %+v", scopes[0])
	}
}
