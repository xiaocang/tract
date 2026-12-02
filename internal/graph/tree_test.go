package graph

import (
	"maps"
	"math"
	"strings"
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
	forests, _, err := buildTrees([]Input{fixture(false)}, ViewEvents)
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
	reversed, _, err := buildTrees([]Input{fixture(true)}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	if got := assertTree(t, reversed); !maps.Equal(got, widths) {
		t.Fatalf("recording order changed layout: %v then %v", widths, got)
	}
	both, _, err := buildTrees([]Input{fixture(false), fixture(false)}, ViewEvents)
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
	forests, _, err := buildTrees([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}}, ViewEvents)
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
	forests, scopes, err := buildTrees([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}}, ViewEvents)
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

func TestStackViewFoldsSharedCallersAndConservesWeights(t *testing.T) {
	line10, line12, line20, line22 := int64(10), int64(12), int64(20), int64(22)
	scope := testScope("s1",
		&checker.Event{
			ID: "mark", ParentID: "@root", Name: "mark", Kind: "emit", Seq: 2,
			Src: &checker.Source{
				File: "emit/a.go", Func: "EmitMark", Line: &line20,
				Stack: []checker.StackFrame{
					{File: "app/handle_a.go", Func: "Handle", Line: &line20},
					{File: "app/serve.go", Func: "Serve", Line: &line10},
				},
			},
		},
		&checker.Event{ID: "follow", ParentID: "mark", Name: "follow", Kind: "emit", Seq: 3},
		&checker.Event{
			ID: "other-mark", ParentID: "@root", Name: "other-mark", Kind: "emit", Seq: 4,
			Src: &checker.Source{
				File: "emit/b.go", Func: "EmitOther", Line: &line22,
				Stack: []checker.StackFrame{
					{File: "app/handle_b.go", Func: "Handle", Line: &line22},
					{File: "app/serve.go", Func: "Serve", Line: &line12},
				},
			},
		},
		&checker.Event{ID: "legacy", ParentID: "@root", Name: "legacy", Kind: "emit", Seq: 5},
	)
	input := Input{Path: "fixture", Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}

	forests, _, err := buildTrees([]Input{input}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	root := forests[0][0]
	mark := root.children[0]
	if root.name != "run" || root.weight != 1 || len(root.children) != 3 || mark.name != "mark" ||
		mark.weight != 1.0/3 || len(mark.children) != 1 || mark.children[0].name != "follow" {
		t.Fatalf("event lineage changed: root=%s weight=%v mark=%s weight=%v", root.name, root.weight, mark.name, mark.weight)
	}

	svg, err := Render([]Input{input, input}, ViewStack)
	if err != nil {
		t.Fatal(err)
	}
	model := readGraphModel(t, svg)
	if len(model.Files) != 2 || len(model.Frames) != 10 {
		t.Fatalf("want two forests of five call frames, got %d files and %d frames", len(model.Files), len(model.Frames))
	}
	for i, file := range model.Files {
		if len(file.Scopes) != 1 || len(file.Scopes[0].Events) != 5 || len(file.Roots) != 1 {
			t.Fatalf("file %d lost its roots or timeline records: %+v", i, file)
		}
		serve := model.Frames[file.Roots[0]]
		if serve.File != i || serve.Name != "Serve" || serve.Parent != -1 || len(serve.Refs) != 2 || len(serve.Children) != 2 {
			t.Fatalf("file %d has invalid shared root: %+v", i, serve)
		}
		if serve.Refs[0].Caller != 2 || serve.Refs[0].Line != 10 || serve.Refs[1].Line != 12 {
			t.Fatalf("shared caller lost observed lines: %+v", serve.Refs)
		}
		for j, childID := range serve.Children {
			handle := model.Frames[childID]
			wantFile := []string{"app/handle_a.go", "app/handle_b.go"}[j]
			if handle.Name != "Handle" || handle.Location.File != wantFile || len(handle.Children) != 1 || len(handle.Refs) != 1 {
				t.Fatalf("wrong folded child for %s: %+v", wantFile, handle)
			}
			emit := model.Frames[handle.Children[0]]
			wantEvent := []int{1, 3}[j]
			if emit.Parent != childID || len(emit.Children) != 0 || len(emit.Refs) != 1 || emit.Refs[0].Event != wantEvent || emit.Refs[0].Self != 1 {
				t.Fatalf("wrong emit-site reference for event %d: %+v", wantEvent, emit)
			}
		}
	}
	for _, frame := range model.Frames {
		if frame.Synthetic != callFrame {
			t.Fatalf("stack view included a non-code frame: %+v", frame)
		}
		weight := func(id int) float64 {
			var sum float64
			for _, ref := range model.Frames[id].Refs {
				sum += ref.Weight
			}
			return sum
		}
		var own, childWeight, self float64
		for _, ref := range frame.Refs {
			own += ref.Weight
			self += ref.Self
		}
		for _, child := range frame.Children {
			childWeight += weight(child)
		}
		if own != childWeight+self {
			t.Fatalf("%s weight %v differs from child and self weight %v", frame.Name, own, childWeight+self)
		}
	}
	for _, want := range []string{">Serve@app/serve.go<", ">Handle@app/handle_a.go:20<", ">EmitMark@emit/a.go:20<"} {
		if !strings.Contains(string(svg), want) {
			t.Errorf("static SVG missing %s", want)
		}
	}
	if strings.Contains(string(svg), ">Serve@app/serve.go:") {
		t.Error("static label shows a line for mixed caller locations")
	}
}

func TestStackViewFoldsCallersAndEmitSitesAtTheSameDepth(t *testing.T) {
	line1, line2 := int64(1), int64(2)
	root := &checker.Event{
		ID: "s1", Name: "run", Kind: "scope", Seq: 1,
		Src: &checker.Source{
			File: "root.go", Func: "Start", Line: &line1,
			Stack: []checker.StackFrame{
				{File: "rec.go", Func: "Recurse", Line: &line2},
				{File: "rec.go", Func: "Recurse", Line: &line1},
			},
		},
	}
	orphan := &checker.Event{
		ID: "orphan", ParentID: "missing", Name: "detached", Kind: "emit", Seq: 2,
		Src: &checker.Source{
			File: "det.go", Func: "DetEmit",
			Stack: []checker.StackFrame{{File: "root.go", Func: "Start"}, {File: "rec.go", Func: "Recurse", Line: &line2}, {File: "rec.go", Func: "Recurse", Line: &line1}},
		},
	}
	scope := &checker.Subtree{ScopeID: "s1", Root: root, Events: []*checker.Event{root, orphan}, Close: &checker.Close{Complete: true}}
	forests, _, err := buildTrees([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}}, ViewStack)
	if err != nil {
		t.Fatal(err)
	}
	if len(forests[0]) != 1 {
		t.Fatalf("expected a common caller root across detached records, got %d", len(forests[0]))
	}
	top := forests[0][0]
	if top.name != "Recurse" || top.parent != nil || top.line != 1 || len(top.children) != 1 {
		t.Fatalf("unexpected outer caller: %+v", top)
	}
	inner := top.children[0]
	if inner.name != "Recurse" || inner.line != 2 || len(inner.children) != 1 {
		t.Fatalf("recursive caller collapsed: %+v", inner)
	}
	start := inner.children[0]
	if start.name != "Start" || start.weight != 2 || start.self != 1 || start.line != 0 || len(start.children) != 1 {
		t.Fatalf("Start should represent both an emit site and a caller: %+v", start)
	}
	if detached := start.children[0]; detached.name != "DetEmit" || detached.unresolved || detached.self != 1 {
		t.Fatalf("event lineage changed the detached event's call path: %+v", detached)
	}
	if _, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}}}}, View("bogus")); err == nil {
		t.Fatal("expected error for unknown graph view")
	}
}

func TestRenderEmbedsBothEventsAndStackViews(t *testing.T) {
	line := int64(10)
	scope := testScope("s1",
		&checker.Event{
			ID: "mark", ParentID: "@root", Name: "mark", Kind: "emit", Seq: 2,
			Src: &checker.Source{
				File: "emit.go", Func: "Emit", Line: &line,
				Stack: []checker.StackFrame{{File: "caller.go", Func: "Outer", Line: &line}},
			},
		},
	)
	input := Input{Path: "fixture", Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}

	evSVG, err := Render([]Input{input}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(evSVG), `id="controls-view-mode"`) || !strings.Contains(string(evSVG), `>View: Events<`) {
		t.Fatal("events SVG missing View: Events toggle control")
	}
	evModel := readGraphModel(t, evSVG)
	if evModel.View != ViewEvents || len(evModel.AltFrames) == 0 || len(evModel.Files[0].AltRoots) == 0 {
		t.Fatalf("events SVG missing embedded stack view: view=%q altFrames=%d altRoots=%d", evModel.View, len(evModel.AltFrames), len(evModel.Files[0].AltRoots))
	}
	foundCallerInAlt := false
	for _, f := range evModel.AltFrames {
		if f.Synthetic == callFrame && f.Name == "Outer" {
			foundCallerInAlt = true
		}
	}
	if !foundCallerInAlt {
		t.Fatal("events SVG altFrames missing caller frame Outer")
	}

	stSVG, err := Render([]Input{input}, ViewStack)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stSVG), `>View: Stack<`) {
		t.Fatal("stack SVG missing View: Stack toggle control")
	}
	stModel := readGraphModel(t, stSVG)
	if stModel.View != ViewStack || len(stModel.AltFrames) == 0 {
		t.Fatalf("stack SVG missing embedded events view: view=%q altFrames=%d", stModel.View, len(stModel.AltFrames))
	}
	for _, f := range stModel.AltFrames {
		if f.Synthetic == callFrame {
			t.Fatalf("stack SVG altFrames (events view) unexpectedly contains code frame %q", f.Name)
		}
	}
}

func TestStackLabelFitsFunctionAndPathIndependently(t *testing.T) {
	for _, tc := range []struct {
		funcName string
		file     string
		limit    int
		want     string
	}{
		{"模块.run", "app/é.lua", 32, "模块.run@app/é.lua:123"},
		{"模块.run", "app/é.lua", 19, "模块.run@…p/é.lua:123"},
		{"模块.run", "app/é.lua", 10, "…run@…:123"},
		{"module.handler.run", "a.lua", 19, "…dler.run@a.lua:123"},
		{"run", "app/é.lua", 3, "…@…"},
		{"run", "app/é.lua", 2, ""},
		{"", "app/é.lua", 10, "…é.lua:123"},
		{"run", "", 64, "run · line 123"},
	} {
		node := &flameNode{synthetic: callFrame, name: tc.funcName, line: 123, location: signatureKey{Func: tc.funcName, File: tc.file}}
		if got := overviewLabel(node, 0, tc.limit); got != tc.want {
			t.Errorf("%q in %q with limit %d: label = %q, want %q", tc.funcName, tc.file, tc.limit, got, tc.want)
		}
	}
}
