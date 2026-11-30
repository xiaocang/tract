// Package lint checks behavior contract rule text for wording that a
// downstream check cannot decide. Every finding comes from a fixed rule set;
// no model and no network are involved.
package lint

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Severity classifies a finding. Errors block a CI lint; warnings do not
// unless the caller asks for strict mode.
type Severity string

const (
	Error   Severity = "ERROR"
	Warning Severity = "WARN"
)

// Finding is one lint result. Rule is the behavior rule ID, or empty for a
// finding about the contract as a whole.
type Finding struct {
	File     string
	Rule     string
	Severity Severity
	Code     string
	Message  string
}

// String renders one line in the CLI output format.
func (f Finding) String() string {
	if f.Rule == "" {
		return fmt.Sprintf("%s %s %s: %s", f.Severity, f.File, f.Code, f.Message)
	}
	return fmt.Sprintf("%s %s %s %s: %s", f.Severity, f.File, f.Rule, f.Code, f.Message)
}

// Report is the lint result for one contract file.
type Report struct {
	Findings []Finding
	Rules    int
}

// Errors counts error findings.
func (r Report) Errors() int {
	return r.count(Error)
}

// Warnings counts warning findings.
func (r Report) Warnings() int {
	return r.count(Warning)
}

func (r Report) count(severity Severity) int {
	total := 0
	for _, finding := range r.Findings {
		if finding.Severity == severity {
			total++
		}
	}
	return total
}

var (
	normativeUpper = regexp.MustCompile(`\b(MUST NOT|MUST|REQUIRED|SHALL NOT|SHALL|SHOULD NOT|SHOULD|RECOMMENDED|MAY|OPTIONAL)\b`)
	normativeLower = regexp.MustCompile(`(?i)\b(must not|must|required|shall not|shall|should not|should|recommended|may|optional)\b`)
	condition      = regexp.MustCompile(`(?i)\b(when|whenever|if|unless|while|always)\b`)
	mustClause     = regexp.MustCompile(`\bMUST\b`)
	callShape      = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_.]*\(\)`)
	pathShape      = regexp.MustCompile(`\b[\w./-]+\.(go|lua|cs|py|rs|ts|js|java|ya?ml|json)\b`)
)

var vagueTerms = []struct {
	pattern *regexp.Regexp
	term    string
}{
	{regexp.MustCompile(`(?i)\bproperly\b`), "properly"},
	{regexp.MustCompile(`(?i)\breasonable\b`), "reasonable"},
	{regexp.MustCompile(`(?i)\bfast\b`), "fast"},
	{regexp.MustCompile(`(?i)\busually\b`), "usually"},
	{regexp.MustCompile(`(?i)\bgracefully\b`), "gracefully"},
	{regexp.MustCompile(`(?i)\betc\.?\b`), "etc."},
	{regexp.MustCompile(`适当`), "适当"},
	{regexp.MustCompile(`尽量`), "尽量"},
	{regexp.MustCompile(`合理`), "合理"},
}

var implementationTerms = []struct {
	pattern *regexp.Regexp
	term    string
}{
	{regexp.MustCompile(`(?i)\bsqlite\b`), "sqlite"},
	{regexp.MustCompile(`(?i)\bredis\b`), "redis"},
	{regexp.MustCompile(`(?i)\bpostgres(?:ql)?\b`), "postgres"},
	{regexp.MustCompile(`(?i)\bmysql\b`), "mysql"},
	{regexp.MustCompile(`(?i)\bkafka\b`), "kafka"},
	{regexp.MustCompile(`(?i)\bnginx\b`), "nginx"},
	{regexp.MustCompile(`(?i)\bmongodb\b`), "mongodb"},
	{regexp.MustCompile(`(?i)\bmemcached\b`), "memcached"},
}

const (
	BehaviorSpec = "tract-behavior/0.1"
	maxWords     = 50
	maxMust      = 2
)

// File reads and lints one behavior contract.
func File(path string) (Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	return Bytes(path, b)
}

// Bytes lints a behavior contract in memory. The name is used in findings.
func Bytes(name string, b []byte) (Report, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(b))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return Report{}, fmt.Errorf("%s: %w", name, err)
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return Report{}, fmt.Errorf("%s: %w", name, err)
		}
		return Report{}, fmt.Errorf("%s: multiple YAML documents are not supported", name)
	}
	if len(document.Content) == 0 {
		return Report{}, fmt.Errorf("%s: empty document", name)
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return Report{}, fmt.Errorf("%s: contract must be a mapping", name)
	}
	if duplicate := duplicateKey(root); duplicate != nil {
		return Report{}, fmt.Errorf("%s: duplicate key %q at line %d", name, duplicate.Value, duplicate.Line)
	}
	fields := mappingFields(root)

	report := Report{}
	rootKeys := make([]string, 0, len(fields))
	for key := range fields {
		rootKeys = append(rootKeys, key)
	}
	sort.Strings(rootKeys)
	for _, key := range rootKeys {
		switch key {
		case "spec", "kind", "domain", "rules":
		default:
			report.add(name, "", Error, "unknown-field", fmt.Sprintf("unknown root field %q; remove it or use spec, kind, domain, or rules", key))
		}
	}

	spec := fields["spec"]
	if spec == nil || spec.Kind != yaml.ScalarNode || spec.Tag != "!!str" || spec.Value != BehaviorSpec {
		report.add(name, "", Error, "spec", fmt.Sprintf("contract spec must be %q; set spec to that value", BehaviorSpec))
	}

	if domain := fields["domain"]; domain != nil && (domain.Kind != yaml.ScalarNode || domain.Tag != "!!str") {
		report.add(name, "", Error, "domain", "contract domain must be a string; provide a string or omit domain")
	}

	kind := fields["kind"]
	if kind == nil || kind.Kind != yaml.ScalarNode || kind.Tag != "!!str" || kind.Value != "behavior" {
		report.add(name, "", Error, "kind", `contract kind must be "behavior"; set kind to "behavior"`)
		return report, nil
	}
	rules := fields["rules"]
	if rules == nil || rules.Kind != yaml.SequenceNode || len(rules.Content) == 0 {
		report.add(name, "", Error, "rules", "contract has no rules; add at least one rule")
		return report, nil
	}
	report.Rules = len(rules.Content)

	seen := make(map[string]bool, len(rules.Content))
	for index, ruleNode := range rules.Content {
		label := fmt.Sprintf("rules[%d]", index)
		if ruleNode.Kind != yaml.MappingNode {
			report.add(name, label, Error, "rule-shape", "rule must be a mapping; add id and description fields")
			continue
		}
		rule := mappingFields(ruleNode)

		id := ""
		if idNode := rule["id"]; idNode != nil && idNode.Tag == "!!str" && idNode.Value != "" {
			id = idNode.Value
		} else {
			report.add(name, label, Error, "rule-id", "rule needs a non-empty string id; add an id such as response_sent")
		}
		if id != "" {
			if seen[id] {
				report.add(name, id, Error, "duplicate-id", "rule id is not unique; give each rule a distinct id")
			}
			seen[id] = true
		}

		keys := make([]string, 0, len(rule))
		for key := range rule {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			switch key {
			case "id", "description":
			case "applies_to":
				report.add(name, id, Error, "dependency-inversion",
					"behavior rules must not name downstream targets; move applies_to to a binding")
			default:
				report.add(name, id, Warning, "unknown-field", fmt.Sprintf("unknown rule field %q", key))
			}
		}

		description := ""
		if descriptionNode := rule["description"]; descriptionNode != nil && descriptionNode.Tag == "!!str" {
			description = strings.TrimSpace(descriptionNode.Value)
		}
		if description == "" {
			report.add(name, id, Error, "description", "rule needs a non-empty description; describe the required behavior")
			continue
		}
		report.checkText(name, id, description)
	}
	return report, nil
}

func (r *Report) add(file, rule string, severity Severity, code, message string) {
	r.Findings = append(r.Findings, Finding{
		File:     file,
		Rule:     rule,
		Severity: severity,
		Code:     code,
		Message:  message,
	})
}

func (r *Report) checkText(name, id, description string) {
	if !normativeUpper.MatchString(description) {
		r.add(name, id, Error, "rfc2119-keyword",
			"no uppercase RFC 2119 keyword (MUST, SHOULD, MAY); use one to state the requirement")
	}
	reported := make(map[string]bool)
	for _, match := range normativeLower.FindAllString(description, -1) {
		upper := strings.ToUpper(match)
		if match == upper || reported[upper] {
			continue
		}
		reported[upper] = true
		r.add(name, id, Warning, "rfc2119-lowercase",
			fmt.Sprintf("lowercase %q is not a normative keyword; use %s", match, upper))
	}

	if !condition.MatchString(description) {
		r.add(name, id, Warning, "missing-condition",
			"no trigger condition; start with When ..., Unless ..., or state that it always holds")
	}

	for _, term := range vagueTerms {
		if term.pattern.MatchString(description) {
			r.add(name, id, Error, "vague-term",
				fmt.Sprintf("%q is not measurable; state the observable outcome", term.term))
			break
		}
	}

	leak := ""
	switch {
	case callShape.MatchString(description):
		leak = "a function call"
	case pathShape.MatchString(description):
		leak = "a file path"
	default:
		for _, term := range implementationTerms {
			if term.pattern.MatchString(description) {
				leak = fmt.Sprintf("%q", term.term)
				break
			}
		}
	}
	if leak != "" {
		r.add(name, id, Warning, "implementation-leak",
			fmt.Sprintf("rule names %s; describe the observable behavior instead", leak))
	}

	if clauses := len(mustClause.FindAllString(description, -1)); clauses > maxMust {
		r.add(name, id, Warning, "compound-rule",
			fmt.Sprintf("%d MUST clauses in one rule; split it into %d rules", clauses, clauses))
	}
	if words := len(strings.Fields(description)); words > maxWords {
		r.add(name, id, Warning, "long-rule", fmt.Sprintf("rule is longer than %d words; keep one commitment per rule", maxWords))
	}
}

func mappingFields(node *yaml.Node) map[string]*yaml.Node {
	fields := make(map[string]*yaml.Node, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		fields[node.Content[i].Value] = node.Content[i+1]
	}
	return fields
}

// duplicateKey returns the first repeated mapping key, or nil. yaml.v3 only
// reports duplicates when decoding into a struct or map, and this package
// walks nodes to keep key order and line numbers.
func duplicateKey(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			if seen[key.Value] {
				return key
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if duplicate := duplicateKey(child); duplicate != nil {
			return duplicate
		}
	}
	return nil
}
