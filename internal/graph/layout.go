package graph

import (
	"sort"

	"github.com/xiaocang/tract/checker"
)

type frameGeometry struct {
	node  *flameNode
	x     float64
	width float64
	y     int
	depth int
}

func sortForest(roots []*flameNode) {
	var sortChildren func([]*flameNode)
	sortChildren = func(nodes []*flameNode) {
		sort.SliceStable(nodes, func(i, j int) bool {
			a, b := nodes[i], nodes[j]
			if a.weight != b.weight {
				return a.weight > b.weight
			}
			if a.name != b.name {
				return a.name < b.name
			}
			if a.kind != b.kind {
				return a.kind < b.kind
			}
			if a.synthetic != b.synthetic {
				return a.synthetic < b.synthetic
			}
			if a.location.Func != b.location.Func {
				return a.location.Func < b.location.Func
			}
			return a.location.File < b.location.File
		})
		for _, node := range nodes {
			sortChildren(node.children)
		}
	}
	sortChildren(roots)
}

func layoutForest(roots []*flameNode, total float64, top int) []frameGeometry {
	if total <= 0 {
		return nil
	}
	const left, width, stride = 12.0, 976.0, 22
	geometries := make([]frameGeometry, 0)
	var layout func(*flameNode, float64, float64, int, int)
	layout = func(node *flameNode, x, interval float64, depth, y int) {
		geometries = append(geometries, frameGeometry{node: node, x: x, width: interval, y: y + depth*stride, depth: depth})
		childX := x
		if node.weight == 0 {
			return
		}
		for _, child := range node.children {
			childWidth := interval * child.weight / node.weight
			layout(child, childX, childWidth, depth+1, y)
			childX += childWidth
		}
	}
	x := left
	for _, root := range roots {
		rootWidth := width * root.weight / total
		layout(root, x, rootWidth, 0, top)
		x += rootWidth
	}
	return geometries
}

func eventSpans(events []*checker.Event, byID map[string]*checker.Event, rootID string) map[string]eventSpan {
	spans := make(map[string]eventSpan, len(events))
	cache := make(map[string]depthResult, len(events))
	ordered := append([]*checker.Event(nil), events...)
	for position, event := range events {
		spans[event.ID] = eventSpan{first: position, last: position}
		eventDepth(event, byID, rootID, cache)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return cache[ordered[i].ID].depth > cache[ordered[j].ID].depth })
	for _, event := range ordered {
		if !cache[event.ID].valid || event.ParentID == rootID {
			continue
		}
		parent, ok := spans[event.ParentID]
		if !ok {
			continue
		}
		child := spans[event.ID]
		if child.first < parent.first {
			parent.first = child.first
		}
		if child.last > parent.last {
			parent.last = child.last
		}
		spans[event.ParentID] = parent
	}
	return spans
}

func eventRows(events []*checker.Event, byID map[string]*checker.Event, rootID string, spans map[string]eventSpan) map[string]int {
	cache := make(map[string]depthResult, len(events))
	ordered := append([]*checker.Event(nil), events...)
	for _, event := range ordered {
		eventDepth(event, byID, rootID, cache)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return cache[ordered[i].ID].depth < cache[ordered[j].ID].depth })
	rows := make(map[string]int, len(events))
	occupied := make(map[int][]eventSpan)
	for _, event := range ordered {
		row := cache[event.ID].depth
		if cache[event.ID].valid && event.ParentID != rootID {
			if parentRow, ok := rows[event.ParentID]; ok && row <= parentRow {
				row = parentRow + 1
			}
		}
		span := spans[event.ID]
		position := 0
		for {
			intervals := occupied[row]
			position = sort.Search(len(intervals), func(i int) bool { return intervals[i].last >= span.first })
			if position == len(intervals) || intervals[position].first > span.last {
				break
			}
			row++
		}
		rows[event.ID] = row
		intervals := append(occupied[row], eventSpan{})
		copy(intervals[position+1:], intervals[position:])
		intervals[position] = span
		occupied[row] = intervals
	}
	return rows
}
