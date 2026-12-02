package graph

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestTimelineUsesNormalizedEdgesAndPreservesEvidenceJSON(t *testing.T) {
	root := &checker.Event{ID: "root", Seq: 0, Name: "run", Kind: "scope"}
	spawn := &checker.Event{ID: "spawn", Seq: 1, Name: "spawn", Kind: "spawn", ParentID: "root"}
	child := &checker.Event{ID: "child", Seq: 2, Name: "finish", Kind: "emit", ParentID: "spawn"}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, spawn, child}, Close: &checker.Close{Complete: true}}
	occ := normalizeScope(scope)
	contract := &checker.Contract{Scope: "run", Invariants: []checker.Invariant{{ID: "order", Precedes: []string{"spawn", "finish"}}}}
	report := &checker.Report{Scope: "run", Rules: []checker.Verdict{{ID: "order", Kind: "invariant", Status: checker.Pass}}}
	details, err := buildTimeline(Input{Contract: contract}, scope, occ.events, occ.root, occ.parents, occ.unresolved, report, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(details.links) != 2 {
		t.Fatalf("expected async and rule links, got %+v", details.links)
	}
	if details.links[0].From < 0 || details.links[0].To < 0 || details.links[0].Rule != "" {
		t.Fatalf("bad async link: %+v", details.links[0])
	}
	if details.events[0].JSON == "" || details.closeError {
		t.Fatalf("missing source records: %+v", details)
	}
	if details.events[occ.root].Slot != nil {
		t.Fatalf("root unexpectedly has a timeline slot: %+v", details.events[occ.root])
	}
}

func TestTimelineDoesNotLinkDetachedParentEdges(t *testing.T) {
	root := &checker.Event{ID: "root", Seq: 0, Name: "run", Kind: "scope"}
	spawn := &checker.Event{ID: "spawn", Seq: 1, Name: "spawn", Kind: "spawn", ParentID: "missing"}
	child := &checker.Event{ID: "child", Seq: 2, Name: "finish", Kind: "emit", ParentID: "spawn"}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, spawn, child}, Close: &checker.Close{Complete: true}}
	occ := normalizeScope(scope)
	details, err := buildTimeline(Input{}, scope, occ.events, occ.root, occ.parents, occ.unresolved, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(details.links) != 1 || details.links[0].To < 0 {
		t.Fatalf("expected only retained spawn-to-child link, got %+v", details.links)
	}
}

func TestTimelineRuleEligibilityAndExactValues(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope", Seq: 1}
	first := &checker.Event{ID: "first", Name: "before", ParentID: "root", Seq: 2, Data: map[string]any{"value": json.Number("9007199254740993")}}
	second := &checker.Event{ID: "second", Name: "after", ParentID: "root", Seq: 3, Data: map[string]any{"value": json.Number("9007199254740992")}}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, first, second}, Close: &checker.Close{Complete: true}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{
		{ID: "root_order", Precedes: []string{"run", "after"}},
		{ID: "unchanged", Preserve: []string{"value"}, From: "before", To: "after"},
	}}
	render := func() timelineDetails {
		evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
		report, err := checker.Check(contract, evidence)
		if err != nil {
			t.Fatal(err)
		}
		occ := normalizeScope(scope)
		details, err := buildTimeline(Input{Contract: contract}, scope, occ.events, occ.root, occ.parents, occ.unresolved, report, nil)
		if err != nil {
			t.Fatal(err)
		}
		return details
	}
	details := render()
	if len(details.links) != 2 || details.links[0].Caption != "seq 1 < 3" || !strings.Contains(details.links[1].Caption, "9007199254740993 → 9007199254740992") {
		t.Fatalf("links=%+v", details.links)
	}
	scope.Events = append(scope.Events, &checker.Event{ID: "duplicate", Name: "after", ParentID: "root", Seq: 4})
	if links := render().links; len(links) != 0 {
		t.Fatalf("ambiguous endpoints produced links: %+v", links)
	}
	scope.Events = scope.Events[:3]
	delete(second.Data, "value")
	for _, link := range render().links {
		if link.Rule == "unchanged" {
			t.Fatalf("missing comparison field produced link: %+v", link)
		}
	}
}

func TestTimelineForbiddenFlagsAndIncompleteClosure(t *testing.T) {
	root := &checker.Event{ID: "root", Name: "run", Kind: "scope"}
	bad := &checker.Event{ID: "bad", Name: "bad", ParentID: "root", Seq: 1}
	scope := &checker.Subtree{ScopeID: "s", Root: root, Events: []*checker.Event{root, bad}, Close: &checker.Close{Complete: false, PendingAsync: 1}}
	contract := &checker.Contract{Spec: checker.ContractSpec, Scope: "run", Invariants: []checker.Invariant{{ID: "forbidden", Forbids: []string{"bad"}}, {ID: "required", Requires: []string{"done"}}}}
	evidence := &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scope}}
	report, err := checker.Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	occ := normalizeScope(scope)
	details, err := buildTimeline(Input{Contract: contract}, scope, occ.events, occ.root, occ.parents, occ.unresolved, report, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, event := range occ.events {
		if event.ID == "bad" && details.events[i].Flags&4 == 0 {
			t.Fatal("forbidden event lacks violation flag")
		}
	}
	if !strings.Contains(details.ghost, "complete=false") || !strings.Contains(details.ghost, "pending_async=1") || !strings.Contains(details.ghost, "not observed: done") {
		t.Fatalf("ghost=%q", details.ghost)
	}
}

func TestTimelineFramesBindStatusToHoverAndFocus(t *testing.T) {
	events := []*checker.Event{sourceEvent("a", "step", "root", "svc/a.go", "Do", 3)}
	svg, err := Render([]Input{{Evidence: &checker.Evidence{Meta: &checker.Meta{}, Subtrees: []*checker.Subtree{scopeWith(events...)}}}}, ViewEvents)
	if err != nil {
		t.Fatal(err)
	}
	script := string(svg)
	for _, want := range []string{
		"node.addEventListener('mouseenter', () => { showEventStatus(event, label, record); });",
		"node.addEventListener('focus', () => { showEventStatus(event, label, record); });",
		"node.addEventListener('mouseleave', () => { setStatus(message, null); });",
		"node.addEventListener('blur', () => { setStatus(message, null); });",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("timeline frame lost %q", want)
		}
	}
	if strings.Contains(script, "innerHTML") {
		t.Fatal("timeline status must be built with DOM APIs")
	}
}
