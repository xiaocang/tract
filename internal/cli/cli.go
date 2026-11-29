package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/contract"
)

func Run(args []string, output io.Writer) (int, error) {
	if len(args) != 3 || args[0] != "check" {
		return 3, fmt.Errorf("usage: tract check <contract.tract.yaml> <evidence.jsonl>")
	}
	contractFile, err := os.Open(args[1])
	if err != nil {
		return 3, err
	}
	defer contractFile.Close()
	spec, err := contract.Read(contractFile)
	if err != nil {
		return 3, fmt.Errorf("contract: %w", err)
	}
	evidence, err := checker.LoadEvidence(args[2])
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
