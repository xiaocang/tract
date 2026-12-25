package checker

import "fmt"

// Diagnostic is the machine-readable half of a verdict's explanation. It sits
// beside the existing `reason` text, never inside it: `reason` keeps its exact
// wording for every consumer that already parses it, and `code` is what a
// program should branch on.
//
// One verdict can carry several diagnostics because one verdict can have several
// causes; joinReason already concatenates their messages, so the same causes are
// listed individually here.
type Diagnostic struct {
	// Code is one of the constants below. It is stable; Message is not.
	Code    string `json:"code"`
	ScopeID string `json:"scope_id,omitempty"`
	TraceID string `json:"trace_id,omitempty"`
	// Event names the event the cause is about: the one that is absent, repeated,
	// unordered, or the one whose field is missing or disagrees.
	Event string `json:"event,omitempty"`
	// Path is the field path below Event, when the cause is about a field.
	Path []string `json:"path,omitempty"`
	// Expr is the fragment of expression text that could not be evaluated.
	Expr string `json:"expr,omitempty"`
	// Observed records what was actually seen. It is only filled when the caller
	// asked for values (Observed values can carry business data).
	Observed *Observed `json:"observed,omitempty"`
	// Message is the human-readable sentence, identical to the corresponding
	// piece of the verdict's reason.
	Message string `json:"message"`
}

// Observed is what the evidence held where the check needed something else.
type Observed struct {
	// EventIDs lists the occurrences that took part in evaluating the check.
	EventIDs []string `json:"event_ids,omitempty"`
	// Value is the single value that was read, when there was exactly one.
	Value any `json:"value,omitempty"`
	// Values holds the disagreeing values when occurrences disagree.
	Values []any `json:"values,omitempty"`
	// Missing says the field key itself was absent, as opposed to present with a
	// null value.
	Missing bool `json:"missing,omitempty"`
}

// Reason codes. Each one corresponds to a distinct thing the evidence can fail
// to supply, so a consumer can tell "the event never happened" from "the scope
// never closed" without parsing prose.
const (
	// CodeEventAbsent: a required event did not occur in the scope.
	CodeEventAbsent = "EVENT_ABSENT"
	// CodeEventNotExactlyOnce: an event that must happen exactly once happened
	// zero times, or several times with disagreeing data.
	CodeEventNotExactlyOnce = "EVENT_NOT_EXACTLY_ONCE"
	// CodeEventNoOrder: a check needs the order of events, and it cannot be
	// established because one of them is missing or repeated.
	CodeEventNoOrder = "EVENT_NO_ORDER"
	// CodeFieldMissing: the field key is not present in the event's data. This is
	// not the same as the key being present with a null value.
	CodeFieldMissing = "FIELD_MISSING"
	// CodeValueDisagrees: the same event occurred several times and the field
	// read from those occurrences does not agree.
	CodeValueDisagrees = "VALUE_DISAGREES"
	// CodeClosureUnreliable: the scope has no usable close record, so "this never
	// happened" cannot be proven.
	CodeClosureUnreliable = "CLOSURE_UNRELIABLE"
	// CodeInstrumentationDegraded: the evidence says this event's collection was
	// not reliable, so a verdict resting on it cannot be trusted.
	CodeInstrumentationDegraded = "INSTRUMENTATION_DEGRADED"
	// CodeExprAmbiguous: the expression could not be decided because the data it
	// read is ambiguous, and the cause is not one of the specific ones above.
	CodeExprAmbiguous = "EXPR_AMBIGUOUS"
	// CodeExprUnevaluable: the expression could not be evaluated for any other
	// reason (missing data, non-boolean result, type mismatch).
	CodeExprUnevaluable = "EXPR_UNEVALUABLE"

	// The codes below cover causes that are not about missing input: the evidence
	// is complete and says the check did not hold. Without them the enum could not
	// name every message the checker already produces, and a consumer would have
	// to fall back to parsing prose for those.
	//
	// CodeScopeAbsent: the whole scope the contract is about never appeared in the
	// evidence, so no check could run in it.
	CodeScopeAbsent = "SCOPE_ABSENT"
	// CodeHitPolicyConflict: more than one branch matched under
	// hit_policy: unique. This is a property of the contract and the input, not of
	// missing evidence.
	CodeHitPolicyConflict = "HIT_POLICY_CONFLICT"
	// CodeEventUnexpected: an event that must not occur occurred. The opposite of
	// CodeEventAbsent, and never a reason to be uncertain: it was observed.
	CodeEventUnexpected = "EVENT_UNEXPECTED"
	// CodeAssertFalse: the assertion was readable and false.
	CodeAssertFalse = "ASSERT_FALSE"
	// CodeOrderViolated: the order was provable and wrong. CodeEventNoOrder means
	// the order could not be established; this means it was established and did
	// not hold.
	CodeOrderViolated = "ORDER_VIOLATED"
	// CodeValueChanged: the field was readable on both ends and the value differs.
	// CodeValueDisagrees is the same field disagreeing across repeated
	// occurrences of one event.
	CodeValueChanged = "VALUE_CHANGED"
	// CodeCountOutOfBound: the observed count is decidable and outside the bound.
	CodeCountOutOfBound = "COUNT_OUT_OF_BOUND"
	// CodeLineageBroken: an async event does not name the spawn it came from.
	CodeLineageBroken = "LINEAGE_BROKEN"
	// CodeConditionUnmet: the check's own condition did not hold in any scope, so
	// it was never evaluated. Distinct from CodeScopeAbsent, which means the
	// evidence held no such scope at all.
	CodeConditionUnmet = "CONDITION_UNMET"
	// CodeBranchPreempted: under hit_policy: first an earlier branch already
	// matched this scope, so this one was not judged. Not a data problem.
	CodeBranchPreempted = "BRANCH_PREEMPTED"
	// CodeScenarioIDInvalid: a recorded discriminator is not a non-blank string.
	CodeScenarioIDInvalid = "SCENARIO_ID_INVALID"
	// CodeScenarioUnexpected: a recorded ID is outside the declared set.
	CodeScenarioUnexpected = "SCENARIO_UNEXPECTED"
	// CodeScenarioDuplicate: two selected scopes recorded the same scenario ID.
	CodeScenarioDuplicate = "SCENARIO_DUPLICATE"
	// CodeScenarioMissing: a declared scenario was not recorded.
	CodeScenarioMissing = "SCENARIO_MISSING"
	// CodeScenarioGateBlocked: rule and invariant checks require scenario coverage.
	CodeScenarioGateBlocked = "SCENARIO_GATE_BLOCKED"
)

// knownCodes lists every code, so a test can assert that no site invents one.
var knownCodes = map[string]bool{
	CodeEventAbsent:             true,
	CodeEventNotExactlyOnce:     true,
	CodeEventNoOrder:            true,
	CodeFieldMissing:            true,
	CodeValueDisagrees:          true,
	CodeClosureUnreliable:       true,
	CodeInstrumentationDegraded: true,
	CodeExprAmbiguous:           true,
	CodeExprUnevaluable:         true,
	CodeScopeAbsent:             true,
	CodeHitPolicyConflict:       true,
	CodeEventUnexpected:         true,
	CodeAssertFalse:             true,
	CodeOrderViolated:           true,
	CodeValueChanged:            true,
	CodeCountOutOfBound:         true,
	CodeLineageBroken:           true,
	CodeConditionUnmet:          true,
	CodeBranchPreempted:         true,
	CodeScenarioIDInvalid:       true,
	CodeScenarioUnexpected:      true,
	CodeScenarioDuplicate:       true,
	CodeScenarioMissing:         true,
	CodeScenarioGateBlocked:     true,
}

// cause is one reason a check did not pass, before it is rendered. Every site
// that reports a problem builds a cause, and both outputs are derived from it:
// the message goes into the verdict's existing `reason`, the fields go into
// Diagnostic. Deriving both from one value is what keeps the old text and the new
// structure from drifting apart.
type cause struct {
	code     string
	scopeID  string
	traceID  string
	event    string
	path     []string
	expr     string
	observed *Observed
	message  string
	// skipRecord keeps a cause out of the diagnostics while still letting it carry
	// the message into the verdict's reason. Used for the generic "could not be
	// evaluated" text when a specific cause already explains the same problem.
	skipRecord bool
}

func (c cause) diagnostic(showValues bool) Diagnostic {
	obs := c.observed
	if obs != nil && !showValues {
		// Identifiers are not business data; the values are. Withholding only the
		// values keeps the report useful without putting payloads in a CI log.
		lean := *obs
		lean.Value, lean.Values = nil, nil
		if lean.EventIDs == nil && !lean.Missing {
			obs = nil
		} else {
			obs = &lean
		}
	}
	return Diagnostic{
		Code:     c.code,
		ScopeID:  c.scopeID,
		TraceID:  c.traceID,
		Event:    c.event,
		Path:     c.path,
		Expr:     c.expr,
		Observed: obs,
		Message:  c.message,
	}
}

// causeSink collects the causes found while checking one scope, and turns them
// into the two outputs a verdict carries.
type causeSink struct {
	list []cause
	// seen indexes what list already holds, so adding a cause costs a lookup
	// rather than a scan of every cause recorded before it. A run with many
	// failing scopes records one cause per scope.
	seen map[string]bool
	// showValues decides whether the values that were read reach the report.
	showValues bool
}

func newCauseSink(opts Options) *causeSink {
	return &causeSink{showValues: opts.ShowValues}
}

func (s *causeSink) add(c cause) {
	if s == nil || c.skipRecord {
		return
	}
	// The same cause can be reached twice (a cell shared by two branches); one
	// entry per (code, scope, event, path, message) is enough.
	if s.seen == nil {
		s.seen = make(map[string]bool, 8)
	}
	key := causeKey(c)
	if s.seen[key] {
		return
	}
	s.seen[key] = true
	s.list = append(s.list, c)
}

func causeKey(c cause) string {
	return c.code + "\x00" + c.scopeID + "\x00" + c.event + "\x00" + fmt.Sprintf("%q", c.path) + "\x00" + c.message
}

// diagnostics returns the collected causes in the order they were found, without
// the observed values unless they were requested.
func (s *causeSink) diagnostics() []Diagnostic {
	if s == nil || len(s.list) == 0 {
		return nil
	}
	out := make([]Diagnostic, 0, len(s.list))
	for _, c := range s.list {
		// A cause with no message has no sentence in the verdict's reason to
		// stand for, so it would be an assertion the report cannot back.
		if c.message == "" {
			continue
		}
		out = append(out, c.diagnostic(s.showValues))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// attachReasonFragment gives every cause recorded since before the verdict's own
// sentence for it. The checker's existing reason text is generic ("could not be
// evaluated (missing data)"); the cause adds the structure (which event, which
// field), not new prose, so Message stays the fragment a reader can find in
// `reason`.
func attachReasonFragment(s *causeSink, before int, fragment string) {
	if s == nil {
		return
	}
	for i := before; i < len(s.list); i++ {
		if s.list[i].message == "" {
			s.list[i].message = fragment
		}
	}
}

// onlyIfSilent returns c only when nothing was recorded since before, so a
// generic "could not be evaluated" cause does not sit beside the specific cause
// that explains it.
func onlyIfSilent(s *causeSink, before int, c cause) cause {
	if s != nil && len(s.list) > before {
		c.skipRecord = true
	}
	return c
}

// causeMark remembers how many causes are recorded, so one operand's causes can
// be dropped when that operand turns out not to affect the result.
func (c *evalCtx) causeMark() int {
	if c == nil || c.causes == nil {
		return 0
	}
	return len(c.causes.list)
}

// causeRollback drops every cause recorded since mark.
func (c *evalCtx) causeRollback(mark int) {
	if c == nil || c.causes == nil {
		return
	}
	s := c.causes
	if mark < 0 || mark >= len(s.list) {
		return
	}
	// Drop only what the rollback discards. Rebuilding the index would walk every
	// cause kept so far, and the sink spans all scopes, so that would be quadratic
	// in a run with many scopes. Nothing discarded can share a key with something
	// kept, because duplicates were rejected on the way in.
	for _, dropped := range s.list[mark:] {
		delete(s.seen, causeKey(dropped))
	}
	s.list = s.list[:mark]
}

// reportCauseFor is reportCause for a cause about a set of occurrences: it adds
// their ids. The id list is built here, and only here, so a read that succeeds
// never pays for it.
func (c *evalCtx) reportCauseFor(cs cause, events []*Event) {
	if cs.observed != nil {
		cs.observed.EventIDs = eventIDs(events)
	}
	c.reportCause(cs)
}

// eventIDs lists the occurrences that took part in a read. Its only caller is
// reportCauseFor: building ids on every read would make an any(...) over many
// events quadratic, so this must not move onto a hot path.
func eventIDs(events []*Event) []string {
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	return ids
}

// reportCause records a cause found while reading a value, filling in the scope
// the context is evaluating. A nil context or sink is ignored, so readers that do
// not care about causes pay nothing.
func (c *evalCtx) reportCause(cs cause) {
	if c == nil || c.causes == nil {
		return
	}
	if cs.scopeID == "" {
		cs.scopeID, cs.traceID = c.sub.ScopeID, c.sub.TraceID
	}
	c.causes.add(cs)
}

// hasDiagnostic reports whether the same code about the same event is already
// listed, so a downgrade reached from two loops is recorded once.
func hasDiagnostic(list []Diagnostic, code, event string) bool {
	for _, d := range list {
		if d.Code == code && d.Event == event {
			return true
		}
	}
	return false
}

func samePath(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// fail records a cause that makes the check FAIL in this scope, and returns the
// Violation the caller would have built. The message is formatted from the same
// format string the old code used, so the verdict's reason text is unchanged.
func (s *causeSink) fail(sub *Subtree, code string, format string, args ...any) Violation {
	msg := fmt.Sprintf(format, args...)
	s.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, message: msg})
	return Violation{ScopeID: sub.ScopeID, TraceID: sub.TraceID, Reason: msg}
}

// failBecause is fail with the event a cause is about.
func (s *causeSink) failBecause(sub *Subtree, code, event, format string, args ...any) Violation {
	msg := fmt.Sprintf(format, args...)
	s.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, event: event, message: msg})
	return Violation{ScopeID: sub.ScopeID, TraceID: sub.TraceID, Reason: msg}
}

// uncertain records a cause that leaves the check INSUF, and returns the message
// the caller appends to the verdict's reason.
func (s *causeSink) uncertain(sub *Subtree, code, msg string) string {
	s.add(cause{code: code, scopeID: sub.ScopeID, traceID: sub.TraceID, message: msg})
	return msg
}

// uncertainBecause is uncertain with the event and expression the cause is about.
func (s *causeSink) uncertainBecause(sub *Subtree, code, event, expr, msg string) string {
	s.add(cause{
		code: code, scopeID: sub.ScopeID, traceID: sub.TraceID,
		event: event, expr: expr, message: msg,
	})
	return msg
}

// lookupUncertain reports why an absent event cannot be proven absent, and which
// code says so. An empty code means absence is provable.
func lookupUncertain(sub *Subtree, name string, degraded map[string]bool) (string, string) {
	if degraded[name] {
		return fmt.Sprintf("instrumentation for %q was reported degraded", name), CodeInstrumentationDegraded
	}
	if !sub.Closed() {
		return sub.closureProblem(), CodeClosureUnreliable
	}
	return "", ""
}
