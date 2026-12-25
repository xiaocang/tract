package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/batch"
	"github.com/xiaocang/tract/internal/coverage"
)

type coverageOptions struct {
	behaviors []string
	contracts []string
	evidence  []string
	format    string
	dialect   string
}

type coverageDocument struct {
	Schema             string                    `json:"schema"`
	Inputs             coverageInputs            `json:"inputs"`
	BindingGranularity string                    `json:"binding_granularity"`
	Metrics            coverageMetrics           `json:"metrics"`
	Counts             map[coverage.State]int    `json:"counts"`
	Behaviors          []coverage.BehaviorResult `json:"behaviors"`
	ExcludedReferences []coverage.Reference      `json:"excluded_references"`
	Reports            []coverageRawReport       `json:"reports"`
}

type coverageInputs struct {
	Behaviors []string `json:"behaviors"`
	Contracts []string `json:"contracts"`
	Evidence  []string `json:"evidence"`
}

type coverageMetrics struct {
	Binding      coverage.Metric `json:"binding"`
	Execution    coverage.Metric `json:"execution"`
	Verification coverage.Metric `json:"verification"`
}

type coverageRawReport struct {
	Contract string          `json:"contract"`
	Evidence string          `json:"evidence"`
	RunID    string          `json:"run_id"`
	Matched  bool            `json:"matched"`
	Report   *checker.Report `json:"report"`
}

func parseCoverageArgs(args []string) (coverageOptions, error) {
	options := coverageOptions{format: "text", behaviors: []string{}, contracts: []string{}, evidence: []string{}}
	for index := 0; index < len(args); index++ {
		name, value, hasValue := strings.Cut(args[index], "=")
		switch name {
		case "--behavior", "--contract", "--evidence", "--format", "--dialect-dir":
		default:
			return options, fmt.Errorf("unknown coverage argument %q", args[index])
		}
		if !hasValue {
			index++
			if index >= len(args) || strings.HasPrefix(args[index], "--") {
				return options, fmt.Errorf("%s requires a value", name)
			}
			value = args[index]
		}
		if value == "" {
			return options, fmt.Errorf("%s requires a value", name)
		}
		switch name {
		case "--behavior":
			options.behaviors = append(options.behaviors, value)
		case "--contract":
			options.contracts = append(options.contracts, value)
		case "--evidence":
			options.evidence = append(options.evidence, value)
		case "--format":
			options.format = value
		case "--dialect-dir":
			options.dialect = value
		}
	}
	if options.format != "text" && options.format != "json" {
		return options, fmt.Errorf("coverage format must be text or json")
	}
	sort.Strings(options.behaviors)
	sort.Strings(options.contracts)
	sort.Strings(options.evidence)
	return options, nil
}

func coverageCommand(args []string, output io.Writer) (int, error) {
	options, err := parseCoverageArgs(args)
	if err != nil {
		return 3, err
	}
	behaviors, bindings, excluded, err := coverage.LoadBindings(options.behaviors, options.contracts)
	if err != nil {
		return 3, err
	}
	if excluded == nil {
		excluded = []coverage.Reference{}
	}
	contracts := make([]batch.ContractInput, 0, len(options.contracts))
	for _, path := range options.contracts {
		contract, _, err := loadContract(path, options.dialect, nil)
		if err != nil {
			return 3, fmt.Errorf("contract %s: %w", path, err)
		}
		contracts = append(contracts, batch.ContractInput{Path: path, Contract: contract})
	}
	evidence := make([]batch.EvidenceInput, 0, len(options.evidence))
	for _, path := range options.evidence {
		loaded, err := checker.LoadEvidence(path)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		evidence = append(evidence, batch.EvidenceInput{Path: path, Evidence: loaded})
	}
	batchResults, err := batch.Evaluate(contracts, evidence, checker.Options{})
	if err != nil {
		return 3, err
	}
	input := coverage.Input{Behaviors: behaviors}
	document := coverageDocument{
		Schema: "tract-coverage/0.1", BindingGranularity: "contract",
		Inputs:             coverageInputs{Behaviors: options.behaviors, Contracts: options.contracts, Evidence: options.evidence},
		ExcludedReferences: excluded, Reports: []coverageRawReport{},
	}
	for _, batchResult := range batchResults {
		contract := coverage.Contract{Path: batchResult.Input.Path, Bindings: bindings[batchResult.Input.Path], Absent: batchResult.ScopeAbsent, NoEvidence: len(evidence) == 0}
		if batchResult.Input.Contract.ScenarioCoverage != nil {
			contract.Checks = append(contract.Checks, coverage.Check{Kind: checker.ScenarioCoverageKind, ID: checker.ScenarioCoverageID})
		}
		for _, rule := range batchResult.Input.Contract.Rules {
			contract.Checks = append(contract.Checks, coverage.Check{Kind: "rule", ID: rule.ID})
		}
		for _, invariant := range batchResult.Input.Contract.Invariants {
			contract.Checks = append(contract.Checks, coverage.Check{Kind: "invariant", ID: invariant.ID, OnError: invariant.OnError != ""})
		}
		for _, entry := range batchResult.Evidence {
			runID := entry.Input.Evidence.Meta.RunID
			document.Reports = append(document.Reports, coverageRawReport{Contract: contract.Path, Evidence: entry.Input.Path, RunID: runID, Matched: entry.Matched, Report: entry.Report})
			if !entry.Matched {
				continue
			}
			for _, verdict := range entry.Report.Rules {
				for index := range contract.Checks {
					check := &contract.Checks[index]
					if check.Kind == verdict.Kind && check.ID == verdict.ID {
						outcome := coverage.Outcome{Evidence: entry.Input.Path, RunID: runID, Verdict: verdict}
						if check.OnError {
							for _, invariant := range batchResult.Input.Contract.Invariants {
								if invariant.ID == check.ID {
									outcome.NoTriggerProven, outcome.TriggerReasons = proveNoTrigger(invariant, verdict, entry.Input.Evidence)
								}
							}
						}
						check.Outcomes = append(check.Outcomes, outcome)
					}
				}
			}
		}
		input.Contracts = append(input.Contracts, contract)
	}
	result := coverage.Aggregate(input)
	document.Counts = result.Counts
	document.Behaviors = result.Behaviors
	document.Metrics = coverageMetrics{Binding: result.Binding, Execution: result.Execution, Verification: result.Verification}
	if options.format == "json" {
		encoder := json.NewEncoder(output)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(document); err != nil {
			return 3, err
		}
	} else {
		var text strings.Builder
		for _, item := range []struct {
			name   string
			metric coverage.Metric
		}{{"Binding", result.Binding}, {"Execution", result.Execution}, {"Verification", result.Verification}} {
			if item.metric.Ratio == nil {
				fmt.Fprintf(&text, "%s: %d/%d n/a (0 denominator)\n", item.name, item.metric.Numerator, item.metric.Denominator)
			} else {
				fmt.Fprintf(&text, "%s: %d/%d %.1f%%\n", item.name, item.metric.Numerator, item.metric.Denominator, *item.metric.Ratio*100)
			}
		}
		for _, behavior := range result.Behaviors {
			fmt.Fprintf(&text, "%s %s#%s\n", behavior.State, behavior.File, behavior.ID)
			for _, binding := range behavior.Bindings {
				for _, check := range binding.Checks {
					fmt.Fprintf(&text, "  %s %s %s#%s", check.State, binding.Contract, check.Kind, check.ID)
					if check.Reason != "" {
						fmt.Fprintf(&text, " (%s)", check.Reason)
					}
					fmt.Fprintln(&text)
					for _, outcome := range check.Outcomes {
						fmt.Fprintf(&text, "    %s run=%s status=%s\n", outcome.Evidence, outcome.RunID, outcome.Verdict.Status)
						for _, scope := range outcome.Verdict.Scopes {
							fmt.Fprintf(&text, "      scope=%s trace=%s state=%s status=%s\n", scope.ScopeID, scope.TraceID, scope.State, scope.Status)
						}
						for _, reason := range outcome.TriggerReasons {
							fmt.Fprintf(&text, "      scope=%s trace=%s trigger=%s\n", reason.ScopeID, reason.TraceID, reason.Reason)
						}
						for _, diagnostic := range outcome.Verdict.Diagnostics {
							fmt.Fprintf(&text, "      %s: %s\n", diagnostic.Code, diagnostic.Message)
						}
					}
				}
			}
		}
		for _, reference := range document.ExcludedReferences {
			fmt.Fprintf(&text, "excluded reference %s: %s#%s\n", reference.Contract, reference.File, reference.ID)
		}
		for _, report := range document.Reports {
			if !report.Matched {
				fmt.Fprintf(&text, "unrouted evidence %s for %s\n", report.Evidence, report.Contract)
			}
			for _, scopeID := range report.Report.ClosureMissing {
				fmt.Fprintf(&text, "missing closure: contract=%s evidence=%s run=%s scope=%s\n", report.Contract, report.Evidence, report.RunID, scopeID)
			}
		}
		written, err := io.WriteString(output, text.String())
		if err != nil {
			return 3, err
		}
		if written != text.Len() {
			return 3, io.ErrShortWrite
		}
	}
	return result.ExitCode(), nil
}

func proveNoTrigger(invariant checker.Invariant, verdict checker.Verdict, evidence *checker.Evidence) (bool, []coverage.ScopeTriggerReason) {
	proven := true
	var reasons []coverage.ScopeTriggerReason
	for _, outcome := range verdict.Scopes {
		if outcome.State == checker.StateUnevaluable {
			proven = false
			reasons = append(reasons, coverage.ScopeTriggerReason{ScopeID: outcome.ScopeID, TraceID: outcome.TraceID, Reason: "unknown"})
			continue
		}
		if outcome.State != checker.StateNotMatched {
			continue
		}
		reason := coverage.ScopeTriggerReason{ScopeID: outcome.ScopeID, TraceID: outcome.TraceID, Reason: "unknown"}
		var subtree *checker.Subtree
		for _, candidate := range evidence.Subtrees {
			if candidate.ScopeID == outcome.ScopeID && candidate.TraceID == outcome.TraceID {
				subtree = candidate
				break
			}
		}
		if subtree == nil || !subtree.Closed() {
			proven = false
			reasons = append(reasons, reason)
			continue
		}
		targets, errors := 0, 0
		for _, event := range subtree.Events {
			if event.Name == invariant.OnError {
				targets++
				if event.Err != nil {
					errors++
				}
			}
		}
		switch {
		case targets == 0:
			reason.Reason = "target_absent"
		case errors == 0:
			reason.Reason = "no_error"
		case targets == 1 && invariant.When != "":
			reason.Reason = "filter_false"
		default:
			proven = false
		}
		reasons = append(reasons, reason)
	}
	return len(reasons) != 0 && proven, reasons
}
