package contract

import (
	"fmt"
	"io"
	"regexp"

	"gopkg.in/yaml.v3"
	"github.com/xiaocang/tract/checker"
)

type Contract = checker.Contract

var ruleID = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
var countBound = regexp.MustCompile(`^(==|<=|>=|<|>)\s*[0-9]+$`)

func Read(input io.Reader) (*Contract, error) {
	var result Contract
	decoder := yaml.NewDecoder(input)
	decoder.KnownFields(true)
	if err := decoder.Decode(&result); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("multiple YAML documents are not supported")
	}
	if result.Tract != "0.1" || result.Scope == "" {
		return nil, fmt.Errorf("tract must be 0.1 and scope must be nonempty")
	}
	if result.HitPolicy == "" {
		result.HitPolicy = "first"
	}
	if result.HitPolicy != "first" && result.HitPolicy != "unique" {
		return nil, fmt.Errorf("invalid hit_policy %q", result.HitPolicy)
	}
	if len(result.Rules)+len(result.Invariants) == 0 {
		return nil, fmt.Errorf("at least one rule or invariant is required")
	}
	ids := make(map[string]bool)
	for _, rule := range result.Rules {
		if !ruleID.MatchString(rule.ID) || ids[rule.ID] {
			return nil, fmt.Errorf("missing or duplicate rule id %q", rule.ID)
		}
		ids[rule.ID] = true
		if rule.When == "" || len(rule.Requires)+len(rule.Forbids) == 0 {
			return nil, fmt.Errorf("rule %q requires when and at least one action", rule.ID)
		}
	}
	for _, invariant := range result.Invariants {
		if !ruleID.MatchString(invariant.ID) || ids[invariant.ID] {
			return nil, fmt.Errorf("missing or duplicate invariant id %q", invariant.ID)
		}
		ids[invariant.ID] = true
		primitives := 0
		for _, present := range []bool{
			len(invariant.Requires) > 0 && invariant.OnError == "",
			len(invariant.Forbids) > 0 && invariant.OnError == "",
			len(invariant.Precedes) > 0,
			len(invariant.Preserve) > 0,
			invariant.Count != "",
			invariant.OnError != "",
			invariant.AsyncFrom != "",
		} {
			if present {
				primitives++
			}
		}
		if primitives != 1 {
			return nil, fmt.Errorf("invariant %q requires exactly one primitive", invariant.ID)
		}
		if len(invariant.Precedes) > 0 && len(invariant.Precedes) != 2 {
			return nil, fmt.Errorf("invariant %q precedes requires two events", invariant.ID)
		}
		if len(invariant.Preserve) > 0 && (invariant.From == "" || invariant.To == "") {
			return nil, fmt.Errorf("invariant %q preserve requires from and to", invariant.ID)
		}
		if invariant.Count != "" && !countBound.MatchString(invariant.Bound) {
			return nil, fmt.Errorf("invariant %q count requires a valid bound", invariant.ID)
		}
		if invariant.OnError != "" && len(invariant.Requires)+len(invariant.Forbids) == 0 {
			return nil, fmt.Errorf("invariant %q on_error requires an action", invariant.ID)
		}
		if invariant.AsyncFrom != "" && invariant.Target == "" {
			return nil, fmt.Errorf("invariant %q async_from requires target", invariant.ID)
		}
	}
	return &result, nil
}
