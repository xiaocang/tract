// Package dialect loads declarative runtime dialect definitions and desugars
// contract sugar into the eight language-agnostic kernel primitives.
//
// A dialect is external data (YAML), never Go code: it carries sugar templates,
// an optional anchor signature pattern and display-only timing metadata. It can
// never change the three-valued verdict rules, and the desugared document is
// still parsed by checker.ParseContract with all of its strict validation.
package dialect

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/xiaocang/tract/dialects"
)

// DefaultAnchorPattern is the language-agnostic default for anchor signatures:
//
//	<file>::<func>[:<line>]
//
// It already fits Go methods ("(*OrderSvc).Create"), C# generics
// ("CreateAsync<T>(Req)"), C++ ("Ns::Cls::Fn"), TypeScript, Python and plain
// E2E scenario names, so dialects should only override it when their runtime
// genuinely uses a different anchor syntax.
const DefaultAnchorPattern = `^(?P<file>.+?)::(?P<func>.+?)(?::(?P<line>[0-9]+))?$`

// reservedInvariantKeys are the 14 kernel invariant keys. A sugar name must
// never collide with them: shadowing a kernel key would let a dialect smuggle
// semantics past the checker's own validation.
var reservedInvariantKeys = map[string]bool{
	"id": true, "when": true,
	"requires": true, "forbids": true, "precedes": true, "preserve": true,
	"from": true, "to": true, "count": true, "bound": true,
	"on_error": true, "async_from": true, "target": true, "assert": true,
}

// primitiveSpec declares the exact template fields each kernel primitive takes.
type primitiveSpec struct {
	required []string
	optional []string
	// anyOf lists field groups where at least one field must be present.
	anyOf [][]string
}

var primitiveSpecs = map[string]primitiveSpec{
	"requires":   {required: []string{"requires"}},
	"forbids":    {required: []string{"forbids"}},
	"precedes":   {required: []string{"precedes"}},
	"preserve":   {required: []string{"preserve", "from", "to"}},
	"count":      {required: []string{"count", "bound"}},
	"on_error":   {required: []string{"on_error"}, optional: []string{"requires", "forbids"}, anyOf: [][]string{{"requires", "forbids"}}},
	"async_from": {required: []string{"async_from", "target"}},
	"assert":     {required: []string{"assert"}},
}

// listFields are primitive fields that hold a list of event names.
var listFields = map[string]bool{
	"requires": true, "forbids": true, "precedes": true, "preserve": true,
}

func (s primitiveSpec) allows(field string) bool {
	for _, name := range s.required {
		if name == field {
			return true
		}
	}
	for _, name := range s.optional {
		if name == field {
			return true
		}
	}
	return false
}

// Param is one declared sugar parameter.
type Param struct {
	Name string
	Type string // "string" | "string_list"
}

// Primitive is one desugaring rule registered by a dialect.
type Primitive struct {
	Name      string
	DesugarTo string
	Params    []Param
	param     map[string]string
	Template  *Template
}

// Dialect is one runtime dialect definition.
type Dialect struct {
	Name          string
	AnchorPattern string
	DefaultTiming map[string]string
	Primitives    map[string]*Primitive
	order         []string

	anchor *regexp.Regexp
}

// Anchor returns the compiled anchor signature pattern.
func (d *Dialect) Anchor() *regexp.Regexp { return d.anchor }

// PrimitiveNames returns the sugar names in declaration order.
func (d *Dialect) PrimitiveNames() []string { return append([]string(nil), d.order...) }

// ParamType returns the declared type of a sugar parameter, or "" when the
// parameter is not declared.
func (p *Primitive) ParamType(name string) string { return p.param[name] }

// Set is the loaded collection of dialects.
type Set struct {
	byName map[string]*Dialect
	names  []string
	files  []string
}

// Files returns the external files read while loading the set.
func (s *Set) Files() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.files...)
}

// Get finds a dialect by name.
func (s *Set) Get(name string) (*Dialect, bool) {
	if s == nil {
		return nil, false
	}
	d, ok := s.byName[name]
	return d, ok
}

// Names returns every loaded dialect name in a stable order.
func (s *Set) Names() []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s.names...)
}

// Len reports how many dialects are loaded.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}
	return len(s.byName)
}

// Load reads the built-in dialects and, when dir is not empty, the *.yaml /
// *.yml files in dir. An external dialect replaces the built-in dialect with the
// same name; a new name is added. Everything is validated and every anchor
// pattern is compiled here, once.
func Load(dir string) (*Set, error) {
	set := &Set{byName: map[string]*Dialect{}}
	entries, err := fs.ReadDir(dialects.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("read built-in dialects: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	builtinSeen := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() || !isYAML(entry.Name()) {
			continue
		}
		data, err := dialects.FS.ReadFile(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read built-in dialect %s: %w", entry.Name(), err)
		}
		d, err := decode(fmt.Sprintf("built-in %s", entry.Name()), data)
		if err != nil {
			return nil, err
		}
		if prev, dup := builtinSeen[d.Name]; dup {
			return nil, fmt.Errorf("built-in dialect %s: duplicate dialect %q (already declared in %s)", entry.Name(), d.Name, prev)
		}
		builtinSeen[d.Name] = "built-in " + entry.Name()
		set.add(d)
	}
	if dir == "" {
		return set, nil
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read dialect dir %s: %w", dir, err)
	}
	sort.Slice(dirEntries, func(i, j int) bool { return dirEntries[i].Name() < dirEntries[j].Name() })
	seen := map[string]string{}
	for _, entry := range dirEntries {
		name := entry.Name()
		if entry.IsDir() || !isYAML(name) {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read dialect %s: %w", path, err)
		}
		d, err := decode(path, data)
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[d.Name]; dup {
			return nil, fmt.Errorf("dialect %s: duplicate dialect %q (already declared in %s)", path, d.Name, prev)
		}
		seen[d.Name] = path
		set.files = append(set.files, path)
		set.add(d)
	}
	return set, nil
}

func (s *Set) add(d *Dialect) {
	if _, exists := s.byName[d.Name]; !exists {
		s.names = append(s.names, d.Name)
		sort.Strings(s.names)
	}
	s.byName[d.Name] = d
}

func isYAML(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".yaml" || ext == ".yml"
}

// ParseAnchor splits one anchor string with the dialect's compiled pattern.
// A pattern miss is not fatal: the caller degrades to "no source information"
// instead of failing a verdict. Only the file group is required.
func (d *Dialect) ParseAnchor(value string) (*AnchorMatch, bool) {
	if d == nil || d.anchor == nil {
		return nil, false
	}
	match := d.anchor.FindStringSubmatch(value)
	if match == nil {
		return nil, false
	}
	out := &AnchorMatch{}
	for i, name := range d.anchor.SubexpNames() {
		if i == 0 || i >= len(match) {
			continue
		}
		switch name {
		case "file":
			out.File = match[i]
		case "func":
			out.Func = match[i]
		case "line":
			out.Line = match[i]
		}
	}
	if strings.TrimSpace(out.File) == "" {
		return nil, false
	}
	return out, true
}

// AnchorMatch is the raw capture of one anchor signature.
type AnchorMatch struct {
	File string
	Func string
	Line string
}

func decode(origin string, data []byte) (*Dialect, error) {
	// A dialect file is exactly one YAML document. yaml.Unmarshal silently keeps
	// only the first document of a multi-document stream, which would let a
	// second document bypass every validation below.
	doc, err := decodeOneDocument(data)
	if err != nil {
		if errors.Is(err, errMultipleDocuments) {
			return nil, fmt.Errorf("dialect %s: %w", origin, err)
		}
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("dialect %s: file is empty", origin)
		}
		return nil, fmt.Errorf("dialect %s: %w", origin, err)
	}
	root := doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil, fmt.Errorf("dialect %s: file is empty", origin)
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("dialect %s: line %d: a dialect file must be a YAML mapping", origin, root.Line)
	}
	d := &Dialect{DefaultTiming: map[string]string{}, Primitives: map[string]*Primitive{}}
	seen := map[string]bool{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Tag == "!!merge" {
			return nil, fmt.Errorf("dialect %s: line %d: merge keys are not allowed", origin, key.Line)
		}
		if err := scalarKey(key, "dialect"); err != nil {
			return nil, fmt.Errorf("dialect %s: line %d: %v", origin, key.Line, err)
		}
		if seen[key.Value] {
			return nil, fmt.Errorf("dialect %s: line %d: duplicate key %q", origin, key.Line, key.Value)
		}
		seen[key.Value] = true
		switch key.Value {
		case "name":
			text, err := scalarString(value)
			if err != nil {
				return nil, fmt.Errorf("dialect %s: line %d: name %v", origin, value.Line, err)
			}
			if strings.TrimSpace(text) == "" || strings.ContainsAny(text, " \t\r\n") {
				return nil, fmt.Errorf("dialect %s: line %d: name %q must be a non-blank token without spaces", origin, value.Line, text)
			}
			d.Name = text
		case "anchor_pattern":
			text, err := scalarString(value)
			if err != nil {
				return nil, fmt.Errorf("dialect %s: line %d: anchor_pattern %v", origin, value.Line, err)
			}
			if strings.TrimSpace(text) == "" {
				return nil, fmt.Errorf("dialect %s: line %d: anchor_pattern must not be blank (omit it to use the default)", origin, value.Line)
			}
			d.AnchorPattern = text
		case "default_timing":
			timing, err := decodeTiming(value)
			if err != nil {
				return nil, fmt.Errorf("dialect %s: line %d: default_timing %v", origin, value.Line, err)
			}
			d.DefaultTiming = timing
		case "sugar_primitives":
			primitives, order, err := decodePrimitives(value)
			if err != nil {
				return nil, fmt.Errorf("dialect %s: %v", origin, err)
			}
			d.Primitives = primitives
			d.order = order
		default:
			return nil, fmt.Errorf("dialect %s: line %d: unknown dialect key %q", origin, key.Line, key.Value)
		}
	}
	if d.Name == "" {
		return nil, fmt.Errorf("dialect %s: missing required key \"name\"", origin)
	}
	if d.AnchorPattern == "" {
		d.AnchorPattern = DefaultAnchorPattern
	}
	pattern, err := regexp.Compile(d.AnchorPattern)
	if err != nil {
		return nil, fmt.Errorf("dialect %s: anchor_pattern %q is not a valid regular expression: %w", origin, d.AnchorPattern, err)
	}
	hasFile := false
	for _, name := range pattern.SubexpNames() {
		if name == "file" {
			hasFile = true
			break
		}
	}
	if !hasFile {
		return nil, fmt.Errorf("dialect %s: anchor_pattern %q must capture a named (?P<file>...) group", origin, d.AnchorPattern)
	}
	d.anchor = pattern
	return d, nil
}

func decodeTiming(node *yaml.Node) (map[string]string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return map[string]string{}, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("must be a YAML mapping")
	}
	out := make(map[string]string, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := scalarKey(key, "default_timing"); err != nil {
			return nil, fmt.Errorf("line %d: %v", key.Line, err)
		}
		if strings.TrimSpace(key.Value) == "" {
			return nil, fmt.Errorf("line %d: key must not be blank", key.Line)
		}
		if _, dup := out[key.Value]; dup {
			return nil, fmt.Errorf("line %d: duplicate key %q", key.Line, key.Value)
		}
		text, err := scalarString(value)
		if err != nil {
			return nil, fmt.Errorf("line %d: key %q %v", value.Line, key.Value, err)
		}
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("line %d: key %q must not be blank", value.Line, key.Value)
		}
		out[key.Value] = text
	}
	return out, nil
}

func decodePrimitives(node *yaml.Node) (map[string]*Primitive, []string, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return map[string]*Primitive{}, nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, nil, fmt.Errorf("line %d: sugar_primitives must be a YAML mapping", node.Line)
	}
	out := make(map[string]*Primitive, len(node.Content)/2)
	order := make([]string, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := scalarKey(key, "sugar_primitives"); err != nil {
			return nil, nil, fmt.Errorf("line %d: %v", key.Line, err)
		}
		name := key.Value
		if reservedInvariantKeys[name] {
			return nil, nil, fmt.Errorf("line %d: sugar name %q collides with kernel invariant key", key.Line, name)
		}
		if strings.TrimSpace(name) == "" {
			return nil, nil, fmt.Errorf("line %d: sugar name must not be blank", key.Line)
		}
		if _, dup := out[name]; dup {
			return nil, nil, fmt.Errorf("line %d: duplicate sugar %q", key.Line, name)
		}
		primitive, err := decodePrimitive(name, value)
		if err != nil {
			return nil, nil, err
		}
		out[name] = primitive
		order = append(order, name)
	}
	return out, order, nil
}

func decodePrimitive(name string, node *yaml.Node) (*Primitive, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: sugar %q must be a YAML mapping", node.Line, name)
	}
	p := &Primitive{Name: name, Params: nil, param: map[string]string{}}
	var paramsNode, templateNode *yaml.Node
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := scalarKey(key, "sugar "+name); err != nil {
			return nil, fmt.Errorf("line %d: sugar %q: %v", key.Line, name, err)
		}
		if seen[key.Value] {
			return nil, fmt.Errorf("line %d: sugar %q: duplicate key %q", key.Line, name, key.Value)
		}
		seen[key.Value] = true
		switch key.Value {
		case "desugar_to":
			text, err := scalarString(value)
			if err != nil {
				return nil, fmt.Errorf("line %d: sugar %q: desugar_to %v", value.Line, name, err)
			}
			p.DesugarTo = text
		case "params":
			paramsNode = value
		case "template":
			templateNode = value
		default:
			return nil, fmt.Errorf("line %d: sugar %q: unknown key %q", key.Line, name, key.Value)
		}
	}
	if p.DesugarTo == "" {
		return nil, fmt.Errorf("line %d: sugar %q: missing required key %q", node.Line, name, "desugar_to")
	}
	spec, ok := primitiveSpecs[p.DesugarTo]
	if !ok {
		return nil, fmt.Errorf("line %d: sugar %q: desugar_to %q is not one of the eight kernel primitives (a sugar may not expand to another sugar)", node.Line, name, p.DesugarTo)
	}
	if paramsNode != nil {
		params, err := decodeParams(name, paramsNode)
		if err != nil {
			return nil, err
		}
		p.Params = params
		for _, param := range params {
			p.param[param.Name] = param.Type
		}
	}
	if templateNode == nil {
		return nil, fmt.Errorf("line %d: sugar %q: missing required key %q", node.Line, name, "template")
	}
	template, err := decodeTemplate(name, p, spec, templateNode)
	if err != nil {
		return nil, err
	}
	p.Template = template
	return p, nil
}

func decodeParams(sugar string, node *yaml.Node) ([]Param, error) {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!null" {
		return nil, fmt.Errorf("line %d: sugar %q: params must be a YAML mapping when present (omit it for a zero-parameter sugar)", node.Line, sugar)
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: sugar %q: params must be a YAML mapping", node.Line, sugar)
	}
	params := make([]Param, 0, len(node.Content)/2)
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := scalarKey(key, "params"); err != nil {
			return nil, fmt.Errorf("line %d: sugar %q: %v", key.Line, sugar, err)
		}
		if seen[key.Value] {
			return nil, fmt.Errorf("line %d: sugar %q: duplicate param %q", key.Line, sugar, key.Value)
		}
		seen[key.Value] = true
		if !paramName.MatchString(key.Value) {
			return nil, fmt.Errorf("line %d: sugar %q: invalid param name %q (use a letter or underscore followed by letters, digits or underscores)", key.Line, sugar, key.Value)
		}
		text, err := scalarString(value)
		if err != nil {
			return nil, fmt.Errorf("line %d: sugar %q: param %q %v", value.Line, sugar, key.Value, err)
		}
		switch text {
		case "string", "string_list":
		default:
			return nil, fmt.Errorf("line %d: sugar %q: param %q has unknown type %q (want string or string_list)", value.Line, sugar, key.Value, text)
		}
		params = append(params, Param{Name: key.Value, Type: text})
	}
	return params, nil
}

var paramName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func decodeTemplate(sugar string, p *Primitive, spec primitiveSpec, node *yaml.Node) (*Template, error) {
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: sugar %q: template must be a YAML mapping", node.Line, sugar)
	}
	template := &Template{Primitive: p.DesugarTo, values: map[string]*templateValue{}}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if err := scalarKey(key, "template"); err != nil {
			return nil, fmt.Errorf("line %d: sugar %q: %v", key.Line, sugar, err)
		}
		if seen[key.Value] {
			return nil, fmt.Errorf("line %d: sugar %q: duplicate template field %q", key.Line, sugar, key.Value)
		}
		seen[key.Value] = true
		if !spec.allows(key.Value) {
			return nil, fmt.Errorf("line %d: sugar %q: template field %q is not valid for primitive %q", key.Line, sugar, key.Value, p.DesugarTo)
		}
		parsed, err := decodeTemplateValue(sugar, p, key.Value, value)
		if err != nil {
			return nil, err
		}
		template.values[key.Value] = parsed
		template.order = append(template.order, key.Value)
	}
	for _, field := range spec.required {
		if !seen[field] {
			return nil, fmt.Errorf("line %d: sugar %q: template is missing required field %q", node.Line, sugar, field)
		}
	}
	for _, group := range spec.anyOf {
		found := false
		for _, field := range group {
			if seen[field] {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("line %d: sugar %q: template needs at least one of %s", node.Line, sugar, strings.Join(group, ", "))
		}
	}
	// A string_list binding is length-checked by the strict parser after
	// expansion; only a literal list can be validated here.
	if precedes := template.values["precedes"]; p.DesugarTo == "precedes" && precedes.kind == valueList && len(precedes.items) != 2 {
		return nil, fmt.Errorf("line %d: sugar %q: precedes must expand to exactly 2 events, got %d", node.Line, sugar, len(precedes.items))
	}
	// Every declared parameter must be referenced, and every placeholder must
	// be declared. Zero-parameter sugars may reference nothing at all.
	used := map[string]bool{}
	if err := template.collectParams(used); err != nil {
		return nil, fmt.Errorf("line %d: sugar %q: %w", node.Line, sugar, err)
	}
	for _, param := range p.Params {
		if !used[param.Name] {
			return nil, fmt.Errorf("line %d: sugar %q: declared param %q is never used in the template", node.Line, sugar, param.Name)
		}
	}
	if len(p.Params) == 0 && len(used) > 0 {
		return nil, fmt.Errorf("line %d: sugar %q: zero-parameter sugar must not reference placeholders", node.Line, sugar)
	}
	return template, nil
}

func decodeTemplateValue(sugar string, p *Primitive, field string, node *yaml.Node) (*templateValue, error) {
	if listFields[field] {
		if node.Kind == yaml.ScalarNode {
			// A whole list can only come from one string_list parameter.
			if node.Tag == "!!null" {
				return nil, fmt.Errorf("line %d: sugar %q: field %q must not be null", node.Line, sugar, field)
			}
			param, err := templateParam(sugar, p, field, node, "string_list")
			if err != nil {
				return nil, err
			}
			return &templateValue{kind: valueParam, param: param}, nil
		}
		if node.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("line %d: sugar %q: field %q must be a YAML list", node.Line, sugar, field)
		}
		if len(node.Content) == 0 {
			return nil, fmt.Errorf("line %d: sugar %q: field %q must not be empty", node.Line, sugar, field)
		}
		items := make([]*templateValue, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := decodeScalarTemplateValue(sugar, p, field, item)
			if err != nil {
				return nil, err
			}
			items = append(items, value)
		}
		return &templateValue{kind: valueList, items: items}, nil
	}
	return decodeScalarTemplateValue(sugar, p, field, node)
}

func decodeScalarTemplateValue(sugar string, p *Primitive, field string, node *yaml.Node) (*templateValue, error) {
	if node.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("line %d: sugar %q: field %q must be a scalar value", node.Line, sugar, field)
	}
	if node.Tag == "!!null" {
		return nil, fmt.Errorf("line %d: sugar %q: field %q must not be null", node.Line, sugar, field)
	}
	if node.Tag != "" && node.Tag != "!!str" {
		return nil, fmt.Errorf("line %d: sugar %q: field %q literal must be a string, got a %s value (quote it)", node.Line, sugar, field, node.Tag)
	}
	if strings.HasPrefix(node.Value, "$") {
		param, err := templateParam(sugar, p, field, node, "string")
		if err != nil {
			return nil, err
		}
		return &templateValue{kind: valueParam, param: param}, nil
	}
	if strings.TrimSpace(node.Value) == "" {
		return nil, fmt.Errorf("line %d: sugar %q: field %q must not be blank", node.Line, sugar, field)
	}
	return &templateValue{kind: valueLiteral, literal: node.Value}, nil
}

// templateParam resolves a placeholder reference. Placeholders must be complete
// scalar values: "prefix_$x" is a literal, and a value that starts with "$" but
// is not a declared parameter is an error rather than a silent literal.
func templateParam(sugar string, p *Primitive, field string, node *yaml.Node, want string) (string, error) {
	name := strings.TrimPrefix(node.Value, "$")
	if !paramName.MatchString(name) || name == node.Value {
		return "", fmt.Errorf("line %d: sugar %q: field %q has malformed placeholder %q (placeholders must be the whole value, e.g. \"$name\")", node.Line, sugar, field, node.Value)
	}
	declared := p.ParamType(name)
	if declared == "" {
		return "", fmt.Errorf("line %d: sugar %q: field %q references undeclared param %q", node.Line, sugar, field, name)
	}
	if declared != want {
		return "", fmt.Errorf("line %d: sugar %q: field %q needs a %s param, %q is %s", node.Line, sugar, field, want, name, declared)
	}
	return name, nil
}

func scalarKey(node *yaml.Node, owner string) error {
	if node.Tag == "!!merge" {
		return fmt.Errorf("merge key %q is not allowed in %s", node.Value, owner)
	}
	if node.Kind != yaml.ScalarNode || (node.Tag != "" && node.Tag != "!!str") {
		return fmt.Errorf("key %q in %s must be a string", node.Value, owner)
	}
	return nil
}

func scalarString(node *yaml.Node) (string, error) {
	if node.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("must be a scalar string")
	}
	if node.Tag == "!!null" {
		return "", fmt.Errorf("must not be null")
	}
	// An integer, boolean or float scalar decodes into a Go string silently, so
	// the tag has to be checked instead of the decoded value.
	if node.Tag != "" && node.Tag != "!!str" {
		return "", fmt.Errorf("must be a string, got a %s value", node.Tag)
	}
	return node.Value, nil
}
