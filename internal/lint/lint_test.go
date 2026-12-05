package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lintText(t *testing.T, text string) Report {
	t.Helper()
	report, err := Bytes("contract.yaml", []byte(text))
	if err != nil {
		t.Fatalf("Bytes: %v", err)
	}
	return report
}

func codes(report Report) map[string]int {
	found := make(map[string]int, len(report.Findings))
	for _, finding := range report.Findings {
		found[finding.Code]++
	}
	return found
}

func TestAcceptsPreciseRule(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
domain: billing
rules:
  - id: hide_headers
    description: "When hide_headers is true, the response MUST NOT include any RateLimit-* header."
  - id: retry_after
    description: "When the response status is not 429, the response MUST NOT include Retry-After."
`)
	if got := codes(report); len(got) != 0 {
		t.Fatalf("want no findings, got %v: %+v", got, report.Findings)
	}
	if report.Rules != 2 || report.Errors() != 0 || report.Warnings() != 0 {
		t.Fatalf("rules = %d, errors = %d, warnings = %d", report.Rules, report.Errors(), report.Warnings())
	}
}

func TestBlocksMissingNormativeKeyword(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: vague
    description: "When the cache is warm, the response includes the cached body."
`)
	if got := codes(report)["rfc2119-keyword"]; got != 1 {
		t.Fatalf("rfc2119-keyword findings = %d, want 1: %+v", got, report.Findings)
	}
	if report.Errors() == 0 {
		t.Fatal("missing keyword must be an error")
	}
}

func TestBlocksVagueTerms(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: quick
    description: "When a request arrives, the service MUST handle it fast and properly."
`)
	if got := codes(report)["vague-term"]; got != 1 {
		t.Fatalf("vague-term findings = %d, want 1: %+v", got, report.Findings)
	}
}

func TestRejectsDownstreamCoupling(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: coupled
    description: "When config changes, the gateway MUST apply it."
    applies_to: [internal/api/plugin_handler.go]
`)
	if got := codes(report)["dependency-inversion"]; got != 1 {
		t.Fatalf("dependency-inversion findings = %d, want 1: %+v", got, report.Findings)
	}
}

func TestWarnsWithoutBlocking(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: leaky
    description: "When a request arrives, the service MUST write the result to Redis and return it."
`)
	if got := codes(report)["implementation-leak"]; got != 1 {
		t.Fatalf("implementation-leak findings = %d, want 1: %+v", got, report.Findings)
	}
	if report.Errors() != 0 {
		t.Fatalf("implementation leak is a warning, got %d errors: %+v", report.Errors(), report.Findings)
	}
}

func TestFindingFormat(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: vague
    description: "When the cache is warm, the response includes the cached body."
`)
	if len(report.Findings) == 0 {
		t.Fatal("want at least one finding")
	}
	line := report.Findings[0].String()
	if !strings.HasPrefix(line, "ERROR contract.yaml vague ") {
		t.Fatalf("finding line = %q", line)
	}
}

func TestRejectsUnknownKind(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: binding
rules:
  - id: x
    description: "When x happens, it MUST do y."
`)
	if got := codes(report)["kind"]; got != 1 {
		t.Fatalf("kind findings = %d, want 1: %+v", got, report.Findings)
	}
}

func TestRejectsEmptyRules(t *testing.T) {
	report := lintText(t, "spec: tract-behavior/0.1\nkind: behavior\n")
	if got := codes(report)["rules"]; got != 1 {
		t.Fatalf("rules findings = %d, want 1: %+v", got, report.Findings)
	}
}

func TestRejectsMultipleDocuments(t *testing.T) {
	_, err := Bytes("contract.yaml", []byte(`spec: tract-behavior/0.1
kind: behavior
rules:
  - id: first
    description: "When x happens, the service MUST respond."
---
kind: behavior
rules:
  - id: second
    description: "handled properly"
`))
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("err = %v, want a multiple-documents error", err)
	}
}

func TestRejectsDuplicateKeys(t *testing.T) {
	for name, text := range map[string]string{
		"root": `kind: behavior
kind: binding
rules:
  - id: rule
    description: "When x happens, the service MUST respond."
`,
		"rule": `kind: behavior
rules:
  - id: rule
    description: "handled properly"
    description: "When x happens, the service MUST respond."
`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Bytes("contract.yaml", []byte(text))
			if err == nil || !strings.Contains(err.Error(), "duplicate key") {
				t.Fatalf("err = %v, want a duplicate-key error", err)
			}
		})
	}
}

func TestRejectsMissingMistypedAndLegacySpec(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"missing", "kind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"},
		{"mistyped number", "spec: 0.1\nkind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"},
		{"mistyped list", "spec: [tract-behavior/0.1]\nkind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"},
		{"legacy kontract", "spec: kontract/0.1\nkind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"},
		{"wrong spec", "spec: tract/0.1\nkind: behavior\nrules:\n  - id: r\n    description: \"When x happens, it MUST respond.\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := lintText(t, tc.yaml)
			if got := codes(report)["spec"]; got != 1 {
				t.Fatalf("spec findings = %d, want 1: %+v", got, report.Findings)
			}
			if report.Errors() == 0 {
				t.Fatal("expected error severity for invalid spec")
			}
		})
	}
}

func TestRejectsUnknownRootFieldsDeterministically(t *testing.T) {
	report := lintText(t, `spec: tract-behavior/0.1
kind: behavior
zeta: 1
alpha: 2
rules:
  - id: r
    description: "When x happens, the service MUST respond."
`)
	var unknown []string
	for _, f := range report.Findings {
		if f.Code == "unknown-field" && f.Severity == Error && f.Rule == "" {
			unknown = append(unknown, f.Message)
		}
	}
	if len(unknown) != 2 || !strings.Contains(unknown[0], `"alpha"`) || !strings.Contains(unknown[1], `"zeta"`) {
		t.Fatalf("unknown root findings = %v, want sorted alpha then zeta", unknown)
	}
}

func TestOptionalDomainMustBeString(t *testing.T) {
	const header = "spec: tract-behavior/0.1\nkind: behavior\n"
	const rules = "rules:\n  - id: reply\n    description: When a request arrives, the service MUST respond.\n"
	for _, tc := range []struct {
		name, field string
		wantErrors  int
	}{
		{"omitted", "", 0},
		{"string", "domain: billing\n", 0},
		{"number", "domain: 42\n", 1},
		{"sequence", "domain: [billing]\n", 1},
		{"null", "domain: null\n", 1},
		{"mapping", "domain: {name: billing}\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := lintText(t, header+tc.field+rules)
			if len(report.Findings) != tc.wantErrors {
				t.Fatalf("want %d findings, got %+v", tc.wantErrors, report.Findings)
			}
			for _, finding := range report.Findings {
				if finding.Code != "domain" || finding.Severity != Error || finding.Rule != "" {
					t.Fatalf("want a file-level domain error, got %+v", finding)
				}
			}
		})
	}
}

func TestInvalidFieldsIncludeGuidance(t *testing.T) {
	report := lintText(t, "spec: tract-behavior/0.1\nkind: behavior\ndomain: 42\nrules:\n  - broken\n  - id: ''\n")
	for _, code := range []string{"domain", "rule-shape", "rule-id", "description"} {
		found := false
		for _, finding := range report.Findings {
			if finding.Code == code && strings.Contains(finding.Message, "; ") {
				found = true
			}
		}
		if !found {
			t.Errorf("missing guidance for %s: %+v", code, report.Findings)
		}
	}
}

const behaviorForRefs = `spec: tract-behavior/0.1
kind: behavior
rules:
  - id: reject_unknown_item
    description: "When a line item names an unknown SKU, the service MUST reject the order."
`

const contractForRefs = `spec: tract/0.1
scope: order.process
behavior_ref:
  - order.behavior.yaml#reject_unknown_item
rules:
  - id: reject_unknown_item
    requires: [order.rejected]
`

// writeRefFixture writes a behavior contract and the executable contract that
// references it into a temp dir, returning the executable contract's path.
func writeRefFixture(t *testing.T, contract string, withBehavior bool) string {
	t.Helper()
	dir := t.TempDir()
	if withBehavior {
		if err := os.WriteFile(filepath.Join(dir, "order.behavior.yaml"), []byte(behaviorForRefs), 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "order.tract.yaml")
	if err := os.WriteFile(path, []byte(contract), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func resolveRefs(t *testing.T, contract string, withBehavior bool) (Report, string) {
	t.Helper()
	path := writeRefFixture(t, contract, withBehavior)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ContractReferences(path, b, NewResolver(filepath.Dir(path)))
	if err != nil {
		t.Fatalf("ContractReferences: %v", err)
	}
	return report, path
}

func TestResolvableReferenceHasNoFindings(t *testing.T) {
	report, _ := resolveRefs(t, contractForRefs, true)
	if len(report.Findings) != 0 {
		t.Fatalf("want no findings, got %+v", report.Findings)
	}
}

// The two failure shapes a typo can take send the reader to different files, so
// they must not collapse into one "not found".
func TestMissingFileAndMissingIDAreDifferentCodes(t *testing.T) {
	missingFile, _ := resolveRefs(t, `spec: tract/0.1
scope: order.process
behavior_ref:
  - nosuch.behavior.yaml#reject_unknown_item
`, true)
	missingID, _ := resolveRefs(t, `spec: tract/0.1
scope: order.process
behavior_ref:
  - order.behavior.yaml#no_such_rule
`, true)

	if len(missingFile.Findings) != 1 || missingFile.Findings[0].Code != "behavior-ref-file" {
		t.Fatalf("want one behavior-ref-file finding, got %+v", missingFile.Findings)
	}
	if len(missingID.Findings) != 1 || missingID.Findings[0].Code != "behavior-ref-missing" {
		t.Fatalf("want one behavior-ref-missing finding, got %+v", missingID.Findings)
	}
	if missingFile.Findings[0].Code == missingID.Findings[0].Code {
		t.Fatalf("both failures share the code %q", missingFile.Findings[0].Code)
	}
}

// A behavior contract that exists but will not parse is a third shape: the
// reference cannot be decided, and blaming a missing id would point at the
// wrong cause.
func TestUnreadableBehaviorContractIsItsOwnCode(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "order.behavior.yaml"), []byte("spec: [\n"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "order.tract.yaml")
	if err := os.WriteFile(path, []byte(contractForRefs), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report, err := ContractReferences(path, b, NewResolver(dir))
	if err != nil {
		t.Fatalf("ContractReferences: %v", err)
	}
	if len(report.Findings) != 1 || report.Findings[0].Code != "behavior-ref-unreadable" {
		t.Fatalf("want one behavior-ref-unreadable finding, got %+v", report.Findings)
	}
}

// One bad reference must not hide the others: the same contract can carry four
// mistakes, and a reviewer wants all four before fixing anything.
func TestEveryBadReferenceIsReported(t *testing.T) {
	report, _ := resolveRefs(t, `spec: tract/0.1
scope: order.process
behavior_ref:
  - order.behavior.yaml#no_such_rule_a
  - nosuch.behavior.yaml#whatever
  - order.behavior.yaml
  - order.behavior.yaml#no_such_rule_b
`, true)
	if len(report.Findings) != 4 {
		t.Fatalf("want 4 findings, got %d: %+v", len(report.Findings), report.Findings)
	}
	for _, finding := range report.Findings {
		if finding.Severity != Error {
			t.Errorf("finding %+v is not an error", finding)
		}
		if !strings.Contains(finding.Message, "line ") {
			t.Errorf("finding %q has no line number", finding.Message)
		}
	}
}

// The field is inert when absent: a contract without it yields nothing, which
// is what keeps `tract lint` byte-identical to today.
func TestContractWithoutReferencesHasNoFindings(t *testing.T) {
	report, _ := resolveRefs(t, `spec: tract/0.1
scope: order.process
rules:
  - id: reject_unknown_item
    requires: [order.rejected]
`, false)
	if len(report.Findings) != 0 {
		t.Fatalf("want no findings, got %+v", report.Findings)
	}
}

func TestReferenceWithoutSeparatorIsAShapeError(t *testing.T) {
	report, _ := resolveRefs(t, `spec: tract/0.1
scope: order.process
behavior_ref:
  - order.behavior.yaml
`, true)
	if len(report.Findings) != 1 || report.Findings[0].Code != "behavior-ref-shape" {
		t.Fatalf("want one behavior-ref-shape finding, got %+v", report.Findings)
	}
}

func TestBehaviorRefMustBeAListOfStrings(t *testing.T) {
	if _, err := ParseReferences("c.yaml", []byte("spec: tract/0.1\nbehavior_ref: order.behavior.yaml#x\n")); err == nil {
		t.Fatal("a scalar behavior_ref was accepted")
	}
	if _, err := ParseReferences("c.yaml", []byte("spec: tract/0.1\nbehavior_ref:\n  - 42\n")); err == nil {
		t.Fatal("a non-string entry was accepted")
	}
}
