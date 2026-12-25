package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/dialect"
	"github.com/xiaocang/tract/internal/graph"
)

const (
	formatText = "text"
	formatTree = "tree"
	formatJSON = "json"
)

// checkOptions is the parsed `tract check` command line.
type checkOptions struct {
	contractPath            string
	evidencePath            []string
	svgPath                 string
	dialectDir              string
	dryRun                  bool
	explain                 bool
	requireScenarioCoverage bool
	// formatsJSON selects the machine-readable document instead of the human
	// report. Both carry the same verdicts and return the same exit code.
	formatsJSON bool
	// formatsTree selects the human verdicts plus the observed event tree
	// instead of the plain verdict list.
	formatsTree bool
	// srcHygiene gates the evidence file before any verdict is computed. It is
	// a configuration error when it fails, never a rewritten PASS or FAIL.
	srcHygiene srcHygieneMode
	// showValues puts the values a check actually observed into its diagnostics.
	// Off by default: they are business data and this output often lands in a log.
	showValues bool
}

// parseCheckArgs accepts flags before, between or after the positional
// arguments, in both "--flag value" and "--flag=value" form. Missing values,
// blank values, unknown flags and repeated flags are usage errors.
func parseCheckArgs(args []string) (*checkOptions, error) {
	out := &checkOptions{}
	seen := map[string]bool{}
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if name == "--dry-run" || name == "--show-values" || name == "--explain" || name == "--require-scenario-coverage" {
			if hasValue || seen[name] {
				return nil, fmt.Errorf("flag %q takes no value and may only be given once\n%s", name, usage)
			}
			seen[name] = true
			switch name {
			case "--dry-run":
				out.dryRun = true
			case "--show-values":
				out.showValues = true
			case "--explain":
				out.explain = true
			case "--require-scenario-coverage":
				out.requireScenarioCoverage = true
			}
			continue
		}
		switch name {
		case "--svg", "--dialect-dir", "--format", "--src-hygiene":
		case "-o", "--output":
			return nil, fmt.Errorf("unexpected flag %q; `tract check` writes SVG with --svg\n%s", name, usage)
		default:
			return nil, fmt.Errorf("unknown flag %q\n%s", name, usage)
		}
		if seen[name] {
			return nil, fmt.Errorf("flag %q given more than once\n%s", name, usage)
		}
		seen[name] = true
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
		switch name {
		case "--svg":
			out.svgPath = value
		case "--dialect-dir":
			out.dialectDir = value
		case "--src-hygiene":
			mode, err := parseSrcHygiene(value)
			if err != nil {
				return nil, fmt.Errorf("%w\n%s", err, usage)
			}
			out.srcHygiene = mode
		case "--format":
			switch value {
			case formatText:
				out.formatsJSON, out.formatsTree = false, false
			case formatTree:
				out.formatsJSON, out.formatsTree = false, true
			case formatJSON:
				out.formatsJSON, out.formatsTree = true, false
			default:
				return nil, fmt.Errorf("invalid format %q (want text, tree or json)\n%s", value, usage)
			}
		}
	}
	if out.dryRun && (len(positional) != 1 || seen["--svg"] || seen["--src-hygiene"] || seen["--show-values"] || out.formatsTree) {
		return nil, fmt.Errorf("--dry-run requires one contract and no evidence, --svg, --format tree, --src-hygiene or --show-values\n%s", usage)
	}
	if !out.dryRun && len(positional) < 2 {
		return nil, fmt.Errorf("check needs a contract and at least one evidence file\n%s", usage)
	}
	out.contractPath = positional[0]
	out.evidencePath = positional[1:]
	return out, nil
}

// loadContract reads the contract, desugars dialect sugar when the contract
// declares a dialect, and then hands the result to the strict parser. A
// contract that declares neither dialect nor anchors keeps the historical parse
// path exactly.
func loadContract(path, dialectDir string, obs *stageObserver) (*checker.Contract, *dialect.Dialect, error) {
	return loadContractWithInputs(path, dialectDir, obs, nil)
}

func loadContractWithInputs(path, dialectDir string, obs *stageObserver, inputs *[]string) (*checker.Contract, *dialect.Dialect, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		obs.stage("tract.contract.parse", nil, err)
		return nil, nil, err
	}
	if obs != nil {
		hasDialect, hasAnchors := declaredKeys(data)
		obs.rootData("has_dialect", hasDialect)
		obs.rootData("has_anchors", hasAnchors)
	}
	needs, err := dialect.HasDialectMeta(data)
	if err != nil {
		obs.stage("tract.contract.parse", nil, err)
		return nil, nil, err
	}

	// Mutation: strict parse runs on the raw sugar and errors before desugaring.
	if obs.mutate(mutateParseBeforeDesugar) {
		_, parseErr := checker.ParseContract(data)
		obs.stage("tract.contract.parse", nil, parseErr)
		return nil, nil, fmt.Errorf("strict parse ran before desugar: %v", parseErr)
	}
	// Mutation: both stages run, in the wrong order. Only meaningful for a
	// sugar-free dialect contract, where the early strict parse succeeds.
	var early *checker.Contract
	if obs.mutate(mutateParseThenDesugar) {
		early, err = checker.ParseContract(data)
		obs.stage("tract.contract.parse", nil, err)
		if err != nil {
			return nil, nil, err
		}
	}

	var set *dialect.Set
	if needs || dialectDir != "" {
		set, err = dialect.Load(dialectDir)
		obs.stage("tract.dialect.load", nil, err)
		if err != nil {
			return nil, nil, err
		}
		if inputs != nil {
			*inputs = append(*inputs, set.Files()...)
		}
	}
	expanded, lines, err := checker.ExpandInvariantGroups(data)
	if err != nil {
		obs.stage("tract.contract.parse", nil, err)
		return nil, nil, err
	}
	result, err := dialect.Desugar(expanded, set)
	if needs {
		count := 0
		if result != nil {
			count = len(result.Desugared)
		}
		obs.stage("tract.dialect.desugar", map[string]any{"desugared_count": count}, err)
	}
	if err != nil {
		return nil, nil, checker.RemapContractLines(err, lines)
	}
	if early != nil {
		return early, result.Dialect, nil
	}
	contract, err := checker.ParseContract(result.Data)
	obs.stage("tract.contract.parse", nil, err)
	if err != nil {
		err = checker.RemapContractLines(err, lines)
		err = annotateRuleLine(data, err)
		return nil, result.Dialect, err
	}
	return contract, result.Dialect, nil
}

func annotateRuleLine(data []byte, err error) error {
	var document yaml.Node
	if yaml.Unmarshal(data, &document) != nil || len(document.Content) == 0 {
		return err
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return err
	}
	type location struct {
		kind string
		line int
	}
	seen := map[string]location{}
	for index := 0; index+1 < len(root.Content); index += 2 {
		key, value := root.Content[index], root.Content[index+1]
		if (key.Value == "facts" || key.Value == "predicates") && value.Kind == yaml.MappingNode {
			kind := strings.TrimSuffix(key.Value, "s")
			for field := 0; field+1 < len(value.Content); field += 2 {
				name := value.Content[field]
				if strings.HasPrefix(err.Error(), fmt.Sprintf("%s name %q is reserved", kind, name.Value)) {
					return fmt.Errorf("line %d: %w", name.Line, err)
				}
			}
		}
		kind := ""
		switch key.Value {
		case "rules":
			kind = "rule"
		case "invariants":
			kind = "invariant"
		}
		if kind == "" || value.Kind != yaml.SequenceNode {
			continue
		}
		items := value.Content
		if kind == "invariant" {
			items = nil
			for _, item := range value.Content {
				group := false
				if item.Kind == yaml.MappingNode {
					for field := 0; field+1 < len(item.Content); field += 2 {
						if item.Content[field].Value == "rules" && item.Content[field+1].Kind == yaml.SequenceNode {
							items = append(items, item.Content[field+1].Content...)
							group = true
							break
						}
					}
				}
				if !group {
					items = append(items, item)
				}
			}
		}
		for _, item := range items {
			if item.Kind != yaml.MappingNode {
				continue
			}
			for field := 0; field+1 < len(item.Content); field += 2 {
				if item.Content[field].Value == "id" {
					id := item.Content[field+1].Value
					if previous, ok := seen[id]; ok && strings.HasPrefix(err.Error(), fmt.Sprintf("duplicate id %q ", id)) {
						return fmt.Errorf("line %d: duplicate id %q (first used by %s at line %d)", item.Line, id, previous.kind, previous.line)
					}
					seen[id] = location{kind, item.Line}
				}
				if item.Content[field].Value == "id" && strings.Contains(err.Error(), fmt.Sprintf("%s %q", kind, item.Content[field+1].Value)) {
					return fmt.Errorf("line %d: %w", item.Line, err)
				}
			}
		}
	}
	return err
}

// declaredKeys reports whether the contract's top level names dialect and
// anchors. It only feeds the observer's root event; a malformed document is
// left for the strict parser to reject.
func declaredKeys(data []byte) (hasDialect, hasAnchors bool) {
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(data, &top); err != nil {
		return false, false
	}
	_, hasDialect = top["dialect"]
	_, hasAnchors = top["anchors"]
	return hasDialect, hasAnchors
}

// buildSources merges native event.src with contract anchor backfill into one
// per-file overlay.
//
// The overlay never mutates checker.Event and never rewrites the raw JSON. A
// fully populated native src wins outright; a partial src keeps its own fields
// and only the missing ones are filled from the anchor. An anchor that does not
// match the dialect pattern degrades to "no source information" - it never
// changes a verdict.
func buildSources(evidence *checker.Evidence, anchors map[string]*checker.Source) map[graph.SourceKey]*checker.Source {
	sources := map[graph.SourceKey]*checker.Source{}
	if evidence == nil {
		return sources
	}
	for _, scope := range evidence.Subtrees {
		if scope == nil {
			continue
		}
		for _, event := range scope.Events {
			if event == nil {
				continue
			}
			var merged *checker.Source
			if event.Src != nil {
				merged = cloneSource(event.Src)
			}
			if complete(merged) {
				sources[graph.SourceKey{ScopeID: scope.ScopeID, EventID: event.ID}] = merged
				continue
			}
			if anchor, ok := anchors[event.Name]; ok {
				merged = fillSource(merged, anchor)
			}
			if merged != nil {
				sources[graph.SourceKey{ScopeID: scope.ScopeID, EventID: event.ID}] = merged
			}
		}
	}
	return sources
}

func complete(src *checker.Source) bool {
	return src != nil && src.File != "" && src.Func != "" && src.Line != nil && *src.Line > 0
}

func cloneSource(src *checker.Source) *checker.Source {
	if src == nil {
		return nil
	}
	out := &checker.Source{
		File:           src.File,
		Func:           src.Func,
		Stack:          src.Stack,
		StackTruncated: src.StackTruncated,
	}
	if src.Line != nil {
		line := *src.Line
		out.Line = &line
	}
	return out
}

// fillSource copies the missing fields of dst from fill. Existing non-empty
// fields are never overwritten, and "line 0" counts as missing.
func fillSource(dst, fill *checker.Source) *checker.Source {
	if fill == nil {
		return dst
	}
	if dst == nil {
		return cloneSource(fill)
	}
	if dst.File == "" {
		dst.File = fill.File
	}
	if dst.Func == "" {
		dst.Func = fill.Func
	}
	if (dst.Line == nil || *dst.Line == 0) && fill.Line != nil && *fill.Line > 0 {
		line := *fill.Line
		dst.Line = &line
	}
	return dst
}

// parseAnchors turns contract anchor strings into sources with the dialect's
// pre-compiled pattern. Returns nil when there is nothing to backfill.
func parseAnchors(contract *checker.Contract, d *dialect.Dialect) map[string]*checker.Source {
	if contract == nil || len(contract.Anchors) == 0 || d == nil {
		return nil
	}
	out := make(map[string]*checker.Source, len(contract.Anchors))
	for name, value := range contract.Anchors {
		match, ok := d.ParseAnchor(value)
		if !ok {
			// Non-fatal: the event simply keeps no source information.
			continue
		}
		src := &checker.Source{File: match.File, Func: match.Func}
		if match.Line != "" {
			if line, err := strconv.ParseInt(match.Line, 10, 64); err == nil && line > 0 {
				src.Line = &line
			}
		}
		out[name] = src
	}
	return out
}
