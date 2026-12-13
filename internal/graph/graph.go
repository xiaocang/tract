package graph

import (
	"bytes"
	"encoding/xml"

	"github.com/xiaocang/tract/checker"
)

// View selects how the overview icicle arranges frames.
type View string

const (
	ViewEvents View = "events"
	ViewStack  View = "stack"
)

// SourceKey identifies one event inside one evidence file.
type SourceKey struct {
	ScopeID string
	EventID string
}

// Input is one evidence file and everything the renderer knows about it.
//
// Sources is a per-file overlay: it never mutates checker.Event, and it can
// only add display information (native event.src merged with contract anchor
// backfill). Keeping it per file means two evidence files can never collide on
// the same scope_id/event_id.
type Input struct {
	Path         string
	Evidence     *checker.Evidence
	Report       *checker.Report
	Contract     *checker.Contract
	Sources      map[SourceKey]*checker.Source
	EmptyMessage string
}

// source resolves the display source for one event: the overlay wins, and pure
// evidence mode falls back to the event's own src.
func (in Input) source(scopeID string, event *checker.Event) *checker.Source {
	if in.Sources != nil {
		if src, ok := in.Sources[SourceKey{ScopeID: scopeID, EventID: event.ID}]; ok {
			return src
		}
	}
	return event.Src
}

type depthResult struct {
	depth int
	valid bool
}

type eventSpan struct {
	first int
	last  int
}

func escape(value string) string {
	var output bytes.Buffer
	_ = xml.EscapeText(&output, []byte(value))
	return output.String()
}

func label(value string, limit int) string {
	if limit < 1 {
		return ""
	}
	end, count := 0, 0
	for offset := range value {
		if count == limit-1 {
			end = offset
		}
		if count == limit {
			return value[:end] + "…"
		}
		count++
	}
	return value
}

func eventDepth(event *checker.Event, byID map[string]*checker.Event, rootID string, cache map[string]depthResult) (int, bool) {
	path := []*checker.Event{}
	seen := map[string]bool{}
	current := event
	base := depthResult{depth: -1, valid: true}
	for {
		if result, ok := cache[current.ID]; ok {
			base = result
			break
		}
		if seen[current.ID] {
			base = depthResult{}
			break
		}
		seen[current.ID] = true
		path = append(path, current)
		if current.ParentID == "" || current.ParentID == rootID {
			break
		}
		current = byID[current.ParentID]
		if current == nil {
			base = depthResult{}
			break
		}
	}
	for index := len(path) - 1; index >= 0; index-- {
		if base.valid {
			base.depth++
		}
		cache[path[index].ID] = base
	}
	result := cache[event.ID]
	return result.depth, result.valid
}

func scopeVerdict(input Input, scope *checker.Subtree, matches int) string {
	if input.Report == nil || scope.Root == nil || scope.Root.Name != input.Report.Scope || matches != 1 {
		return ""
	}
	switch input.Report.Code {
	case 0:
		return "PASS"
	case 1:
		return "FAIL"
	case 2:
		return "INSUF"
	default:
		return ""
	}
}
