package cli

import (
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/graph"
)

// noteWidth keeps every rendered line inside a standard 80-column terminal,
// so a note never wraps on its own and breaks the tree indentation.
const noteWidth = 80

// writeTree merges the selected scopes into one event tree. Each scope keeps
// only the events an effective check referenced plus their ancestors; scopes
// are then folded together on (name, kind, has err), so shared execution paths
// appear once and divergences become forks. Forks are labelled from the checks
// and fields that differ between their branches. The result is display-only.
func writeTree(output io.Writer, report *checker.Report, evidence *checker.Evidence, sources map[graph.SourceKey]*checker.Source, contract *checker.Contract) {
	writeVerdicts(output, report)
	refs := referenceIndex(report)
	statuses := scopeStatuses(report)
	reasons := scopeReasons(report)
	scopes := selectedScopes(report, evidence)
	if len(scopes) > 0 {
		root := mergeScopes(scopes, refs, statuses)
		compressChains(root)
		annotateBranches(root, evaluatedRules(report))
		nodes := flattenSteps(root.children)
		renderMerged(output, nodes, "  ", sources, reasons, root.pruned)
	}
	writeUncovered(output, report, contract)
	writeClosureSummary(output, report, evidence)
}

// selectedScopes mirrors the checker's selection: only a subtree whose root
// event name is the contract's scope belongs to the run. Other scopes in the
// same file stay out of the tree even when they carry events.
func selectedScopes(report *checker.Report, evidence *checker.Evidence) []*checker.Subtree {
	out := make([]*checker.Subtree, 0, len(evidence.Subtrees))
	for _, scope := range evidence.Subtrees {
		if scope != nil && scope.Root != nil && scope.Root.Name == report.Scope {
			out = append(out, scope)
		}
	}
	return out
}

// ruleRef is one check's references to a single event: the rule id, every role
// that rule gave the event, and the rule's aggregate severity for ordering.
type ruleRef struct {
	rule  string
	roles []string
	rank  int
}

// referenceIndex maps scope id, then event id, to the checks that referenced
// that occurrence. Only checks that actually ran in the scope contribute: a
// `when` that simply did not match is not evidence worth drawing.
func referenceIndex(report *checker.Report) map[string]map[string][]ruleRef {
	out := map[string]map[string][]ruleRef{}
	for _, verdict := range report.Rules {
		rank := severity(verdict.Status)
		for _, outcome := range verdict.Scopes {
			if outcome.State != checker.StateEvaluated && outcome.State != checker.StateUnevaluable {
				continue
			}
			for _, ref := range outcome.Events {
				byEvent := out[outcome.ScopeID]
				if byEvent == nil {
					byEvent = map[string][]ruleRef{}
					out[outcome.ScopeID] = byEvent
				}
				byEvent[ref.ID] = addRuleRole(byEvent[ref.ID], verdict.ID, ref.Role, rank)
			}
		}
	}
	return out
}

func addRuleRole(refs []ruleRef, rule, role string, rank int) []ruleRef {
	for i := range refs {
		if refs[i].rule != rule {
			continue
		}
		if !containsString(refs[i].roles, role) {
			refs[i].roles = append(refs[i].roles, role)
		}
		return refs
	}
	return append(refs, ruleRef{rule: rule, roles: []string{role}, rank: rank})
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// scopeStatuses reduces every check's per-scope result to the most severe one,
// so a node never claims PASS while a check failed inside it.
func scopeStatuses(report *checker.Report) map[string]checker.Status {
	out := map[string]checker.Status{}
	for _, verdict := range report.Rules {
		for _, outcome := range verdict.Scopes {
			status := outcomeStatus(outcome)
			if status == "" || severity(status) < severity(out[outcome.ScopeID]) {
				continue
			}
			out[outcome.ScopeID] = status
		}
	}
	return out
}

// outcomeStatus reduces one scope outcome to a status, including the states
// that carry none: an undecidable condition is INSUF and a hit-policy conflict
// is FAIL.
func outcomeStatus(outcome checker.ScopeOutcome) checker.Status {
	switch {
	case outcome.PolicyViolation != nil || outcome.Status == checker.Fail:
		return checker.Fail
	case outcome.Status == checker.Insuf, outcome.State == checker.StateUnevaluable:
		return checker.Insuf
	}
	return outcome.Status
}

// scopeReasons keeps the most severe explanation recorded for each scope.
func scopeReasons(report *checker.Report) map[string]string {
	out := map[string]string{}
	rank := map[string]int{}
	for _, verdict := range report.Rules {
		for _, outcome := range verdict.Scopes {
			status := outcomeStatus(outcome)
			if outcome.Reason == "" || status == "" || status == checker.Pass {
				continue
			}
			if previous, ok := rank[outcome.ScopeID]; ok && previous >= severity(status) {
				continue
			}
			out[outcome.ScopeID] = outcome.Reason
			rank[outcome.ScopeID] = severity(status)
		}
	}
	return out
}

func severity(status checker.Status) int {
	switch status {
	case checker.Fail:
		return 2
	case checker.Insuf:
		return 1
	}
	return 0
}

// evaluatedRules maps each selected scope to the checks that actually ran
// there. Branch labels are derived from these sets.
func evaluatedRules(report *checker.Report) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, verdict := range report.Rules {
		for _, outcome := range verdict.Scopes {
			if outcome.State != checker.StateEvaluated {
				continue
			}
			set := out[outcome.ScopeID]
			if set == nil {
				set = map[string]bool{}
				out[outcome.ScopeID] = set
			}
			set[verdict.ID] = true
		}
	}
	return out
}

// treeNode is one recorded occurrence inside a single scope.
type treeNode struct {
	event    *checker.Event
	children []*treeNode
}

// buildEventTree links events to their recorded parent. An event becomes a
// root when its parent is absent, itself, or not strictly earlier, which keeps
// malformed parent chains from forming cycles.
func buildEventTree(events []*checker.Event) []*treeNode {
	ordered := make([]*checker.Event, 0, len(events))
	seen := make(map[string]bool, len(events))
	for _, event := range events {
		if event == nil || event.ID == "" || seen[event.ID] {
			continue
		}
		seen[event.ID] = true
		ordered = append(ordered, event)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Seq != ordered[j].Seq {
			return ordered[i].Seq < ordered[j].Seq
		}
		return ordered[i].ID < ordered[j].ID
	})
	nodes := make(map[string]*treeNode, len(ordered))
	for _, event := range ordered {
		nodes[event.ID] = &treeNode{event: event}
	}
	roots := make([]*treeNode, 0, 1)
	for _, event := range ordered {
		node := nodes[event.ID]
		if parent := nodes[event.ParentID]; parent != nil && parent != node && parent.event.Seq < node.event.Seq {
			parent.children = append(parent.children, node)
			continue
		}
		roots = append(roots, node)
	}
	return roots
}

// classifyTree marks the nodes a filter keeps: a node survives when it carries
// a reference or has a surviving descendant. It returns the surviving state
// and, for a pruned node, the size of the whole pruned subtree.
func classifyTree(node *treeNode, refs map[string][]ruleRef, keep map[*treeNode]bool, omitted map[*treeNode]int) (bool, int) {
	kept := len(refs[node.event.ID]) > 0
	omitted[node] = 0
	for _, child := range node.children {
		ok, size := classifyTree(child, refs, keep, omitted)
		if ok {
			kept = true
		} else {
			omitted[node] += size
		}
	}
	keep[node] = kept
	if kept {
		return true, 0
	}
	return false, omitted[node] + 1
}

// mergedEvent is one link of a merged node's display chain.
type mergedEvent struct {
	event   *checker.Event
	scopeID string
}

// mergedNode is one trie node: the same (name, kind, has err) occurrence in
// every scope that reached it. Data and err fields are kept per scope so notes
// can show only what agrees and forks can label what differs.
type mergedNode struct {
	display  []mergedEvent
	scopes   map[string]struct{}
	status   checker.Status
	refs     []ruleRef
	data     map[string]map[string]any
	err      map[string]map[string]any
	children []*mergedNode
	// next is the step that always follows this one in the same scopes. It
	// renders on its own line at the same depth instead of nesting deeper.
	next   *mergedNode
	step   bool
	branch string
	pruned int
}

func (n *mergedNode) addScope(scopeID string, status checker.Status, event *checker.Event) *mergedNode {
	if n.scopes == nil {
		n.scopes = map[string]struct{}{}
		n.data = map[string]map[string]any{}
		n.err = map[string]map[string]any{}
		n.display = []mergedEvent{{event: event, scopeID: scopeID}}
	}
	n.scopes[scopeID] = struct{}{}
	if n.data[scopeID] == nil && len(event.Data) > 0 {
		n.data[scopeID] = event.Data
	}
	if n.err[scopeID] == nil && len(event.Err) > 0 {
		n.err[scopeID] = event.Err
	}
	if severity(status) > severity(n.status) {
		n.status = status
	}
	return n
}

func (n *mergedNode) mergeRefs(refs []ruleRef) {
	for _, ref := range refs {
		for _, role := range ref.roles {
			n.refs = addRuleRole(n.refs, ref.rule, role, ref.rank)
		}
	}
}

// child finds or creates the trie child for one event, using only the display
// key: data values must never split a node.
func (n *mergedNode) child(scopeID string, status checker.Status, event *checker.Event) *mergedNode {
	for _, child := range n.children {
		last := child.display[len(child.display)-1].event
		if last.Name != event.Name || last.Kind != event.Kind || (last.Err != nil) != (event.Err != nil) {
			continue
		}
		return child.addScope(scopeID, status, event)
	}
	child := &mergedNode{}
	child.addScope(scopeID, status, event)
	n.children = append(n.children, child)
	return child
}

// mergeScopes trims each scope to the events an effective check referenced,
// keeps their ancestors, and inserts the retained events as one stream ordered
// by Seq. Sibling events are execution steps rather than alternatives, so the
// recorded order is preserved and scopes diverge only where their next step
// differs.
func mergeScopes(scopes []*checker.Subtree, refs map[string]map[string][]ruleRef, statuses map[string]checker.Status) *mergedNode {
	root := &mergedNode{}
	for _, scope := range scopes {
		scopeRefs := refs[scope.ScopeID]
		events, pruned := retainedEvents(scope, scopeRefs)
		root.pruned += pruned
		parent := root
		for _, node := range events {
			child := parent.child(scope.ScopeID, statuses[scope.ScopeID], node.event)
			child.mergeRefs(scopeRefs[node.event.ID])
			parent = child
		}
	}
	return root
}

// retainedEvents returns one scope's retained events in Seq order: each
// referenced event and its ancestors, or every event when nothing was
// referenced. The second result counts the trimmed events.
func retainedEvents(scope *checker.Subtree, refs map[string][]ruleRef) ([]*treeNode, int) {
	nodes := buildEventTree(scope.Events)
	keep, omitted := map[*treeNode]bool{}, map[*treeNode]int{}
	filtering, total := false, 0
	var count func([]*treeNode)
	count = func(list []*treeNode) {
		for _, node := range list {
			total++
			count(node.children)
		}
	}
	count(nodes)
	for _, node := range nodes {
		if ok, _ := classifyTree(node, refs, keep, omitted); ok {
			filtering = true
		}
	}
	kept := make([]*treeNode, 0, total)
	var walk func([]*treeNode)
	walk = func(list []*treeNode) {
		for _, node := range list {
			if filtering && !keep[node] {
				continue
			}
			kept = append(kept, node)
			walk(node.children)
		}
	}
	walk(nodes)
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].event.Seq != kept[j].event.Seq {
			return kept[i].event.Seq < kept[j].event.Seq
		}
		return kept[i].event.ID < kept[j].event.ID
	})
	return kept, total - len(kept)
}

// compressChains folds a node into its only child while both stand for exactly
// the same scopes and the node itself has nothing to annotate. A shared linear
// path therefore renders as `a → b → c` instead of one line per event.
func compressChains(root *mergedNode) {
	// Walk each level iteratively, and fold a whole run at once: appending the
	// child's display to the parent and then that parent's display to its own
	// parent copies the same events again for every link of the chain.
	stack := []*mergedNode{root}
	for len(stack) > 0 {
		head := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		tail := head
		run := make([]*mergedNode, 0, 4)
		for len(tail.children) == 1 {
			child := tail.children[0]
			if !sameScopes(tail.scopes, child.scopes) || tail.hasNotes() {
				break
			}
			run = append(run, child)
			tail = child
		}
		if len(run) > 0 {
			size := len(head.display)
			for _, node := range run {
				size += len(node.display)
			}
			display := make([]mergedEvent, 0, size)
			display = append(display, head.display...)
			for _, node := range run {
				display = append(display, node.display...)
				head.pruned += node.pruned
			}
			head.display = display
			head.refs, head.data, head.err = tail.refs, tail.data, tail.err
			head.children = tail.children
		}
		stack = append(stack, head.children...)
	}
}

func (n *mergedNode) hasNotes() bool {
	return len(n.refs) > 0 || len(n.data) > 0 || len(n.err) > 0
}

func sameScopes(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for scope := range a {
		if _, ok := b[scope]; !ok {
			return false
		}
	}
	return true
}

// flattenSteps hoists a step that every scope of its predecessor also took, so
// a run of steps renders at one depth and only real forks add indentation.
func flattenSteps(nodes []*mergedNode) []*mergedNode {
	out := make([]*mergedNode, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, node)
		for len(node.children) == 1 && sameScopes(node.scopes, node.children[0].scopes) {
			child := node.children[0]
			node.children = nil
			node.next = child
			child.step = true
			out = append(out, child)
			node = child
		}
		node.children = flattenSteps(node.children)
	}
	return out
}

// annotateBranches labels every fork. In a merged stream a node with more than
// one child is exactly a point where the scopes took different next steps.
func annotateBranches(node *mergedNode, rules map[string]map[string]bool) {
	for _, child := range node.children {
		annotateBranches(child, rules)
	}
	if len(node.children) > 1 {
		labelBranches(node, node.children, rules)
	}
}

// labelBranches names the checks that only one alternative ran and the first
// field whose value is constant inside each alternative but not shared.
func labelBranches(node *mergedNode, members []*mergedNode, rules map[string]map[string]bool) {
	common := make([]map[string]bool, len(members))
	for i, member := range members {
		common[i] = commonRules(member.scopes, rules)
	}
	key, values, constant, hasField := branchField(node, members)
	for i, member := range members {
		others := map[string]bool{}
		for j := range members {
			if j == i {
				continue
			}
			for rule := range common[j] {
				others[rule] = true
			}
		}
		var own []string
		for rule := range common[i] {
			if !others[rule] {
				own = append(own, rule)
			}
		}
		sort.Strings(own)
		label := strings.Join(own, ", ")
		if hasField && constant[i] && fieldDistinguishes(members, values, constant, i) {
			if label != "" {
				label += " · "
			}
			label += fmt.Sprintf("%s=%v", key, values[i])
		}
		member.branch = label
	}
}

// fieldDistinguishes reports whether a member's field value separates it from
// its same-named siblings. When the twins share the value, the err marker and
// their own notes already tell them apart.
func fieldDistinguishes(members []*mergedNode, values []any, constant []bool, i int) bool {
	name := members[i].display[0].event.Name
	for j := range members {
		if j == i || members[j].display[0].event.Name != name || !constant[j] {
			continue
		}
		if reflect.DeepEqual(values[i], values[j]) {
			return false
		}
	}
	return true
}

// commonRules intersects the evaluated check sets of every scope in a branch.
func commonRules(scopes map[string]struct{}, rules map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}
	first := true
	for scope := range scopes {
		set := rules[scope]
		if first {
			for rule := range set {
				out[rule] = true
			}
			first = false
			continue
		}
		for rule := range out {
			if !set[rule] {
				delete(out, rule)
			}
		}
	}
	return out
}

// branchField picks the field that separates the most branches: it is constant
// inside each branch and takes at least two values there. Ties keep the
// alphabetically first key, so the label stays deterministic.
func branchField(node *mergedNode, children []*mergedNode) (string, []any, []bool, bool) {
	keys := map[string]bool{}
	for _, fields := range node.data {
		for key := range fields {
			keys[key] = true
		}
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	bestKey, bestDistinct := "", 1
	var bestValues []any
	var bestConstant []bool
	for _, key := range sorted {
		values := make([]any, len(children))
		constant := make([]bool, len(children))
		distinct := make([]any, 0, len(children))
		for i, child := range children {
			value, single := constantValue(node.data, child.scopes, key)
			values[i], constant[i] = value, single
			if !single || containsValue(distinct, value) {
				continue
			}
			distinct = append(distinct, value)
		}
		if len(distinct) <= bestDistinct {
			continue
		}
		bestKey, bestDistinct = key, len(distinct)
		bestValues, bestConstant = values, constant
	}
	if bestKey == "" {
		return "", nil, nil, false
	}
	return bestKey, bestValues, bestConstant, true
}

func containsValue(values []any, want any) bool {
	for _, value := range values {
		if reflect.DeepEqual(value, want) {
			return true
		}
	}
	return false
}

// constantValue reports the field's value when every scope in the branch has
// it and agrees on it.
func constantValue(fields map[string]map[string]any, scopes map[string]struct{}, key string) (any, bool) {
	var value any
	first := true
	for scope := range scopes {
		current, ok := fields[scope][key]
		if !ok {
			return nil, false
		}
		if first {
			value, first = current, false
			continue
		}
		if !reflect.DeepEqual(value, current) {
			return nil, false
		}
	}
	return value, !first
}

// renderMerged prints one level. A node flagged as a step continues the run at
// the same depth with a `→` connector; only forks and ended scopes open a new
// level. trailing counts trimmed events shown as the level's last child.
func renderMerged(output io.Writer, nodes []*mergedNode, prefix string, sources map[graph.SourceKey]*checker.Source, reasons map[string]string, trailing int) {
	// A level stays open while any later node is a fork or an ended scope, so
	// resolve that once from the right: a long run of step nodes would otherwise
	// rescan the rest of the level for every node it prints.
	openAfter := make([]bool, len(nodes)+1)
	for i := len(nodes) - 1; i >= 0; i-- {
		openAfter[i] = openAfter[i+1] || !nodes[i].step
	}
	for i, node := range nodes {
		open := trailing > 0 || openAfter[i+1]
		connector, childPrefix := "`- ", prefix+"   "
		if open {
			connector, childPrefix = "|- ", prefix+"|  "
		}
		if node.step {
			connector = "→  "
		}
		writeMain(output, nodeLine(node, sources), prefix+connector, childPrefix)
		guide := "   "
		if len(node.children) > 0 || node.pruned > 0 {
			guide = "|  "
		}
		writeNotes(output, nodeNotes(node, reasons), childPrefix+guide, childPrefix+guide)
		renderMerged(output, node.children, childPrefix, sources, reasons, node.pruned)
	}
	if trailing > 0 {
		fmt.Fprintf(output, "%s`- ... %d more event(s)\n", prefix, trailing)
	}
}

// writeMain prints a node's main line, wrapping it at noteWidth with the same
// hanging indent as its notes so a deep node never breaks the tree guides.
func writeMain(output io.Writer, text, prefix, continuation string) {
	width := noteWidth - len([]rune(prefix))
	if width < 20 {
		width = 20
	}
	for i, part := range wrapText(text, width) {
		linePrefix := prefix
		if i > 0 {
			linePrefix = continuation
		}
		fmt.Fprintf(output, "%s%s\n", linePrefix, part)
	}
}

// nodeLine keeps a node scannable: the compressed chain, the kind of a
// non-emit event, an err marker, the worst status and the scope count.
func nodeLine(node *mergedNode, sources map[graph.SourceKey]*checker.Source) string {
	chain := make([]string, 0, len(node.display))
	for _, entry := range node.display {
		event := entry.event
		text := event.Name
		if event.Kind == "scope" || event.Kind == "spawn" {
			text += " (" + event.Kind + ")"
		}
		if event.Err != nil {
			text += " (err)"
		}
		chain = append(chain, text)
	}
	line := strings.Join(chain, " → ")
	entry := node.display[len(node.display)-1]
	src := entry.event.Src
	if overlay := sources[graph.SourceKey{ScopeID: entry.scopeID, EventID: entry.event.ID}]; overlay != nil {
		src = overlay
	}
	if location := formatLocation(src); location != "" {
		line += "  " + location
	}
	if node.status != "" && node.status != checker.Pass {
		line += "  " + string(node.status)
	}
	if len(node.scopes) > 1 {
		line += fmt.Sprintf("  in %d scopes", len(node.scopes))
	}
	return line
}

func nodeNotes(node *mergedNode, reasons map[string]string) []string {
	notes := make([]string, 0, 4)
	if node.branch != "" {
		notes = append(notes, "branch: "+node.branch)
	}
	if line := agreedNote("data", node.data, node.scopes); line != "" {
		notes = append(notes, line)
	}
	if line := agreedNote("err", node.err, node.scopes); line != "" {
		notes = append(notes, line)
	}
	if len(node.refs) > 0 {
		notes = append(notes, "refs: "+refsLabel(node.refs))
	}
	if node.status != "" && node.status != checker.Pass {
		for _, reason := range terminalReasons(node, reasons) {
			notes = append(notes, "reason: "+reason)
		}
	}
	return notes
}

// agreedNote renders the fields every scope on the node agrees on, at most
// three per line, so differing values never print as if they were shared.
func agreedNote(prefix string, fields map[string]map[string]any, scopes map[string]struct{}) string {
	keys := map[string]bool{}
	for _, scope := range sortedScopes(scopes) {
		for key := range fields[scope] {
			keys[key] = true
		}
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	parts := make([]string, 0, 4)
	for _, key := range sorted {
		value, ok := constantValue(fields, scopes, key)
		if !ok {
			continue
		}
		if len(parts) == 3 {
			parts = append(parts, "...")
			break
		}
		parts = append(parts, fmt.Sprintf("%s=%v", key, value))
	}
	if len(parts) == 0 {
		return ""
	}
	return prefix + ": " + strings.Join(parts, ", ")
}

func sortedScopes(scopes map[string]struct{}) []string {
	out := make([]string, 0, len(scopes))
	for scope := range scopes {
		out = append(out, scope)
	}
	sort.Strings(out)
	return out
}

// terminalReasons names every scope that ends at this node and why it failed.
// A scope that continues into the next step or a fork child is not reported.
func terminalReasons(node *mergedNode, reasons map[string]string) []string {
	continuing := map[string]struct{}{}
	for _, child := range node.children {
		for scope := range child.scopes {
			continuing[scope] = struct{}{}
		}
	}
	if node.next != nil {
		for scope := range node.next.scopes {
			continuing[scope] = struct{}{}
		}
	}
	var out []string
	for _, scope := range sortedScopes(node.scopes) {
		if _, ok := continuing[scope]; ok {
			continue
		}
		if reason := reasons[scope]; reason != "" {
			out = append(out, reason)
		}
	}
	return out
}

// writeNotes prints one note per block, wrapping long text at noteWidth. A
// continuation line keeps the ancestors' guides and aligns under the first
// character of the note, so the hanging indent stays visible.
func writeNotes(output io.Writer, notes []string, prefix, continuation string) {
	for _, note := range notes {
		width := noteWidth - len([]rune(prefix))
		if width < 20 {
			width = 20
		}
		for i, line := range wrapText(note, width) {
			linePrefix := prefix
			if i > 0 {
				linePrefix = continuation
			}
			fmt.Fprintf(output, "%s%s\n", linePrefix, line)
		}
	}
}

// wrapText breaks text into lines of at most width runes, preferring a space
// in the second half of the line and cutting mid-word only when no space is
// available.
func wrapText(text string, width int) []string {
	runes := []rune(text)
	var lines []string
	start := 0
	for len(runes)-start > width {
		cut := width
		for i := cut; i > width/2; i-- {
			if runes[start+i] == ' ' {
				cut = i
				break
			}
		}
		lines = append(lines, strings.TrimRight(string(runes[start:start+cut]), " "))
		start += cut
		for start < len(runes) && runes[start] == ' ' {
			start++
		}
	}
	if start < len(runes) {
		lines = append(lines, string(runes[start:]))
	}
	return lines
}

// refsLabel merges one check's roles into `check(role+role)` and orders checks
// by aggregate severity, so a failing check reads first.
func refsLabel(refs []ruleRef) string {
	ordered := make([]ruleRef, len(refs))
	copy(ordered, refs)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].rank > ordered[j].rank })
	parts := make([]string, 0, len(ordered))
	for _, ref := range ordered {
		parts = append(parts, fmt.Sprintf("%s(%s)", ref.rule, strings.Join(ref.roles, "+")))
	}
	return strings.Join(parts, ", ")
}

// formatLocation renders a call site as `func · file:line`. Unknown fields are
// omitted rather than shown as blanks.
func formatLocation(src *checker.Source) string {
	if src == nil {
		return ""
	}
	where := src.File
	if src.Line != nil && *src.Line > 0 {
		where = fmt.Sprintf("%s:%d", src.File, *src.Line)
	}
	switch {
	case src.Func != "" && where != "":
		return src.Func + " · " + where
	case src.Func != "":
		return src.Func
	}
	return where
}

// writeUncovered lists checks that never ran in any selected scope, so the
// branches the evidence never took are visible next to the ones it did.
func writeUncovered(output io.Writer, report *checker.Report, contract *checker.Contract) {
	when := map[string]string{}
	if contract != nil {
		for _, rule := range contract.Rules {
			if rule.When != "" {
				when[rule.ID] = rule.When
			}
		}
		for _, invariant := range contract.Invariants {
			if invariant.When != "" {
				when[invariant.ID] = invariant.When
			}
		}
	}
	var lines []string
	for _, verdict := range report.Rules {
		if verdict.Status != checker.Insuf || ranInAnyScope(verdict) {
			continue
		}
		line := verdict.ID
		if condition := when[verdict.ID]; condition != "" {
			line += "  when: " + condition
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(output, "\nuncovered: %d check(s) never ran in a selected scope\n", len(lines))
	for _, line := range lines {
		for i, part := range wrapText(line, noteWidth-4) {
			if i == 0 {
				fmt.Fprintf(output, "  - %s\n", part)
			} else {
				fmt.Fprintf(output, "    %s\n", part)
			}
		}
	}
}

func ranInAnyScope(verdict checker.Verdict) bool {
	for _, outcome := range verdict.Scopes {
		if outcome.State == checker.StateEvaluated {
			return true
		}
	}
	return false
}
