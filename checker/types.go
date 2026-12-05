// Package checker implements the tract/0.1 three-valued verdict engine.
//
// Inputs are (1) a parsed contract - the shape below is the contract with the
// parser and must stay flat, one struct for all eight invariant primitives -
// and (2) an evidence file in the tract-evidence/0.1 JSONL format.
//
// The engine never executes user scripts: `when` is a closed micro-syntax
// evaluated by expr.go.
package checker

// ContractSpec is the only executable contract format this checker accepts.
const ContractSpec = "tract/0.1"

// Contract is one *.tract.yaml file.
type Contract struct {
	Spec        string            `yaml:"spec"`
	Scope       string            `yaml:"scope"`
	Description string            `yaml:"description"`
	HitPolicy   string            `yaml:"hit_policy"` // "first" (default) | "unique"
	Facts       FactBindings      `yaml:"facts"`
	Predicates  PredicateBindings `yaml:"predicates"`
	Rules       []Rule            `yaml:"rules"`
	Invariants  []Invariant       `yaml:"invariants"`

	// Dialect names the external runtime dialect that sugar invariants are
	// desugared against. Anchors maps an event name to a source anchor string
	// for display backfill. Neither field takes part in the verdict: the checker
	// only carries them so the CLI and graph can use them as a source overlay.
	Dialect string            `yaml:"dialect"`
	Anchors map[string]string `yaml:"anchors"`

	// BehaviorRef lists "<behavior file>#<rule id>" references to the behavior
	// contract this executable contract implements. Like Dialect and Anchors it
	// takes no part in the verdict: `tract lint` is the only reader, and `tract
	// check` must accept or reject evidence exactly the same with or without it.
	BehaviorRef []string `yaml:"behavior_ref"`
}

// FactBindings maps declared fact names to their event/path sources.
type FactBindings map[string]Fact

// Fact binds a name in expressions to a dotted data path on one event in scope.
type Fact struct {
	From string `yaml:"from"`
	Path string `yaml:"path"`
}

// PredicateBindings maps declared predicate names to scope-level boolean
// expressions in the same micro-syntax as `when`. A predicate may reference
// facts and other predicates, but not it, err or followed_by outside any(...).
type PredicateBindings map[string]string

// Rule is one decision branch.
type Rule struct {
	ID       string   `yaml:"id"`
	When     string   `yaml:"when"`
	Requires []string `yaml:"requires"`
	Forbids  []string `yaml:"forbids"`
	Note     string   `yaml:"note"`
}

// Invariant carries all eight primitives in flat fields; the checker dispatches
// on whichever field is set. Exactly one primitive per invariant.
type Invariant struct {
	ID string `yaml:"id"`

	// requires / forbids / precedes / preserve all use these two lists.
	Requires []string `yaml:"requires"`
	Forbids  []string `yaml:"forbids"`
	Precedes []string `yaml:"precedes"`
	Preserve []string `yaml:"preserve"`

	From string `yaml:"from"` // preserve
	To   string `yaml:"to"`   // preserve

	Count     string `yaml:"count"`      // count
	Bound     string `yaml:"bound"`      // count
	OnError   string `yaml:"on_error"`   // on_error
	AsyncFrom string `yaml:"async_from"` // async_from
	Target    string `yaml:"target"`     // async_from
	Assert    string `yaml:"assert"`     // assert

	When string `yaml:"when"` // optional filter for invariants
}

// Status is one of the three verdicts.
type Status string

const (
	Pass  Status = "PASS"
	Fail  Status = "FAIL"
	Insuf Status = "INSUF"
)

// Violation names one scope whose recorded evidence broke a rule or
// invariant. A verdict can fail in several scopes at once, so the scope of
// each violation is recorded instead of only the first matching scope.
type Violation struct {
	ScopeID string `json:"scope_id"`
	TraceID string `json:"trace_id,omitempty"`
	Reason  string `json:"reason"`
}

// Verdict is the result for one rule or invariant.
type Verdict struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // "rule" | "invariant"
	Status  Status `json:"status"`
	Reason  string `json:"reason,omitempty"`
	TraceID string `json:"trace_id,omitempty"`
	ScopeID string `json:"scope_id,omitempty"`

	// Violations lists every scope that broke this check, with the reason
	// recorded for that scope. TraceID and ScopeID name the first one.
	Violations []Violation `json:"violations,omitempty"`
}

// Report is the whole run.
type Report struct {
	Scope  string    `json:"scope"`
	Rules  []Verdict `json:"rules"`
	Code   int       `json:"code"`
	Events int       `json:"events"`
	Scopes int       `json:"scopes"`

	// ClosureMissing counts scope subtrees that emitted events but never a
	// close record. These are the runs where instrumentation, not coverage,
	// is what is missing - surfaced separately so the caller can tell the
	// difference even though the verdict stays INSUF.
	ClosureMissing []string `json:"closure_missing,omitempty"`
}

// Pos returns an indexed verdict slice of only the non-PASS entries.
func (r *Report) Failing() []Verdict {
	out := make([]Verdict, 0, 4)
	for _, v := range r.Rules {
		if v.Status != Pass {
			out = append(out, v)
		}
	}
	return out
}

// exitCode maps verdicts to the CLI contract: 0 all PASS, 1 any FAIL,
// 2 no FAIL but some INSUF.
func (r *Report) exitCode() int {
	code := 0
	for _, v := range r.Rules {
		switch v.Status {
		case Fail:
			return 1
		case Insuf:
			code = 2
		}
	}
	return code
}
