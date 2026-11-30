package graph

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"

	"github.com/xiaocang/tract/checker"
)

type Input struct {
	Path     string
	Evidence *checker.Evidence
	Report   *checker.Report
	Contract *checker.Contract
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
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return value
}

type depthResult struct {
	depth int
	valid bool
}

type eventSpan struct {
	first int
	last  int
}

func eventSpans(events []*checker.Event, byID map[string]*checker.Event, rootID string) map[string]eventSpan {
	spans := make(map[string]eventSpan, len(events))
	cache := make(map[string]depthResult, len(events))
	ordered := append([]*checker.Event(nil), events...)
	for position, event := range events {
		spans[event.ID] = eventSpan{first: position, last: position}
		eventDepth(event, byID, rootID, cache)
	}
	sort.SliceStable(ordered, func(left, right int) bool {
		return cache[ordered[left].ID].depth > cache[ordered[right].ID].depth
	})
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
	sort.SliceStable(ordered, func(left, right int) bool {
		return cache[ordered[left].ID].depth < cache[ordered[right].ID].depth
	})
	firstChild := make(map[string]bool)
	for _, event := range ordered {
		if !cache[event.ID].valid || event.ParentID == rootID || firstChild[event.ParentID] {
			continue
		}
		parent, ok := spans[event.ParentID]
		if !ok {
			continue
		}
		child := spans[event.ID]
		child.first = parent.first
		spans[event.ID] = child
		firstChild[event.ParentID] = true
	}
	return spans
}

func eventRows(events []*checker.Event, byID map[string]*checker.Event, rootID string, spans map[string]eventSpan) map[string]int {
	cache := make(map[string]depthResult, len(events))
	ordered := append([]*checker.Event(nil), events...)
	for _, event := range ordered {
		eventDepth(event, byID, rootID, cache)
	}
	sort.SliceStable(ordered, func(left, right int) bool {
		return cache[ordered[left].ID].depth < cache[ordered[right].ID].depth
	})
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
			position = sort.Search(len(intervals), func(index int) bool {
				return intervals[index].last >= span.first
			})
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

func eventAttributes(event *checker.Event) (string, error) {
	type field struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	var fields []field
	var collect func(string, any, bool) error
	collect = func(key string, value any, flatten bool) error {
		if object, ok := value.(map[string]any); ok && flatten {
			keys := make([]string, 0, len(object))
			for child := range object {
				keys = append(keys, child)
			}
			sort.Strings(keys)
			for _, child := range keys {
				if err := collect(key+"."+child, object[child], false); err != nil {
					return err
				}
			}
			return nil
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		fields = append(fields, field{Key: key, Value: string(raw)})
		return nil
	}
	keys := make([]string, 0, len(event.Data))
	for key := range event.Data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := collect(key, event.Data[key], true); err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	errorJSON, err := json.Marshal(event.Err)
	if err != nil {
		return "", err
	}
	prettyJSON, err := json.MarshalIndent(event, "", "  ")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(` data-fields="%s" data-error="%s" data-json="%s"`, escape(string(encoded)), escape(string(errorJSON)), escape(string(prettyJSON))), nil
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
	if input.Report == nil || scope.Root == nil || scope.Root.Name != input.Report.Scope {
		return ""
	}
	if matches != 1 {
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

func Render(inputs []Input) ([]byte, error) {
	var body bytes.Buffer
	y := 44
	scopeNumber := 0
	counts := map[string]int{}
	for index, input := range inputs {
		if input.Evidence == nil || input.Evidence.Meta == nil {
			return nil, fmt.Errorf("input %d has no evidence", index)
		}
		matches := 0
		if input.Report != nil {
			for _, candidate := range input.Evidence.Subtrees {
				if candidate != nil && candidate.Root != nil && candidate.Root.Name == input.Report.Scope {
					matches++
				}
			}
		}
		scopes := append([]*checker.Subtree(nil), input.Evidence.Subtrees...)
		scopeVerdicts := make(map[*checker.Subtree]string, len(scopes))
		scopeReports := make(map[*checker.Subtree]*checker.Report, len(scopes))
		forbiddenEvents := make(map[*checker.Subtree]map[string]bool, len(scopes))
		for _, scope := range scopes {
			if scope == nil {
				continue
			}
			verdict := scopeVerdict(input, scope, matches)
			if input.Contract != nil && scope.Root != nil && scope.Root.Name == input.Contract.Scope {
				scopeReport, err := checker.Check(input.Contract, &checker.Evidence{
					Meta: input.Evidence.Meta, Subtrees: []*checker.Subtree{scope},
				})
				if err != nil {
					return nil, fmt.Errorf("scope %s: %w", scope.ScopeID, err)
				}
				verdict = scopeVerdict(Input{Report: scopeReport}, scope, 1)
				scopeReports[scope] = scopeReport
				for _, result := range scopeReport.Rules {
					if result.Status != checker.Fail || result.Kind != "invariant" {
						continue
					}
					for _, invariant := range input.Contract.Invariants {
						if invariant.ID != result.ID || invariant.When != "" || invariant.OnError != "" {
							continue
						}
						for _, name := range invariant.Forbids {
							if forbiddenEvents[scope] == nil {
								forbiddenEvents[scope] = make(map[string]bool)
							}
							forbiddenEvents[scope][name] = true
						}
					}
				}
			}
			scopeVerdicts[scope] = verdict
			counts[verdict]++
		}
		rank := map[string]int{"FAIL": 0, "INSUF": 1, "PASS": 2, "": 3}
		sort.SliceStable(scopes, func(left, right int) bool {
			return rank[scopeVerdicts[scopes[left]]] < rank[scopeVerdicts[scopes[right]]]
		})
		for _, scope := range scopes {
			if scope == nil {
				continue
			}
			scopeNumber++
			verdict := scopeVerdicts[scope]
			laneStart := y
			fmt.Fprintf(&body, `<g class="lane" data-input="%d" data-verdict="%s">`, index, verdict)
			closeText := "NO CLOSE RECORD"
			if scope.Close != nil {
				closeText = fmt.Sprintf("complete=%t pending_async=%d", scope.Close.Complete, scope.Close.PendingAsync)
			}
			name := scope.ScopeID
			detail := "trace " + scope.TraceID + " · scope " + scope.ScopeID + " · " + closeText
			class := "scope-header"
			if !scope.Closed() {
				class += " incomplete"
			}
			attributes := ""
			if scope.Root != nil {
				name = scope.Root.Name + " · " + scope.ScopeID
				rootJSON, err := json.Marshal(scope.Root)
				if err != nil {
					return nil, err
				}
				detail += " · " + string(rootJSON)
				class += " event"
				attributes = ` tabindex="0"`
				extra, err := eventAttributes(scope.Root)
				if err != nil {
					return nil, err
				}
				attributes += extra
			}
			color := "#DAFBE1"
			if !scope.Closed() {
				color = "#FFF1C2"
			}
			switch verdict {
			case "FAIL":
				color = "#FFDCE0"
			case "INSUF":
				color = "#FFF1C2"
			case "PASS":
				color = "#DAFBE1"
			}
			if verdict != "" {
				closeText = verdict + " (scope-only) · " + closeText
			}
			fmt.Fprintf(&body, `<g class="%s"%s data-detail="%s"><rect x="12" y="%d" width="976" height="20" rx="1" fill="%s"/><text x="18" y="%d" fill="#1F2328">%s</text><text x="985" y="%d" text-anchor="end" fill="#57606A">%s</text></g>`,
				class, attributes, escape(detail), y, color, y+14, escape(label(name, 80)), y+14, escape(closeText))
			y += 21
			events := append([]*checker.Event(nil), scope.Events...)
			sort.SliceStable(events, func(i, j int) bool { return events[i].Seq < events[j].Seq })
			byID := make(map[string]*checker.Event, len(events))
			for _, event := range events {
				byID[event.ID] = event
			}
			rootID := ""
			if scope.Root != nil {
				rootID = scope.Root.ID
			}
			visible := events[:0]
			for _, event := range events {
				if event.ID != rootID {
					visible = append(visible, event)
				}
			}
			events = visible
			if len(events) > 0 || (scope.Root != nil && input.Contract != nil) {
				slots := len(events)
				if !scope.Closed() {
					slots++
				}
				if slots == 0 {
					slots = 1
				}
				width := 976.0 / float64(slots)
				maxDepth := 0
				depthCache := make(map[string]depthResult, len(events))
				spans := eventSpans(events, byID, rootID)
				rows := eventRows(events, byID, rootID, spans)
				type point struct {
					x float64
					y int
				}
				points := make(map[string]point, len(events))
				if scope.Root != nil {
					points[rootID] = point{x: 18, y: y - 21}
				}
				for position, event := range events {
					span := spans[event.ID]
					x := 12 + float64(span.first)*width
					frameWidth := float64(span.last-span.first+1) * width
					_, resolved := eventDepth(event, byID, rootID, depthCache)
					row := rows[event.ID]
					if row > maxDepth {
						maxDepth = row
					}
					eventY := y + 21*row
					points[event.ID] = point{x: x + frameWidth/2, y: eventY}
					detail, err := json.Marshal(event)
					if err != nil {
						return nil, err
					}
					fill := "#EAF7EE"
					if !scope.Closed() {
						fill = "#FEF6D8"
					} else if position%2 != 0 {
						fill = "#DCEFE2"
					}
					if verdict == "FAIL" {
						fill = "#FCE8EA"
						if position%2 != 0 {
							fill = "#F9D5D9"
						}
					} else if verdict == "INSUF" {
						fill = "#FEF6D8"
					}
					textColor := "#1F2328"
					if forbiddenEvents[scope][event.Name] {
						fill = "#CF222E"
						textColor = "#FFFFFF"
					}
					text := fmt.Sprintf("#%d %s", event.Seq, event.Name)
					if len(event.Data) > 0 {
						data, err := json.Marshal(event.Data)
						if err != nil {
							return nil, err
						}
						text += " " + string(data)
					}
					if len(event.Err) > 0 {
						detail, err := json.Marshal(event.Err)
						if err != nil {
							return nil, err
						}
						text += " ERR " + string(detail)
					}
					limit := int((frameWidth - 8) / 7)
					detailText := string(detail)
					if !resolved {
						detailText += " (parent chain unresolved within this scope)"
					}
					extra, err := eventAttributes(event)
					if err != nil {
						return nil, err
					}
					nodeClass := "event node"
					if forbiddenEvents[scope][event.Name] {
						nodeClass += " violation"
					}
					fmt.Fprintf(&body, `<g class="%s" tabindex="0" data-scope="%d" data-id="%s" data-parent="%s"%s data-detail="%s"><rect x="%.2f" y="%d" width="%.2f" height="20" rx="1" fill="%s" stroke="#FFFFFF"/>`,
						nodeClass, scopeNumber, escape(event.ID), escape(event.ParentID), extra, escape(detailText), x, eventY, frameWidth, fill)
					if parent := byID[event.ParentID]; parent != nil && parent.Kind == "spawn" {
						fmt.Fprintf(&body, `<rect x="%.2f" y="%d" width="2" height="20" fill="#8250DF"/>`, x+1, eventY)
					}
					if limit > 1 {
						fmt.Fprintf(&body, `<text x="%.2f" y="%d" fill="%s">%s</text>`, x+4, eventY+14, textColor, escape(label(text, limit)))
					}
					body.WriteString(`</g>`)
				}
				for _, event := range events {
					parent := byID[event.ParentID]
					parentPoint, parentOK := points[event.ParentID]
					childPoint, childOK := points[event.ID]
					if parent == nil || parent.Kind != "spawn" || !parentOK || !childOK {
						continue
					}
					fmt.Fprintf(&body, `<path class="async-link" data-scope="%d" data-from="%s" data-to="%s" d="M %.2f %d C %.2f %d %.2f %d %.2f %d" fill="none" stroke="#8250DF" stroke-width="1.5" stroke-dasharray="3 2" pointer-events="none" visibility="hidden"/>`,
						scopeNumber, escape(parent.ID), escape(event.ID), parentPoint.x, parentPoint.y+20, parentPoint.x, childPoint.y, childPoint.x, parentPoint.y+20, childPoint.x, childPoint.y)
				}
				if input.Contract != nil && scopeReports[scope] != nil {
					for _, invariant := range input.Contract.Invariants {
						if len(invariant.Precedes) != 2 || invariant.When != "" {
							continue
						}
						var status checker.Status
						for _, result := range scopeReports[scope].Rules {
							if result.ID == invariant.ID {
								status = result.Status
								break
							}
						}
						if status != checker.Pass && status != checker.Fail {
							continue
						}
						var first, second *checker.Event
						firstCount, secondCount := 0, 0
						for _, event := range scope.Events {
							if event.Name == invariant.Precedes[0] {
								first, firstCount = event, firstCount+1
							}
							if event.Name == invariant.Precedes[1] {
								second, secondCount = event, secondCount+1
							}
						}
						if firstCount != 1 || secondCount != 1 {
							continue
						}
						from, fromOK := points[first.ID]
						to, toOK := points[second.ID]
						if !fromOK || !toOK {
							continue
						}
						color, operator := "#0969DA", "<"
						if status == checker.Fail {
							color, operator = "#CF222E", ">="
						}
						arcY := min(from.y, to.y) - 8
						fmt.Fprintf(&body, `<g class="rule-link" data-input="%d" data-rule="%s" visibility="hidden" pointer-events="none"><path d="M %.2f %d Q %.2f %d %.2f %d" fill="none" stroke="%s" stroke-width="2" marker-end="url(#rule-arrow)"/><text x="%.2f" y="%d" text-anchor="middle" fill="%s">seq %d %s %d</text></g>`,
							index, escape(invariant.ID), from.x, from.y, (from.x+to.x)/2, arcY, to.x, to.y, color, (from.x+to.x)/2, arcY-2, color, first.Seq, escape(operator), second.Seq)
					}
					for _, invariant := range input.Contract.Invariants {
						if len(invariant.Preserve) == 0 || invariant.When != "" {
							continue
						}
						var status checker.Status
						for _, result := range scopeReports[scope].Rules {
							if result.ID == invariant.ID {
								status = result.Status
								break
							}
						}
						var first, second *checker.Event
						firstCount, secondCount := 0, 0
						for _, event := range scope.Events {
							if event.Name == invariant.From {
								first, firstCount = event, firstCount+1
							}
							if event.Name == invariant.To {
								second, secondCount = event, secondCount+1
							}
						}
						if firstCount != 1 || secondCount != 1 {
							continue
						}
						from, fromOK := points[first.ID]
						to, toOK := points[second.ID]
						if !fromOK || !toOK {
							continue
						}
						var fields []string
						for _, field := range invariant.Preserve {
							firstValue, firstOK := first.Data[field]
							secondValue, secondOK := second.Data[field]
							if !firstOK || !secondOK {
								continue
							}
							firstJSON, err := json.Marshal(firstValue)
							if err != nil {
								return nil, err
							}
							secondJSON, err := json.Marshal(secondValue)
							if err != nil {
								return nil, err
							}
							fields = append(fields, fmt.Sprintf("%s: %s → %s", field, firstJSON, secondJSON))
						}
						if len(fields) == 0 {
							continue
						}
						color := "#0969DA"
						if status == checker.Fail {
							color = "#CF222E"
						} else if status != checker.Pass {
							color = "#9A6700"
						}
						arcY := min(from.y, to.y) - 8
						fmt.Fprintf(&body, `<g class="rule-link" data-input="%d" data-rule="%s" visibility="hidden" pointer-events="none"><path d="M %.2f %d Q %.2f %d %.2f %d" fill="none" stroke="%s" stroke-width="2" marker-end="url(#rule-arrow)"/><text x="%.2f" y="%d" text-anchor="middle" fill="%s">%s</text></g>`,
							index, escape(invariant.ID), from.x, from.y, (from.x+to.x)/2, arcY, to.x, to.y, color, (from.x+to.x)/2, arcY-2, color, escape(label(strings.Join(fields, " · "), 100)))
					}
				}
				if !scope.Closed() {
					x := 12 + float64(len(events))*width
					fmt.Fprintf(&body, `<g class="ghost"><rect x="%.2f" y="%d" width="%.2f" height="20" fill="url(#ghost-stripe)" stroke="#BF8700" stroke-dasharray="4 2"/><text x="%.2f" y="%d" fill="#6A4B00">%s</text></g>`,
						x, y, width, x+4, y+14, escape(label("incomplete closure", int((width-8)/7))))
				}
				y += 21 * (maxDepth + 1)
			}
			fmt.Fprintf(&body, `<metadata data-lane-height="%d"/></g>`, y-laneStart+10)
			y += 10
		}
		y += 8
	}
	for index, input := range inputs {
		summary := fmt.Sprintf("File %d: %s · run %s · %s", index+1, input.Path, input.Evidence.Meta.RunID, input.Evidence.Meta.SDK)
		if input.Report != nil {
			status := []string{"PASS", "FAIL", "INSUF"}
			if input.Report.Code >= 0 && input.Report.Code < len(status) {
				summary += " · overall " + status[input.Report.Code]
			}
		}
		fmt.Fprintf(&body, `<text x="12" y="%d" fill="#1F2328" font-weight="bold">%s</text>`, y, escape(label(summary, 125)))
		y += 9
		if input.Report != nil {
			for _, verdict := range input.Report.Rules {
				text := fmt.Sprintf("%s %s: %s", verdict.Status, verdict.ID, verdict.Reason)
				fmt.Fprintf(&body, `<text class="rule-filter" tabindex="0" role="button" data-input="%d" data-rule="%s" x="18" y="%d" fill="#57606A"><title>Show available event relationships for %s</title>%s</text>`, index, escape(verdict.ID), y+13, escape(verdict.ID), escape(label(text, 140)))
				y += 18
			}
		}
		y += 8
	}
	height := y + 360
	var result bytes.Buffer
	health := fmt.Sprintf("scope-only: %d FAIL · %d INSUF · %d PASS · %d unrated", counts["FAIL"], counts["INSUF"], counts["PASS"], counts[""])
	fmt.Fprintf(&result, `<svg xmlns="http://www.w3.org/2000/svg" width="1000" height="%d" viewBox="0 0 1000 %d" role="img" aria-label="tract evidence graph"><style><![CDATA[.node{cursor:pointer}.dark .background{fill:#171b21}.dark text{fill:#e6edf3}.dark .bar{fill:#252a31}.dark .panel{fill:#252a31;stroke:#51606e}.dark .node rect:first-of-type{fill:#29434d;stroke:#171b21}.dark .scope-header rect{fill:#163829}.dark .scope-header.incomplete rect{fill:#4e3410}.match rect:first-of-type{stroke:#0969da;stroke-width:2}]]></style><rect class="background" width="1000" height="%d" fill="#FFFFFF"/><g font-family="ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" font-size="11"><rect class="bar" width="1000" height="27" fill="#F6F8FA"/><text x="12" y="18" fill="#1F2328" font-weight="bold">tract · evidence graph</text><text x="610" y="18" text-anchor="end" fill="#57606A">%s</text><g id="search" tabindex="0" role="button" aria-label="Search events"><rect class="panel" x="630" y="4" width="110" height="19" rx="2" fill="#FFFFFF" stroke="#D0D7DE"/><text x="685" y="18" text-anchor="middle" fill="#0969DA">Search /</text></g><g id="reset" tabindex="0" role="button" aria-label="Reset view"><rect class="panel" x="750" y="4" width="110" height="19" rx="2" fill="#FFFFFF" stroke="#D0D7DE"/><text x="805" y="18" text-anchor="middle" fill="#0969DA">Reset</text></g><g id="theme" tabindex="0" role="button" aria-label="Toggle theme"><rect class="panel" x="870" y="4" width="118" height="19" rx="2" fill="#FFFFFF" stroke="#D0D7DE"/><text x="929" y="18" text-anchor="middle" fill="#0969DA">Light / Dark</text></g>`, height, height, height, health)
	result.WriteString(`<defs><pattern id="ghost-stripe" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="6" height="6" fill="#fff1c2"/><rect width="2" height="6" fill="#f3dfaa"/></pattern><marker id="rule-arrow" markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto"><path d="M 0 0 L 6 3 L 0 6 z" fill="context-stroke"/></marker></defs><style><![CDATA[.dark .lane[data-verdict="FAIL"] .scope-header rect{fill:#5e191e}.dark .lane[data-verdict="INSUF"] .scope-header rect{fill:#4e3410}.dark .lane[data-verdict="FAIL"] .node rect:first-of-type{fill:#4a252a}.dark .lane[data-verdict="INSUF"] .node rect:first-of-type{fill:#4a3c22}.dark .lane .node.violation rect:first-of-type{fill:#c92a2a}.dark .ghost rect{fill:#4a3c22}.dark #drawer-content{color:#e6edf3!important}.rule-filter{cursor:pointer;text-decoration:underline}]]></style>`)
	if scopeNumber > 0 {
		x := 0.0
		for _, item := range []struct{ verdict, color string }{
			{"FAIL", "#cf222e"}, {"INSUF", "#bf8700"}, {"PASS", "#2da44e"}, {"", "#8c959f"},
		} {
			width := 1000 * float64(counts[item.verdict]) / float64(scopeNumber)
			if width > 0 {
				name := item.verdict
				if name == "" {
					name = "UNATTRIBUTED"
				}
				fmt.Fprintf(&result, `<rect class="status-filter" data-status="%s" tabindex="0" role="button" aria-label="Show %s scopes" x="%.2f" y="27" width="%.2f" height="4" fill="%s"><title>%s: %d</title></rect>`, escape(item.verdict), escape(name), x, width, item.color, escape(name), counts[item.verdict])
				x += width
			}
		}
	}
	result.Write(body.Bytes())
	fmt.Fprintf(&result, `<rect class="bar" x="0" y="%d" width="1000" height="24" fill="#F6F8FA"/><text id="status" x="12" y="%d" fill="#57606A">Hover for details · click to inspect · Esc resets · / searches</text><g id="drawer" visibility="hidden"><rect class="panel" x="10" y="%d" width="980" height="320" fill="#FFFFFF" stroke="#D0D7DE"/><text x="20" y="%d" fill="#1F2328">Selected event JSON</text><foreignObject x="20" y="%d" width="960" height="250"><div xmlns="http://www.w3.org/1999/xhtml" id="drawer-content" style="height:100%%;overflow:auto;color:#1f2328;font:11px ui-monospace,monospace"><pre id="drawer-text" style="margin:0;white-space:pre"></pre></div></foreignObject><g id="copy" role="button" tabindex="0"><rect class="panel" x="20" y="%d" width="110" height="22" fill="#FFFFFF" stroke="#D0D7DE"/><text x="28" y="%d" fill="#0969DA">Copy JSON</text></g><text id="copy-status" x="145" y="%d" fill="#57606A"></text></g>`, y, y+16, y+29, y+47, y+56, y+310, y+325, y+325)
	fmt.Fprintf(&result, `<g id="filter" role="button" tabindex="0" aria-label="Toggle passing scopes"><rect class="panel" x="862" y="%d" width="126" height="19" fill="#FFFFFF" stroke="#D0D7DE"/><text x="873" y="%d" fill="#0969DA">Hide PASS</text></g>`, y+2, y+16)
	result.WriteString(`<g id="card" visibility="hidden" pointer-events="none"><rect id="card-background" class="panel" x="0" y="0" width="320" height="74" rx="3" fill="#FFFFFF" stroke="#D0D7DE"/><g id="card-content"/></g></g><script><![CDATA[
(() => {
  const root = document.documentElement;
  const events = Array.from(document.querySelectorAll('.event'));
  const lanes = Array.from(document.querySelectorAll('.lane'));
  const laneHeights = new Map(lanes.map(lane => [lane, Number(lane.querySelector('[data-lane-height]').dataset.laneHeight)]));
  const drawer = document.getElementById('drawer');
  const closeDrawer = document.createElementNS('http://www.w3.org/2000/svg', 'g');
  closeDrawer.id = 'close-drawer';
  closeDrawer.setAttribute('role', 'button');
  closeDrawer.setAttribute('tabindex', '0');
  closeDrawer.setAttribute('aria-label', 'Close event details');
  const closeRect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
  closeRect.setAttribute('x', '820');
  closeRect.setAttribute('y', String(Number(drawer.querySelector('rect').getAttribute('y')) + 8));
  closeRect.setAttribute('width', '150');
  closeRect.setAttribute('height', '22');
  closeRect.setAttribute('class', 'panel');
  closeRect.setAttribute('fill', '#FFFFFF');
  closeRect.setAttribute('stroke', '#D0D7DE');
  const closeText = document.createElementNS('http://www.w3.org/2000/svg', 'text');
  closeText.setAttribute('x', '830');
  closeText.setAttribute('y', String(Number(closeRect.getAttribute('y')) + 15));
  closeText.setAttribute('fill', '#0969DA');
  closeText.textContent = 'Close details';
  closeDrawer.append(closeRect, closeText);
  drawer.appendChild(closeDrawer);
  const card = document.getElementById('card');
  const status = document.getElementById('status');
  const initial = status.textContent;
  let current = '';
  let focused = null;
  let timer = null;
  let hidePassing = false;
  let selected = null;
  let selectedRule = null;
  function layoutLanes() {
    const offsets = new Map();
    lanes.forEach(lane => {
      const input = lane.dataset.input;
      const offset = offsets.get(input) || 0;
      if (lane.style.display === 'none') {
        offsets.set(input, offset + laneHeights.get(lane));
      } else {
        lane.setAttribute('transform', 'translate(0 ' + (-offset) + ')');
      }
    });
  }
  function clear() { events.forEach(event => { event.style.opacity = ''; event.classList.remove('match'); }); }
  function search() {
    const query = window.prompt('Search event details');
    if (query === null) return;
    if (focused || hidePassing || selected !== null || selectedRule !== null) reset();
    const term = query.toLowerCase();
    let count = 0;
    events.forEach(event => {
      const match = event.dataset.detail.toLowerCase().includes(term);
      event.style.opacity = match ? '1' : '0.2';
      event.classList.toggle('match', !!term && match);
      if (term && match) count++;
    });
    status.textContent = term ? count + ' matching events' : initial;
  }
  function reset() {
    clear();
    events.forEach(event => {
      event.style.display = '';
      const rect = event.querySelector('rect');
      const text = event.querySelector('text');
      if (rect && rect.dataset.originalX !== undefined) {
        rect.setAttribute('x', rect.dataset.originalX);
        rect.setAttribute('width', rect.dataset.originalWidth);
        if (text) text.setAttribute('x', text.dataset.originalX);
        event.querySelectorAll('rect:not(:first-of-type)').forEach(marker => { marker.style.display = ''; });
      }
    });
    focused = null;
    hidePassing = false;
    selected = null;
    selectedRule = null;
    lanes.forEach(lane => { lane.style.display = ''; });
    layoutLanes();
    drawer.setAttribute('visibility', 'hidden');
    card.setAttribute('visibility', 'hidden');
    document.querySelectorAll('.async-link').forEach(link => link.setAttribute('visibility', 'hidden'));
    document.querySelectorAll('.rule-link').forEach(link => link.setAttribute('visibility', 'hidden'));
    status.textContent = initial;
  }
  function activate(id, action) {
    const button = document.getElementById(id);
    button.addEventListener('click', action);
    button.addEventListener('keydown', event => {
      if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); action(); }
    });
  }
  activate('search', search);
  activate('reset', reset);
  activate('theme', () => root.classList.toggle('dark'));
  activate('close-drawer', () => drawer.setAttribute('visibility', 'hidden'));
  document.querySelectorAll('.rule-filter').forEach(control => {
    function selectRule() {
      const key = control.dataset.input + ':' + control.dataset.rule;
      const next = selectedRule === key ? null : key;
      reset();
      selectedRule = next;
      if (next === null) return;
      let count = 0;
      document.querySelectorAll('.rule-link').forEach(link => {
        if (link.dataset.input === control.dataset.input && link.dataset.rule === control.dataset.rule) {
          link.setAttribute('visibility', 'visible');
          count++;
        }
      });
      status.textContent = count ? count + ' scope relationships for ' + control.dataset.rule : 'No unambiguous event relationships available';
    }
    control.addEventListener('click', selectRule);
    control.addEventListener('keydown', event => {
      if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); selectRule(); }
    });
  });
  document.querySelectorAll('.status-filter').forEach(control => {
    function select() {
      const next = selected === control.dataset.status ? null : control.dataset.status;
      reset();
      selected = next;
      lanes.forEach(lane => { lane.style.display = selected !== null && lane.dataset.verdict !== selected ? 'none' : ''; });
      layoutLanes();
    }
    control.addEventListener('click', select);
    control.addEventListener('keydown', event => {
      if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); select(); }
    });
  });
  activate('filter', () => {
    const next = !hidePassing;
    reset();
    hidePassing = next;
    lanes.forEach(lane => { lane.style.display = hidePassing && lane.dataset.verdict === 'PASS' ? 'none' : ''; });
    layoutLanes();
  });
  activate('copy', async () => {
    try { await navigator.clipboard.writeText(current); document.getElementById('copy-status').textContent = 'Copied'; }
    catch (_) { document.getElementById('copy-status').textContent = 'Copy unavailable'; }
  });
  events.forEach(event => {
    const json = event.dataset.json;
    event.addEventListener('dblclick', () => {
      if (focused === event) reset();
    });
    event.addEventListener('mouseenter', pointer => {
      let summary = {};
      try { summary = JSON.parse(json); } catch (_) {}
      status.textContent = (summary.name || 'scope') + ' · ' + (summary.kind || 'scope');
      if ((!focused || focused.classList.contains('scope-header')) && event.classList.contains('node')) {
        document.querySelectorAll('.async-link').forEach(link => {
          if (link.dataset.scope === event.dataset.scope && (link.dataset.from === event.dataset.id || link.dataset.to === event.dataset.id)) link.setAttribute('visibility', 'visible');
        });
      }
      clearTimeout(timer);
      timer = setTimeout(() => {
        let data = {};
        try { data = JSON.parse(json); } catch (_) {}
        const content = document.getElementById('card-content');
        content.replaceChildren();
        let y = 18;
        function line(value, color) {
          const text = document.createElementNS('http://www.w3.org/2000/svg', 'text');
          text.setAttribute('x', '10'); text.setAttribute('y', String(y));
          text.setAttribute('fill', color); text.textContent = value.slice(0, 44);
          content.appendChild(text); y += 16;
        }
        line((data.name || 'scope') + '  [' + (data.kind || 'scope') + ']  #' + (data.seq ?? ''), '#1f2328');
        line((data.trace_id || '') + ' · ' + (data.scope_id || '') + ' · id ' + (data.id || ''), '#57606a');
        if (data.parent_id) line('parent ' + data.parent_id, '#57606a');
        if (event.dataset.detail.endsWith('(parent chain unresolved within this scope)')) line('parent chain unresolved', '#9a6700');
        if (event.dataset.error && event.dataset.error !== 'null') line('ERR  ' + event.dataset.error, '#cf222e');
        const fields = JSON.parse(event.dataset.fields || 'null') || [];
        if (fields.length) line('DATA', '#57606a');
        fields.slice(0, 6).forEach(({key, value}) => {
          line(key + ': ' + value, value.startsWith('"') ? '#0a3069' : '#0550ae');
        });
        if (fields.length > 6) line('+' + (fields.length - 6) + ' more fields', '#57606a');
        document.getElementById('card-background').setAttribute('height', String(y + 4));
        const point = root.createSVGPoint(); point.x = pointer.clientX; point.y = pointer.clientY;
        const position = point.matrixTransform(root.getScreenCTM().inverse());
        card.setAttribute('transform', 'translate(' + Math.max(0, Math.min(675, position.x + 12)) + ' ' + Math.max(30, position.y - y - 12) + ')');
        card.setAttribute('visibility', 'visible');
      }, 120);
    });
    event.addEventListener('mouseleave', () => { clearTimeout(timer); card.setAttribute('visibility', 'hidden'); document.querySelectorAll('.async-link').forEach(link => link.setAttribute('visibility', 'hidden')); status.textContent = initial; });
    event.addEventListener('click', () => {
      clearTimeout(timer);
      card.setAttribute('visibility', 'hidden');
      current = json;
      document.getElementById('drawer-text').textContent = json;
      document.getElementById('copy-status').textContent = '';
      drawer.setAttribute('visibility', 'visible');
      if (event.classList.contains('scope-header')) {
        const lane = event.closest('.lane');
        if (focused === event) { reset(); return; }
        if (focused || selectedRule !== null) reset();
        focused = event;
        lanes.forEach(other => { other.style.display = other === lane ? '' : 'none'; });
        layoutLanes();
        drawer.setAttribute('visibility', 'visible');
      }
      if (event.classList.contains('node')) {
        if (focused || selectedRule !== null) reset();
        focused = event;
        const lane = event.closest('.lane');
        lanes.forEach(other => { other.style.display = other === lane ? '' : 'none'; });
        layoutLanes();
        const nodes = events.filter(other => other.classList.contains('node'));
        const children = new Map();
        nodes.filter(node => node.dataset.scope === event.dataset.scope).forEach(node => {
          if (!children.has(node.dataset.parent)) children.set(node.dataset.parent, []);
          children.get(node.dataset.parent).push(node);
        });
        const subtree = new Set();
        const pending = [event];
        while (pending.length) {
          const node = pending.pop();
          if (subtree.has(node)) continue;
          subtree.add(node);
          (children.get(node.dataset.id) || []).forEach(child => pending.push(child));
        }
        let left = Infinity; let right = -Infinity;
        subtree.forEach(node => {
          const rect = node.querySelector('rect');
          left = Math.min(left, Number(rect.getAttribute('x')));
          right = Math.max(right, Number(rect.getAttribute('x')) + Number(rect.getAttribute('width')));
        });
        if (!(right > left)) return;
        nodes.forEach(node => {
          if (!subtree.has(node)) { node.style.display = 'none'; return; }
          const rect = node.querySelector('rect'); const text = node.querySelector('text');
          rect.dataset.originalX = rect.getAttribute('x'); rect.dataset.originalWidth = rect.getAttribute('width');
          const x = 12 + (Number(rect.dataset.originalX) - left) * 976 / (right - left);
          rect.setAttribute('x', String(x)); rect.setAttribute('width', String(Number(rect.dataset.originalWidth) * 976 / (right - left)));
          if (text) { text.dataset.originalX = text.getAttribute('x'); text.setAttribute('x', String(x + 4)); }
          node.querySelectorAll('rect:not(:first-of-type)').forEach(marker => { marker.style.display = 'none'; });
        });
        drawer.setAttribute('visibility', 'visible');
      }
    });
  });
  document.addEventListener('keydown', event => {
    if (event.key === '/' || ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'f')) { event.preventDefault(); search(); }
    if (event.key === 'Escape') reset();
    if (event.key.toLowerCase() === 'c' && current) document.getElementById('copy').dispatchEvent(new MouseEvent('click'));
  });
})();
]]></script></svg>`)
	return result.Bytes(), nil
}
