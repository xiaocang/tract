package graph

import (
	"bytes"
	"encoding/xml"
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
	for _, tc := range []struct {
		event *checker.Event
		depth int
		valid bool
	}{{parent, 0, true}, {child, 1, true}, {orphan, 0, false}, {cycle, 0, false}} {
		depth, valid := eventDepth(tc.event, byID, root.ID)
		if depth != tc.depth || valid != tc.valid {
			t.Errorf("%s: got (%d, %t), want (%d, %t)", tc.event.ID, depth, valid, tc.depth, tc.valid)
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
