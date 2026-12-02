package cli

import (
	"bytes"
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
	return runWithObserver(args, output, nil)
}

// runWithObserver is Run with an optional stage observer. Production passes
// nil, which skips every observation; the self-check tests pass a real one.
func runWithObserver(args []string, output io.Writer, obs *stageObserver) (int, error) {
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
		obs.begin("tract.check.run", map[string]any{
			"has_dialect": false, "has_anchors": false, "has_svg": false, "has_dialect_dir": false, "evidence_count": 0,
		})
		code, err := checkCommand(args[1:], output, obs)
		obs.end(code)
		return code, err
	case "lint":
		obs.begin("tract.lint.run", map[string]any{"strict": false})
		code, err := lintCommand(args[1:], output, obs)
		obs.end(code)
		return code, err
	case "graph":
		obs.begin("tract.graph.run", map[string]any{"evidence_count": 0})
		code, err := graphCommand(args[1:], obs)
		obs.end(code)
		return code, err
	}
	return 3, fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func checkCommand(args []string, output io.Writer, obs *stageObserver) (int, error) {
	options, err := parseCheckArgs(args)
	obs.stage("tract.args.parse", nil, err)
	if err != nil {
		return 3, err
	}
	obs.rootData("has_svg", options.svgPath != "")
	obs.rootData("has_dialect_dir", options.dialectDir != "")
	obs.rootData("evidence_count", len(options.evidencePath))
	// Dialect backfill is display-only, but a declared dialect and its anchors
	// are still validated even when no SVG is written.
	spec, loadedDialect, err := loadContract(options.contractPath, options.dialectDir, obs)
	if err != nil {
		return 3, fmt.Errorf("contract: %w", err)
	}
	anchors := parseAnchors(spec, loadedDialect)
	sources := make([]graph.Input, 0, len(options.evidencePath))
	loaded := make([][]*checker.Subtree, 0, len(options.evidencePath))
	code, missingClosure := 0, 0
	for index, path := range options.evidencePath {
		evidence, err := checker.LoadEvidence(path)
		obs.stage("tract.evidence.load", map[string]any{"index": index}, err)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		report, err := checker.Check(spec, evidence)
		if err != nil {
			obs.stage("tract.evidence.check", map[string]any{"index": index}, err)
			return 3, fmt.Errorf("check %s: %w", path, err)
		}
		if len(options.evidencePath) > 1 {
			fmt.Fprintf(output, "evidence %s\n", path)
		}
		writeReport(output, report, evidence)
		if report.Code == 1 || (report.Code == 2 && code == 0) {
			code = report.Code
		}
		missingClosure += len(report.ClosureMissing)
		loaded = append(loaded, evidence.Subtrees)
		sources = append(sources, graph.Input{
			Path:     path,
			Evidence: evidence,
			Report:   report,
			Contract: spec,
			Sources:  buildSources(evidence, anchors),
		})
	}
	if obs != nil {
		obs.stage("tract.evidence.snapshot", inputSnapshot(loaded), nil)
		obs.stage("tract.verdict.summary", map[string]any{
			"status": statusName(code), "code": code, "missing_closure": missingClosure,
		}, nil)
	}
	if options.svgPath != "" {
		// Only real inputs are protected from being overwritten; flags never are.
		inputs := append([]string{options.contractPath}, options.evidencePath...)
		if err := writeGraph(options.svgPath, inputs, sources, obs); err != nil {
			return 3, fmt.Errorf("svg: %w", err)
		}
	}
	return code, nil
}

func statusName(code int) string {
	switch code {
	case 0:
		return "PASS"
	case 1:
		return "FAIL"
	}
	return "INSUF"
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

func graphCommand(args []string, obs *stageObserver) (int, error) {
	if len(args) < 3 || args[len(args)-2] != "-o" || args[len(args)-1] == "" {
		err := fmt.Errorf("graph needs evidence files and -o <graph.svg>\n%s", usage)
		obs.stage("tract.args.parse", nil, err)
		return 3, err
	}
	obs.stage("tract.args.parse", nil, nil)
	paths, output := args[:len(args)-2], args[len(args)-1]
	obs.rootData("evidence_count", len(paths))
	var inputs []graph.Input
	loaded := make([][]*checker.Subtree, 0, len(paths))
	for index, path := range paths {
		evidence, err := checker.LoadEvidence(path)
		obs.stage("tract.evidence.load", map[string]any{"index": index}, err)
		if err != nil {
			return 3, fmt.Errorf("evidence %s: %w", path, err)
		}
		loaded = append(loaded, evidence.Subtrees)
		inputs = append(inputs, graph.Input{Path: path, Evidence: evidence})
	}
	if obs != nil {
		obs.stage("tract.evidence.snapshot", inputSnapshot(loaded), nil)
	}
	if err := writeGraph(output, paths, inputs, obs); err != nil {
		return 3, fmt.Errorf("svg: %w", err)
	}
	return 0, nil
}

// checkOutputGuard refuses an SVG path that is, or points at, an input file.
func checkOutputGuard(path string, inputs []string) error {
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
	return nil
}

func writeGraph(path string, inputs []string, sources []graph.Input, obs *stageObserver) error {
	guardErr := checkOutputGuard(path, inputs)
	obs.stage("tract.graph.guard", nil, guardErr)
	if guardErr != nil && !obs.mutate(mutateIgnoreGuard) {
		return guardErr
	}
	data, err := graph.Render(sources)
	obs.stage("tract.graph.render", nil, err)
	if err != nil {
		return err
	}
	if obs.mutate(mutateTamperGraphData) {
		data = bytes.Replace(data, []byte(`"seq":"`), []byte(`"seq":"9`), 1)
	}
	if obs != nil {
		snapshot, err := renderedSnapshot(data)
		if err != nil {
			return err
		}
		obs.stage("tract.graph.snapshot", snapshot, nil)
	}
	if obs.mutate(mutateSkipWrite) {
		return nil
	}
	err = os.WriteFile(path, data, 0644)
	obs.stage("tract.graph.write", nil, err)
	return err
}

func lintCommand(args []string, output io.Writer, obs *stageObserver) (int, error) {
	strict := false
	if len(args) > 0 && args[0] == "--strict" {
		strict = true
		args = args[1:]
	}
	obs.rootData("strict", strict)
	if len(args) == 0 {
		err := fmt.Errorf("lint needs at least one behavior contract\n%s", usage)
		obs.stage("tract.lint.parse", nil, err)
		return 3, err
	}

	var reports []lint.Report
	for _, path := range args {
		report, err := lint.File(path)
		obs.stage("tract.lint.parse", nil, err)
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
	obs.stage("tract.lint.report", map[string]any{"errors": errCount, "warnings": warnCount, "rules": ruleCount}, nil)
	if errCount > 0 || (strict && warnCount > 0) {
		return 1, nil
	}
	return 0, nil
}
