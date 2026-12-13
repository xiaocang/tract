package coverage

import (
	"sort"

	"github.com/xiaocang/tract/checker"
)

type State string

const (
	Unbound      State = "UNBOUND"
	Violated     State = "VIOLATED"
	Insufficient State = "INSUFFICIENT"
	Unexercised  State = "UNEXERCISED"
	Verified     State = "VERIFIED"
)

type Input struct {
	Behaviors []Behavior
	Contracts []Contract
}

type Behavior struct {
	File string
	ID   string
}

type Contract struct {
	Path       string
	Bindings   []Behavior
	Checks     []Check
	Absent     bool
	NoEvidence bool
}

type Check struct {
	Kind     string
	ID       string
	OnError  bool
	Outcomes []Outcome
}

type Outcome struct {
	Evidence        string               `json:"evidence"`
	RunID           string               `json:"run_id,omitempty"`
	Verdict         checker.Verdict      `json:"verdict"`
	NoTriggerProven bool                 `json:"-"`
	TriggerReasons  []ScopeTriggerReason `json:"trigger_reasons,omitempty"`
}

type ScopeTriggerReason struct {
	ScopeID string `json:"scope_id"`
	TraceID string `json:"trace_id,omitempty"`
	Reason  string `json:"reason"`
}

type Result struct {
	Behaviors    []BehaviorResult `json:"behaviors"`
	Counts       map[State]int    `json:"counts"`
	Binding      Metric           `json:"binding"`
	Execution    Metric           `json:"execution"`
	Verification Metric           `json:"verification"`
}

type BehaviorResult struct {
	File     string           `json:"file"`
	ID       string           `json:"id"`
	State    State            `json:"state"`
	Bindings []ContractResult `json:"bindings"`
}

type ContractResult struct {
	Contract string        `json:"contract"`
	Checks   []CheckResult `json:"checks"`
}

type CheckResult struct {
	Kind     string    `json:"kind"`
	ID       string    `json:"id"`
	State    State     `json:"state"`
	Executed bool      `json:"executed"`
	Reason   string    `json:"reason,omitempty"`
	Outcomes []Outcome `json:"outcomes"`
}

type Metric struct {
	Numerator   int      `json:"numerator"`
	Denominator int      `json:"denominator"`
	Ratio       *float64 `json:"ratio"`
	Reason      string   `json:"reason,omitempty"`
}

func metric(numerator, denominator int) Metric {
	result := Metric{Numerator: numerator, Denominator: denominator}
	if denominator != 0 {
		ratio := float64(numerator) / float64(denominator)
		result.Ratio = &ratio
	} else {
		result.Reason = "zero denominator"
	}
	return result
}

func Aggregate(input Input) Result {
	result := Result{Counts: map[State]int{Unbound: 0, Violated: 0, Insufficient: 0, Unexercised: 0, Verified: 0}}
	behaviors := append([]Behavior(nil), input.Behaviors...)
	sort.Slice(behaviors, func(left, right int) bool {
		if behaviors[left].File != behaviors[right].File {
			return behaviors[left].File < behaviors[right].File
		}
		return behaviors[left].ID < behaviors[right].ID
	})
	contracts := append([]Contract(nil), input.Contracts...)
	sort.Slice(contracts, func(left, right int) bool { return contracts[left].Path < contracts[right].Path })
	bound, executed, verified := 0, 0, 0
	for _, behavior := range behaviors {
		item := BehaviorResult{File: behavior.File, ID: behavior.ID, State: Unbound, Bindings: []ContractResult{}}
		allExecuted := true
		for _, contract := range contracts {
			if !contains(contract.Bindings, behavior) {
				continue
			}
			if item.State == Unbound {
				item.State = Verified
			}
			binding := ContractResult{Contract: contract.Path, Checks: []CheckResult{}}
			for _, check := range contract.Checks {
				state, wasExecuted := classify(check, contract.Absent)
				reason := ""
				switch {
				case contract.NoEvidence:
					reason = "no_evidence"
				case contract.Absent:
					reason = "scope_absent"
				case state == Unexercised:
					reason = unexercisedReason(check)
				}
				item.State = merge(item.State, state)
				allExecuted = allExecuted && wasExecuted
				outcomes := append([]Outcome(nil), check.Outcomes...)
				sort.Slice(outcomes, func(left, right int) bool { return outcomes[left].Evidence < outcomes[right].Evidence })
				binding.Checks = append(binding.Checks, CheckResult{Kind: check.Kind, ID: check.ID, State: state, Executed: wasExecuted, Reason: reason, Outcomes: outcomes})
			}
			if len(contract.Checks) == 0 {
				item.State = merge(item.State, Insufficient)
				allExecuted = false
			}
			sort.Slice(binding.Checks, func(left, right int) bool {
				if binding.Checks[left].Kind != binding.Checks[right].Kind {
					return binding.Checks[left].Kind < binding.Checks[right].Kind
				}
				return binding.Checks[left].ID < binding.Checks[right].ID
			})
			item.Bindings = append(item.Bindings, binding)
		}
		if item.State != Unbound {
			bound++
			if allExecuted {
				executed++
			}
			if item.State == Verified {
				verified++
			}
		}
		result.Counts[item.State]++
		result.Behaviors = append(result.Behaviors, item)
	}
	result.Binding = metric(bound, len(behaviors))
	result.Execution = metric(executed, bound)
	result.Verification = metric(verified, bound)
	return result
}

func unexercisedReason(check Check) string {
	if check.OnError {
		return "no_trigger"
	}
	for _, outcome := range check.Outcomes {
		for _, scope := range outcome.Verdict.Scopes {
			if scope.State == checker.StatePreempted {
				return "preempted"
			}
		}
	}
	return "condition_false"
}

func contains(bindings []Behavior, behavior Behavior) bool {
	for _, binding := range bindings {
		if binding == behavior {
			return true
		}
	}
	return false
}

func merge(left, right State) State {
	priority := map[State]int{Verified: 0, Unexercised: 1, Insufficient: 2, Violated: 3}
	if priority[right] > priority[left] {
		return right
	}
	return left
}

func classify(check Check, absent bool) (State, bool) {
	if absent || len(check.Outcomes) == 0 {
		return Insufficient, false
	}
	state, executed := Verified, false
	for _, outcome := range check.Outcomes {
		verdict := outcome.Verdict
		for _, scope := range verdict.Scopes {
			if scope.PolicyViolation != nil || scope.Status == checker.Fail {
				state = merge(state, Violated)
			}
			if scope.State == checker.StateUnevaluable || scope.Status == checker.Insuf {
				state = merge(state, Insufficient)
			}
			if scope.State == checker.StateEvaluated {
				executed = true
			}
		}
		if verdict.Status == checker.Fail || len(verdict.Violations) > 0 {
			state = merge(state, Violated)
		}
		if check.OnError && !outcome.NoTriggerProven {
			for _, scope := range verdict.Scopes {
				if scope.State == checker.StateNotMatched {
					state = merge(state, Insufficient)
				}
			}
		}
		if verdict.Status == checker.Insuf {
			for _, diagnostic := range verdict.Diagnostics {
				if check.OnError && outcome.NoTriggerProven && diagnostic.ScopeID == "" && (diagnostic.Code == checker.CodeEventAbsent || diagnostic.Code == checker.CodeConditionUnmet) {
					continue
				}
				if diagnostic.Code != checker.CodeConditionUnmet && diagnostic.Code != checker.CodeBranchPreempted {
					state = merge(state, Insufficient)
				}
			}
			if len(verdict.Diagnostics) == 0 {
				state = merge(state, Insufficient)
			}
			if check.OnError && !outcome.NoTriggerProven {
				state = merge(state, Insufficient)
			}
		}
	}
	if !executed {
		state = merge(state, Unexercised)
	}
	return state, executed
}

func (result Result) ExitCode() int {
	if result.Counts[Violated] > 0 {
		return 1
	}
	if result.Counts[Unbound]+result.Counts[Insufficient]+result.Counts[Unexercised] > 0 {
		return 2
	}
	return 0
}
