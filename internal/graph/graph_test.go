package graph

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func readGraphModel(t *testing.T, svg []byte) graphModel {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(svg))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid SVG: %v", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "script" {
			continue
		}
		id := ""
		for _, attr := range start.Attr {
			if attr.Name.Local == "id" {
				id = attr.Value
			}
		}
		if id != "graph-data" {
			continue
		}
		var raw strings.Builder
		for {
			token, err = decoder.Token()
			if err != nil {
				t.Fatal(err)
			}
			if end, ok := token.(xml.EndElement); ok && end.Name.Local == "script" {
				break
			}
			if text, ok := token.(xml.CharData); ok {
				raw.Write([]byte(text))
			}
		}
		var model graphModel
		if err := json.Unmarshal([]byte(raw.String()), &model); err != nil {
			t.Fatalf("decode graph data: %v", err)
		}
		return model
	}
	t.Fatal("graph-data script missing")
	return graphModel{}
}

func TestRenderMergesSharedPrefixSeparatelyPerFile(t *testing.T) {
	makeScope := func(id string, leaf bool) *checker.Subtree {
		root := &checker.Event{ID: id, Name: "run", Kind: "scope"}
		mark := &checker.Event{ID: id + "m", ParentID: id, Name: "mark", Kind: "emit"}
		events := []*checker.Event{root, mark}
		if leaf {
			events = append(events, &checker.Event{ID: id + "a", ParentID: mark.ID, Name: "a", Kind: "emit"})
		}
		return &checker.Subtree{ScopeID: id, Root: root, Events: events, Close: &checker.Close{Complete: true}}
	}
	input := Input{Path: "fixture", Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{makeScope("one", true), makeScope("two", true), makeScope("three", false)}}}
	first, err := Render([]Input{input, input})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Render([]Input{input, input})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("same evidence did not produce deterministic SVG")
	}
	model := readGraphModel(t, first)
	if len(model.Files) != 2 || len(model.Frames) != 6 {
		t.Fatalf("files=%d frames=%d", len(model.Files), len(model.Frames))
	}
	for i, file := range model.Files {
		if len(file.Roots) != 1 {
			t.Fatalf("file %d roots=%v", i, file.Roots)
		}
		root := model.Frames[file.Roots[0]]
		if root.Name != "run" || len(root.Refs) != 3 {
			t.Fatalf("root=%+v", root)
		}
		mark := model.Frames[root.Children[0]]
		if mark.Name != "mark" || len(mark.Refs) != 3 {
			t.Fatalf("mark=%+v", mark)
		}
	}
	if strings.Contains(string(first), `class="event`) || strings.Contains(string(first), `data-json=`) {
		t.Fatal("SVG opening contains occurrence markup")
	}
}

func TestRenderPreservesEventJSONAndEscapesScriptContent(t *testing.T) {
	payload := strings.Repeat("unique-escaped-payload", 256) + `" ]]> </script><svg onload="x">`
	root := &checker.Event{ID: "root", Name: `</script><svg onload="x">`, Kind: "scope", Data: map[string]any{"large": json.Number("9007199254740993"), "text": payload}}
	other := *root
	other.ID = "other"
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{{Root: root}, {Root: &other}}}
	svg, err := Render([]Input{{Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(svg, []byte(strings.Repeat("unique-escaped-payload", 256))) != 2 {
		t.Fatal("expected one payload per original event")
	}
	model := readGraphModel(t, svg)
	for _, scope := range model.Files[0].Scopes {
		var record checker.Event
		decoder := json.NewDecoder(strings.NewReader(scope.Events[0].JSON))
		decoder.UseNumber()
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Data["large"] != json.Number("9007199254740993") || record.Data["text"] != payload || record.Name != root.Name {
			t.Fatal("record changed during serialization")
		}
	}
	decoder := xml.NewDecoder(bytes.NewReader(svg))
	var scripts, roots, frames int
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if start, ok := token.(xml.StartElement); ok {
			switch start.Name.Local {
			case "svg":
				roots++
			case "script":
				scripts++
			}
			for _, attr := range start.Attr {
				if attr.Name.Local == "onload" || attr.Name.Local == "data-json" {
					t.Fatalf("unexpected SVG attribute %s", attr.Name.Local)
				}
				if attr.Name.Local == "class" && strings.Contains(" "+attr.Value+" ", " flame-frame ") {
					frames++
				}
			}
		}
	}
	if roots != 1 || scripts != 2 || frames != 1 {
		t.Fatalf("unexpected document structure: svg=%d scripts=%d frames=%d", roots, scripts, frames)
	}
}

func TestRenderCloseOnlyScopeAndEmptyEvidence(t *testing.T) {
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{nil, {ScopeID: "close-only", Close: &checker.Close{Complete: true}}}}
	svg, err := Render([]Input{{Path: "fixture", Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	model := readGraphModel(t, svg)
	if len(model.Files) != 1 || len(model.Files[0].Scopes) != 1 || len(model.Files[0].Roots) != 1 {
		t.Fatalf("model=%+v", model)
	}
	if model.Files[0].Scopes[0].Root != -1 || model.Frames[model.Files[0].Roots[0]].Synthetic != "rootless" {
		t.Fatalf("scope=%+v", model.Files[0].Scopes[0])
	}
}

func TestRenderContractScopeReportsAndTimelineLinks(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	spawn := &checker.Event{ID: "spawn", Name: "begin", Kind: "spawn", ParentID: "root", Seq: 2}
	end := &checker.Event{ID: "end", Name: "finish", Kind: "emit", ParentID: "spawn", Seq: 3}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, spawn, end}, Close: &checker.Close{Complete: true}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "order", Precedes: []string{"begin", "finish"}}}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	model, err := buildGraph([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	links := model.Files[0].Scopes[0].Links
	if len(links) != 2 || links[0].Rule != "" || links[1].Rule != "order" || links[1].Caption != "seq 2 < 3" {
		t.Fatalf("timeline links=%+v", links)
	}
}

func TestFrameAppearanceCountsDistinctScopesAndLocalViolations(t *testing.T) {
	file := graphFile{Scopes: []graphScope{
		{Verdict: "FAIL", Events: []timelineEvent{{}, {}, {Flags: 4}}},
		{Verdict: "PASS", Events: []timelineEvent{{}}},
	}}
	node := &flameNode{name: "emit", refs: []frameRef{
		{scope: 0, event: 0}, {scope: 0, event: 1}, {scope: 1, event: 0},
	}}
	style := frameAppearance(node, file, false, 1)
	if style.statusClass != "status-fail" || style.ratio != 0.5 || style.violation {
		t.Fatalf("ordinary mixed frame: %+v", style)
	}
	node.refs = append(node.refs, frameRef{scope: 0, event: 2})
	style = frameAppearance(node, file, false, 1)
	if !style.violation || style.fill != "#CF222E" || style.textFill != "#ffffff" {
		t.Fatalf("forbidden occurrence did not get its own highlight: %+v", style)
	}
}

func TestEventDepthAndLongCycle(t *testing.T) {
	const count = 8000
	byID := make(map[string]*checker.Event, count)
	for i := range count {
		id := fmt.Sprint(i)
		byID[id] = &checker.Event{ID: id, ParentID: fmt.Sprint((i + 1) % count)}
	}
	cache := make(map[string]depthResult, count)
	for _, event := range byID {
		if _, valid := eventDepth(event, byID, "root", cache); valid {
			t.Fatal("cycle unexpectedly resolved")
		}
	}
	if len(cache) != count {
		t.Fatalf("cached %d of %d", len(cache), count)
	}
}

func TestEventSpansKeepActualFirstChildSlots(t *testing.T) {
	events := []*checker.Event{{ID: "first", ParentID: "root"}, {ID: "spawn", ParentID: "root"}, {ID: "child", ParentID: "spawn"}, {ID: "last", ParentID: "root"}}
	byID := make(map[string]*checker.Event, len(events))
	for _, event := range events {
		byID[event.ID] = event
	}
	spans := eventSpans(events, byID, "root")
	if got := spans["spawn"]; got.first != 1 || got.last != 2 {
		t.Fatalf("spawn span=%+v", got)
	}
	if got := spans["child"]; got.first != 2 || got.last != 2 {
		t.Fatalf("child span=%+v", got)
	}
	rows := eventRows(events, byID, "root", spans)
	for i, event := range events {
		for _, other := range events[:i] {
			if rows[event.ID] == rows[other.ID] && spans[event.ID].first <= spans[other.ID].last && spans[other.ID].first <= spans[event.ID].last {
				t.Fatalf("same-row spans overlap: %s and %s", event.ID, other.ID)
			}
		}
	}
}

func TestInterleavedBranchesDoNotOverlap(t *testing.T) {
	events := []*checker.Event{{ID: "spawn_a", ParentID: "root"}, {ID: "spawn_b", ParentID: "root"}, {ID: "child_a", ParentID: "spawn_a"}, {ID: "child_b", ParentID: "spawn_b"}}
	byID := make(map[string]*checker.Event, len(events))
	for _, event := range events {
		byID[event.ID] = event
	}
	spans := eventSpans(events, byID, "root")
	rows := eventRows(events, byID, "root", spans)
	for i, event := range events {
		if parentRow, ok := rows[event.ParentID]; ok && rows[event.ID] <= parentRow {
			t.Errorf("%s is not below its parent", event.ID)
		}
		for _, other := range events[:i] {
			a, b := spans[event.ID], spans[other.ID]
			if rows[event.ID] == rows[other.ID] && a.first <= b.last && b.first <= a.last {
				t.Errorf("%s overlaps %s", event.ID, other.ID)
			}
		}
	}
}
