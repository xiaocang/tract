package checker

import (
	"fmt"
	"strings"
	"testing"
)

const scenarioContract = `
spec: tract/0.1
scope: fixture.call
scenario_coverage:
  expected: [first, second]
  discriminator: {from: fixture.id, path: id}
  comparisons:
    - expected: {from: fixture.expected, path: response}
      observed: {from: fixture.observed, path: response}
facts:
  id: {from: fixture.id, path: id}
rules:
  - id: accepted_calls
    when: "id == 'first' || id == 'second'"
    requires: [call.complete]
`

func TestScenarioCoverageContractValidation(t *testing.T) {
	for _, tc := range []struct{ name, replace, with, diagnostic string }{
		{"empty expectations", "[first, second]", "[]", "at least one scenario ID"},
		{"duplicate expectations", "[first, second]", "[first, first]", `repeats scenario ID "first"`},
		{"non-string expectation", "[first, second]", "[first, 42]", "must be a string"},
		{"null expectation", "[first, second]", "[first, null]", "must be a string"},
		{"blank expectation", "[first, second]", "[first, ' ']", "only non-blank scenario IDs"},
		{"unknown operand key", "path: id}", "pat: id}", "field pat not found"},
		{"non-string operand path", "path: id}", "path: true}", "must be a string"},
		{"empty path", "path: id}", "path: ''}", "invalid path"},
		{"identical operands", "from: fixture.observed", "from: fixture.expected", "must name different operands"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			yml := strings.Replace(scenarioContract, tc.replace, tc.with, 1)
			if _, err := ParseContract([]byte(yml)); err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("expected %q, got %v", tc.diagnostic, err)
			}
		})
	}
	for _, declaration := range []string{
		"scenario_coverage: null",
		"<<: {scenario_coverage: null}",
	} {
		yml := "spec: tract/0.1\nscope: fixture.call\ninvariants: [{id: smoke, requires: [call.complete]}]\n" + declaration
		if _, err := ParseContract([]byte(yml)); err == nil || !strings.Contains(err.Error(), "must be a mapping") {
			t.Fatalf("expected invalid declaration for %q, got %v", declaration, err)
		}
	}
}

const scenarioMeta = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"run","sdk":"test","ts":0}` + "\n"

func fixtureScope(scope, id, expected, observed string) string {
	event := func(suffix, name, kind, data string, seq int) string {
		return fmt.Sprintf(`{"type":"event","id":%q,"trace_id":%q,"scope_id":%q,"seq":%d,"name":%q,"kind":%q,"data":%s}`+"\n",
			scope+suffix, scope, scope, seq, name, kind, data)
	}
	records := event("", "fixture.call", "scope", "{}", 1)
	if id != "" {
		records += event("-discriminator", "fixture.id", "emit", `{"id":`+id+"}", 2)
	}
	records += event("-expected", "fixture.expected", "emit", expected, 3)
	records += event("-observed", "fixture.observed", "emit", observed, 4)
	records += event("-result", "call.complete", "emit", "{}", 5)
	return records + fmt.Sprintf(`{"type":"close","scope_id":%q,"trace_id":%q,"complete":true,"pending_async":0}`+"\n", scope, scope)
}

func TestScenarioCoverageRequiresCompleteScopesAndRawOperands(t *testing.T) {
	contract, err := ParseContract([]byte(scenarioContract))
	if err != nil {
		t.Fatal(err)
	}
	const response = `{"response":{"limit":42,"warning":null,"accepted":true}}`
	first := fixtureScope("a", `"first"`, response, response)
	second := fixtureScope("b", `"second"`, response, response)
	duplicateDiscriminator := func(scope, id, records string) string {
		event := fmt.Sprintf(`{"type":"event","id":%q,"trace_id":%q,"scope_id":%q,"seq":6,"name":"fixture.id","kind":"emit","data":{"id":%q}}`+"\n",
			scope+"-duplicate", scope, scope, id)
		return strings.Replace(records, `{"type":"close"`, event+`{"type":"close"`, 1)
	}

	cases := []struct {
		name, scopes, diagnostic, message string
		code                              int
	}{
		{name: "both scenarios", scopes: first + second},
		{name: "explicit null operands", scopes: first + fixtureScope("b", `"second"`, `{"response":null}`, `{"response":null}`)},
		{name: "missing discriminator with a passing sibling", scopes: first + fixtureScope("b", "", response, response), code: 2, diagnostic: CodeEventNotExactlyOnce, message: "scope b"},
		{name: "repeated discriminator with identical value", scopes: first + duplicateDiscriminator("b", "second", second), code: 2, diagnostic: CodeEventNotExactlyOnce, message: "found 2"},
		{name: "extra unidentified scope even with complete set", scopes: first + second + fixtureScope("c", "", response, response), code: 2, diagnostic: CodeEventNotExactlyOnce, message: "scope c"},
		{name: "extra ambiguous scope even with complete set", scopes: first + second + duplicateDiscriminator("c", "first", fixtureScope("c", `"first"`, response, response)), code: 2, diagnostic: CodeEventNotExactlyOnce, message: "scope c"},
		{name: "missing expected scope", scopes: first, code: 2, diagnostic: CodeScenarioMissing, message: `"second"`},
		{name: "all scopes missing", code: 2, diagnostic: CodeScenarioMissing, message: `"first"`},
		{name: "duplicate scenario across traces", scopes: first + second + fixtureScope("c", `"second"`, response, response), code: 1, diagnostic: CodeScenarioDuplicate, message: `duplicate scenario ID "second"`},
		{name: "unexpected scenario", scopes: first + second + fixtureScope("c", `"extra"`, response, response), code: 1, diagnostic: CodeScenarioUnexpected, message: "scope c"},
		{name: "null discriminator", scopes: first + fixtureScope("b", "null", response, response), code: 1, diagnostic: CodeScenarioIDInvalid, message: "scope b"},
		{name: "numeric discriminator", scopes: first + fixtureScope("b", "42", response, response), code: 1, diagnostic: CodeScenarioIDInvalid, message: "scope b"},
		{name: "numeric string inside object", scopes: first + fixtureScope("b", `"second"`, response, strings.Replace(response, "42", `"42"`, 1)), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "mismatching object", scopes: first + fixtureScope("b", `"second"`, response, strings.Replace(response, "42", "43", 1)), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "numeric operand replaced by string", scopes: first + fixtureScope("b", `"second"`, `{"response":42}`, `{"response":"42"}`), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "object replaced by number", scopes: first + fixtureScope("b", `"second"`, response, `{"response":42}`), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "object replaced by string", scopes: first + fixtureScope("b", `"second"`, response, `{"response":"42"}`), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "explicit null nested field omitted", scopes: first + fixtureScope("b", `"second"`, response, strings.Replace(response, `"warning":null,`, "", 1)), code: 1, diagnostic: CodeValueChanged, message: "scope b"},
		{name: "operand missing versus explicit null", scopes: first + fixtureScope("b", `"second"`, `{"response":null}`, "{}"), code: 2, diagnostic: CodeFieldMissing, message: "observed operand"},
		{name: "missing expected operand", scopes: first + fixtureScope("b", `"second"`, "{}", response), code: 2, diagnostic: CodeFieldMissing, message: "expected operand"},
		{name: "open scope", scopes: first + strings.Replace(second, `"complete":true`, `"complete":false`, 1), code: 2, diagnostic: CodeClosureUnreliable, message: "scope b"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evidence, err := parseEvidence(strings.NewReader(scenarioMeta + tc.scopes))
			if err != nil {
				t.Fatal(err)
			}
			report, err := CheckWithOptions(contract, evidence, Options{ObserveDeps: true})
			if err != nil || report.Code != tc.code {
				t.Fatalf("want exit %d, got report %+v, error %v", tc.code, report, err)
			}
			coverage := verdictByID(t, report, ScenarioCoverageID)
			rule := verdictByID(t, report, "accepted_calls")
			if tc.code == 0 {
				if coverage.Status != Pass || rule.Status != Pass {
					t.Fatalf("expected both checks to pass, got %+v / %+v", coverage, rule)
				}
				return
			}
			diagnostic := diagnosticWithCode(t, coverage, tc.diagnostic)
			if !strings.Contains(diagnostic.Message, tc.message) {
				t.Errorf("expected %q in diagnostic %+v", tc.message, diagnostic)
			}
			if diagnostic.Observed != nil && len(diagnostic.Observed.Values) != 0 {
				t.Errorf("default report leaks operand values: %+v", diagnostic.Observed)
			}
			diagnosticWithCode(t, rule, CodeScenarioGateBlocked)
			for _, read := range report.Observed {
				if read.Check != ScenarioCoverageID {
					t.Errorf("a rule read evidence before the scenario gate passed: %+v", read)
				}
			}
		})
	}
}

func TestScenarioCoverageRejectsDegradedOperands(t *testing.T) {
	c, err := ParseContract([]byte(scenarioContract))
	if err != nil {
		t.Fatal(err)
	}
	meta := strings.Replace(scenarioMeta, `"run_id":"run"`, `"run_id":"run","degraded":["fixture.observed"]`, 1)
	ev, err := parseEvidence(strings.NewReader(meta +
		fixtureScope("a", `"first"`, `{"response":false}`, `{"response":false}`) +
		fixtureScope("b", `"second"`, `{"response":true}`, `{"response":true}`)))
	if err != nil {
		t.Fatal(err)
	}
	report, err := Check(c, ev)
	if err != nil || report.Code != 2 {
		t.Fatalf("want INSUF, got %+v, %v", report, err)
	}
	diagnosticWithCode(t, verdictByID(t, report, ScenarioCoverageID), CodeInstrumentationDegraded)
}
