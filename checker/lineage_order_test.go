package checker

import "testing"

func TestAsyncLineageChecksEveryTarget(t *testing.T) {
	contract := mustParse(t, `tract: "0.1"
scope: work
invariants:
  - id: lineage
    async_from: chunk.spawn
    target: chunk.done
`)
	for _, test := range []struct {
		name   string
		parent string
		want   Status
	}{
		{"linked", "spawn", Pass},
		{"orphan", "", Insuf},
		{"wrong parent", "other", Insuf},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"spawn","trace_id":"t","scope_id":"s","seq":2,"name":"chunk.spawn","kind":"spawn"}
{"type":"event","id":"first","trace_id":"t","scope_id":"s","seq":3,"name":"chunk.done","kind":"emit","parent_id":"spawn"}
{"type":"event","id":"second","trace_id":"t","scope_id":"s","seq":4,"name":"chunk.done","kind":"emit","parent_id":"` + test.parent + `"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
			report, err := Check(contract, mustEvidence(t, evidence))
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(report)["lineage"]; got != test.want {
				t.Fatalf("got %s, want %s: %+v", got, test.want, report.Rules)
			}
		})
	}
}

func TestOnErrorRequiresStrictlyLaterSequence(t *testing.T) {
	for _, test := range []struct {
		name      string
		assertion string
		sequence  string
		want      Status
	}{
		{"required simultaneous", "requires", "0", Fail},
		{"required later", "requires", "1", Pass},
		{"forbidden simultaneous", "forbids", "0", Pass},
		{"forbidden later", "forbids", "1", Fail},
	} {
		t.Run(test.name, func(t *testing.T) {
			contract := mustParse(t, "tract: '0.1'\nscope: work\ninvariants:\n  - id: check\n    on_error: request\n    "+test.assertion+": [retry]\n")
			evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"work","kind":"scope"}
{"type":"event","id":"e","trace_id":"t","scope_id":"s","seq":0,"name":"request","kind":"emit","err":{"code":1}}
{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":` + test.sequence + `,"name":"retry","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`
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
