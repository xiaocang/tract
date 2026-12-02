package dialect

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// valueKind discriminates one piece of a sugar template.
type valueKind int

const (
	valueLiteral valueKind = iota
	valueParam
	valueList
)

// templateValue is one expanded value: a literal, a whole-parameter reference,
// or a list of those.
type templateValue struct {
	kind    valueKind
	literal string
	param   string
	items   []*templateValue
}

// Template is a validated desugaring template. Loading has already checked
// that its fields are exactly the ones the target primitive accepts.
type Template struct {
	Primitive string
	order     []string
	values    map[string]*templateValue
}

func (t *Template) collectParams(used map[string]bool) error {
	var walk func(*templateValue) error
	walk = func(value *templateValue) error {
		switch value.kind {
		case valueParam:
			used[value.param] = true
		case valueList:
			for _, item := range value.items {
				if err := walk(item); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, field := range t.order {
		if err := walk(t.values[field]); err != nil {
			return err
		}
	}
	return nil
}

// Argument is one validated sugar call argument.
type Argument struct {
	String string
	List   []string
}

// Result is the outcome of one desugar pass.
type Result struct {
	// Dialect is the dialect the contract declared, or nil.
	Dialect *Dialect
	// Data is the YAML handed to the strict contract parser.
	Data []byte
	// Desugared names the sugar invariants that were expanded.
	Desugared []string
}

// HasDialectMeta reports whether a contract declares `dialect` or `anchors`.
// When it does not, the historical strict parse path is used unchanged:
// dialect loading is skipped unless --dialect-dir is passed, in which case the
// directory is always loaded and validated.
func HasDialectMeta(data []byte) (bool, error) {
	doc, err := decodeOneDocument(data)
	if err != nil {
		// Let checker.ParseContract report the YAML problem with its own wording.
		return false, nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return false, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return false, nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		switch root.Content[i].Value {
		case "dialect", "anchors":
			return true, nil
		}
	}
	return false, nil
}

// errMultipleDocuments marks a YAML stream that holds more than one document.
// Callers wrap it with their own context.
var errMultipleDocuments = errors.New("multiple YAML documents are not supported")

// decodeOneDocument parses exactly one YAML document. yaml.Unmarshal silently
// keeps only the first document, which would let a second document slip past
// both the desugar pass and the strict contract parser, so a multi-document
// stream is rejected here instead.
func decodeOneDocument(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case err == nil:
		return nil, errMultipleDocuments
	case errors.Is(err, io.EOF):
		return &doc, nil
	default:
		// A broken second document is still an extra document.
		return nil, errMultipleDocuments
	}
}

// Desugar rewrites dialect sugar invariants into kernel primitives.
//
// It runs before checker.ParseContract: the rewritten document still has to
// pass every strict check the parser performs, so sugar can never bypass a
// validation rule. A contract without `dialect` and `anchors` is returned
// untouched, which keeps the historical parse path byte-identical.
func Desugar(data []byte, set *Set) (*Result, error) {
	result := &Result{Data: data}
	doc, err := decodeOneDocument(data)
	if errors.Is(err, errMultipleDocuments) {
		// Sugar must never swallow a trailing document: report it here because
		// the document is re-encoded before the strict parser ever sees it. The
		// wording matches checker.ParseContract's own diagnostic.
		return nil, fmt.Errorf("parse contract: %w", err)
	}
	if err != nil {
		// Let the strict parser own the diagnostic: it reports the same YAML
		// problem with the same contract-level wording as before.
		return result, nil
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return result, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return result, nil
	}

	var dialectNode, anchorsNode, invariantsNode *yaml.Node
	topSeen := map[string]bool{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		if topSeen[key.Value] {
			// Duplicate top-level keys are the strict parser's business, so stop
			// rewriting and hand the original bytes over unchanged.
			return result, nil
		}
		topSeen[key.Value] = true
		switch key.Value {
		case "dialect":
			dialectNode = derefAlias(value)
		case "anchors":
			anchorsNode = value
		case "invariants":
			invariantsNode = derefAlias(value)
		}
	}

	if dialectNode == nil && anchorsNode == nil {
		return result, nil
	}
	if dialectNode == nil {
		return nil, fmt.Errorf("contract declares anchors but no dialect; anchors need a dialect to parse them (line %d)", anchorsNode.Line)
	}
	name, err := scalarString(dialectNode)
	if err != nil {
		return nil, fmt.Errorf("line %d: contract dialect %v", dialectNode.Line, err)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("line %d: contract dialect must not be blank", dialectNode.Line)
	}
	d, ok := set.Get(name)
	if !ok {
		return nil, fmt.Errorf("line %d: unknown dialect %q; known dialects: %s", dialectNode.Line, name, strings.Join(set.Names(), ", "))
	}
	result.Dialect = d
	if anchorsNode != nil {
		if err := checkAnchors(anchorsNode); err != nil {
			return nil, err
		}
	}
	if invariantsNode == nil {
		return result, nil
	}
	if invariantsNode.Kind == yaml.ScalarNode && invariantsNode.Tag == "!!null" {
		return result, nil
	}
	if invariantsNode.Kind != yaml.SequenceNode {
		// Shape errors belong to the strict parser.
		return result, nil
	}

	changed := false
	for index, invariant := range invariantsNode.Content {
		if invariant.Kind == yaml.AliasNode && invariant.Alias != nil {
			invariant = invariant.Alias
		}
		if invariant.Kind != yaml.MappingNode {
			continue
		}
		sugar, sugarNode, err := findSugar(d, invariant)
		if err != nil {
			return nil, err
		}
		if sugar == nil {
			continue
		}
		replacement, err := desugarOne(sugar, sugarNode, invariant)
		if err != nil {
			return nil, err
		}
		invariantsNode.Content[index] = replacement
		changed = true
		if id := invariantID(invariant); id != "" {
			result.Desugared = append(result.Desugared, id)
		} else {
			result.Desugared = append(result.Desugared, sugar.Name)
		}
	}
	if !changed {
		return result, nil
	}
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(doc); err != nil {
		return nil, fmt.Errorf("re-encode desugared contract: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("re-encode desugared contract: %w", err)
	}
	result.Data = out.Bytes()
	return result, nil
}

// findSugar locates the single registered sugar key on one invariant. It also
// enforces the pre-desugar key whitelist: only `id`, an optional `when` and
// exactly one sugar key may appear, so a typo or a mixed kernel key can never be
// silently dropped while the node is rebuilt.
func findSugar(d *Dialect, invariant *yaml.Node) (*Primitive, *yaml.Node, error) {
	var sugar *Primitive
	var sugarNode *yaml.Node
	type entry struct {
		key   *yaml.Node
		value *yaml.Node
	}
	entries := make([]entry, 0, len(invariant.Content)/2)
	seen := map[string]bool{}
	for i := 0; i+1 < len(invariant.Content); i += 2 {
		key, value := invariant.Content[i], invariant.Content[i+1]
		if key.Tag == "!!merge" {
			return nil, nil, fmt.Errorf("line %d: merge key %q is not allowed in an invariant", key.Line, key.Value)
		}
		if key.Kind != yaml.ScalarNode || (key.Tag != "" && key.Tag != "!!str") {
			return nil, nil, fmt.Errorf("line %d: invariant key %q must be a string", key.Line, key.Value)
		}
		if seen[key.Value] {
			return nil, nil, fmt.Errorf("line %d: duplicate invariant key %q", key.Line, key.Value)
		}
		seen[key.Value] = true
		entries = append(entries, entry{key: key, value: value})
		if primitive, ok := d.Primitives[key.Value]; ok {
			if sugar != nil {
				return nil, nil, fmt.Errorf("line %d: invariant mixes sugar %q with sugar %q; use exactly one primitive", key.Line, sugar.Name, key.Value)
			}
			sugar, sugarNode = primitive, value
		}
	}
	if sugar == nil {
		// No registered sugar key: this is an ordinary kernel invariant and the
		// strict parser owns every diagnostic about it.
		return nil, nil, nil
	}
	// Pre-desugar key whitelist: only `id`, `when` and the one sugar key may
	// appear, so a typo or a mixed kernel field is never silently dropped while
	// the node is rebuilt.
	for _, item := range entries {
		switch item.key.Value {
		case "id", "when", sugar.Name:
			continue
		}
		if reservedInvariantKeys[item.key.Value] {
			return nil, nil, fmt.Errorf("line %d: invariant mixes kernel key %q with sugar %q; use one or the other", item.key.Line, item.key.Value, sugar.Name)
		}
		return nil, nil, fmt.Errorf("line %d: unknown invariant key %q (invariant uses sugar %q; only id, when and %s are allowed)", item.key.Line, item.key.Value, sugar.Name, sugar.Name)
	}
	return sugar, sugarNode, nil
}

func invariantID(invariant *yaml.Node) string {
	for i := 0; i+1 < len(invariant.Content); i += 2 {
		if invariant.Content[i].Value == "id" && invariant.Content[i+1].Kind == yaml.ScalarNode {
			return invariant.Content[i+1].Value
		}
	}
	return ""
}

func desugarOne(sugar *Primitive, sugarNode, invariant *yaml.Node) (*yaml.Node, error) {
	args, err := readArguments(sugar, sugarNode)
	if err != nil {
		return nil, err
	}
	out := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: invariant.Line, Column: invariant.Column}
	for i := 0; i+1 < len(invariant.Content); i += 2 {
		key := invariant.Content[i]
		if key.Value == "id" || key.Value == "when" {
			out.Content = append(out.Content, key, invariant.Content[i+1])
		}
	}
	for _, field := range sugar.Template.order {
		value, err := sugar.Template.build(field, args, invariant.Line)
		if err != nil {
			return nil, err
		}
		out.Content = append(out.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: field, Line: invariant.Line, Column: invariant.Column},
			value,
		)
	}
	return out, nil
}

// readArguments validates the sugar call block against the declared params:
// types, required keys, non-blank values and the exact key set.
func readArguments(sugar *Primitive, node *yaml.Node) (map[string]Argument, error) {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: sugar %q needs a YAML mapping block; %s", node.Line, sugar.Name, argumentHint(sugar))
	}
	if len(sugar.Params) == 0 {
		if len(node.Content) != 0 {
			return nil, fmt.Errorf("line %d: sugar %q takes no parameters; write %s: {}", node.Line, sugar.Name, sugar.Name)
		}
		return map[string]Argument{}, nil
	}
	args := make(map[string]Argument, len(sugar.Params))
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Tag == "!!merge" {
			return nil, fmt.Errorf("line %d: merge key %q is not allowed in sugar %q", key.Line, key.Value, sugar.Name)
		}
		if key.Kind != yaml.ScalarNode || (key.Tag != "" && key.Tag != "!!str") {
			return nil, fmt.Errorf("line %d: sugar %q parameter name %q must be a string", key.Line, sugar.Name, key.Value)
		}
		name := key.Value
		if seen[name] {
			return nil, fmt.Errorf("line %d: sugar %q has duplicate parameter %q", key.Line, sugar.Name, name)
		}
		seen[name] = true
		want := sugar.ParamType(name)
		if want == "" {
			return nil, fmt.Errorf("line %d: sugar %q does not declare parameter %q; %s", key.Line, sugar.Name, name, argumentHint(sugar))
		}
		switch want {
		case "string":
			text, err := nonBlankScalar(value)
			if err != nil {
				return nil, fmt.Errorf("line %d: sugar %q parameter %q %v", value.Line, sugar.Name, name, err)
			}
			args[name] = Argument{String: text}
		case "string_list":
			list, err := nonBlankList(value)
			if err != nil {
				return nil, fmt.Errorf("line %d: sugar %q parameter %q %v", value.Line, sugar.Name, name, err)
			}
			args[name] = Argument{List: list}
		}
	}
	for _, param := range sugar.Params {
		if !seen[param.Name] {
			return nil, fmt.Errorf("line %d: sugar %q is missing required parameter %q; %s", node.Line, sugar.Name, param.Name, argumentHint(sugar))
		}
	}
	return args, nil
}

func argumentHint(sugar *Primitive) string {
	if len(sugar.Params) == 0 {
		return "it takes no parameters"
	}
	parts := make([]string, 0, len(sugar.Params))
	for _, param := range sugar.Params {
		parts = append(parts, param.Name+": "+param.Type)
	}
	return "expected " + strings.Join(parts, ", ")
}

func nonBlankScalar(node *yaml.Node) (string, error) {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("must be a string")
	}
	if node.Tag == "!!null" {
		return "", fmt.Errorf("must not be null")
	}
	// Integers, booleans and floats decode into a Go string without complaint,
	// so the YAML tag has to be checked instead of the decoded value.
	if node.Tag != "" && node.Tag != "!!str" {
		return "", fmt.Errorf("must be a string, got a %s value", node.Tag)
	}
	if strings.TrimSpace(node.Value) == "" {
		return "", fmt.Errorf("must not be blank")
	}
	return node.Value, nil
}

func nonBlankList(node *yaml.Node) ([]string, error) {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("must be a non-empty list of strings")
	}
	if len(node.Content) == 0 {
		return nil, fmt.Errorf("must not be empty")
	}
	out := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		text, err := nonBlankScalar(item)
		if err != nil {
			return nil, fmt.Errorf("item %d %v", len(out), err)
		}
		out = append(out, text)
	}
	return out, nil
}

// build renders one template field into a YAML node holding the call's values.
func (t *Template) build(field string, args map[string]Argument, line int) (*yaml.Node, error) {
	value := t.values[field]
	switch value.kind {
	case valueLiteral:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value.literal, Line: line}, nil
	case valueParam:
		if list, ok := args[value.param]; ok && list.List != nil {
			return listNode(list.List, line), nil
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: args[value.param].String, Line: line}, nil
	case valueList:
		node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Line: line}
		for _, item := range value.items {
			if item.kind != valueParam {
				node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: item.literal, Line: line})
				continue
			}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: args[item.param].String, Line: line})
		}
		return node, nil
	}
	return nil, fmt.Errorf("internal: unsupported template value")
}

func listNode(values []string, line int) *yaml.Node {
	node := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Line: line}
	for _, value := range values {
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Line: line})
	}
	return node
}

// checkAnchors rejects non-string anchor values before the strict parser turns
// them into a confusing decoder error.
func checkAnchors(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: anchors must be a mapping of event name to anchor string", node.Line)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Tag == "!!merge" {
			return fmt.Errorf("line %d: merge key %q is not allowed in anchors", key.Line, key.Value)
		}
		if key.Kind != yaml.ScalarNode || (key.Tag != "" && key.Tag != "!!str") {
			return fmt.Errorf("line %d: anchors event name %q must be a string", key.Line, key.Value)
		}
		if strings.TrimSpace(key.Value) == "" {
			return fmt.Errorf("line %d: anchors has an empty event name", key.Line)
		}
		if _, err := nonBlankScalar(value); err != nil {
			return fmt.Errorf("line %d: anchors[%q] %v", value.Line, key.Value, err)
		}
	}
	return nil
}

// derefAlias follows a YAML alias to its anchored node.
func derefAlias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return node.Alias
	}
	return node
}
