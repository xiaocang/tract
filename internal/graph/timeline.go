package graph

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/xiaocang/tract/checker"
)

type timelineEvent struct {
	// JSON is the original record, unmodified, for Inspect / Copy JSON.
	JSON string `json:"json"`
	Name string `json:"name"`
	// Seq is the event's int64 seq formatted in Go. The front end must not
	// scrape "seq" out of JSON: the original record keeps its field order, so a
	// nested data.seq can appear before the top-level one.
	Seq string `json:"seq"`
	// Src is the final display source after merging native src and anchors.
	Src   *checker.Source `json:"src,omitempty"`
	Flags int             `json:"flags"`
	Slot  []int           `json:"slot,omitempty"`
}

type timelineLink struct {
	From    int    `json:"from"`
	To      int    `json:"to"`
	Rule    string `json:"rule"`
	Status  string `json:"status"`
	Caption string `json:"caption"`
}

type timelineDetails struct {
	verdict    string
	incomplete bool
	closeError bool
	close      *string
	events     []timelineEvent
	ghost      string
	links      []timelineLink
}

func buildTimeline(input Input, scope *checker.Subtree, events []*checker.Event, root int, parents []int, unresolved []bool, report *checker.Report, contractRefs map[string]bool) (timelineDetails, error) {
	result := timelineDetails{incomplete: !scope.Closed(), closeError: scope.Close != nil && scope.Close.Err != nil, links: []timelineLink{}}
	var proof []bool
	if input.Contract != nil && scope.Root != nil && scope.Root.Name == input.Contract.Scope && len(contractRefs) > 0 {
		proof = markProofEvents(events, root, parents, contractRefs)
	}
	if report != nil {
		result.verdict = scopeVerdict(Input{Report: report}, scope, 1)
	} else {
		result.verdict = scopeVerdict(input, scope, 1)
	}
	if scope.Close != nil {
		if scope.Close.RawJSON != "" {
			text := scope.Close.RawJSON
			result.close = &text
		} else {
			data, err := json.Marshal(scope.Close)
			if err != nil {
				return result, err
			}
			text := string(data)
			result.close = &text
		}
	}
	view := make([]*checker.Event, len(events))
	for i, event := range events {
		copyEvent := *event
		copyEvent.ParentID = ""
		if parents[i] >= 0 {
			copyEvent.ParentID = events[parents[i]].ID
		}
		view[i] = &copyEvent
	}
	visible := make([]*checker.Event, 0, len(events))
	for i := range events {
		if i != root {
			visible = append(visible, view[i])
		}
	}
	byID := eventMap(view)
	spans := eventSpans(visible, byID, rootID(events, root))
	rows := eventRows(visible, byID, rootID(events, root), spans)
	result.events = make([]timelineEvent, len(events))
	for i, event := range events {
		encoded := event.RawJSON
		if encoded == "" {
			data, err := json.Marshal(event)
			if err != nil {
				return result, err
			}
			encoded = string(data)
		}
		flags := 0
		if unresolved[i] {
			flags |= 1
		}
		if event.Err != nil {
			flags |= 2
		}
		if len(proof) > i && proof[i] {
			flags |= 8
		}
		result.events[i] = timelineEvent{JSON: encoded, Name: event.Name, Seq: strconv.FormatInt(event.Seq, 10), Src: input.source(scope.ScopeID, event), Flags: flags}
		if i != root {
			span := spans[event.ID]
			result.events[i].Slot = []int{span.first, span.last, rows[event.ID]}
		}
	}
	for i := range events {
		if parents[i] >= 0 && events[parents[i]].Kind == "spawn" {
			result.links = append(result.links, timelineLink{From: parents[i], To: i, Caption: "async"})
		}
	}
	if input.Contract != nil && report != nil {
		for _, invariant := range input.Contract.Invariants {
			if invariant.When != "" {
				continue
			}
			status := statusForRule(report, invariant.ID)
			if invariant.OnError == "" && status == checker.Fail && len(invariant.Forbids) > 0 {
				for i, event := range events {
					for _, name := range invariant.Forbids {
						if name == event.Name {
							result.events[i].Flags |= 4
							break
						}
					}
				}
			}
			if len(invariant.Precedes) == 2 && (status == checker.Pass || status == checker.Fail) {
				from, fromCount := uniqueNamed(events, invariant.Precedes[0])
				to, toCount := uniqueNamed(events, invariant.Precedes[1])
				if fromCount == 1 && toCount == 1 {
					operator := "<"
					if status == checker.Fail {
						operator = ">="
					}
					result.links = append(result.links, timelineLink{From: from, To: to, Rule: invariant.ID, Status: string(status), Caption: fmt.Sprintf("seq %d %s %d", events[from].Seq, operator, events[to].Seq)})
				}
			}
			if len(invariant.Preserve) == 0 {
				continue
			}
			from, fromCount := uniqueNamed(events, invariant.From)
			to, toCount := uniqueNamed(events, invariant.To)
			if fromCount != 1 || toCount != 1 {
				continue
			}
			var fields []string
			for _, field := range invariant.Preserve {
				first, firstOK := events[from].Data[field]
				second, secondOK := events[to].Data[field]
				if !firstOK || !secondOK {
					continue
				}
				firstJSON, err := json.Marshal(first)
				if err != nil {
					return result, err
				}
				secondJSON, err := json.Marshal(second)
				if err != nil {
					return result, err
				}
				fields = append(fields, fmt.Sprintf("%s: %s → %s", field, firstJSON, secondJSON))
			}
			if len(fields) > 0 {
				result.links = append(result.links, timelineLink{From: from, To: to, Rule: invariant.ID, Status: string(status), Caption: strings.Join(fields, " · ")})
			}
		}
	}
	if !scope.Closed() {
		result.ghost = ghostReason(input, scope, report)
	}
	return result, nil
}

func markProofEvents(events []*checker.Event, root int, parents []int, refs map[string]bool) []bool {
	proof := make([]bool, len(events))
	for i, event := range events {
		if i == root || refs[event.Name] {
			for cur := i; cur >= 0 && !proof[cur]; cur = parents[cur] {
				proof[cur] = true
			}
		}
	}
	return proof
}

func eventMap(events []*checker.Event) map[string]*checker.Event {
	result := make(map[string]*checker.Event, len(events))
	for _, event := range events {
		result[event.ID] = event
	}
	return result
}
func rootID(events []*checker.Event, root int) string {
	if root < 0 {
		return ""
	}
	return events[root].ID
}
func statusForRule(report *checker.Report, id string) checker.Status {
	if report == nil {
		return ""
	}
	for _, v := range report.Rules {
		if v.ID == id {
			return v.Status
		}
	}
	return ""
}
func uniqueNamed(events []*checker.Event, name string) (int, int) {
	index, count := -1, 0
	for i, event := range events {
		if event.Name == name {
			index = i
			count++
		}
	}
	return index, count
}
func ghostReason(input Input, scope *checker.Subtree, report *checker.Report) string {
	parts := []string{}
	if scope.Close == nil {
		parts = append(parts, "no close record")
	} else {
		if !scope.Close.Complete {
			parts = append(parts, "complete=false")
		}
		if scope.Close.PendingAsync > 0 {
			parts = append(parts, fmt.Sprintf("pending_async=%d", scope.Close.PendingAsync))
		}
	}
	if input.Contract != nil && report != nil {
		observed := map[string]bool{}
		for _, event := range scope.Events {
			observed[event.Name] = true
		}
		var missing []string
		for _, inv := range input.Contract.Invariants {
			if inv.When != "" || inv.OnError != "" {
				continue
			}
			for _, name := range inv.Requires {
				if !observed[name] {
					missing = append(missing, name)
					observed[name] = true
				}
			}
		}
		if len(missing) > 0 {
			parts = append([]string{"not observed: " + strings.Join(missing, ", ")}, parts...)
		}
	}
	return strings.Join(parts, " · ")
}
