package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestGroupedDialectVerdictsMatchFlatKernel(t *testing.T) {
	f := newFixtures(t)
	grouped := writeFile(t, t.TempDir(), "grouped.yaml", `spec: tract/0.1
scope: tract.check.run
dialect: tract-self
invariants:
  - when: "exists(tract.dialect.desugar) and exists(tract.contract.parse)"
    rules:
      - id: order
        desugar_before_strict_parse: {}
      - id: requires_desugar
        requires: [tract.dialect.desugar]
`)
	flatText := `spec: tract/0.1
scope: tract.check.run
invariants:
  - id: order
    when: "exists(tract.dialect.desugar) and exists(tract.contract.parse)"
    precedes: [tract.dialect.desugar, tract.contract.parse]
  - id: requires_desugar
    when: "exists(tract.dialect.desugar) and exists(tract.contract.parse)"
    requires: [tract.dialect.desugar]
`
	flat := writeFile(t, t.TempDir(), "flat.yaml", flatText)
	different := writeFile(t, t.TempDir(), "different.yaml", strings.Replace(flatText,
		"precedes: [tract.dialect.desugar, tract.contract.parse]",
		"precedes: [tract.contract.parse, tract.dialect.desugar]", 1))

	observed := baseline(t, f, "check")
	clean := observed.write(t, "clean.jsonl")
	observed.obs.mutations[mutateParseThenDesugar] = true
	kernelOnly := writeFile(t, t.TempDir(), "kernel-only.yaml", "spec: tract/0.1\nscope: order.flow\ndialect: flow\ninvariants:\n  - id: has_open\n    requires: [cart.open]\n")
	runScenarios(t, observed.obs, []scenario{{"parse then desugar", []string{"check", kernelOnly, f.ok, "--dialect-dir", f.dialectDir}, 0}})
	delete(observed.obs.mutations, mutateParseThenDesugar)
	failed := observed.write(t, "failed.jsonl")
	data, err := baseline(t, f, "check").obs.Evidence()
	if err != nil {
		t.Fatal(err)
	}
	incomplete := editSession(t, data, func(records []map[string]any) []map[string]any {
		var kept []map[string]any
		for _, record := range records {
			if record["type"] != "close" {
				kept = append(kept, record)
			}
		}
		return kept
	})

	check := func(contract, evidence string) (int, map[string]checker.Status) {
		t.Helper()
		var output bytes.Buffer
		code, err := Run([]string{"check", contract, evidence, "--dialect-dir", f.selfDialectDir(), "--format", "json"}, &output)
		if err != nil {
			t.Fatalf("check: code=%d err=%v", code, err)
		}
		var report checkDocument
		if err := json.Unmarshal(output.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Evidence) != 1 || report.Code != code || report.Evidence[0].Code != code {
			t.Fatalf("unexpected report: %+v", report)
		}
		statuses := make(map[string]checker.Status)
		for _, rule := range report.Evidence[0].Rules {
			statuses[rule.ID] = rule.Status
		}
		return code, statuses
	}
	for _, test := range []struct {
		name     string
		evidence string
		wantCode int
	}{
		{"pass", clean, 0},
		{"fail", failed, 1},
		{"insufficient", incomplete, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			groupedCode, groupedStatuses := check(grouped, test.evidence)
			flatCode, flatStatuses := check(flat, test.evidence)
			if groupedCode != test.wantCode || flatCode != groupedCode ||
				len(groupedStatuses) != 2 || !reflect.DeepEqual(groupedStatuses, flatStatuses) {
				t.Fatalf("grouped=%d %v flat=%d %v, want exit %d", groupedCode, groupedStatuses, flatCode, flatStatuses, test.wantCode)
			}
		})
	}
	groupedCode, groupedStatuses := check(grouped, clean)
	differentCode, differentStatuses := check(different, clean)
	if groupedCode == differentCode || reflect.DeepEqual(groupedStatuses, differentStatuses) ||
		groupedStatuses["order"] != checker.Pass || differentStatuses["order"] != checker.Fail {
		t.Fatalf("counterexample not detected: grouped=%d %v different=%d %v", groupedCode, groupedStatuses, differentCode, differentStatuses)
	}
}
