package graph

import (
	"fmt"
	"sort"

	"github.com/xiaocang/tract/checker"
)

type occurrence struct {
	events     []*checker.Event
	root       int
	parents    []int
	unresolved []bool
	children   [][]int
}

type frameRef struct {
	scope  int
	event  int
	caller int
	line   int64
	weight float64
	self   float64
}

type flameNode struct {
	name       string
	kind       string
	synthetic  string
	location   signatureKey
	line       int64
	mixedLine  bool
	unresolved bool
	parent     *flameNode
	children   []*flameNode
	refs       []frameRef
	weight     float64
	self       float64
	scopes     map[int]struct{}
	events     int
	incomplete int

	// signatures aggregates real event references by (func, file). The line
	// number is deliberately excluded so a moved line does not split one
	// polymorphic implementation into two entries.
	signatures map[signatureKey]*signatureCount
	// unannotated counts real event references that lack a func.
	unannotated int
	// files aggregates the func-less references that still carry a file, so a
	// frame with only file metadata can show where it came from.
	files map[string]*fileCount
}

type fileCount struct {
	File  string
	Count int
	Line  int64 // unique positive line in this file, or 0
	mixed bool
}

// mergeLine folds one event line into a group's shared line. The group keeps a
// line only while every member has the same positive one; a missing, zero or
// different line makes the group show just its file.
func mergeLine(line *int64, mixed *bool, next *int64) {
	if next == nil || *next <= 0 {
		*line, *mixed = 0, true
		return
	}
	switch {
	case *line == 0 && !*mixed:
		*line = *next
	case *line != *next:
		*line, *mixed = 0, true
	}
}

type signatureKey struct {
	Func string `json:"func,omitempty"`
	File string `json:"file,omitempty"`
}

type signatureCount struct {
	Key   signatureKey
	Count int
	Line  int64 // unique positive line in this group, or 0
	mixed bool
}

type normalizedScope struct {
	scope      *checker.Subtree
	occurrence occurrence
}

func normalizeScope(scope *checker.Subtree) occurrence {
	ordered := make([]*checker.Event, 0, len(scope.Events)+1)
	seen := make(map[string]bool, len(scope.Events)+1)
	for _, event := range scope.Events {
		if event != nil && !seen[event.ID] {
			ordered = append(ordered, event)
			seen[event.ID] = true
		}
	}
	if scope.Root != nil && !seen[scope.Root.ID] {
		ordered = append(ordered, scope.Root)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Seq != ordered[j].Seq {
			return ordered[i].Seq < ordered[j].Seq
		}
		return ordered[i].ID < ordered[j].ID
	})
	byID := make(map[string]int, len(ordered))
	root := -1
	for i, event := range ordered {
		byID[event.ID] = i
		if scope.Root != nil && event.ID == scope.Root.ID {
			root = i
		}
	}
	parents := make([]int, len(ordered))
	for i, event := range ordered {
		parents[i] = -1
		if i != root && event.ParentID != "" {
			if p, ok := byID[event.ParentID]; ok {
				parents[i] = p
			}
		}
	}
	// Parent walks mark each completed path; a cycle is cut at its earliest event.
	state := make([]uint8, len(ordered))
	for start := range ordered {
		if state[start] != 0 {
			continue
		}
		end := start
		for end >= 0 && state[end] == 0 {
			state[end] = 1
			end = parents[end]
		}
		cut := -1
		if end >= 0 && state[end] == 1 {
			cut = end
			for i := parents[end]; i != end; i = parents[i] {
				cut = min(cut, i)
			}
		}
		for i := start; i >= 0 && state[i] == 1; i = parents[i] {
			state[i] = 2
		}
		if cut >= 0 {
			parents[cut] = -1
		}
	}
	children := make([][]int, len(ordered))
	for i, p := range parents {
		if i != root && p >= 0 {
			children[p] = append(children[p], i)
		}
	}
	unresolved := make([]bool, len(ordered))
	var mark func(int)
	mark = func(i int) {
		if unresolved[i] {
			return
		}
		unresolved[i] = true
		for _, c := range children[i] {
			mark(c)
		}
	}
	for i := range ordered {
		if i != root && parents[i] < 0 {
			mark(i)
		}
	}
	return occurrence{events: ordered, root: root, parents: parents, unresolved: unresolved, children: children}
}

const callFrame = "call"

func newFlameNode(name, kind, synthetic string, parent *flameNode) *flameNode {
	node := &flameNode{
		name:       name,
		kind:       kind,
		synthetic:  synthetic,
		unresolved: synthetic == "unresolved" || (parent != nil && parent.unresolved),
		parent:     parent,
		scopes:     make(map[int]struct{}),
	}
	if synthetic != callFrame {
		node.signatures = make(map[signatureKey]*signatureCount)
		node.files = make(map[string]*fileCount)
	}
	return node
}

func childFrame(parent *flameNode, name, kind, synthetic string, location signatureKey) *flameNode {
	for _, child := range parent.children {
		if child.name == name && child.kind == kind && child.synthetic == synthetic && child.location == location {
			return child
		}
	}
	child := newFlameNode(name, kind, synthetic, parent)
	child.location = location
	parent.children = append(parent.children, child)
	return child
}

func (node *flameNode) record(ref frameRef, closed bool, source *checker.Source) {
	if ref.self > 0 {
		node.self += ref.self
	}
	if _, exists := node.scopes[ref.scope]; !exists {
		node.scopes[ref.scope] = struct{}{}
		if !closed {
			node.incomplete++
		}
	}
	if ref.event >= 0 {
		node.events++
		if node.synthetic != callFrame {
			node.recordSignature(source)
		}
	}
	node.weight += ref.weight
	node.refs = append(node.refs, ref)
}

func recordCall(parent *flameNode, frame checker.StackFrame, ref frameRef, closed bool) *flameNode {
	name := frame.Func
	if name == "" {
		name = frame.File
	}
	if name == "" {
		name = "(unknown location)"
	}
	node := childFrame(parent, name, "call", callFrame, signatureKey{Func: frame.Func, File: frame.File})
	if frame.Line != nil && *frame.Line > 0 {
		ref.line = *frame.Line
	}
	mergeLine(&node.line, &node.mixedLine, frame.Line)
	node.record(ref, closed, nil)
	return node
}

func appendStackPath(parent *flameNode, src *checker.Source, ref frameRef, closed bool) {
	for i := len(src.Stack) - 1; i >= 0; i-- {
		ref.caller = i + 1
		parent = recordCall(parent, src.Stack[i], ref, closed)
	}
	ref.caller = 0
	ref.self = ref.weight
	recordCall(parent, checker.StackFrame{File: src.File, Func: src.Func, Line: src.Line}, ref, closed)
}

func aggregateScope(root *flameNode, scopeIndex int, occ occurrence, closed bool, src func(int) *checker.Source) {
	var attached, detached []int
	if occ.root >= 0 {
		attached = occ.children[occ.root]
	}
	for i, parent := range occ.parents {
		if i != occ.root && parent < 0 {
			detached = append(detached, i)
		}
	}
	heads := len(attached) + len(detached)
	rootRef := frameRef{scope: scopeIndex, event: occ.root, weight: 1}
	if heads == 0 {
		rootRef.self = 1
	}
	root.record(rootRef, closed, src(occ.root))
	if heads == 0 {
		return
	}
	var visit func(*flameNode, int, float64)
	visit = func(parent *flameNode, index int, weight float64) {
		event := occ.events[index]
		node := childFrame(parent, event.Name, event.Kind, "", signatureKey{})
		children := occ.children[index]
		ref := frameRef{scope: scopeIndex, event: index, weight: weight}
		if len(children) == 0 {
			ref.self = weight
		}
		node.record(ref, closed, src(index))
		if len(children) > 0 {
			share := weight / float64(len(children))
			for _, child := range children {
				visit(node, child, share)
			}
		}
	}
	share := 1 / float64(heads)
	for _, index := range attached {
		visit(root, index, share)
	}
	if len(detached) > 0 {
		unresolved := childFrame(root, "(unresolved)", "", "unresolved", signatureKey{})
		unresolved.record(frameRef{scope: scopeIndex, event: -1, weight: share * float64(len(detached))}, closed, nil)
		for _, index := range detached {
			visit(unresolved, index, share)
		}
	}
}

func buildTrees(inputs []Input, view View) ([][]*flameNode, [][]*normalizedScope, error) {
	forests := make([][]*flameNode, len(inputs))
	scopesByFile := make([][]*normalizedScope, len(inputs))
	for fileIndex, input := range inputs {
		if input.Evidence == nil || input.Evidence.Meta == nil {
			return nil, nil, fmt.Errorf("input %d has no evidence", fileIndex)
		}
		for _, scope := range input.Evidence.Subtrees {
			if scope != nil {
				scopesByFile[fileIndex] = append(scopesByFile[fileIndex], &normalizedScope{scope: scope, occurrence: normalizeScope(scope)})
			}
		}
		forests[fileIndex] = buildForest(input, scopesByFile[fileIndex], view)
	}
	return forests, scopesByFile, nil
}

func buildForest(input Input, scopes []*normalizedScope, view View) []*flameNode {
	if view == ViewStack {
		// One sample per recorded stack. Fold code locations across scopes in
		// this file, regardless of the events' recorded parent links.
		var bucket flameNode
		for scopeIndex, normalized := range scopes {
			scope := normalized.scope
			closed := scope.Closed()
			for i, event := range normalized.occurrence.events {
				src := input.source(scope.ScopeID, event)
				if src != nil && len(src.Stack) > 0 {
					appendStackPath(&bucket, src, frameRef{scope: scopeIndex, event: i, weight: 1}, closed)
				}
			}
		}
		for _, root := range bucket.children {
			root.parent = nil
		}
		return bucket.children
	}

	roots := make(map[[3]string]*flameNode)
	var forest []*flameNode
	for scopeIndex, normalized := range scopes {
		scope, occ := normalized.scope, normalized.occurrence
		name, kind, synthetic := "(no scope event)", "", "rootless"
		if occ.root >= 0 {
			name, kind, synthetic = occ.events[occ.root].Name, occ.events[occ.root].Kind, ""
		}
		key := [3]string{name, kind, synthetic}
		root := roots[key]
		if root == nil {
			root = newFlameNode(name, kind, synthetic, nil)
			roots[key] = root
			forest = append(forest, root)
		}
		aggregateScope(root, scopeIndex, occ, scope.Closed(), func(i int) *checker.Source {
			if i < 0 {
				return nil
			}
			return input.source(scope.ScopeID, occ.events[i])
		})
	}
	return forest
}

// recordSignature files one real event reference into the frame's (func, file)
// distribution. A reference without a func is not turned into a fake signature;
// it counts as unannotated instead, and its file distribution still shows up
// through the event list.
func (node *flameNode) recordSignature(src *checker.Source) {
	if src == nil || src.Func == "" {
		node.unannotated++
		if src != nil && src.File != "" {
			entry := node.files[src.File]
			if entry == nil {
				entry = &fileCount{File: src.File}
				node.files[src.File] = entry
			}
			entry.Count++
			mergeLine(&entry.Line, &entry.mixed, src.Line)
		}
		return
	}
	key := signatureKey{Func: src.Func, File: src.File}
	entry := node.signatures[key]
	if entry == nil {
		entry = &signatureCount{Key: key}
		node.signatures[key] = entry
	}
	entry.Count++
	mergeLine(&entry.Line, &entry.mixed, src.Line)
}

// fileList returns the file-only distribution ordered by count desc, then file.
func (node *flameNode) fileList() []fileCount {
	out := make([]fileCount, 0, len(node.files))
	for _, entry := range node.files {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].File < out[j].File
	})
	return out
}

// signatureList returns the distribution ordered by count desc, then func and
// file asc, so both the primary signature and the display order are fully
// deterministic when counts tie.
func (node *flameNode) signatureList() []signatureCount {
	out := make([]signatureCount, 0, len(node.signatures))
	for _, entry := range node.signatures {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Key.Func != out[j].Key.Func {
			return out[i].Key.Func < out[j].Key.Func
		}
		return out[i].Key.File < out[j].Key.File
	})
	return out
}
