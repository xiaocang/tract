package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/graph"
	"github.com/xiaocang/tract/internal/lint"
)

const usage = `usage:
  tract -version
  tract check <contract.tract.yaml> <evidence.jsonl>... [--svg <report.svg>] [--dialect-dir <dir>]
  tract graph <evidence.jsonl>... -o <graph.svg>
  tract lint [--strict] <behavior.yaml>...`

var Version = "dev"

// Run executes one CLI command and returns its documented exit code.
func Run(args []string, output io.Writer) (int, error) {
	if len(args) == 0 {
		return 3, errors.New(usage)
	}
	switch args[0] {
	case "-version", "--version":
		if len(args) != 1 {
			return 3, fmt.Errorf("version takes no arguments\n%s", usage)
		}
		fmt.Fprintln(output, Version)
		return 0, nil
	case "check":
		return checkCommand(args[1:], output)
	case "lint":
		return lintCommand(args[1:], output)
	case "graph":
		return graphCommand(args[1:])
	}
	return 3, fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func checkCommand(args []string, output io.Writer) (int, error) {
	options, err := parseCheckArgs(args)
	if err != nil {
		return 3, err
	}
	// Dialect backfill is display-only, but a declared dialect and its anchors
	// are still validated even when no SVG is written.
	spec, loadedDialect, err := loadContract(options.contractPath, options.dialectDir)
	if err != nil {
		return 3, fmt.Errorf("contract: %w", err)
	}
	anchors := parseAnchors(spec, loadedDialect)
	sources := make([]graph.Input, 0, len(options.evidencePath))
	code := 0
	for _, path := range options.evidencePath {
		evidence, err := checker.LoadEvidence(path)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		report, err := checker.Check(spec, evidence)
		if err != nil {
			return 3, fmt.Errorf("check %s: %w", path, err)
		}
		if len(options.evidencePath) > 1 {
			fmt.Fprintf(output, "evidence %s\n", path)
		}
		writeReport(output, report, evidence)
		if report.Code == 1 || (report.Code == 2 && code == 0) {
			code = report.Code
		}
		sources = append(sources, graph.Input{
			Path:     path,
			Evidence: evidence,
			Report:   report,
			Contract: spec,
			Sources:  buildSources(evidence, anchors),
		})
	}
	if options.svgPath != "" {
		// Only real inputs are protected from being overwritten; flags never are.
		inputs := append([]string{options.contractPath}, options.evidencePath...)
		if err := writeGraph(options.svgPath, inputs, sources); err != nil {
			return 3, fmt.Errorf("svg: %w", err)
		}
	}
	return code, nil
}

func writeReport(output io.Writer, report *checker.Report, evidence *checker.Evidence) {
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
	if len(report.ClosureMissing) > 0 {
		fmt.Fprintln(output, "hint: check that the evidence producer emits a close record when each scope finishes")
	}
	fmt.Fprintf(output, "missing_closure: %d\n", len(report.ClosureMissing))
}

func graphCommand(args []string) (int, error) {
	if len(args) < 3 || args[len(args)-2] != "-o" || args[len(args)-1] == "" {
		return 3, fmt.Errorf("graph needs evidence files and -o <graph.svg>\n%s", usage)
	}
	paths, output := args[:len(args)-2], args[len(args)-1]
	var inputs []graph.Input
	for _, path := range paths {
		evidence, err := checker.LoadEvidence(path)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		inputs = append(inputs, graph.Input{Path: path, Evidence: evidence})
	}
	if err := writeGraph(output, paths, inputs); err != nil {
		return 3, fmt.Errorf("svg: %w", err)
	}
	return 0, nil
}

func writeGraph(path string, inputs []string, sources []graph.Input) error {
	out, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		in, err := filepath.Abs(input)
		if err != nil {
			return err
		}
		if in == out {
			return fmt.Errorf("output must not overwrite an input file")
		}
		if a, err := os.Stat(in); err == nil {
			if b, err := os.Stat(out); err == nil && os.SameFile(a, b) {
				return fmt.Errorf("output must not overwrite an input file")
			}
		}
	}
	data, err := graph.Render(sources)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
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
