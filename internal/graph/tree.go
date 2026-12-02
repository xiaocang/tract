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
	weight float64
	self   float64
}

type flameNode struct {
	name       string
	kind       string
	synthetic  string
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
	Func string
	File string
}

type signatureCount struct {
	Key   signatureKey
	Count int
	Line  int64 // unique positive line in this group, or 0
	mixed bool
}

type normalizedScope struct {
	scope      *checker.Subtree
	index      int
	occurrence occurrence
	root       *flameNode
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

func newFlameNode(name, kind, synthetic string, parent *flameNode) *flameNode {
	return &flameNode{name: name, kind: kind, synthetic: synthetic, parent: parent, scopes: make(map[int]struct{}), signatures: map[signatureKey]*signatureCount{}, files: map[string]*fileCount{}}
}

func childFrame(parent *flameNode, name, kind, synthetic string) *flameNode {
	for _, child := range parent.children {
		if child.name == name && child.kind == kind && child.synthetic == synthetic {
			return child
		}
	}
	child := newFlameNode(name, kind, synthetic, parent)
	parent.children = append(parent.children, child)
	return child
}

func aggregateScope(root *flameNode, scopeIndex int, occ occurrence, closed bool, src func(int) *checker.Source) {
	record := func(node *flameNode, event int, weight float64, leaf bool) {
		ref := frameRef{scope: scopeIndex, event: event, weight: weight}
		if leaf {
			ref.self = weight
			node.self += weight
		}
		if _, exists := node.scopes[scopeIndex]; !exists {
			node.scopes[scopeIndex] = struct{}{}
			if !closed {
				node.incomplete++
			}
		}
		if event >= 0 {
			node.events++
			node.recordSignature(src(event))
		}
		node.weight += weight
		node.refs = append(node.refs, ref)
	}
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
	record(root, occ.root, 1, heads == 0)
	if heads == 0 {
		return
	}
	var visit func(*flameNode, int, float64)
	visit = func(parent *flameNode, index int, weight float64) {
		event := occ.events[index]
		node := childFrame(parent, event.Name, event.Kind, "")
		children := occ.children[index]
		record(node, index, weight, len(children) == 0)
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
		unresolved := childFrame(root, "(unresolved)", "", "unresolved")
		record(unresolved, -1, share*float64(len(detached)), false)
		for _, index := range detached {
			visit(unresolved, index, share)
		}
	}
}

func buildTrees(inputs []Input) ([][]*flameNode, [][]*normalizedScope, error) {
	forests := make([][]*flameNode, len(inputs))
	scopesByFile := make([][]*normalizedScope, len(inputs))
	for fileIndex, input := range inputs {
		if input.Evidence == nil || input.Evidence.Meta == nil {
			return nil, nil, fmt.Errorf("input %d has no evidence", fileIndex)
		}
		roots := make(map[[3]string]*flameNode)
		for _, scope := range input.Evidence.Subtrees {
			if scope == nil {
				continue
			}
			occ := normalizeScope(scope)
			name, kind, synthetic := "(no scope event)", "", "rootless"
			if occ.root >= 0 {
				name, kind, synthetic = occ.events[occ.root].Name, occ.events[occ.root].Kind, ""
			}
			key := [3]string{name, kind, synthetic}
			r := roots[key]
			if r == nil {
				r = newFlameNode(name, kind, synthetic, nil)
				roots[key] = r
				forests[fileIndex] = append(forests[fileIndex], r)
			}
			idx := len(scopesByFile[fileIndex])
			scopesByFile[fileIndex] = append(scopesByFile[fileIndex], &normalizedScope{scope: scope, index: idx, occurrence: occ, root: r})
			aggregateScope(r, idx, occ, scope.Closed(), func(event int) *checker.Source {
				if event < 0 || event >= len(occ.events) {
					return nil
				}
				return input.source(scope.ScopeID, occ.events[event])
			})
		}
	}
	return forests, scopesByFile, nil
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
