package cli

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/xiaocang/tract/checker"
)

// mergedChain builds one level of the merged tree: each node carries a single
// event and the step flag that decides its connector.
func mergedChain(steps ...bool) []*mergedNode {
	nodes := make([]*mergedNode, 0, len(steps))
	for i, step := range steps {
		nodes = append(nodes, &mergedNode{
			display: []mergedEvent{{event: &checker.Event{Name: fmt.Sprintf("e%d", i)}, scopeID: "s"}},
			scopes:  map[string]struct{}{"s": {}},
			status:  checker.Pass,
			step:    step,
		})
	}
	return nodes
}

// mergedChainWithChildren gives every node one child, so the guide drawn under
// each node shows whether the level stays open at that point.
func mergedChainWithChildren(steps ...bool) []*mergedNode {
	nodes := mergedChain(steps...)
	for _, node := range nodes {
		node.children = mergedChain(false)
	}
	return nodes
}

// TestRenderMergedKeepsLevelOpenForLaterForks pins the rule that a level stays
// open while any later node on it is a fork or an ended scope. The connectors
// and guides come from a suffix scan, so a node's own shape must not decide
// them: a step node with a fork after it keeps drawing "|" for its children.
func TestRenderMergedKeepsLevelOpenForLaterForks(t *testing.T) {
	cases := []struct {
		name  string
		nodes []*mergedNode
		want  string
	}{
		{
			name:  "last node of the level closes it",
			nodes: mergedChain(false, false, false),
			want: "|- e0\n" +
				"|- e1\n" +
				"`- e2\n",
		},
		{
			name:  "step run before a fork keeps the level open",
			nodes: mergedChainWithChildren(true, true, false),
			want: "→  e0\n" +
				"|  `- e0\n" +
				"→  e1\n" +
				"|  `- e0\n" +
				"`- e2\n" +
				"   `- e0\n",
		},
		{
			name:  "step run with no later fork closes under each step",
			nodes: mergedChainWithChildren(true, true),
			want: "→  e0\n" +
				"   `- e0\n" +
				"→  e1\n" +
				"   `- e0\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			renderMerged(&out, tc.nodes, "", nil, nil, 0)
			if got := out.String(); got != tc.want {
				t.Fatalf("rendered tree\ngot:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// TestCompressChainsFoldsAWholeRun pins that a linear chain becomes one node
// carrying every display entry, wherever in the tree the chain starts.
func TestCompressChainsFoldsAWholeRun(t *testing.T) {
	scopes := map[string]struct{}{"s": {}}
	tail := &mergedNode{
		display: []mergedEvent{{event: &checker.Event{Name: "e2"}, scopeID: "s"}},
		scopes:  scopes,
	}
	link := &mergedNode{
		display:  []mergedEvent{{event: &checker.Event{Name: "e1"}, scopeID: "s"}},
		scopes:   scopes,
		children: []*mergedNode{tail},
	}
	root := &mergedNode{
		display:  []mergedEvent{{event: &checker.Event{Name: "root"}, scopeID: "s"}},
		scopes:   scopes,
		children: []*mergedNode{link},
	}
	compressChains(root)
	if len(root.children) != 0 {
		t.Fatalf("expected the run to fold into one node, got %d children", len(root.children))
	}
	if got, want := len(root.display), 3; got != want {
		t.Fatalf("folded node kept %d display entries, want %d", got, want)
	}
	if name := root.display[len(root.display)-1].event.Name; name != "e2" {
		t.Fatalf("folded node ends at %q, want the tail of the run", name)
	}
}
