package checker

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadContract parses one *.tract.yaml file.
func LoadContract(path string) (*Contract, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseContract(b)
}

// ParseContract parses contract YAML from memory. It is the strict path: after
// the CLI has desugared a dialect contract, every unknown key, unknown primitive
// and unknown sugar name still fails here.
func ParseContract(b []byte) (*Contract, error) {
	expanded, lines, err := ExpandInvariantGroups(b)
	if err != nil {
		return nil, err
	}
	contract, err := parseContract(expanded)
	return contract, RemapContractLines(err, lines)
}

func parseContract(b []byte) (*Contract, error) {
	if err := checkContractMetaTypes(b); err != nil {
		return nil, err
	}
	var c Contract
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true) // an unknown key is a typo, not a no-op
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse contract: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("parse contract: %w", err)
		}
		return nil, fmt.Errorf("parse contract: multiple YAML documents are not supported")
	}
	if _, err := prepareContract(&c); err != nil {
		return nil, err
	}
	if err := validateContractMeta(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// checkContractMetaTypes rejects non-string `dialect` and `anchors` scalars
// before yaml decodes them into Go strings. An integer, boolean or float would
// otherwise be accepted silently by a direct ParseContract call that never went
// through the dialect desugar pass. It also rejects `anchors` without a dialect
// even when the mapping is empty, matching the desugar pass and the JSON Schema
// path. Any other YAML problem is left to the main decoder so its wording stays
// unchanged.
func checkContractMetaTypes(b []byte) error {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	dialect := ""
	var anchors *yaml.Node
	scanScenarios := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		if key.Value == "scenario_coverage" || key.Tag == "!!merge" {
			scanScenarios = true
		}
		switch key.Value {
		case "dialect":
			if err := requireStringScalar(value); err != nil {
				return fmt.Errorf("parse contract: line %d: dialect %v", value.Line, err)
			}
			resolved := value
			if resolved.Kind == yaml.AliasNode && resolved.Alias != nil {
				resolved = resolved.Alias
			}
			if resolved.Kind == yaml.ScalarNode && resolved.Tag != "!!null" {
				dialect = strings.TrimSpace(resolved.Value)
			}
		case "anchors":
			anchors = value
			if err := checkAnchorTypes(value); err != nil {
				return err
			}
		}
	}
	if scanScenarios {
		if err := checkScenarioCoverageYAML(root); err != nil {
			return err
		}
	}
	if anchors != nil && dialect == "" {
		return fmt.Errorf("parse contract: contract declares anchors but no dialect; anchors need a dialect to parse them")
	}
	return nil
}

func checkAnchorTypes(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := requireStringScalar(value); err != nil {
			return fmt.Errorf("parse contract: line %d: anchors[%q] %v", value.Line, key.Value, err)
		}
	}
	return nil
}

func requireStringScalar(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.ScalarNode {
		return nil
	}
	if node.Tag == "!!null" {
		return nil
	}
	if node.Tag != "" && node.Tag != "!!str" {
		return fmt.Errorf("must be a string, got a %s value", node.Tag)
	}
	return nil
}

// validateContractMeta checks the display-only dialect and anchors metadata.
// They never reach the verdict engine, but a malformed anchor string must fail
// as a contract error rather than silently vanishing.
func validateContractMeta(c *Contract) error {
	if c.Dialect != "" && strings.TrimSpace(c.Dialect) == "" {
		return fmt.Errorf("contract dialect must not be blank")
	}
	if len(c.Anchors) > 0 {
		if strings.TrimSpace(c.Dialect) == "" {
			return fmt.Errorf("contract declares anchors but no dialect; anchors need a dialect to parse them")
		}
		names := make([]string, 0, len(c.Anchors))
		for name := range c.Anchors {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("contract anchors has an empty event name")
			}
			if strings.TrimSpace(c.Anchors[name]) == "" {
				return fmt.Errorf("contract anchors[%q] must not be blank", name)
			}
		}
	}
	return nil
}

// UnmarshalYAML enforces strict invariant keys, rejects duplicate keys and
// merge keys, and rejects explicit null, blank scalar, or empty sequence values
// with the offending key name and source line.
func (inv *Invariant) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: invariant must be a YAML mapping", n.Line)
	}
	const (
		bitID uint32 = 1 << iota
		bitWhen
		bitRequires
		bitForbids
		bitPrecedes
		bitPreserve
		bitFrom
		bitTo
		bitCount
		bitBound
		bitOnError
		bitAsyncFrom
		bitTarget
		bitAssert
	)
	var seen uint32
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		v := n.Content[i+1]
		if k.Kind != yaml.ScalarNode || (k.Tag != "" && k.Tag != "!!str") {
			return fmt.Errorf("line %d: unknown invariant key %q", k.Line, k.Value)
		}
		var bit uint32
		switch k.Value {
		case "id":
			bit = bitID
		case "when":
			bit = bitWhen
		case "requires":
			bit = bitRequires
		case "forbids":
			bit = bitForbids
		case "precedes":
			bit = bitPrecedes
		case "preserve":
			bit = bitPreserve
		case "from":
			bit = bitFrom
		case "to":
			bit = bitTo
		case "count":
			bit = bitCount
		case "bound":
			bit = bitBound
		case "on_error":
			bit = bitOnError
		case "async_from":
			bit = bitAsyncFrom
		case "target":
			bit = bitTarget
		case "assert":
			bit = bitAssert
		default:
			return fmt.Errorf("line %d: unknown invariant key %q", k.Line, k.Value)
		}
		if seen&bit != 0 {
			return fmt.Errorf("line %d: duplicate invariant key %q", k.Line, k.Value)
		}
		seen |= bit

		val := v
		if val.Kind == yaml.AliasNode && val.Alias != nil {
			val = val.Alias
		}
		if val.Kind == yaml.ScalarNode {
			if val.Tag == "!!null" {
				return fmt.Errorf("line %d: invariant field %q must not be null", val.Line, k.Value)
			}
			if strings.TrimSpace(val.Value) == "" {
				return fmt.Errorf("line %d: invariant field %q must not be blank", val.Line, k.Value)
			}
		} else if val.Kind == yaml.SequenceNode {
			if len(val.Content) == 0 {
				return fmt.Errorf("line %d: invariant field %q must not be empty", val.Line, k.Value)
			}
			for _, elem := range val.Content {
				ev := elem
				if ev.Kind == yaml.AliasNode && ev.Alias != nil {
					ev = ev.Alias
				}
				if ev.Kind == yaml.ScalarNode && (ev.Tag == "!!null" || strings.TrimSpace(ev.Value) == "") {
					return fmt.Errorf("line %d: invariant field %q must not contain null or blank items", ev.Line, k.Value)
				}
			}
		}
	}
	type invariantFields Invariant
	var decoded invariantFields
	if err := n.Decode(&decoded); err != nil {
		return err
	}
	*inv = Invariant(decoded)
	return nil
}

func aliasTarget(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		return n.Alias
	}
	return n
}

// UnmarshalYAML enforces strict facts mapping shape, rejecting non-string keys,
// duplicate names, merge keys, non-mapping declarations, unknown or duplicate
// declaration keys, and missing or non-string from/path values.
func (fb *FactBindings) UnmarshalYAML(n *yaml.Node) error {
	rootLine := n.Line
	n = aliasTarget(n)
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		*fb = nil
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: facts must be a YAML mapping", rootLine)
	}
	out := make(FactBindings, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		v := n.Content[i+1]
		keyLine := k.Line
		k = aliasTarget(k)
		if k.Tag == "!!merge" {
			return fmt.Errorf("line %d: merge key %q is not allowed in facts", keyLine, k.Value)
		}
		if k.Kind != yaml.ScalarNode || (k.Tag != "" && k.Tag != "!!str") {
			return fmt.Errorf("line %d: fact name %q must be a string", keyLine, k.Value)
		}
		name := k.Value
		if _, exists := out[name]; exists {
			return fmt.Errorf("line %d: duplicate fact %q", keyLine, name)
		}

		valLine := v.Line
		val := aliasTarget(v)
		if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
			return fmt.Errorf("line %d: fact %q must not be null", valLine, name)
		}
		if val.Kind != yaml.MappingNode {
			return fmt.Errorf("line %d: fact %q must be a YAML mapping", valLine, name)
		}

		var fact Fact
		var hasFrom, hasPath bool
		for j := 0; j+1 < len(val.Content); j += 2 {
			key := val.Content[j]
			mkLine := key.Line
			mk := aliasTarget(key)
			if mk.Tag == "!!merge" {
				return fmt.Errorf("line %d: merge key %q is not allowed in fact %q", mkLine, mk.Value, name)
			}
			if mk.Kind != yaml.ScalarNode || (mk.Tag != "" && mk.Tag != "!!str") {
				return fmt.Errorf("line %d: unknown fact key %q in fact %q", mkLine, mk.Value, name)
			}
			value := val.Content[j+1]
			fv := aliasTarget(value)
			switch mk.Value {
			case "from":
				if hasFrom {
					return fmt.Errorf("line %d: duplicate fact key %q in fact %q", mkLine, mk.Value, name)
				}
				fact.From = fv.Value
				hasFrom = true
			case "path":
				if hasPath {
					return fmt.Errorf("line %d: duplicate fact key %q in fact %q", mkLine, mk.Value, name)
				}
				fact.Path = fv.Value
				hasPath = true
			default:
				return fmt.Errorf("line %d: unknown fact key %q in fact %q", mkLine, mk.Value, name)
			}
			if fv.Kind != yaml.ScalarNode || (fv.Tag != "" && fv.Tag != "!!str") {
				return fmt.Errorf("line %d: fact %q field %q must be a string", value.Line, name, mk.Value)
			}
		}
		if !hasFrom {
			return fmt.Errorf("line %d: fact %q missing required key %q", valLine, name, "from")
		}
		if !hasPath {
			return fmt.Errorf("line %d: fact %q missing required key %q", valLine, name, "path")
		}
		out[name] = fact
	}
	*fb = out
	return nil
}

// UnmarshalYAML enforces a strict predicates mapping: string keys, no duplicate
// names, no merge keys, and string expression values. Blank expressions and
// naming rules are checked when the contract is prepared, alongside facts.
func (pb *PredicateBindings) UnmarshalYAML(n *yaml.Node) error {
	rootLine := n.Line
	n = aliasTarget(n)
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		*pb = nil
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: predicates must be a YAML mapping", rootLine)
	}
	out := make(PredicateBindings, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k := n.Content[i]
		v := n.Content[i+1]
		keyLine := k.Line
		k = aliasTarget(k)
		if k.Tag == "!!merge" {
			return fmt.Errorf("line %d: merge key %q is not allowed in predicates", keyLine, k.Value)
		}
		if k.Kind != yaml.ScalarNode || (k.Tag != "" && k.Tag != "!!str") {
			return fmt.Errorf("line %d: predicate name %q must be a string", keyLine, k.Value)
		}
		name := k.Value
		if _, exists := out[name]; exists {
			return fmt.Errorf("line %d: duplicate predicate %q", keyLine, name)
		}
		valLine := v.Line
		val := aliasTarget(v)
		if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
			return fmt.Errorf("line %d: predicate %q must not be null", valLine, name)
		}
		if val.Kind != yaml.ScalarNode || (val.Tag != "" && val.Tag != "!!str") {
			return fmt.Errorf("line %d: predicate %q must be a string expression", valLine, name)
		}
		if strings.TrimSpace(val.Value) == "" {
			return fmt.Errorf("line %d: predicate %q must not be blank", valLine, name)
		}
		out[name] = val.Value
	}
	*pb = out
	return nil
}
