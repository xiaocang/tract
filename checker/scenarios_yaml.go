package checker

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Check scalar tags before YAML decodes numbers or booleans into Go strings.
// KnownFields on the main contract decoder still owns unknown-key validation.
func checkScenarioCoverageYAML(root *yaml.Node) error {
	var top struct {
		Coverage yaml.Node `yaml:"scenario_coverage"`
	}
	// Decode the mapping to resolve inherited values and explicit overrides.
	if err := root.Decode(&top); err != nil || top.Coverage.Kind == 0 {
		return nil
	}
	block := resolveScenarioAlias(&top.Coverage)
	if block.Kind != yaml.MappingNode {
		return fmt.Errorf("parse contract: line %d: scenario_coverage must be a mapping", block.Line)
	}
	type operand struct {
		From yaml.Node `yaml:"from"`
		Path yaml.Node `yaml:"path"`
	}
	var declaration struct {
		Discriminator operand     `yaml:"discriminator"`
		Expected      []yaml.Node `yaml:"expected"`
		Comparisons   []struct {
			Expected operand `yaml:"expected"`
			Observed operand `yaml:"observed"`
		} `yaml:"comparisons"`
	}
	if err := block.Decode(&declaration); err != nil {
		return fmt.Errorf("parse contract: scenario_coverage: %w", err)
	}
	checkString := func(node *yaml.Node, label string) error {
		resolved := resolveScenarioAlias(node)
		if resolved.Kind != 0 && (resolved.Kind != yaml.ScalarNode || resolved.Tag != "!!str") {
			return fmt.Errorf("parse contract: line %d: %s must be a string", resolved.Line, label)
		}
		return nil
	}
	checkOperand := func(value operand, label string) error {
		if err := checkString(&value.From, label+".from"); err != nil {
			return err
		}
		return checkString(&value.Path, label+".path")
	}
	for i, id := range declaration.Expected {
		if err := checkString(&id, fmt.Sprintf("scenario_coverage.expected[%d]", i)); err != nil {
			return err
		}
	}
	if err := checkOperand(declaration.Discriminator, "scenario_coverage.discriminator"); err != nil {
		return err
	}
	for i, comparison := range declaration.Comparisons {
		label := fmt.Sprintf("scenario_coverage.comparisons[%d]", i)
		if err := checkOperand(comparison.Expected, label+".expected"); err != nil {
			return err
		}
		if err := checkOperand(comparison.Observed, label+".observed"); err != nil {
			return err
		}
	}
	return nil
}

func resolveScenarioAlias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode && node.Alias != nil {
		return node.Alias
	}
	return node
}
