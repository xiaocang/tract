package checker

import (
	"fmt"
	"strings"
	"testing"
)

func TestMissingRequiredEventNeedsReliableClosure(t *testing.T) {
	contracts := map[string]string{
		"rule":      "rules:\n  - id: check\n    when: 'true'\n    requires: [done]\n",
		"invariant": "invariants:\n  - id: check\n    requires: [done]\n",
		"on_error":  "invariants:\n  - id: check\n    on_error: request\n    requires: [done]\n",
	}
	closures := map[string]string{
		"missing":    "",
		"incomplete": `{"type":"close","trace_id":"t","scope_id":"s","complete":false,"pending_async":0}`,
		"pending":    `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":1}`,
		"complete":   `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`,
	}
	for kind, body := range contracts {
		for closure, closeRecord := range closures {
			for _, degraded := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/degraded=%t", kind, closure, degraded), func(t *testing.T) {
					header := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0`
					if degraded {
						header += `,"degraded":["done"]`
					}
					header += "}\n"
					events := `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}` + "\n"
					if kind == "on_error" {
						events += `{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":2,"name":"request","kind":"emit","err":{"code":1}}` + "\n"
					}
					report, err := Check(mustParse(t, "spec: tract/0.1\nscope: work\n"+body), mustEvidence(t, header+events+closeRecord))
					if err != nil {
						t.Fatal(err)
					}
					want := Insuf
					if closure == "complete" && !degraded {
						want = Fail
					}
					if got := statuses(report)["check"]; got != want {
						t.Fatalf("got %s, want %s: %+v", got, want, report.Rules)
					}
				})
			}
		}
	}
}

func TestDegradedCountPreservesObservedViolations(t *testing.T) {
	for _, test := range []struct {
		name   string
		bound  string
		events int
		want   Status
	}{
		{"lower bound", ">= 1", 0, Insuf},
		{"strict lower bound", "> 0", 0, Insuf},
		{"equality undercount", "== 1", 0, Insuf},
		{"upper bound exceeded", "<= 0", 1, Fail},
		{"equality exceeded", "== 0", 1, Fail},
	} {
		t.Run(test.name, func(t *testing.T) {
			contract := mustParse(t, "spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    count: done\n    bound: '"+test.bound+"'\n")
			evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["done"]}` + "\n"
			evidence += `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}` + "\n"
			if test.events > 0 {
				evidence += `{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}` + "\n"
			}
			evidence += `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
			report, err := Check(contract, mustEvidence(t, evidence))
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(report)["check"]; got != test.want {
				t.Fatalf("got %s, want %s: %+v", got, test.want, report.Rules)
			}
		})
	}
}

func TestObservedViolationOutweighsDegradedAbsence(t *testing.T) {
	contract := mustParse(t, "spec: tract/0.1\nscope: work\nrules:\n  - id: check\n    when: 'true'\n    requires: [done]\n    forbids: [bad]\n")
	evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["done"]}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":2,"name":"bad","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
	report, err := Check(contract, mustEvidence(t, evidence))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(report)["check"]; got != Fail || !strings.Contains(reasonOf(report, "check"), "bad") {
		t.Fatalf("observed forbidden event must fail: %+v", report.Rules)
	}
}
