package checker

import (
	"fmt"
	"testing"
)

func TestConditionsWaitForReliableAbsenceAndCount(t *testing.T) {
	for _, condition := range []string{"!exists(cancel)", "count(cancel) == 0"} {
		for _, state := range []string{"open", "closed", "degraded"} {
			t.Run(condition+"/"+state, func(t *testing.T) {
				contract := mustParse(t, fmt.Sprintf("spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    when: '%s'\n    forbids: [bad]\n", condition))
				header := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0`
				if state == "degraded" {
					header += `,"degraded":["cancel"]`
				}
				evidence := header + "}\n" +
					`{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}` + "\n" +
					`{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":2,"name":"bad","kind":"emit"}` + "\n"
				if state != "open" {
					evidence += `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
				}
				report, err := Check(contract, mustEvidence(t, evidence))
				if err != nil {
					t.Fatal(err)
				}
				want := Insuf
				if state == "closed" {
					want = Fail
				}
				if got := statuses(report)["check"]; got != want {
					t.Fatalf("got %s, want %s: %+v", got, want, report.Rules)
				}
			})
		}
	}
}

func TestFirstHitWaitsForEarlierUnknownCondition(t *testing.T) {
	contract := mustParse(t, `spec: tract/0.1
scope: work
hit_policy: first
rules:
  - id: earlier
    when: input.flag
    requires: [done]
  - id: later
    when: "true"
    forbids: [bad]
`)
	for _, test := range []struct {
		name  string
		input string
		want  Status
	}{
		{"unknown", "", Insuf},
		{"false", `{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"flag":false}}` + "\n", Fail},
		{"true", `{"type":"event","id":"i","trace_id":"t","scope_id":"s","seq":2,"name":"input","kind":"emit","data":{"flag":true}}` + "\n", Insuf},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
` + test.input + `{"type":"event","id":"b","trace_id":"t","scope_id":"s","seq":3,"name":"bad","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
			report, err := Check(contract, mustEvidence(t, evidence))
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(report)["later"]; got != test.want {
				t.Fatalf("got %s, want %s: %+v", got, test.want, report.Rules)
			}
		})
	}
}

func TestObservedExistsRemainsDecidableBeforeClose(t *testing.T) {
	contract := mustParse(t, "spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    when: 'exists(started)'\n    forbids: [bad]\n")
	evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"started","kind":"emit"}
{"type":"event","id":"b","trace_id":"t","scope_id":"s","seq":3,"name":"bad","kind":"emit"}`
	report, err := Check(contract, mustEvidence(t, evidence))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(report)["check"]; got != Fail {
		t.Fatalf("observed condition and violation should fail: %+v", report.Rules)
	}
}

func TestFirstHitIgnoresUnreachableMissingCondition(t *testing.T) {
	contract := mustParse(t, `spec: tract/0.1
scope: work
hit_policy: first
rules:
  - id: early
    when: exists(first)
    requires: [done]
  - id: later
    when: input.flag
    requires: [done]
`)
	evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"t1","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a1","trace_id":"t1","scope_id":"a","seq":2,"name":"first","kind":"emit"}
{"type":"event","id":"a2","trace_id":"t1","scope_id":"a","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t1","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"t2","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b1","trace_id":"t2","scope_id":"b","seq":2,"name":"input","kind":"emit","data":{"flag":true}}
{"type":"event","id":"b2","trace_id":"t2","scope_id":"b","seq":3,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t2","scope_id":"b","complete":true,"pending_async":0}`
	report, err := Check(contract, mustEvidence(t, evidence))
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(report)["later"]; got != Pass {
		t.Fatalf("later = %s, want PASS: %+v", got, report.Rules)
	}
}
