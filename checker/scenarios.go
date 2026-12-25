package checker

import (
	"fmt"
	"strings"
)

// ScenarioCoverage declares exactly one scope per expected scenario in an
// evidence file. Each comparison reads both operands in every selected scope.
type ScenarioCoverage struct {
	Discriminator Fact                 `yaml:"discriminator"`
	Expected      []string             `yaml:"expected"`
	Comparisons   []ScenarioComparison `yaml:"comparisons"`
}

// ScenarioComparison compares separately recorded data within a scope.
type ScenarioComparison struct {
	Expected Fact `yaml:"expected"`
	Observed Fact `yaml:"observed"`
}

// ScenarioCoverageID cannot collide with a rule or invariant ID.
const ScenarioCoverageID = "scenario-coverage"

// ScenarioCoverageKind identifies the scenario verdict in reports.
const ScenarioCoverageKind = "scenario_coverage"

type preparedComparison struct {
	expected factNode
	observed factNode
}

type preparedScenarioCoverage struct {
	discriminator factNode
	expected      []string
	expectedSet   map[string]bool
	comparisons   []preparedComparison
}

func prepareScenarioCoverage(c *ScenarioCoverage) (*preparedScenarioCoverage, error) {
	if c == nil {
		return nil, nil
	}
	if len(c.Expected) == 0 {
		return nil, fmt.Errorf("scenario_coverage.expected must list at least one scenario ID")
	}
	p := &preparedScenarioCoverage{
		expected:    c.Expected,
		expectedSet: make(map[string]bool, len(c.Expected)),
	}
	for _, id := range c.Expected {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("scenario_coverage.expected must contain only non-blank scenario IDs")
		}
		if p.expectedSet[id] {
			return nil, fmt.Errorf("scenario_coverage.expected repeats scenario ID %q", id)
		}
		p.expectedSet[id] = true
	}

	var err error
	p.discriminator, err = prepareFact("scenario_coverage.discriminator", c.Discriminator)
	if err != nil {
		return nil, err
	}
	for i, comparison := range c.Comparisons {
		label := fmt.Sprintf("scenario_coverage.comparisons[%d]", i)
		if comparison.Expected == comparison.Observed {
			return nil, fmt.Errorf("%s: expected and observed must name different operands", label)
		}
		expected, err := prepareFact(label+".expected", comparison.Expected)
		if err != nil {
			return nil, err
		}
		observed, err := prepareFact(label+".observed", comparison.Observed)
		if err != nil {
			return nil, err
		}
		p.comparisons = append(p.comparisons, preparedComparison{expected: expected, observed: observed})
	}
	return p, nil
}

func (p *preparedScenarioCoverage) check(subs []*Subtree, degraded map[string]bool, indexFor func(int) *subtreeIndex, opts Options, probe *probeSink) Verdict {
	verdict := Verdict{ID: ScenarioCoverageID, Kind: ScenarioCoverageKind, Status: Pass}
	seen := make(map[string]*Subtree, len(p.expected))
	var messages []string
	add := func(outcome *ScopeOutcome, status Status, detail cause) {
		if outcome != nil {
			detail.scopeID, detail.traceID = outcome.ScopeID, outcome.TraceID
			if status == Fail || outcome.Status == Pass {
				outcome.Status = status
			}
			outcome.Reason = joinReason(outcome.Reason, detail.message)
			if status == Fail {
				verdict.Violations = append(verdict.Violations, Violation{
					ScopeID: outcome.ScopeID, TraceID: outcome.TraceID, Reason: detail.message,
				})
				if verdict.ScopeID == "" {
					verdict.ScopeID, verdict.TraceID = outcome.ScopeID, outcome.TraceID
				}
			}
		}
		if status == Fail || verdict.Status == Pass {
			verdict.Status = status
		}
		messages = append(messages, detail.message)
		verdict.Diagnostics = append(verdict.Diagnostics, detail.diagnostic(opts.ShowValues))
	}
	for i, sub := range subs {
		outcome := ScopeOutcome{ScopeID: sub.ScopeID, TraceID: sub.TraceID, State: StateEvaluated, Status: Pass}
		ctx := evalCtx{sub: sub, idx: indexFor(i), probe: probe, check: ScenarioCoverageID, scopeID: sub.ScopeID, degraded: degraded}
		if !sub.Closed() {
			add(&outcome, Insuf, cause{code: CodeClosureUnreliable, message: sub.closureProblem()})
		}
		discriminator, problem := scenarioOperand(&ctx, &outcome, p.discriminator, "discriminator")
		if problem.code != "" {
			add(&outcome, Insuf, problem)
		} else if id, ok := discriminator.(string); !ok || strings.TrimSpace(id) == "" {
			add(&outcome, Fail, cause{
				code: CodeScenarioIDInvalid, event: p.discriminator.event, path: p.discriminator.path,
				message: fmt.Sprintf("scope %s: scenario discriminator must be a non-blank string", sub.ScopeID),
			})
		} else if !p.expectedSet[id] {
			add(&outcome, Fail, cause{
				code: CodeScenarioUnexpected, event: p.discriminator.event, path: p.discriminator.path,
				observed: &Observed{Value: id},
				message:  fmt.Sprintf("scope %s: scenario ID is not in scenario_coverage.expected", sub.ScopeID),
			})
		} else if first := seen[id]; first != nil {
			add(&outcome, Fail, cause{
				code: CodeScenarioDuplicate, event: p.discriminator.event, path: p.discriminator.path,
				message: fmt.Sprintf("scope %s (trace %s): duplicate scenario ID %q, already recorded in scope %s (trace %s)", sub.ScopeID, sub.TraceID, id, first.ScopeID, first.TraceID),
			})
		} else {
			seen[id] = sub
		}
		for _, comparison := range p.comparisons {
			expected, expectedProblem := scenarioOperand(&ctx, &outcome, comparison.expected, "expected operand")
			observed, observedProblem := scenarioOperand(&ctx, &outcome, comparison.observed, "observed operand")
			if expectedProblem.code != "" {
				add(&outcome, Insuf, expectedProblem)
			}
			if observedProblem.code != "" {
				add(&outcome, Insuf, observedProblem)
			}
			if expectedProblem.code == "" && observedProblem.code == "" && !equalValues(expected, observed) {
				add(&outcome, Fail, cause{
					code: CodeValueChanged, event: comparison.observed.event, path: comparison.observed.path,
					message: fmt.Sprintf("scope %s: observed %s.%s differs from expected %s.%s",
						sub.ScopeID, comparison.observed.event, strings.Join(comparison.observed.path, "."),
						comparison.expected.event, strings.Join(comparison.expected.path, ".")),
					observed: &Observed{Values: []any{expected, observed}},
				})
			}
		}
		verdict.Scopes = append(verdict.Scopes, outcome)
	}
	for _, id := range p.expected {
		if seen[id] == nil {
			add(nil, Insuf, cause{
				code: CodeScenarioMissing, event: p.discriminator.event,
				message: fmt.Sprintf("expected scenario %q was not recorded", id),
			})
		}
	}
	verdict.Reason = strings.Join(messages, "; ")
	return verdict
}

// scenarioOperand reads a single occurrence. Checking the event count before
// looking up data prevents duplicate events with identical data from passing.
func scenarioOperand(ctx *evalCtx, outcome *ScopeOutcome, operand factNode, role string) (any, cause) {
	events := ctx.named(operand.event)
	ctx.observe(ReadEvent, operand.event, nil, len(events) > 0, false)
	outcome.Events = append(outcome.Events, eventRefs(events, role)...)
	detail := cause{event: operand.event, path: operand.path}
	switch {
	case ctx.degraded[operand.event]:
		detail.code = CodeInstrumentationDegraded
		detail.message = fmt.Sprintf("scope %s: instrumentation for %s %q was reported degraded", ctx.sub.ScopeID, role, operand.event)
	case len(events) != 1:
		detail.code = CodeEventNotExactlyOnce
		detail.message = fmt.Sprintf("scope %s: %s %q must occur exactly once, found %d", ctx.sub.ScopeID, role, operand.event, len(events))
	default:
		value, resolved := walk(events[0].Data, operand.path)
		ctx.observe(ReadField, operand.event, operand.path, resolved == resolveFound, false)
		if resolved == resolveFound {
			return value, cause{}
		}
		detail.code = CodeFieldMissing
		detail.message = fmt.Sprintf("scope %s: %s %s.%s is missing", ctx.sub.ScopeID, role, operand.event, strings.Join(operand.path, "."))
		detail.observed = &Observed{EventIDs: []string{events[0].ID}, Missing: true}
	}
	return nil, detail
}
