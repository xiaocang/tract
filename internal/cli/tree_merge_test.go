package cli

import (
	"bytes"
	"fmt"
	"strings"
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

// TestWrapTextBreaksLongLines pins the wrapping rule: prefer a space in the
// second half of the line, cut mid-word only when there is none, and drop the
// spaces the break consumed.
func TestWrapTextBreaksLongLines(t *testing.T) {
	cases := []struct {
		text  string
		width int
		want  []string
	}{
		{"alpha beta gamma delta", 11, []string{"alpha beta", "gamma delta"}},
		{"abcdefghijklmno", 4, []string{"abcd", "efgh", "ijkl", "mno"}},
		{"a b  c   d e f", 5, []string{"a b", "c   d", "e f"}},
		{"short", 20, []string{"short"}},
		{"trailing   ", 6, []string{"traili", "ng   "}},
	}
	for _, tc := range cases {
		got := wrapText(tc.text, tc.width)
		if len(got) != len(tc.want) {
			t.Fatalf("wrapText(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("wrapText(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
			}
		}
	}
}

// TestWrapTextHandlesLongLines wraps the long single line a deep compressed
// chain produces, so the index-based walk is exercised past one width.
func TestWrapTextHandlesLongLines(t *testing.T) {
	const events = 4000
	text := strings.Repeat("event.name \u2192 ", events)
	lines := wrapText(text, 40)
	if len(lines) == 0 {
		t.Fatal("expected the long line to wrap")
	}
	if joined := strings.Join(lines, ""); len(joined) < len(text)/2 {
		t.Fatalf("wrapped text lost content: %d of %d runes kept", len(joined), len(text))
	}
}

// bytesPerRun reports how many bytes fn allocates per run. Bytes are
// deterministic for a given input, unlike wall time, and they are what catches
// a quadratic copy: the number of allocations can stay linear while each one
// grows with the remaining input.
func bytesPerRun(fn func()) uint64 {
	run := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			fn()
		}
	})
	return uint64(run.AllocedBytesPerOp())
}

// TestWrapTextAllocationsStayLinear catches the quadratic redraw of a long
// line: wrapping used to rebuild the remaining suffix once per output line, so
// doubling the input multiplied allocations by about four.
// TestWrapTextAllocationsStayLinear catches the wrapping that rebuilt the
// remaining suffix once per output line, which cost quadratic bytes.
func TestWrapTextAllocationsStayLinear(t *testing.T) {
	small := strings.Repeat("event.name \u2192 ", 1000)
	large := strings.Repeat("event.name \u2192 ", 2000)
	smallBytes := bytesPerRun(func() { wrapText(small, 40) })
	largeBytes := bytesPerRun(func() { wrapText(large, 40) })
	if largeBytes > 3*smallBytes {
		t.Fatalf("wrapping 2x the line allocated %d bytes instead of about %d", largeBytes, 2*smallBytes)
	}
}

// TestCompressChainsAllocationsStayLinear catches a chain folded one link at a
// time, which re-copied the whole display for every link.
// TestCompressChainsAllocationsStayLinear catches a chain folded one link at a
// time, which re-copied the whole display for every link.
func TestCompressChainsAllocationsStayLinear(t *testing.T) {
	chain := func(length int) *mergedNode {
		scopes := map[string]struct{}{"s": {}}
		var head *mergedNode
		for i := length - 1; i >= 0; i-- {
			node := &mergedNode{
				display: []mergedEvent{{event: &checker.Event{Name: fmt.Sprintf("e%d", i)}, scopeID: "s"}},
				scopes:  scopes,
			}
			if head != nil {
				node.children = []*mergedNode{head}
			}
			head = node
		}
		return head
	}
	smallBytes := bytesPerRun(func() { compressChains(chain(1000)) })
	largeBytes := bytesPerRun(func() { compressChains(chain(2000)) })
	if largeBytes > 3*smallBytes {
		t.Fatalf("folding 2x the chain allocated %d bytes instead of about %d", largeBytes, 2*smallBytes)
	}
}
