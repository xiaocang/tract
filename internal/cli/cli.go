package cli

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/contract"
	"github.com/xiaocang/tract/internal/lint"
)

const usage = `usage:
  tract check <contract.tract.yaml> <evidence.jsonl>
  tract lint [--strict] <behavior.yaml>...`

// Run executes one CLI command and returns its documented exit code.
func Run(args []string, output io.Writer) (int, error) {
	if len(args) == 0 {
		return 3, errors.New(usage)
	}
	switch args[0] {
	case "check":
		return checkCommand(args[1:], output)
	case "lint":
		return lintCommand(args[1:], output)
	}
	return 3, fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func checkCommand(args []string, output io.Writer) (int, error) {
	if len(args) != 2 {
		return 3, fmt.Errorf("check needs a contract and an evidence file\n%s", usage)
	}
	contractFile, err := os.Open(args[0])
	if err != nil {
		return 3, err
	}
	defer contractFile.Close()
	spec, err := contract.Read(contractFile)
	if err != nil {
		return 3, fmt.Errorf("contract: %w", err)
	}
	evidence, err := checker.LoadEvidence(args[1])
	if err != nil {
		return 3, fmt.Errorf("evidence: %w", err)
	}
	report, err := checker.Check(spec, evidence)
	if err != nil {
		return 3, fmt.Errorf("check: %w", err)
	}
	for _, verdict := range report.Rules {
		fmt.Fprintf(output, "%s %s", verdict.Status, verdict.ID)
		if verdict.Reason != "" {
			fmt.Fprintf(output, ": %s", verdict.Reason)
		}
		fmt.Fprintln(output)
	}
	for _, scopeID := range report.ClosureMissing {
		for _, subtree := range evidence.Subtrees {
			if subtree.ScopeID == scopeID {
				fmt.Fprintf(output, "scope %s has %d events but no close record\n", scopeID, len(subtree.Events))
				break
			}
		}
	}
	fmt.Fprintf(output, "missing_closure: %d\n", len(report.ClosureMissing))
	return report.Code, nil
}

func lintCommand(args []string, output io.Writer) (int, error) {
	strict := false
	if len(args) > 0 && args[0] == "--strict" {
		strict = true
		args = args[1:]
	}
	if len(args) == 0 {
		return 3, fmt.Errorf("lint needs at least one behavior contract\n%s", usage)
	}

	var reports []lint.Report
	for _, path := range args {
		report, err := lint.File(path)
		if err != nil {
			return 3, err
		}
		reports = append(reports, report)
	}

	errCount, warnCount, ruleCount := 0, 0, 0
	for _, report := range reports {
		for _, finding := range report.Findings {
			fmt.Fprintln(output, finding)
		}
		errCount += report.Errors()
		warnCount += report.Warnings()
		ruleCount += report.Rules
	}
	fmt.Fprintf(output, "tract lint: %d file(s), %d rule(s), %d error(s), %d warning(s)\n",
		len(reports), ruleCount, errCount, warnCount)
	if errCount > 0 || (strict && warnCount > 0) {
		return 1, nil
	}
	return 0, nil
}
