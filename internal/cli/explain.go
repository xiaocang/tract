package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/analysis"
)

type scopeExplanation struct {
	Scope        string                 `json:"scope"`
	Trace        string                 `json:"trace"`
	Dependencies *analysis.ContractDeps `json:"dependencies"`
	Observed     []checker.ObservedRead `json:"observed"`
}

func explainScopes(contract *checker.Contract, evidence *checker.Evidence, reads []checker.ObservedRead) ([]scopeExplanation, error) {
	explanations := make([]scopeExplanation, 0)
	for _, subtree := range evidence.Subtrees {
		if subtree == nil || subtree.Root == nil || subtree.Root.Name != contract.Scope {
			continue
		}
		scopeReads := make([]checker.ObservedRead, 0)
		for _, read := range reads {
			if read.Scope == subtree.ScopeID {
				scopeReads = append(scopeReads, read)
			}
		}
		deps, err := analysis.AnalyzeObserved(contract, scopeReads)
		if err != nil {
			return nil, err
		}
		explanations = append(explanations, scopeExplanation{
			Scope: subtree.ScopeID, Trace: subtree.TraceID, Dependencies: deps, Observed: scopeReads,
		})
	}
	sort.Slice(explanations, func(left, right int) bool {
		if explanations[left].Trace != explanations[right].Trace {
			return explanations[left].Trace < explanations[right].Trace
		}
		return explanations[left].Scope < explanations[right].Scope
	})
	return explanations, nil
}

func writeDryRunJSON(output io.Writer, path string, deps *analysis.ContractDeps, explain bool) error {
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if explain {
		return encoder.Encode(deps)
	}
	document := struct {
		Contract string `json:"contract"`
		Valid    bool   `json:"valid"`
	}{Contract: path, Valid: true}
	return encoder.Encode(document)
}

func writeDependencies(output io.Writer, deps *analysis.ContractDeps) {
	fmt.Fprintf(output, "dependencies for scope %s:\n", deps.Scope)
	for _, fact := range deps.Facts {
		writeDependency(output, "  fact", fact)
	}
	for _, predicate := range deps.Predicates {
		writeDependency(output, "  predicate", predicate)
	}
	for _, check := range deps.Checks {
		fmt.Fprintf(output, "  %s (%s):\n", check.ID, check.Prim)
		for _, dependency := range check.Deps {
			writeDependency(output, "   ", dependency)
		}
	}
	fmt.Fprintln(output, "events referenced by checks:")
	events := make([]string, 0, len(deps.ByEvent))
	for event := range deps.ByEvent {
		events = append(events, event)
	}
	sort.Strings(events)
	for _, event := range events {
		fmt.Fprintf(output, "  %s: %v\n", event, deps.ByEvent[event])
	}
}

func writeDependency(output io.Writer, prefix string, dependency analysis.Dependency) {
	path, _ := json.Marshal(dependency.Path)
	fmt.Fprintf(output, "%s %s event=%q path=%s name=%q origin=%s", prefix, dependency.Kind, dependency.Event, path, dependency.Name, dependency.Origin)
	if dependency.ErrObject {
		fmt.Fprint(output, " error-object")
	}
	if dependency.NeedsClosure {
		fmt.Fprint(output, " needs-closure")
	}
	if dependency.Ambiguity != "" {
		fmt.Fprintf(output, " ? %s", dependency.Ambiguity)
	}
	fmt.Fprintln(output)
}

func writeObserved(output io.Writer, reads []checker.ObservedRead) {
	fmt.Fprintln(output, "reads during evaluation:")
	for _, read := range reads {
		path, _ := json.Marshal(read.Path)
		fmt.Fprintf(output, "  scope=%q check=%q kind=%s event=%q path=%s found=%t attribution=%s", read.Scope, read.Check, read.Kind, read.Event, path, read.Found, read.Attribution)
		if read.Err {
			fmt.Fprint(output, " error-object")
		}
		fmt.Fprintln(output)
	}
}

func writeDiagnostic(output io.Writer, diagnostic checker.Diagnostic) {
	fmt.Fprintf(output, "  [%s]", diagnostic.Code)
	if diagnostic.ScopeID != "" {
		fmt.Fprintf(output, " scope %s", diagnostic.ScopeID)
	}
	fmt.Fprintln(output)
	if diagnostic.Expr != "" {
		fmt.Fprintf(output, "    expression: %s\n", diagnostic.Expr)
	}
	if diagnostic.Event != "" || len(diagnostic.Path) > 0 {
		path, _ := json.Marshal(diagnostic.Path)
		fmt.Fprintf(output, "    evidence: event=%q path=%s\n", diagnostic.Event, path)
	}
	fmt.Fprintf(output, "    %s\n", diagnostic.Message)
	switch diagnostic.Code {
	case checker.CodeFieldMissing:
		fmt.Fprintln(output, "    hint: check that the event contains the required field.")
	case checker.CodeValueDisagrees:
		fmt.Fprintln(output, "    hint: check whether repeated events contain conflicting values.")
	case checker.CodeClosureUnreliable:
		fmt.Fprintln(output, "    hint: check that the scope completed and emitted a close record.")
	case checker.CodeEventNoOrder:
		fmt.Fprintln(output, "    hint: check that the required events have an unambiguous order.")
	}
	if diagnostic.Observed != nil {
		value, err := json.Marshal(diagnostic.Observed)
		if err == nil {
			fmt.Fprintf(output, "    observed: %s\n", value)
		}
	}
}

func sortDiagnostics(report *checker.Report) {
	for index := range report.Rules {
		diagnostics := report.Rules[index].Diagnostics
		sort.SliceStable(diagnostics, func(left, right int) bool {
			first, second := diagnostics[left], diagnostics[right]
			if first.ScopeID != second.ScopeID {
				return first.ScopeID < second.ScopeID
			}
			if first.Event != second.Event {
				return first.Event < second.Event
			}
			firstPath, secondPath := strings.Join(first.Path, "\x00"), strings.Join(second.Path, "\x00")
			if firstPath != secondPath {
				return firstPath < secondPath
			}
			return false
		})
	}
}
