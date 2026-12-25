package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/analysis"
	"github.com/xiaocang/tract/internal/dialect"
	"github.com/xiaocang/tract/internal/graph"
	"github.com/xiaocang/tract/internal/lint"
)

const usage = `usage:
  tract -version
  tract check <contract.tract.yaml> <evidence.jsonl>... [--svg <report.svg>] [--dialect-dir <dir>] [--format <text|tree|json>] [--src-hygiene <portable|strict>] [--show-values] [--explain] [--require-scenario-coverage]
  tract check --contract <contract.tract.yaml>... --evidence <evidence.jsonl>... [--dialect-dir <dir>] [--format <text|json>] [--src-hygiene <portable|strict>] [--svg-dir <dir>] [--show-values] [--require-scenario-coverage]
  tract check --dry-run <contract.tract.yaml> [--dialect-dir <dir>] [--format <text|json>] [--explain] [--require-scenario-coverage]
  tract coverage --behavior <behavior.yaml>... [--contract <contract.tract.yaml>...] [--evidence <evidence.jsonl>...] [--dialect-dir <dir>] [--format <text|json>]
  tract graph <evidence.jsonl>... -o <graph.svg|-> [--view <events|stack>] [--scope <name-or-id>]... [--contract <contract.tract.yaml> [--dialect-dir <dir>] [--proof-only]] [--src-hygiene <portable|strict>] (-o alias: --output)
  tract lint [--strict] <behavior.yaml>...
  tract refs <contract.tract.yaml>...`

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
		var code int
		var err error
		if isBatchCheck(args[1:]) {
			code, err = batchCheckCommand(args[1:], output, obs)
		} else {
			code, err = checkCommand(args[1:], output, obs)
		}
		obs.end(code)
		return code, err
	case "lint":
		obs.begin("tract.lint.run", map[string]any{"strict": false})
		code, err := lintCommand(args[1:], output, obs)
		obs.end(code)
		return code, err
	case "coverage":
		return coverageCommand(args[1:], output)
	case "refs":
		return refsCommand(args[1:], output)
	case "graph":
		obs.begin("tract.graph.run", map[string]any{"evidence_count": 0})
		code, err := graphCommand(args[1:], output, obs)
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
	obs.rootData("src_hygiene", string(options.srcHygiene))
	obs.rootData("evidence_count", len(options.evidencePath))
	// Dialect backfill is display-only, but a declared dialect and its anchors
	// are still validated even when no SVG is written.
	spec, loadedDialect, err := loadContract(options.contractPath, options.dialectDir, obs)
	if err != nil {
		return 3, fmt.Errorf("contract %s: %w", options.contractPath, err)
	}
	if options.requireScenarioCoverage && spec.ScenarioCoverage == nil {
		return 3, fmt.Errorf("contract %s: --require-scenario-coverage needs a scenario_coverage declaration", options.contractPath)
	}
	if options.dryRun {
		if options.explain || options.formatsJSON {
			deps, err := analysis.AnalyzeContract(spec)
			if err != nil {
				return 3, fmt.Errorf("analyze contract: %w", err)
			}
			if options.formatsJSON {
				return 0, writeDryRunJSON(output, options.contractPath, deps, options.explain)
			}
			writeDependencies(output, deps)
			return 0, nil
		}
		fmt.Fprintf(output, "contract %s is valid\n", options.contractPath)
		return 0, nil
	}
	anchors := parseAnchors(spec, loadedDialect)
	sources := make([]graph.Input, 0, len(options.evidencePath))
	loaded := make([][]*checker.Subtree, 0, len(options.evidencePath))
	var document *checkDocument
	if options.formatsJSON {
		document = newCheckDocument(options.contractPath, len(options.evidencePath))
	}
	code, missingClosure := 0, 0
	// Hygiene diagnostics never reach the JSON document's stream: a consumer that
	// parses stdout must still get either a document or nothing at all.
	hygieneOutput := output
	if options.formatsJSON {
		hygieneOutput = os.Stderr
	}
	validated, err := loadHygieneEvidence(options.evidencePath, options.srcHygiene, hygieneOutput, obs)
	if err != nil {
		return 3, err
	}
	for index, path := range options.evidencePath {
		var evidence *checker.Evidence
		if validated != nil {
			evidence = validated[index]
		} else {
			evidence, err = checker.LoadEvidence(path)
			obs.stage("tract.evidence.load", map[string]any{"index": index}, err)
			if err != nil {
				return 3, fmt.Errorf("evidence %s: %w", path, err)
			}
		}
		report, err := checker.CheckWithOptions(spec, evidence, checker.Options{ShowValues: options.showValues, ObserveDeps: options.explain})
		if err != nil {
			obs.stage("tract.evidence.check", map[string]any{"index": index}, err)
			return 3, fmt.Errorf("check %s: %w", path, err)
		}
		sortDiagnostics(report)
		overlay := buildSources(evidence, anchors)
		var explanations []scopeExplanation
		var staticDeps *analysis.ContractDeps
		if options.explain {
			staticDeps, err = analysis.AnalyzeContract(spec)
			if err != nil {
				return 3, fmt.Errorf("analyze contract: %w", err)
			}
			explanations, err = explainScopes(spec, evidence, report.Observed)
			if err != nil {
				return 3, fmt.Errorf("analyze contract: %w", err)
			}
		}
		if document != nil {
			entry := evidenceCheckFor(path, report)
			entry.Dependencies = staticDeps
			entry.Explanations = explanations
			document.Evidence = append(document.Evidence, entry)
		} else {
			if len(options.evidencePath) > 1 {
				fmt.Fprintf(output, "evidence %s\n", path)
			}
			if options.formatsTree {
				writeTree(output, report, evidence, overlay, spec)
			} else {
				writeReport(output, report, evidence)
			}
			if staticDeps != nil && len(explanations) == 0 {
				writeDependencies(output, staticDeps)
			}
			for _, explanation := range explanations {
				fmt.Fprintf(output, "scope %s:\n", explanation.Scope)
				writeDependencies(output, explanation.Dependencies)
				writeObserved(output, explanation.Observed)
			}
		}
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
			Sources:  overlay,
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
		if err := writeGraph(options.svgPath, inputs, sources, graph.ViewEvents, nil, obs); err != nil {
			return 3, fmt.Errorf("svg: %w", err)
		}
	}
	// The document is written last: a failure to write the SVG returns 3, and a
	// document already on stdout would claim a code the process never returned.
	if document != nil {
		document.Code = code
		if err := document.write(output); err != nil {
			return 3, fmt.Errorf("json: %w", err)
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
	writeVerdicts(output, report)
	writeClosureSummary(output, report, evidence)
}

// writeVerdicts prints the one-line result for every rule and invariant.
func writeVerdicts(output io.Writer, report *checker.Report) {
	for _, verdict := range report.Rules {
		fmt.Fprintf(output, "%s %s", verdict.Status, verdict.ID)
		if verdict.Reason != "" {
			fmt.Fprintf(output, ": %s", verdict.Reason)
		}
		fmt.Fprintln(output)
		if verdict.Status != checker.Pass {
			for _, diagnostic := range verdict.Diagnostics {
				writeDiagnostic(output, diagnostic)
			}
		}
	}
}

// writeClosureSummary explains scopes that ended without a close record and
// then reports the total. Both human formats share it.
func writeClosureSummary(output io.Writer, report *checker.Report, evidence *checker.Evidence) {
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

// checkSpec identifies the machine-readable `tract check --format json`
// document. It is versioned separately from the contract and the evidence
// because it describes the CLI's own output, not the input formats.
const checkSpec = "tract-check/0.1"

// checkDocument is the whole structured report. Code is the exit code the
// process returns, and every evidence file keeps its own verdicts.
type checkDocument struct {
	Spec     string          `json:"spec"`
	Contract string          `json:"contract"`
	Code     int             `json:"code"`
	Evidence []evidenceCheck `json:"evidence"`
}

func newCheckDocument(contract string, evidence int) *checkDocument {
	return &checkDocument{Spec: checkSpec, Contract: contract, Evidence: make([]evidenceCheck, 0, evidence)}
}

// evidenceCheck is one evidence file's verdicts. MissingClosure and Rules are
// always arrays so a reader never has to distinguish an empty result from an
// omitted field.
type evidenceCheck struct {
	Path           string                 `json:"path"`
	Scope          string                 `json:"scope"`
	Code           int                    `json:"code"`
	Events         int                    `json:"events"`
	Scopes         int                    `json:"scopes"`
	MissingClosure []string               `json:"missing_closure"`
	Rules          []checker.Verdict      `json:"rules"`
	Dependencies   *analysis.ContractDeps `json:"dependencies,omitempty"`
	Explanations   []scopeExplanation     `json:"explanations,omitempty"`
}

func evidenceCheckFor(path string, report *checker.Report) evidenceCheck {
	missing := report.ClosureMissing
	if missing == nil {
		missing = []string{}
	}
	rules := report.Rules
	if rules == nil {
		rules = []checker.Verdict{}
	}
	return evidenceCheck{
		Path:           path,
		Scope:          report.Scope,
		Code:           report.Code,
		Events:         report.Events,
		Scopes:         report.Scopes,
		MissingClosure: missing,
		Rules:          rules,
	}
}

// write encodes the document with stable indentation; the trailing newline
// keeps it readable when a terminal or log captures stdout.
func (d *checkDocument) write(output io.Writer) error {
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(d)
}

type graphOptions struct {
	evidencePaths  []string
	outputPath     string
	view           graph.View
	scopeSelectors map[string]struct{}
	contractPath   string
	dialectDir     string
	proofOnly      bool
	srcHygiene     srcHygieneMode
}

func parseGraphArgs(args []string) (*graphOptions, error) {
	out := &graphOptions{view: graph.ViewEvents}
	seen := map[string]bool{}
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		canonical := name
		switch name {
		case "-o", "--output":
			canonical = "--output"
		case "--view", "--scope", "--contract", "--dialect-dir", "--proof-only", "--src-hygiene":
		default:
			return nil, fmt.Errorf("unknown flag %q\n%s", name, usage)
		}
		if canonical != "--scope" {
			if seen[canonical] {
				return nil, fmt.Errorf("flag %q given more than once\n%s", canonical, usage)
			}
			seen[canonical] = true
		}
		if canonical == "--proof-only" {
			if hasValue {
				return nil, fmt.Errorf("flag %q does not take a value\n%s", name, usage)
			}
			out.proofOnly = true
			continue
		}
		if !hasValue {
			if i+1 >= len(args) || (strings.HasPrefix(args[i+1], "-") && args[i+1] != "-") {
				return nil, fmt.Errorf("flag %q needs a value\n%s", name, usage)
			}
			i++
			value = args[i]
		}
		if strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("flag %q needs a non-empty value\n%s", name, usage)
		}
		switch canonical {
		case "--output":
			out.outputPath = value
		case "--view":
			switch graph.View(value) {
			case graph.ViewEvents, graph.ViewStack:
				out.view = graph.View(value)
			default:
				return nil, fmt.Errorf("invalid graph view %q (want events or stack)\n%s", value, usage)
			}
		case "--scope":
			if out.scopeSelectors == nil {
				out.scopeSelectors = map[string]struct{}{}
			}
			out.scopeSelectors[value] = struct{}{}
		case "--contract":
			out.contractPath = value
		case "--dialect-dir":
			out.dialectDir = value
		case "--src-hygiene":
			mode, err := parseSrcHygiene(value)
			if err != nil {
				return nil, fmt.Errorf("%w\n%s", err, usage)
			}
			out.srcHygiene = mode
		}
	}
	if len(positional) == 0 {
		return nil, fmt.Errorf("graph needs at least one evidence file\n%s", usage)
	}
	if out.outputPath == "" {
		return nil, fmt.Errorf("graph needs -o or --output\n%s", usage)
	}
	if out.dialectDir != "" && out.contractPath == "" {
		return nil, fmt.Errorf("--dialect-dir requires --contract for graph\n%s", usage)
	}
	if out.proofOnly && out.contractPath == "" {
		return nil, fmt.Errorf("--proof-only requires --contract for graph\n%s", usage)
	}
	out.evidencePaths = positional
	return out, nil
}

// hasBehaviorRef reports whether path is an executable contract that actually
// carries behavior_ref entries.
//
// The narrower test matters: `tract lint` on an executable contract is a
// pre-existing error path (it reports the spec and kind mistmatches), and a
// contract that does not use the new field must keep that output byte for byte.
// Only a contract that opts in is treated as a reference site, so the field
// stays inert until someone writes it.
func hasBehaviorRef(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return false
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return false
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false
	}
	spec, hasRef := "", false
	for i := 0; i+1 < len(root.Content); i += 2 {
		switch root.Content[i].Value {
		case "spec":
			spec = strings.TrimSpace(root.Content[i+1].Value)
		case "behavior_ref":
			hasRef = true
		}
	}
	return hasRef && spec == checker.ContractSpec
}

func filterEvidence(ev *checker.Evidence, contractScope string, selectors map[string]struct{}) (*checker.Evidence, bool) {
	active := contractScope != "" || len(selectors) > 0
	if !active || ev == nil {
		return ev, active
	}
	selected := make([]*checker.Subtree, 0, len(ev.Subtrees))
	for _, scope := range ev.Subtrees {
		if scope == nil {
			continue
		}
		if contractScope != "" && (scope.Root == nil || scope.Root.Name != contractScope) {
			continue
		}
		if len(selectors) > 0 {
			_, byID := selectors[scope.ScopeID]
			byName := false
			if scope.Root != nil {
				_, byName = selectors[scope.Root.Name]
			}
			if !byID && !byName {
				continue
			}
		}
		selected = append(selected, scope)
	}
	copied := *ev
	copied.Subtrees = selected
	return &copied, true
}

func pruneEvidenceToProof(ev *checker.Evidence, refs map[string]bool) *checker.Evidence {
	if ev == nil || len(refs) == 0 {
		return ev
	}
	pruned := make([]*checker.Subtree, 0, len(ev.Subtrees))
	for _, scope := range ev.Subtrees {
		if scope == nil {
			continue
		}
		byID := make(map[string]*checker.Event, len(scope.Events))
		for _, e := range scope.Events {
			if e != nil {
				byID[e.ID] = e
			}
		}
		keep := map[string]bool{}
		if scope.Root != nil {
			keep[scope.Root.ID] = true
		}
		for _, e := range scope.Events {
			if e == nil || !refs[e.Name] {
				continue
			}
			for cur := e; cur != nil && !keep[cur.ID]; {
				keep[cur.ID] = true
				if cur.ParentID == "" {
					break
				}
				cur = byID[cur.ParentID]
			}
		}
		events := make([]*checker.Event, 0, len(keep))
		for _, e := range scope.Events {
			if e != nil && keep[e.ID] {
				events = append(events, e)
			}
		}
		sub := *scope
		sub.Events = events
		pruned = append(pruned, &sub)
	}
	copied := *ev
	copied.Subtrees = pruned
	return &copied
}

func graphCommand(args []string, output io.Writer, obs *stageObserver) (int, error) {
	options, err := parseGraphArgs(args)
	obs.stage("tract.args.parse", nil, err)
	if err != nil {
		return 3, err
	}
	obs.rootData("evidence_count", len(options.evidencePaths))
	var (
		spec    *checker.Contract
		anchors map[string]*checker.Source
	)
	if options.contractPath != "" {
		var loadedDialect *dialect.Dialect
		spec, loadedDialect, err = loadContract(options.contractPath, options.dialectDir, obs)
		if err != nil {
			return 3, fmt.Errorf("contract: %w", err)
		}
		anchors = parseAnchors(spec, loadedDialect)
	}
	contractScope := ""
	if spec != nil {
		contractScope = spec.Scope
	}
	inputs := make([]graph.Input, 0, len(options.evidencePaths))
	loaded := make([][]*checker.Subtree, 0, len(options.evidencePaths))
	validated, err := loadHygieneEvidence(options.evidencePaths, options.srcHygiene, output, obs)
	if err != nil {
		return 3, err
	}
	for index, path := range options.evidencePaths {
		var evidence *checker.Evidence
		if validated != nil {
			evidence = validated[index]
		} else {
			evidence, err = checker.LoadEvidence(path)
			obs.stage("tract.evidence.load", map[string]any{"index": index}, err)
			if err != nil {
				return 3, fmt.Errorf("evidence %s: %w", path, err)
			}
		}
		selected, filtered := filterEvidence(evidence, contractScope, options.scopeSelectors)
		in := graph.Input{
			Path:     path,
			Evidence: selected,
		}
		if filtered {
			in.EmptyMessage = "No scopes match the selection"
		}
		if spec != nil {
			report, err := checker.Check(spec, selected)
			if err != nil {
				obs.stage("tract.evidence.check", map[string]any{"index": index}, err)
				return 3, fmt.Errorf("check %s: %w", path, err)
			}
			if options.proofOnly {
				refs, err := checker.ReferencedEvents(spec, selected.Subtrees)
				if err != nil {
					return 3, fmt.Errorf("check %s: %w", path, err)
				}
				selected = pruneEvidenceToProof(selected, refs)
				in.Evidence = selected
			}
			in.Report = report
			in.Contract = spec
			in.Sources = buildSources(selected, anchors)
		}
		loaded = append(loaded, selected.Subtrees)
		inputs = append(inputs, in)
	}
	if obs != nil {
		obs.stage("tract.evidence.snapshot", inputSnapshot(loaded), nil)
	}
	guardInputs := append([]string(nil), options.evidencePaths...)
	if options.contractPath != "" {
		guardInputs = append(guardInputs, options.contractPath)
	}
	destPath := options.outputPath
	var stdout io.Writer
	if destPath == "-" {
		destPath = ""
		stdout = output
	}
	if err := writeGraph(destPath, guardInputs, inputs, options.view, stdout, obs); err != nil {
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

func writeGraph(path string, inputs []string, sources []graph.Input, view graph.View, stdout io.Writer, obs *stageObserver) error {
	if path != "" {
		guardErr := checkOutputGuard(path, inputs)
		obs.stage("tract.graph.guard", nil, guardErr)
		if guardErr != nil && !obs.mutate(mutateIgnoreGuard) {
			return guardErr
		}
	}
	data, err := graph.Render(sources, view)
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
	if path == "" {
		if stdout == nil {
			err = errors.New("stdout writer is required")
		} else {
			var n int
			n, err = stdout.Write(data)
			if err == nil && n != len(data) {
				err = io.ErrShortWrite
			}
		}
	} else {
		err = os.MkdirAll(filepath.Dir(path), 0755)
		if err == nil {
			err = os.WriteFile(path, data, 0644)
		}
	}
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
		obs.stage("tract.args.parse", nil, err)
		return 3, err
	}

	var reports []lint.Report
	// One resolver per directory, shared across the run: a behavior contract
	// that many executable contracts reference is parsed once.
	resolvers := map[string]*lint.Resolver{}
	resolverFor := func(path string) *lint.Resolver {
		dir := filepath.Dir(path)
		resolver, ok := resolvers[dir]
		if !ok {
			resolver = lint.NewResolver(dir)
			resolvers[dir] = resolver
		}
		return resolver
	}
	for _, path := range args {
		// An executable contract carries behavior_ref entries instead of rules
		// to lint, so the two file kinds take different paths. The kind is read
		// from the document itself rather than the filename extension, because
		// the filename is a convention.
		if hasBehaviorRef(path) {
			b, err := os.ReadFile(path)
			obs.stage("tract.lint.parse", nil, err)
			if err != nil {
				return 3, err
			}
			report, err := lint.ContractReferences(path, b, resolverFor(path))
			obs.stage("tract.lint.parse", nil, err)
			if err != nil {
				return 3, err
			}
			reports = append(reports, report)
			continue
		}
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
