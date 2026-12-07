package graph

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func sourceEvent(id, name, parent, file, fn string, line int64) *checker.Event {
	src := &checker.Source{File: file, Func: fn}
	if line > 0 {
		src.Line = &line
	}
	event := &checker.Event{ID: id, Name: name, Kind: "emit", ParentID: parent, Src: src}
	event.RawJSON = `{"type":"event","id":"` + id + `"}`
	return event
}

func scopeWith(events ...*checker.Event) *checker.Subtree {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 0}
	root.RawJSON = `{"type":"event","id":"root"}`
	all := append([]*checker.Event{root}, events...)
	for index, event := range events {
		event.Seq = int64(index + 1)
	}
	return &checker.Subtree{ScopeID: "s", Root: root, Events: all, Close: &checker.Close{Complete: true}}
}

func frameByName(model *graphModel, name string) *graphFrame {
	for index := range model.Frames {
		if model.Frames[index].Name == name {
			return &model.Frames[index]
		}
	}
	return nil
}

// flameNodeFor returns the node behind a model frame. The frame payload no
// longer carries counts the graph script recomputes, so aggregation rules are
// asserted on the node instead.
func flameNodeFor(t *testing.T, model *graphModel, match func(graphFrame) bool) *flameNode {
	t.Helper()
	for index := range model.Frames {
		if !match(model.Frames[index]) {
			continue
		}
		for node, id := range model.NodeIDs {
			if id == index {
				return node
			}
		}
		t.Fatalf("frame %q has no node", model.Frames[index].Name)
	}
	t.Fatal("frame missing")
	return nil
}

func TestFrameSignaturesAggregateByFuncAndFileIgnoringLine(t *testing.T) {
	events := []*checker.Event{
		sourceEvent("a", "store.incr", "root", "redis.go", "RedisStore.Incr", 10),
		sourceEvent("b", "store.incr", "root", "redis.go", "RedisStore.Incr", 44),
		sourceEvent("c", "store.incr", "root", "local.go", "LocalStore.Incr", 7),
		sourceEvent("d", "store.incr", "root", "local.go", "", 7),
		sourceEvent("e", "store.incr", "root", "", "", 0),
	}
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	model := readGraphModel(t, svg)
	frame := frameByName(&model, "store.incr")
	if frame == nil {
		t.Fatal("frame missing")
	}
	if len(frame.Refs) != 5 {
		t.Fatalf("fold key changed: refs=%d", len(frame.Refs))
	}
	// The frame payload no longer carries the signature distribution: the graph
	// script recomputes it from the per-reference sources. The aggregation rule
	// itself still decides what the script can show, so it is asserted on the
	// node that feeds both.
	node := newFlameNode("store.incr", "emit", "", nil)
	ten, fortyFour, seven := int64(10), int64(44), int64(7)
	node.recordSignature(&checker.Source{File: "redis.go", Func: "RedisStore.Incr", Line: &ten})
	node.recordSignature(&checker.Source{File: "redis.go", Func: "RedisStore.Incr", Line: &fortyFour})
	node.recordSignature(&checker.Source{File: "local.go", Func: "LocalStore.Incr", Line: &seven})
	node.recordSignature(&checker.Source{File: "local.go"})
	node.recordSignature(nil)

	list := node.signatureList()
	if len(list) != 2 {
		t.Fatalf("signatures=%+v", list)
	}
	redis := list[0]
	if redis.Key.Func != "RedisStore.Incr" || redis.Count != 2 {
		t.Fatalf("primary signature=%+v", redis)
	}
	if redis.Line != 0 || redis.Key.File != "redis.go" {
		t.Fatalf("two different lines in one (func, file) group should show only the file: %+v", redis)
	}
	local := list[1]
	if local.Key.Func != "LocalStore.Incr" || local.Line != 7 || local.Key.File != "local.go" {
		t.Fatalf("unique line lost: %+v", local)
	}
	if node.unannotated != 2 {
		t.Fatalf("unannotated=%d (a file-only event must not become a signature)", node.unannotated)
	}
}

func TestFrameSignaturesOrderByCountFirst(t *testing.T) {
	events := []*checker.Event{
		sourceEvent("a", "x", "root", "z.go", "zeta", 1),
		sourceEvent("b", "x", "root", "a.go", "alpha", 1),
		sourceEvent("c", "x", "root", "a.go", "alpha", 2),
	}
	model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	if frame := frameByName(model, "x"); frame == nil {
		t.Fatal("frame missing")
	}
	one, two := int64(1), int64(2)
	node := newFlameNode("x", "emit", "", nil)
	node.recordSignature(&checker.Source{File: "z.go", Func: "zeta", Line: &one})
	node.recordSignature(&checker.Source{File: "a.go", Func: "alpha", Line: &one})
	node.recordSignature(&checker.Source{File: "a.go", Func: "alpha", Line: &two})
	list := node.signatureList()
	if len(list) != 2 || list[0].Key.Func != "alpha" || list[0].Count != 2 {
		t.Fatalf("primary signature=%+v", list)
	}
}

func TestFrameSignaturesTieBreakIsDeterministic(t *testing.T) {
	for _, order := range [][]string{{"zeta", "alpha"}, {"alpha", "zeta"}} {
		events := make([]*checker.Event, 0, len(order))
		for index, fn := range order {
			events = append(events, sourceEvent(string(rune('a'+index)), "x", "root", fn+".go", fn, 1))
		}
		model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
		if err != nil {
			t.Fatal(err)
		}
		if frame := frameByName(model, "x"); frame == nil {
			t.Fatal("frame missing")
		}
		node := newFlameNode("x", "emit", "", nil)
		for _, fn := range order {
			line := int64(1)
			node.recordSignature(&checker.Source{File: fn + ".go", Func: fn, Line: &line})
		}
		list := node.signatureList()
		if len(list) != 2 || list[0].Key.Func != "alpha" || list[1].Key.Func != "zeta" {
			t.Fatalf("input order %v produced %+v", order, list)
		}
	}
}

func TestSyntheticNodesAreNotUnannotated(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope"}
	detached := &checker.Event{ID: "d", Name: "orphan", Kind: "emit", ParentID: "missing"}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, detached}, Close: &checker.Close{Complete: true}}
	model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	if frameByName(model, "(unresolved)") == nil {
		t.Fatal("unresolved frame missing")
	}
	unresolved := flameNodeFor(t, model, func(f graphFrame) bool { return f.Name == "(unresolved)" })
	if unresolved.unannotated != 0 {
		t.Fatalf("synthetic container counted as unannotated: %d", unresolved.unannotated)
	}
	if frameByName(model, "orphan") == nil {
		t.Fatal("orphan frame missing")
	}
	orphan := flameNodeFor(t, model, func(f graphFrame) bool { return f.Name == "orphan" })
	if orphan.unannotated != 1 {
		t.Fatalf("real child under a synthetic node must still count: %+v", orphan)
	}
}

func TestRenderUsesPerFileSourceOverlay(t *testing.T) {
	makeInput := func(path, file string) Input {
		return Input{
			Path:     path,
			Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith()}},
			Sources: map[SourceKey]*checker.Source{
				{ScopeID: "s", EventID: "root"}: {File: file, Func: "Run"},
			},
		}
	}
	svg, err := Render([]Input{makeInput("one.jsonl", "one/root.go"), makeInput("two.jsonl", "two/root.go")}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	model := readGraphModel(t, svg)
	for index, want := range []string{"one/root.go", "two/root.go"} {
		src := model.Files[index].Scopes[0].Events[0].Src
		if src == nil || src.File != want {
			t.Fatalf("file %d overlay = %+v, want %q", index, src, want)
		}
	}
}

func TestTimelineSeqComesFromInt64NotRawJSON(t *testing.T) {
	rootJSON := `{"type":"event","id":"s","data":{"seq":99},"seq":2,"name":"run","kind":"scope"}`
	root := &checker.Event{ID: "s", Name: "run", Kind: "scope", Seq: 2, RawJSON: rootJSON}
	big := &checker.Event{ID: "b", Name: "mark", Kind: "emit", ParentID: "s", Seq: 1 << 62, RawJSON: `{"type":"event","id":"b"}`}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, big}, Close: &checker.Close{Complete: true}}
	occ := normalizeScope(scope)
	details, err := buildTimeline(Input{}, scope, occ.events, occ.root, occ.parents, occ.unresolved, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if details.events[0].Seq != "2" {
		t.Fatalf("root seq = %q, want \"2\" (not the nested data.seq)", details.events[0].Seq)
	}
	if details.events[1].Seq != "4611686018427387904" {
		t.Fatalf("large seq = %q", details.events[1].Seq)
	}
	if !strings.Contains(details.events[0].JSON, `"data":{"seq":99}`) {
		t.Fatalf("raw JSON was rewritten: %s", details.events[0].JSON)
	}
}

func TestTimelineCarriesMergedSource(t *testing.T) {
	line := int64(20)
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope"}
	child := &checker.Event{ID: "c", Name: "mark", Kind: "emit", ParentID: "root", Src: &checker.Source{File: "native.go", Func: "Native"}}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, child}, Close: &checker.Close{Complete: true}}
	occ := normalizeScope(scope)
	overlay := map[SourceKey]*checker.Source{
		{ScopeID: "s", EventID: "c"}: {
			File:           "anchor.go",
			Func:           "Anchored",
			Stack:          []checker.StackFrame{{File: "caller.go", Func: "Call", Line: &line}},
			StackTruncated: true,
		},
	}
	details, err := buildTimeline(Input{Sources: overlay}, scope, occ.events, occ.root, occ.parents, occ.unresolved, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if details.events[occ.root].Src != nil {
		t.Fatalf("root had no overlay: %+v", details.events[occ.root].Src)
	}
	childIndex := -1
	for index, event := range occ.events {
		if event.ID == "c" {
			childIndex = index
		}
	}
	got := details.events[childIndex].Src
	if childIndex < 0 || got == nil || got.File != "anchor.go" || !got.StackTruncated || len(got.Stack) != 1 || got.Stack[0].Func != "Call" {
		t.Fatalf("overlay did not win with callers: %+v", got)
	}
	if child.Src.File != "native.go" {
		t.Fatal("overlay mutated checker.Event")
	}
}

func TestTimelineMarksContractProofAndAncestors(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	mid := &checker.Event{ID: "mid", ParentID: "root", Name: "step.mid", Kind: "emit", Seq: 2}
	target := &checker.Event{ID: "target", ParentID: "mid", Name: "step.done", Kind: "emit", Seq: 3}
	noise := &checker.Event{ID: "noise", ParentID: "root", Name: "step.noise", Kind: "emit", Seq: 4}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, mid, target, noise}, Close: &checker.Close{Complete: true}}
	contract := &checker.Contract{
		Spec:       checker.ContractSpec,
		Scope:      "run",
		Invariants: []checker.Invariant{{ID: "must_done", Requires: []string{"step.done"}}},
	}
	model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}, Contract: contract}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	events := model.Files[0].Scopes[0].Events
	wantProof := []bool{true, true, true, false}
	for i, want := range wantProof {
		got := events[i].Flags&8 != 0
		if got != want {
			t.Errorf("event[%d] proof flag = %t, want %t", i, got, want)
		}
	}
}

func TestStaticSVGDefaultsToEventLabels(t *testing.T) {
	events := []*checker.Event{sourceEvent("a", "rate_limit.apply", "root", "rate_limit.go", "(*RateLimiter).Allow", 84)}
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	text := string(svg)
	if !strings.Contains(text, "Label: Event") {
		t.Fatal("label toggle missing")
	}
	if !strings.Contains(text, ">rate_limit.apply<") && !strings.Contains(text, ">rate_limit.apply #") {
		t.Fatalf("static SVG is not in Event mode:\n%s", text)
	}
	if strings.Contains(text, "innerHTML") {
		t.Fatal("status box must be built with DOM APIs, not innerHTML")
	}
	if !strings.Contains(text, `id="status-source"`) || !strings.Contains(text, `class="status-line source-line"`) {
		t.Fatal("status box lost its fixed two-line slots")
	}
}

func TestLayoutConstantsStayConsistent(t *testing.T) {
	// The status box has to fit two lines above the overview divider.
	if statusTop+statusHeight > overviewTop-4 {
		t.Fatalf("status box %d..%d overlaps the overview top %d", statusTop, statusTop+statusHeight, overviewTop)
	}
	if overviewTop-6 != statusTop+statusHeight+6 {
		t.Fatalf("overview top %d does not follow the status box", overviewTop)
	}
	// The rendered SVG must use the same constants, not stale literals.
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith()}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	text := string(svg)
	box := fmt.Sprintf(`id="status-box" x="12" y="%d" width="976" height="%d"`, statusTop, statusHeight)
	if !strings.Contains(text, box) {
		t.Fatalf("status box does not use the layout constants %q", box)
	}
	divider := fmt.Sprintf(`class="toolbar-divider" x1="12" y1="%d" x2="988" y2="%d"`, overviewTop-6, overviewTop-6)
	if !strings.Contains(text, divider) {
		t.Fatalf("overview divider does not follow overviewTop: %q", divider)
	}
}

func TestStyleSheetEscapesTheBlankSourceLineOnce(t *testing.T) {
	// style.css is embedded verbatim, so a doubled backslash would render the
	// literal text \00a0 instead of a no-break space placeholder.
	if strings.Contains(graphStyle, `content: "\\00a0"`) {
		t.Fatal("style.css double-escapes the blank-line placeholder")
	}
	if !strings.Contains(graphStyle, `content: "\00a0"`) {
		t.Fatal("style.css lost the blank-line placeholder")
	}
}

func TestMixedLineGroupShowsOnlyTheFile(t *testing.T) {
	line := int64(22)
	sig := &checker.Source{File: "svc/cart.go", Func: "Cart.Open", Line: &line}
	mixed := &checker.Source{File: "svc/cart.go", Func: "Cart.Open"}
	node := newFlameNode("cart.open", "emit", "", nil)
	node.recordSignature(sig)
	node.recordSignature(mixed)
	list := node.signatureList()
	if len(list) != 1 || list[0].Line != 0 {
		t.Fatalf("a group with one missing line must not show another member's line: %+v", list)
	}
	// Order must not matter: missing first, then a real line.
	reordered := newFlameNode("cart.open", "emit", "", nil)
	reordered.recordSignature(mixed)
	reordered.recordSignature(sig)
	if list := reordered.signatureList(); len(list) != 1 || list[0].Line != 0 {
		t.Fatalf("a later line must not revive a mixed group: %+v", list)
	}
}

func TestUnannotatedSourcesKeepTheStatusSlotBlank(t *testing.T) {
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith()}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	script := string(svg)
	// The blank-slot rule lives in sourceCard: an unannotated-only frame must
	// not render "unannotated xN" in the status line.
	if strings.Contains(script, `else if (unannotated > 0) {`) {
		t.Fatal("sourceCard still renders an unannotated-only status line")
	}
}

func TestFileOnlyFramesAggregateFilesInGo(t *testing.T) {
	events := []*checker.Event{
		sourceEvent("a", "x", "root", "svc/a.go", "", 5),
		sourceEvent("b", "x", "root", "svc/a.go", "", 5),
		sourceEvent("c", "x", "root", "svc/b.go", "", 1),
		sourceEvent("d", "x", "root", "svc/b.go", "", 2),
		sourceEvent("e", "x", "root", "svc/b.go", "", 3),
		sourceEvent("f", "x", "root", "svc/c.go", "Fn", 9),
	}
	model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	frame := frameByName(model, "x")
	if frame == nil {
		t.Fatal("frame missing")
	}
	if len(frame.Files) != 2 {
		t.Fatalf("files=%+v (a func-bearing event must not join the file distribution)", frame.Files)
	}
	if first := frame.Files[0]; first.File != "svc/b.go" || first.Count != 3 || first.Line != 0 {
		t.Fatalf("conflicting lines must show only the file: %+v", first)
	}
	if second := frame.Files[1]; second.File != "svc/a.go" || second.Count != 2 || second.Line != 5 {
		t.Fatalf("a uniform line must be kept: %+v", second)
	}
	if node := flameNodeFor(t, model, func(f graphFrame) bool { return f.Name == "x" }); node.unannotated != 5 {
		t.Fatalf("unannotated=%d", node.unannotated)
	}
}

func TestFileDistributionTieIsDeterministic(t *testing.T) {
	node := newFlameNode("x", "emit", "", nil)
	node.recordSignature(&checker.Source{File: "z.go"})
	node.recordSignature(&checker.Source{File: "a.go"})
	list := node.fileList()
	if len(list) != 2 || list[0].File != "a.go" {
		t.Fatalf("tie must sort by file: %+v", list)
	}
}

func TestStaticSVGEmitsWideFrameSignatureTspan(t *testing.T) {
	events := []*checker.Event{
		sourceEvent("a", "store.incr", "root", "redis.go", "RedisStore.Incr", 10),
		sourceEvent("b", "store.incr", "root", "local.go", "LocalStore.Incr", 7),
		sourceEvent("c", "store.incr", "root", "redis.go", "RedisStore.Incr", 10),
	}
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	text := string(svg)
	if !strings.Contains(text, `<tspan>store.incr</tspan><tspan class="frame-sig"> · RedisStore.Incr (+1)</tspan>`) {
		t.Fatalf("wide polymorphic frame lost its static signature tspan:\n%s", text)
	}
}

func TestStaticSVGKeepsNarrowFramesNameOnly(t *testing.T) {
	head, sig := labelFrameWithSignature(narrowSigNode(), 0, 100, 12)
	if head != "" || sig != "" {
		t.Fatalf("narrow frame got a signature: %q %q", head, sig)
	}
	node := narrowSigNode()
	if _, sig := labelFrameWithSignature(node, 2, 400, 50); sig != "" {
		t.Fatal("ordinal marker frames must stay marker-only")
	}
	if _, sig := labelFrameWithSignature(node, 0, 400, 12); sig != "" {
		t.Fatal("a signature with less than two characters of room must be dropped")
	}
	if _, sig := labelFrameWithSignature(node, 0, 400, 30); !strings.HasSuffix(sig, "…") {
		t.Fatalf("a long signature must be trimmed, not dropped: %q", sig)
	}
}

func narrowSigNode() *flameNode {
	node := newFlameNode("store.incr", "emit", "", nil)
	node.recordSignature(&checker.Source{File: "a.go", Func: "AVeryLongReceiver.IncrementCounterSignature"})
	return node
}

func TestRootlessSyntheticNodeIsNotUnannotated(t *testing.T) {
	child := sourceEvent("c", "step", "head", "svc/a.go", "Do", 3)
	child.Seq = 2
	head := &checker.Event{ID: "head", Name: "head", Kind: "emit", Seq: 1}
	scope := &checker.Subtree{ScopeID: "rootless", Events: []*checker.Event{head, child}, Close: &checker.Close{Complete: true}}
	model, err := buildGraph([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	var rootless, real *graphFrame
	for i := range model.Frames {
		switch {
		case model.Frames[i].Synthetic == "rootless":
			rootless = &model.Frames[i]
		case model.Frames[i].Name == "step":
			real = &model.Frames[i]
		}
	}
	if rootless == nil || real == nil {
		t.Fatalf("frames missing: rootless=%v real=%v", rootless, real)
	}
	rootlessNode := flameNodeFor(t, model, func(f graphFrame) bool { return f.Synthetic == "rootless" })
	if rootlessNode.unannotated != 0 {
		t.Fatalf("rootless container counted as unannotated: %d", rootlessNode.unannotated)
	}
	realNode := flameNodeFor(t, model, func(f graphFrame) bool { return f.Name == "step" })
	if realNode.unannotated != 0 || len(realNode.signatureList()) != 1 {
		t.Fatalf("real child must be counted normally: %+v", realNode.signatureList())
	}
}

// The graph script recomputes the signature distribution from the per-reference
// sources, so the frame payload must not ship it a second time. This keeps the
// duplicate out of every report instead of re-measuring it in each review.
func TestFramePayloadCarriesNoRecomputedDistribution(t *testing.T) {
	events := []*checker.Event{
		sourceEvent("a", "x", "root", "svc/a.go", "A.Run", 1),
		sourceEvent("b", "x", "root", "svc/a.go", "B.Run", 2),
		sourceEvent("c", "x", "root", "svc/b.go", "", 3),
	}
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	payload := graphDataSegment(t, string(svg))
	var model struct {
		Frames []map[string]json.RawMessage `json:"frames"`
	}
	if err := json.Unmarshal([]byte(payload), &model); err != nil {
		t.Fatal(err)
	}
	if len(model.Frames) == 0 {
		t.Fatal("no frames")
	}
	dead := []string{"signatures", "extraSignatures", "unannotated"}
	withSources := 0
	for _, frame := range model.Frames {
		for _, key := range dead {
			if _, ok := frame[key]; ok {
				t.Fatalf("frame %q still ships %q; the script recomputes it from sources", string(frame["name"]), key)
			}
		}
		if _, ok := frame["sources"]; ok {
			withSources++
		}
	}
	if withSources == 0 {
		t.Fatal("no frame carries sources, which the script reads")
	}
}

func graphDataSegment(t *testing.T, svg string) string {
	t.Helper()
	const open = `<script type="application/json" id="graph-data"><![CDATA[`
	start := strings.Index(svg, open)
	if start < 0 {
		t.Fatal("graph-data segment missing")
	}
	rest := svg[start+len(open):]
	end := strings.Index(rest, "]]></script>")
	if end < 0 {
		t.Fatal("graph-data segment not terminated")
	}
	return rest[:end]
}
