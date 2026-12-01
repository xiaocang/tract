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

func TestEscapesEvidence(t *testing.T) {
	event := &checker.Event{ID: "scope", Name: `</title><script>alert(1)</script>`, Kind: "scope"}
	evidence := &checker.Evidence{
		Meta:     &checker.Meta{RunID: `"><script/>`},
		Subtrees: []*checker.Subtree{{ScopeID: "scope", Root: event, Events: []*checker.Event{event}}},
	}
	data, err := Render([]Input{{Path: `a&b`, Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "<script>alert(1)</script>") || !strings.Contains(string(data), "&lt;script") {
		t.Fatal("evidence was not escaped")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid SVG: %v", err)
		}
	}
}

func TestEventDepthUsesOnlyKnownParentChains(t *testing.T) {
	root := &checker.Event{ID: "root"}
	parent := &checker.Event{ID: "parent", ParentID: "root"}
	child := &checker.Event{ID: "child", ParentID: "parent"}
	orphan := &checker.Event{ID: "orphan", ParentID: "other-file"}
	cycle := &checker.Event{ID: "cycle", ParentID: "cycle"}
	byID := map[string]*checker.Event{"root": root, "parent": parent, "child": child, "orphan": orphan, "cycle": cycle}
	cache := make(map[string]depthResult)
	for _, tc := range []struct {
		event *checker.Event
		depth int
		valid bool
	}{{parent, 0, true}, {child, 1, true}, {orphan, 0, false}, {cycle, 0, false}} {
		depth, valid := eventDepth(tc.event, byID, root.ID, cache)
		if depth != tc.depth || valid != tc.valid {
			t.Errorf("%s: got (%d, %t), want (%d, %t)", tc.event.ID, depth, valid, tc.depth, tc.valid)
		}
	}
}

func TestEventDepthCachesLongCycle(t *testing.T) {
	const count = 8000
	byID := make(map[string]*checker.Event, count)
	for index := 0; index < count; index++ {
		id := fmt.Sprint(index)
		byID[id] = &checker.Event{ID: id, ParentID: fmt.Sprint((index + 1) % count)}
	}
	cache := make(map[string]depthResult, count)
	for _, event := range byID {
		if _, valid := eventDepth(event, byID, "root", cache); valid {
			t.Fatal("cycle unexpectedly resolved")
		}
	}
	if len(cache) != count {
		t.Fatalf("cached %d of %d events", len(cache), count)
	}
}

func TestEventSpansContainDescendants(t *testing.T) {
	events := []*checker.Event{
		{ID: "first", ParentID: "root"},
		{ID: "spawn", ParentID: "root"},
		{ID: "child", ParentID: "spawn"},
		{ID: "last", ParentID: "root"},
	}
	byID := make(map[string]*checker.Event)
	for _, event := range events {
		byID[event.ID] = event
	}
	spans := eventSpans(events, byID, "root")
	if got := spans["spawn"]; got.first != 1 || got.last != 2 {
		t.Fatalf("spawn span = %+v", got)
	}
	if got := spans["child"]; got.first != 1 || got.last != 2 {
		t.Fatalf("child span = %+v", got)
	}
	if got := spans["last"]; got.first != 3 || got.last != 3 {
		t.Fatalf("last span = %+v", got)
	}
}

func TestInterleavedBranchesDoNotOverlap(t *testing.T) {
	events := []*checker.Event{
		{ID: "spawn_a", ParentID: "root"},
		{ID: "spawn_b", ParentID: "root"},
		{ID: "child_a", ParentID: "spawn_a"},
		{ID: "child_b", ParentID: "spawn_b"},
	}
	byID := make(map[string]*checker.Event)
	for _, event := range events {
		byID[event.ID] = event
	}
	spans := eventSpans(events, byID, "root")
	rows := eventRows(events, byID, "root", spans)
	for index, event := range events {
		if parentRow, ok := rows[event.ParentID]; ok && rows[event.ID] <= parentRow {
			t.Errorf("%s is not below its parent", event.ID)
		}
		for _, other := range events[:index] {
			first, second := spans[event.ID], spans[other.ID]
			if rows[event.ID] == rows[other.ID] && first.first <= second.last && second.first <= first.last {
				t.Errorf("%s overlaps %s", event.ID, other.ID)
			}
		}
	}
}

func TestScopeHeaderPreservesRootEvidence(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", ParentID: "external", Data: map[string]any{"secret_key": "searchable"}}
	evidence := &checker.Evidence{Meta: &checker.Meta{RunID: "run"}, Subtrees: []*checker.Subtree{{ScopeID: "root", Root: root, Events: []*checker.Event{root}}}}
	data, err := Render([]Input{{Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `class="scope-header incomplete event"`) || !strings.Contains(string(data), "secret_key") || !strings.Contains(string(data), "external") {
		t.Fatal("root event details are not searchable in the scope header")
	}
}

func TestEventAttributesPreserveNumericPrecision(t *testing.T) {
	event := &checker.Event{Data: map[string]any{"large": json.Number("9007199254740993")}}
	attributes, err := eventAttributes(event)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(attributes, "9007199254740993") {
		t.Fatal("large number lost precision")
	}
}

func TestEventDetailsArePrettyJSONWithoutNativeTooltip(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Data: map[string]any{"large": json.Number("9007199254740993")}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{{
		ScopeID: "root", Root: root, Events: []*checker.Event{root},
	}}}
	svg, err := Render([]Input{{Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(svg))
	for {
		token, err := decoder.Token()
		if err != nil {
			t.Fatalf("event not found: %v", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "g" {
			continue
		}
		attributes := make(map[string]string)
		for _, attribute := range start.Attr {
			attributes[attribute.Name.Local] = attribute.Value
		}
		if !strings.Contains(attributes["class"], "scope-header") {
			continue
		}
		if !strings.Contains(attributes["data-json"], "\n  ") || !strings.Contains(attributes["data-json"], "9007199254740993") || !json.Valid([]byte(attributes["data-json"])) {
			t.Fatalf("invalid or imprecise pretty JSON: %q", attributes["data-json"])
		}
		next, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		if element, ok := next.(xml.StartElement); ok && element.Name.Local == "title" {
			t.Fatal("native tooltip remains on event")
		}
		return
	}
}

func TestScopeVerdictRequiresUniqueMatchingScope(t *testing.T) {
	scope := &checker.Subtree{Root: &checker.Event{Name: "run"}}
	input := Input{Evidence: &checker.Evidence{Subtrees: []*checker.Subtree{scope}}, Report: &checker.Report{Scope: "run", Code: 1}}
	if got := scopeVerdict(input, scope, 1); got != "FAIL" {
		t.Fatalf("unique matching scope: got %q", got)
	}
	if got := scopeVerdict(input, scope, 2); got != "" {
		t.Fatalf("ambiguous scopes: got %q", got)
	}
	input.Report = nil
	if got := scopeVerdict(input, scope, 1); got != "" {
		t.Fatalf("evidence only: got %q", got)
	}
}

func TestContractEvaluatesEachScopeSeparately(t *testing.T) {
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "completion", Requires: []string{"done"}}}}
	makeScope := func(id string, complete, closed bool) *checker.Subtree {
		root := &checker.Event{ID: id, Name: "run", Kind: "scope"}
		scope := &checker.Subtree{ScopeID: id, Root: root, Events: []*checker.Event{root}}
		if complete {
			scope.Events = append(scope.Events, &checker.Event{ID: id + "_done", Name: "done", ParentID: id})
		}
		if closed {
			scope.Close = &checker.Close{Complete: true}
		}
		return scope
	}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{
		makeScope("pass", true, true), makeScope("fail", false, true), makeScope("unknown", false, false),
	}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	for _, verdict := range []string{"PASS", "FAIL", "INSUF"} {
		if !strings.Contains(string(svg), `data-verdict="`+verdict+`"`) {
			t.Errorf("missing scope-only %s", verdict)
		}
	}
	if !strings.Contains(string(svg), `<title>not observed: done · no close record</title>`) {
		t.Error("missing unobserved required event in incomplete scope")
	}
	evidence.Subtrees[2].Close = &checker.Close{Complete: false, PendingAsync: 1}
	svg, err = Render([]Input{{Evidence: evidence, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), `<title>not observed: done · complete=false · pending_async=1</title>`) {
		t.Error("missing actual incomplete close reasons")
	}
}

func TestForbiddenEventIsMarkedOnlyForUnconditionalInvariant(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope"}
	event := &checker.Event{ID: "bad", Name: "bad", Kind: "emit", ParentID: "root"}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{{
		ScopeID: "root", Root: root, Events: []*checker.Event{root, event}, Close: &checker.Close{Complete: true},
	}}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "no_bad", Forbids: []string{"bad"}}}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), `class="event node violation"`) {
		t.Fatal("forbidden event was not marked")
	}
}

func TestAsyncLinksUseActualSpawnParent(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope"}
	spawn := &checker.Event{ID: "spawn", Kind: "spawn", ParentID: "root", Seq: 2}
	child := &checker.Event{ID: "child", Kind: "emit", ParentID: "spawn", Seq: 3}
	other := &checker.Event{ID: "other", Kind: "emit", ParentID: "root", Seq: 4}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{{
		ScopeID: "root", Root: root, Events: []*checker.Event{root, spawn, child, other},
	}}}
	svg, err := Render([]Input{{Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(svg), `class="async-link"`) != 1 || !strings.Contains(string(svg), `data-from="spawn" data-to="child"`) {
		t.Fatal("expected only the recorded spawn-to-child link")
	}
}

func TestPrecedesLinkRequiresUniqueObservedEvents(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	first := &checker.Event{ID: "first", Name: "begin", Kind: "emit", ParentID: "root", Seq: 2}
	second := &checker.Event{ID: "second", Name: "finish", Kind: "emit", ParentID: "root", Seq: 3}
	scope := &checker.Subtree{ScopeID: "root", Root: root, Events: []*checker.Event{root, first, second}, Close: &checker.Close{Complete: true}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "ordered", Precedes: []string{"begin", "finish"}}}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), `class="rule-link" data-input="0" data-rule="ordered"`) || !strings.Contains(string(svg), `seq 2 &lt; 3`) {
		t.Fatal("missing proven precedes link")
	}
	scope.Events = append(scope.Events, &checker.Event{ID: "duplicate", Name: "finish", Kind: "emit", ParentID: "root", Seq: 4})
	report, err = checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err = Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(svg), `class="rule-link"`) {
		t.Fatal("drew a link for ambiguous events")
	}
}

func TestPrecedesLinkCanUseScopeRoot(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	event := &checker.Event{ID: "done", Name: "done", Kind: "emit", ParentID: "root", Seq: 2}
	scope := &checker.Subtree{ScopeID: "root", Root: root, Events: []*checker.Event{root, event}, Close: &checker.Close{Complete: true}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "ordered", Precedes: []string{"run", "done"}}}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), `class="rule-link" data-input="0" data-rule="ordered"`) || !strings.Contains(string(svg), `seq 1 &lt; 2`) {
		t.Fatal("missing relationship from scope root")
	}
}

func TestPreserveLinkShowsExactObservedValues(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	first := &checker.Event{ID: "first", Name: "before", Kind: "emit", ParentID: "root", Seq: 2, Data: map[string]any{"value": json.Number("9007199254740993")}}
	second := &checker.Event{ID: "second", Name: "after", Kind: "emit", ParentID: "root", Seq: 3, Data: map[string]any{"value": json.Number("9007199254740992")}}
	scope := &checker.Subtree{ScopeID: "root", Root: root, Events: []*checker.Event{root, first, second}, Close: &checker.Close{Complete: true}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "unchanged", Preserve: []string{"value"}, From: "before", To: "after"}}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), `data-rule="unchanged"`) || !strings.Contains(string(svg), `value: 9007199254740993 → 9007199254740992`) {
		t.Fatal("missing exact preserve values")
	}
	delete(second.Data, "value")
	report, err = checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	svg, err = Render([]Input{{Evidence: evidence, Report: report, Contract: contract}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(svg), `class="rule-link"`) {
		t.Fatal("drew a value comparison for a missing field")
	}
}
