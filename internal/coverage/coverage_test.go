package coverage

import (
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestAggregationPrioritiesAndDenominators(t *testing.T) {
	behaviors := []Behavior{{File: "one", ID: "shared"}, {File: "two", ID: "shared"}, {File: "two", ID: "unbound"}}
	pass := Outcome{Evidence: "pass", Verdict: checker.Verdict{Status: checker.Pass, Scopes: []checker.ScopeOutcome{{State: checker.StateEvaluated, Status: checker.Pass}}}}
	fail := Outcome{Evidence: "fail", Verdict: checker.Verdict{Status: checker.Fail, Scopes: []checker.ScopeOutcome{{State: checker.StateEvaluated, Status: checker.Fail}}}}
	unknown := Outcome{Evidence: "unknown", Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateUnevaluable}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeFieldMissing}}}}
	result := Aggregate(Input{Behaviors: behaviors, Contracts: []Contract{
		{Path: "first", Bindings: []Behavior{behaviors[0], behaviors[0]}, Checks: []Check{{Kind: "rule", ID: "check", Outcomes: []Outcome{pass, fail}}}},
		{Path: "second", Bindings: []Behavior{behaviors[1]}, Checks: []Check{{Kind: "rule", ID: "check", Outcomes: []Outcome{pass, unknown}}}},
	}})
	if result.Counts[Violated] != 1 || result.Counts[Insufficient] != 1 || result.Counts[Unbound] != 1 || result.ExitCode() != 1 {
		t.Fatalf("unexpected states: %+v", result)
	}
	if result.Binding.Numerator != 2 || result.Binding.Denominator != 3 || result.Execution.Numerator != 2 || result.Execution.Denominator != 2 || result.Verification.Numerator != 0 || result.Verification.Denominator != 2 {
		t.Fatalf("unexpected metrics: %+v", result)
	}
}

func TestUnexecutedAndPolicyConflict(t *testing.T) {
	cases := []struct {
		name  string
		check Check
		want  State
	}{
		{"not matched", Check{Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateNotMatched}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeConditionUnmet}}}}}}, Unexercised},
		{"preempted", Check{Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StatePreempted}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeConditionUnmet}}}}}}, Unexercised},
		{"degraded", Check{Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateNotMatched}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeInstrumentationDegraded}}}}}}, Insufficient},
		{"policy", Check{Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateNotMatched, PolicyViolation: &checker.Violation{}}}}}}}, Violated},
		{"on error unknown", Check{OnError: true, Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateNotMatched}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeConditionUnmet}}}}}}, Insufficient},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got, _ := classify(test.check, false)
			if got != test.want {
				t.Fatalf("got %s, want %s", got, test.want)
			}
		})
	}
}

func TestNoBindingsHasNullRatios(t *testing.T) {
	result := Aggregate(Input{Behaviors: []Behavior{{File: "one", ID: "only"}}})
	if result.Execution.Ratio != nil || result.Verification.Ratio != nil || result.ExitCode() != 2 {
		t.Fatalf("unexpected unbound result: %+v", result)
	}
}

func TestEveryObligationMustExecuteAndAbsentScopeIsInsufficient(t *testing.T) {
	behavior := Behavior{File: "one", ID: "only"}
	pass := Check{Kind: "rule", ID: "pass", Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Pass, Scopes: []checker.ScopeOutcome{{State: checker.StateEvaluated, Status: checker.Pass}}}}}}
	missed := Check{Kind: "rule", ID: "missed", Outcomes: []Outcome{{Verdict: checker.Verdict{Status: checker.Insuf, Scopes: []checker.ScopeOutcome{{State: checker.StateNotMatched}}, Diagnostics: []checker.Diagnostic{{Code: checker.CodeConditionUnmet}}}}}}
	result := Aggregate(Input{Behaviors: []Behavior{behavior}, Contracts: []Contract{{Path: "first", Bindings: []Behavior{behavior}, Checks: []Check{pass, missed}}}})
	if result.Counts[Unexercised] != 1 || result.Execution.Numerator != 0 || result.Verification.Numerator != 0 {
		t.Fatalf("one check covered another: %+v", result)
	}
	result = Aggregate(Input{Behaviors: []Behavior{behavior}, Contracts: []Contract{{Path: "first", Bindings: []Behavior{behavior}, Checks: []Check{pass}, Absent: true}}})
	if result.Counts[Insufficient] != 1 || result.Execution.Numerator != 0 {
		t.Fatalf("missing scope considered executed: %+v", result)
	}
}
