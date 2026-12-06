package graph

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/xiaocang/tract/checker"
)

const (
	svgWidth     = 1000
	statusTop    = 34
	statusHeight = 58
	overviewTop  = 104
	frameHeight  = 20
	rowStride    = 22
)

type graphModel struct {
	View      View               `json:"view,omitempty"`
	Files     []graphFile        `json:"files"`
	Frames    []graphFrame       `json:"frames"`
	AltFrames []graphFrame       `json:"altFrames,omitempty"`
	Forests   [][]*flameNode     `json:"-"`
	NodeIDs   map[*flameNode]int `json:"-"`
}

type graphFile struct {
	Path        string          `json:"path"`
	Run         string          `json:"run"`
	SDK         string          `json:"sdk"`
	Report      *checker.Report `json:"report,omitempty"`
	Roots       []int           `json:"roots"`
	AltRoots    []int           `json:"altRoots,omitempty"`
	Scopes      []graphScope    `json:"scopes"`
	Incomplete  int             `json:"incomplete"`
	CloseErrors int             `json:"closeErrors"`
}

type graphScope struct {
	ID         string            `json:"id"`
	Trace      string            `json:"trace"`
	Verdict    string            `json:"verdict"`
	Incomplete bool              `json:"incomplete"`
	CloseError bool              `json:"closeError"`
	Root       int               `json:"root"`
	Close      *string           `json:"close"`
	Events     []timelineEvent   `json:"events"`
	Ghost      string            `json:"ghost"`
	Links      []timelineLink    `json:"links"`
	Rules      map[string]string `json:"rules,omitempty"`
}

type graphFrame struct {
	File            int             `json:"file"`
	Parent          int             `json:"parent"`
	Name            string          `json:"name"`
	Kind            string          `json:"kind"`
	Synthetic       string          `json:"synthetic"`
	Unresolved      bool            `json:"unresolved,omitempty"`
	Location        *signatureKey   `json:"location,omitempty"`
	Ordinal         int             `json:"ordinal,omitempty"`
	Children        []int           `json:"children"`
	Refs            []frameRefJSON  `json:"refs"`
	Sources         []signatureKey  `json:"sources,omitempty"`
	Signatures      []signatureJSON `json:"signatures,omitempty"`
	Files           []fileJSON      `json:"files,omitempty"`
	Unannotated     int             `json:"unannotated,omitempty"`
	ExtraSignatures int             `json:"extraSignatures,omitempty"`
}

// fileJSON is one file of a frame's file-only distribution (events that carry a
// file but no func). Line follows the same unique-positive-line rule.
type fileJSON struct {
	File  string `json:"file"`
	Line  int64  `json:"line,omitempty"`
	Count int    `json:"count"`
}

// signatureJSON is one (func, file) entry of a frame's signature distribution.
// Line is only set when every event in the group shares one positive line.
type signatureJSON struct {
	Func  string `json:"func"`
	File  string `json:"file"`
	Line  int64  `json:"line,omitempty"`
	Count int    `json:"count"`
}

type frameRefJSON struct {
	Scope      int     `json:"scope"`
	Event      int     `json:"event"`
	Caller     int     `json:"caller,omitempty"`
	Line       int64   `json:"line,string,omitempty"`
	Weight     float64 `json:"weight"`
	Self       float64 `json:"self"`
	Source     int     `json:"source,omitempty"`
	SourceLine int64   `json:"sourceLine,omitempty"`
}

func reportRules(report *checker.Report) []checker.Verdict {
	if report == nil {
		return nil
	}
	return report.Rules
}

func buildGraph(inputs []Input, view View) (*graphModel, error) {
	switch view {
	case ViewEvents, ViewStack:
	default:
		return nil, fmt.Errorf("unknown graph view %q", view)
	}
	forests, scopesByFile, err := buildTrees(inputs, view)
	if err != nil {
		return nil, err
	}
	altView := ViewStack
	if view == ViewStack {
		altView = ViewEvents
	}
	model := &graphModel{
		View:      view,
		Files:     make([]graphFile, len(inputs)),
		Frames:    make([]graphFrame, 0),
		AltFrames: make([]graphFrame, 0),
		Forests:   forests,
		NodeIDs:   make(map[*flameNode]int),
	}
	for fileIndex, input := range inputs {
		sortForest(forests[fileIndex])
		altForest := buildForest(input, scopesByFile[fileIndex], altView)
		sortForest(altForest)
		file := graphFile{
			Path:     input.Path,
			Run:      input.Evidence.Meta.RunID,
			SDK:      input.Evidence.Meta.SDK,
			Report:   input.Report,
			Roots:    make([]int, 0, len(forests[fileIndex])),
			AltRoots: make([]int, 0, len(altForest)),
			Scopes:   make([]graphScope, 0, len(scopesByFile[fileIndex])),
		}
		matches := 0
		if input.Report != nil {
			for _, scope := range input.Evidence.Subtrees {
				if scope != nil && scope.Root != nil && scope.Root.Name == input.Report.Scope {
					matches++
				}
			}
		}
		var contractRefs map[string]bool
		if input.Contract != nil {
			contractRefs, err = checker.ReferencedEvents(input.Contract, input.Evidence.Subtrees)
			if err != nil {
				return nil, fmt.Errorf("contract refs: %w", err)
			}
		}
		for _, normalized := range scopesByFile[fileIndex] {
			var report *checker.Report
			if input.Contract != nil && normalized.scope.Root != nil && normalized.scope.Root.Name == input.Contract.Scope {
				report, err = checker.Check(input.Contract, &checker.Evidence{Meta: input.Evidence.Meta, Subtrees: []*checker.Subtree{normalized.scope}})
				if err != nil {
					return nil, fmt.Errorf("scope %s: %w", normalized.scope.ScopeID, err)
				}
			}
			occ := normalized.occurrence
			timeline, err := buildTimeline(input, normalized.scope, occ.events, occ.root, occ.parents, occ.unresolved, report, contractRefs)
			if err != nil {
				return nil, fmt.Errorf("scope %s: %w", normalized.scope.ScopeID, err)
			}
			verdict := timeline.verdict
			if report == nil && input.Report != nil {
				verdict = scopeVerdict(input, normalized.scope, matches)
			}
			if timeline.incomplete {
				file.Incomplete++
			}
			if timeline.closeError {
				file.CloseErrors++
			}
			ruleStatus := make(map[string]string, len(reportRules(report)))
			for _, result := range reportRules(report) {
				ruleStatus[result.ID] = string(result.Status)
			}
			file.Scopes = append(file.Scopes, graphScope{
				ID:         normalized.scope.ScopeID,
				Trace:      normalized.scope.TraceID,
				Verdict:    verdict,
				Incomplete: timeline.incomplete,
				CloseError: timeline.closeError,
				Root:       normalized.occurrence.root,
				Close:      timeline.close,
				Events:     timeline.events,
				Ghost:      timeline.ghost,
				Links:      timeline.links,
				Rules:      ruleStatus,
			})
		}
		model.Files[fileIndex] = file
		for _, root := range forests[fileIndex] {
			model.Files[fileIndex].Roots = append(model.Files[fileIndex].Roots, assignFrameTo(&model.Frames, model.NodeIDs, fileIndex, -1, root))
		}
		for _, root := range altForest {
			model.Files[fileIndex].AltRoots = append(model.Files[fileIndex].AltRoots, assignFrameTo(&model.AltFrames, nil, fileIndex, -1, root))
		}
	}
	populateFrameSources(model.Frames, model.Files)
	populateFrameSources(model.AltFrames, model.Files)
	return model, nil
}

func populateFrameSources(frames []graphFrame, files []graphFile) {
	for frameIndex := range frames {
		frame := &frames[frameIndex]
		indexes := make(map[signatureKey]int)
		for refIndex := range frame.Refs {
			ref := &frame.Refs[refIndex]
			if ref.Event < 0 {
				continue
			}
			src := files[frame.File].Scopes[ref.Scope].Events[ref.Event].Src
			if src == nil || (src.Func == "" && src.File == "") {
				continue
			}
			key := signatureKey{Func: src.Func, File: src.File}
			index := indexes[key]
			if index == 0 {
				frame.Sources = append(frame.Sources, key)
				index = len(frame.Sources)
				indexes[key] = index
			}
			ref.Source = index
			if src.Line != nil && *src.Line > 0 {
				ref.SourceLine = *src.Line
			}
		}
	}
}

func assignFrameTo(dst *[]graphFrame, nodeIDs map[*flameNode]int, file, parent int, node *flameNode) int {
	id := len(*dst)
	frame := graphFrame{
		File:       file,
		Parent:     parent,
		Name:       node.name,
		Kind:       node.kind,
		Synthetic:  node.synthetic,
		Unresolved: node.unresolved,
		Children:   make([]int, 0, len(node.children)),
		Refs:       make([]frameRefJSON, 0, len(node.refs)),
	}
	if parent >= 0 && node.synthetic == "" {
		p := &(*dst)[parent]
		if p.Synthetic == "" && p.Name == node.name && p.Kind == node.kind {
			p.Ordinal = max(1, p.Ordinal)
			frame.Ordinal = p.Ordinal + 1
		}
	}
	if node.synthetic == callFrame {
		frame.Location = &node.location
	}
	for _, ref := range node.refs {
		frame.Refs = append(frame.Refs, frameRefJSON{Scope: ref.scope, Event: ref.event, Caller: ref.caller, Line: ref.line, Weight: ref.weight, Self: ref.self})
	}
	for _, entry := range node.signatureList() {
		frame.Signatures = append(frame.Signatures, signatureJSON{Func: entry.Key.Func, File: entry.Key.File, Line: entry.Line, Count: entry.Count})
	}
	for _, entry := range node.fileList() {
		frame.Files = append(frame.Files, fileJSON{File: entry.File, Line: entry.Line, Count: entry.Count})
	}
	if extra := len(frame.Signatures) - 1; extra > 0 {
		frame.ExtraSignatures = extra
	}
	frame.Unannotated = node.unannotated
	*dst = append(*dst, frame)
	if nodeIDs != nil {
		nodeIDs[node] = id
	}
	for _, child := range node.children {
		childID := assignFrameTo(dst, nodeIDs, file, id, child)
		(*dst)[id].Children = append((*dst)[id].Children, childID)
	}
	return id
}

//go:embed script.js
var graphScript string

//go:embed style.css
var graphStyle string

func Render(inputs []Input, view View) ([]byte, error) {
	model, err := buildGraph(inputs, view)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}

	var overview bytes.Buffer
	y := overviewTop
	for fi, roots := range model.Forests {
		input := inputs[fi]
		fileTop := y
		header := fmt.Sprintf("File %d · %s · run %s · %s", fi+1, input.Path, input.Evidence.Meta.RunID, input.Evidence.Meta.SDK)
		if input.Report != nil {
			header += " · overall " + reportVerdict(input.Report)
		}

		var fileBody bytes.Buffer
		fmt.Fprintf(&fileBody, `<text class="file-header" x="12" y="%d" fill="#1f2328">%s</text>`, fileTop+13, escape(label(header, 138)))
		var fileBottom int
		emptyText := input.EmptyMessage
		if len(model.Files[fi].Scopes) > 0 {
			emptyText = "No call stacks recorded"
		} else if emptyText == "" {
			emptyText = "No scopes recorded"
		}
		showEmpty := "none"
		if len(roots) == 0 {
			showEmpty = "inline"
		}
		fmt.Fprintf(&fileBody, `<text class="file-empty" data-file="%d" x="12" y="%d" fill="#57606a" display="%s">%s</text>`, fi, fileTop+35, showEmpty, escape(emptyText))
		fmt.Fprintf(&fileBody, `<text class="file-empty-filter" data-file="%d" data-filter-empty="%d" x="12" y="%d" fill="#57606a" display="none">No scopes match the filter</text>`, fi, fi, fileTop+36)
		if len(roots) == 0 {
			fileBottom = fileTop + 44
			y = fileBottom + 16
		} else {
			forestTop := fileTop + 22
			total := 0.0
			for _, root := range roots {
				total += root.weight
			}
			plain := input.Report == nil && input.Contract == nil
			geometry := layoutForest(roots, total, forestTop)
			for _, g := range geometry {
				id := model.NodeIDs[g.node]
				style := frameAppearance(g.node, model.Files[fi], plain, g.depth)
				frameClass := "flame-frame " + style.statusClass
				ordinal := model.Frames[id].Ordinal
				fullName := displayFrameName(g.node)
				if g.node.synthetic == callFrame {
					fullName = stackLabel(fullName, g.node.location, g.node.line)
				}
				if ordinal > 0 {
					fullName += " #" + strconv.Itoa(ordinal)
				}
				if ordinal > 1 {
					frameClass += " repeat"
				}
				if style.plain {
					frameClass += " plain"
				}
				if style.violation {
					frameClass += " violation"
				}
				stroke, strokeWidth, dash := "#ffffff", "1", ""
				if g.node.incomplete > 0 {
					frameClass += " incomplete"
					stroke, strokeWidth, dash = "#bf8700", "2", ` stroke-dasharray="5 2.5"`
				}
				aria := fmt.Sprintf("%s %s, %d scopes", fullName, g.node.kind, len(g.node.scopes))
				unresolvedAttr := ""
				if g.node.unresolved {
					unresolvedAttr = ` data-unresolved="true"`
				}
				styleAttr := fmt.Sprintf("--seed:%.4f;--ratio:%.4f;--depth:%d", style.seed, style.ratio, style.depth)
				fmt.Fprintf(&fileBody, `<g class="%s" data-frame="%d" data-file="%d"%s style="%s" tabindex="0" role="button" aria-label="%s"><rect id="frame-box-%d" x="%s" y="%d" width="%s" height="%d" rx="1" fill="%s" stroke="%s" stroke-width="%s"%s/>`,
					frameClass, id, fi, unresolvedAttr, styleAttr, escape(aria), id,
					fmtCoord(g.x), g.y, fmtCoord(g.width), frameHeight, style.fill, stroke, strokeWidth, dash)
				fmt.Fprintf(&fileBody, `<clipPath id="frame-clip-%d"><use href="#frame-box-%d"/></clipPath>`, id, id)
				limit := int((g.width - 8) / 7.2)
				if head, sig := labelFrameWithSignature(g.node, ordinal, g.width, limit); sig != "" {
					// Static SVG must be self-sufficient: GitHub renders <img> SVG without
					// scripts, so the wide-frame signature is emitted here, not by script.js.
					fmt.Fprintf(&fileBody, `<text class="frame-label" clip-path="url(#frame-clip-%d)" x="%s" y="%d" fill="%s"><tspan>%s</tspan><tspan class="frame-sig"> · %s</tspan></text>`,
						id, fmtCoord(g.x+4), g.y+14, style.textFill, escape(head), escape(sig))
				} else if text := overviewLabel(g.node, ordinal, limit); text != "" {
					fmt.Fprintf(&fileBody, `<text class="frame-label" clip-path="url(#frame-clip-%d)" x="%s" y="%d" fill="%s">%s</text>`,
						id, fmtCoord(g.x+4), g.y+14, style.textFill, escape(text))
				}
				fmt.Fprintf(&fileBody, `<title>%s · weight %.6g · self %.6g · %d scopes · %d events</title></g>`,
					escape(fullName), g.node.weight, g.node.self, len(g.node.scopes), g.node.events)
			}
			if len(geometry) > 0 {
				fileBottom = forestTop + (maxDepth(geometry)+1)*rowStride
			} else {
				fileBottom = forestTop + rowStride
			}
			y = fileBottom + 20
		}
		fmt.Fprintf(&overview, `<g class="file-group" data-file="%d" data-top="%d" data-bottom="%d">%s</g>`, fi, fileTop, fileBottom, fileBody.Bytes())
	}

	var footer bytes.Buffer
	footerTop := y
	hasRules := false
	for _, input := range inputs {
		if input.Report != nil && len(input.Report.Rules) > 0 {
			hasRules = true
			break
		}
	}
	if hasRules {
		fmt.Fprintf(&footer, `<line class="toolbar-divider" x1="12" y1="%d" x2="988" y2="%d"/>`, y, y)
		y += 16
		for i, input := range inputs {
			if input.Report == nil || len(input.Report.Rules) == 0 {
				continue
			}
			if len(inputs) > 1 {
				fileLabel := fmt.Sprintf("File %d · %s", i+1, input.Path)
				fmt.Fprintf(&footer, `<text class="footer-file-label" x="12" y="%d" fill="#57606a">%s</text>`, y+11, escape(label(fileLabel, 138)))
				y += 18
			}
			for _, v := range input.Report.Rules {
				ruleText := fmt.Sprintf("%s %s: %s", v.Status, v.ID, v.Reason)
				fmt.Fprintf(&footer, `<text class="rule-filter" tabindex="0" role="button" data-file="%d" data-rule="%s" x="12" y="%d" fill="#57606a">%s</text>`,
					i, escape(v.ID), y+11, escape(label(ruleText, 138)))
				y += 18
			}
			y += 6
		}
	}
	footerBottom := y
	height := max(footerBottom+8, overviewTop+40)

	var body bytes.Buffer
	fmt.Fprintf(&body, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" data-overview-top="%d" data-overview-height="%d" role="img" aria-label="tract evidence icicle graph">`,
		svgWidth, height, svgWidth, height, overviewTop, height)
	body.WriteString(`<style><![CDATA[` + graphStyle + `]]></style>`)
	body.WriteString(`<defs><marker id="rule-arrow" markerWidth="6" markerHeight="6" refX="5" refY="3" orient="auto"><path d="M0 0L6 3L0 6Z" fill="context-stroke"/></marker></defs>`)
	fmt.Fprintf(&body, `<rect class="background" x="0" y="0" width="%d" height="%d" fill="#ffffff"/>`, svgWidth, height)
	body.WriteString(`<g id="controls" font-family="ui-monospace,SFMono-Regular,Menlo,monospace" font-size="11">`)
	body.WriteString(`<text id="search" class="control" tabindex="0" role="button" x="12" y="22">Search /</text>`)
	body.WriteString(`<text id="reset" class="control" tabindex="0" role="button" x="96" y="22">Reset</text>`)
	body.WriteString(`<text id="theme" class="control" tabindex="0" role="button" x="160" y="22">Light/Dark</text>`)
	viewLabel := "Events"
	if view == ViewStack {
		viewLabel = "Stack"
	}
	fmt.Fprintf(&body, `<text id="controls-view-mode" class="control" tabindex="0" role="button" x="772" y="22" aria-label="Toggle graph view mode">View: %s</text>`, viewLabel)
	body.WriteString(`<text id="controls-label-mode" class="control" tabindex="0" role="button" x="878" y="22" aria-label="Toggle frame label mode">Label: Event</text>`)
	fmt.Fprintf(&body, `<foreignObject id="status-box" x="12" y="%d" width="976" height="%d"><div xmlns="http://www.w3.org/1999/xhtml" id="status" class="status-bar"><div class="status-line" id="status-summary">Click a frame to zoom</div><div class="status-line source-line" id="status-source"></div></div></foreignObject>`, statusTop, statusHeight)
	fmt.Fprintf(&body, `<line class="toolbar-divider" x1="12" y1="%d" x2="988" y2="%d"/>`, overviewTop-6, overviewTop-6)
	body.WriteString(`</g>`)
	body.WriteString(`<g id="overview" font-family="ui-monospace,SFMono-Regular,Menlo,monospace" font-size="11">`)
	body.Write(overview.Bytes())
	body.WriteString(`</g>`)
	fmt.Fprintf(&body, `<g id="footer" data-top="%d" data-bottom="%d" font-family="ui-monospace,SFMono-Regular,Menlo,monospace" font-size="11">`, footerTop, footerBottom)
	body.Write(footer.Bytes())
	body.WriteString(`</g>`)
	body.WriteString(`<script type="application/json" id="graph-data"><![CDATA[`)
	body.Write(encoded)
	body.WriteString(`]]></script><script><![CDATA[` + graphScript + `]]></script></svg>`)
	return body.Bytes(), nil
}

func fmtCoord(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func displayFrameName(node *flameNode) string {
	if node.synthetic == "unresolved" {
		return "(unresolved)"
	}
	if node.name == "" && node.synthetic == "" {
		return "(unnamed event)"
	}
	return node.name
}

func stackLabelParts(name string, loc signatureKey, line int64) (function, separator, location string) {
	location = loc.File
	separator = "@"
	if line > 0 {
		if location == "" {
			location = "line " + strconv.FormatInt(line, 10)
			separator = " · "
		} else {
			location += ":" + strconv.FormatInt(line, 10)
		}
	}
	if location == "" {
		return name, "", ""
	}
	if loc.Func == "" {
		return "", "", location
	}
	return loc.Func, separator, location
}

func stackLabel(name string, loc signatureKey, line int64) string {
	function, separator, location := stackLabelParts(name, loc, line)
	return function + separator + location
}

func overviewLabel(node *flameNode, ordinal, limit int) string {
	if node.synthetic != callFrame {
		return labelFrame(displayFrameName(node), ordinal, limit)
	}
	function, separator, location := stackLabelParts(node.name, node.location, node.line)
	if separator == "" {
		return labelTail(function+location, limit)
	}
	available := limit - utf8.RuneCountInString(separator)
	if available < 2 {
		return ""
	}
	functionLimit := min(utf8.RuneCountInString(function), max(available/2, available-utf8.RuneCountInString(location)))
	return labelTail(function, functionLimit) + separator + labelTail(location, available-functionLimit)
}

func labelTail(value string, limit int) string {
	if limit < 1 {
		return ""
	}
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	start := len(value)
	for range limit - 1 {
		_, size := utf8.DecodeLastRuneInString(value[:start])
		start -= size
	}
	return "…" + value[start:]
}

// wideFrameWidth is the frame width from which Event mode appends the primary
// signature. script.js uses the same threshold.
const wideFrameWidth = 220

// labelFrameWithSignature returns the event-name head and the trimmed primary
// signature for a wide frame, mirroring script.js renderFrameLabel in Event
// mode. sig is empty when the frame is narrow, has no signature, is a repeated
// ordinal marker, or has no room for at least two signature characters.
func labelFrameWithSignature(node *flameNode, ordinal int, width float64, limit int) (head, sig string) {
	if ordinal > 1 || width < wideFrameWidth || node.synthetic == callFrame {
		return "", ""
	}
	list := node.signatureList()
	if len(list) == 0 {
		return "", ""
	}
	head = displayFrameName(node)
	if ordinal == 1 {
		head += " #1"
	}
	room := limit - len([]rune(head)) - 3 // " · "
	if room < 2 {
		return "", ""
	}
	text := list[0].Key.Func
	if extra := len(list) - 1; extra > 0 {
		text += " (+" + strconv.Itoa(extra) + ")"
	}
	return head, label(text, room)
}

func labelFrame(name string, ordinal, limit int) string {
	if ordinal == 0 {
		return label(name, limit)
	}
	marker := "#" + strconv.Itoa(ordinal)
	if len(marker) > limit {
		return ""
	}
	if ordinal > 1 {
		return marker
	}
	room := limit - len(marker) - 1
	if room < 2 {
		return marker
	}
	return label(name, room) + " " + marker
}

func maxDepth(items []frameGeometry) int {
	depth := 0
	for _, item := range items {
		if item.depth > depth {
			depth = item.depth
		}
	}
	return depth
}

type frameStyle struct {
	statusClass string
	plain       bool
	violation   bool
	fill        string
	textFill    string
	seed        float64
	ratio       float64
	depth       int
}

func nameSeed(name string) float64 {
	var h uint32 = 2166136261
	for i := range len(name) {
		h ^= uint32(name[i])
		h *= 16777619
	}
	return float64(h%10000) / 10000.0
}

func frameAppearance(node *flameNode, file graphFile, plain bool, depth int) frameStyle {
	violated := false
	counts := map[string]int{}
	seen := make(map[int]bool)
	total := 0
	for _, ref := range node.refs {
		if ref.scope < 0 || ref.scope >= len(file.Scopes) {
			continue
		}
		if !seen[ref.scope] {
			counts[file.Scopes[ref.scope].Verdict]++
			seen[ref.scope] = true
			total++
		}
		if node.synthetic != callFrame && ref.event >= 0 && ref.event < len(file.Scopes[ref.scope].Events) && file.Scopes[ref.scope].Events[ref.event].Flags&4 != 0 {
			violated = true
		}
	}
	clampedDepth := max(0, min(depth, 6))
	style := frameStyle{
		textFill: "#1f2328",
		seed:     nameSeed(displayFrameName(node)),
		depth:    clampedDepth,
	}
	switch {
	case violated:
		style.statusClass = "status-fail"
		style.violation = true
		style.fill = "#CF222E"
		style.textFill = "#ffffff"
		if total > 0 && counts["FAIL"] > 0 {
			style.ratio = float64(counts["FAIL"]) / float64(total)
		} else {
			style.ratio = 1
		}
	case counts["FAIL"] > 0:
		style.statusClass = "status-fail"
		style.fill = "#FFDCE0"
		style.ratio = float64(counts["FAIL"]) / float64(total)
	case counts["INSUF"] > 0:
		style.statusClass = "status-insuf"
		style.fill = "#FFF1C2"
		style.ratio = float64(counts["INSUF"]) / float64(total)
	case counts["PASS"] > 0:
		style.statusClass = "status-pass"
		style.fill = "#DAFBE1"
		style.ratio = float64(counts["PASS"]) / float64(total)
	default:
		style.statusClass = "status-unrated"
		style.plain = plain
		style.fill = "#EAEFF3"
	}
	return style
}

func reportVerdict(report *checker.Report) string {
	if report == nil {
		return ""
	}
	switch report.Code {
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
