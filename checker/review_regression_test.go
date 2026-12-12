package checker

import (
	"strings"
	"testing"
)

func TestEvidenceRejectsTrailingContent(t *testing.T) {
	for _, suffix := range []string{` {}`, ` true`, ` garbage`} {
		_, err := parseEvidence(strings.NewReader(meta + "\n" + `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}` + suffix))
		if err == nil || !strings.Contains(err.Error(), "line 2:") {
			t.Errorf("suffix %q: expected line 2 error, got %v", suffix, err)
		}
	}
	if _, err := parseEvidence(strings.NewReader(meta + " \t\n")); err != nil {
		t.Fatalf("trailing whitespace must be accepted: %v", err)
	}
}

func TestPreservedFieldIsNotDegradedEvent(t *testing.T) {
	contract := mustParse(t, `
spec: tract/0.1
scope: job
invariants:
  - id: preserved
    preserve: [value]
    from: a
    to: b
`)
	evidence := mustEvidence(t, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0,"degraded":["value"]}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"job","kind":"scope"}
{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"a","kind":"emit","data":{"value":1}}
{"type":"event","id":"b","trace_id":"t","scope_id":"s","seq":3,"name":"b","kind":"emit","data":{"value":1}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`)
	report, err := Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if got := statuses(report)["preserved"]; got != Pass {
		t.Fatalf("preserved = %s, want PASS: %s", got, reasonOf(report, "preserved"))
	}
}

func TestEvidenceRejectsConflictingScopeTraces(t *testing.T) {
	root := `{"type":"event","id":"s","trace_id":"t1","scope_id":"s","seq":1,"name":"job","kind":"scope"}`
	event := `{"type":"event","id":"e","trace_id":"t2","scope_id":"s","seq":2,"name":"bad","kind":"emit"}`
	close := `{"type":"close","trace_id":"t2","scope_id":"s","complete":true,"pending_async":0}`
	for _, records := range [][]string{{root, event}, {root, close}, {close, root}, {event, root}} {
		src := meta + "\n" + strings.Join(records, "\n")
		_, err := parseEvidence(strings.NewReader(src))
		if err == nil || !strings.Contains(err.Error(), "conflicting trace_id") {
			t.Errorf("records %q: expected conflicting trace error, got %v", records, err)
		}
	}
}

func TestEvidenceRejectsEmptyEventID(t *testing.T) {
	src := meta + "\n" + `{"type":"event","id":"","trace_id":"t","scope_id":"s","seq":1,"name":"spawn","kind":"spawn"}`
	_, err := parseEvidence(strings.NewReader(src))
	if err == nil || !strings.Contains(err.Error(), "event id is empty") {
		t.Fatalf("expected empty event id error, got %v", err)
	}
}

func TestAsyncLineageRequiresParentID(t *testing.T) {
	sub := &Subtree{
		ScopeID: "s",
		Events: []*Event{
			{ID: "", Name: "spawn", Kind: "spawn"},
			{ID: "target", Name: "target", Kind: "emit"},
		},
		Close: &Close{Complete: true},
	}
	fails, insufs := evalAsyncFrom(sub, Invariant{AsyncFrom: "spawn", Target: "target"}, nil, &causeSink{}, nil)
	if len(fails) == 0 || len(insufs) != 0 {
		t.Fatalf("expected FAIL for missing parent ID, got fails=%v insufs=%v", fails, insufs)
	}
}

func TestInvariantRejectsCombinedRequiresAndForbids(t *testing.T) {
	contract := &Contract{
		Spec:  "tract/0.1",
		Scope: "work",
		Invariants: []Invariant{{
			ID: "mixed", Requires: []string{"done"}, Forbids: []string{"bad"},
		}},
	}
	if _, err := prepareContract(contract); err == nil {
		t.Fatal("expected combined invariant primitives to be rejected")
	}
	contract.Invariants[0].OnError = "error"
	if _, err := prepareContract(contract); err != nil {
		t.Fatalf("on_error may combine requires and forbids: %v", err)
	}
}

func TestParseContractRejectsAdditionalYAMLDocuments(t *testing.T) {
	contract := "spec: tract/0.1\nscope: work\ninvariants:\n  - id: check\n    forbids: [bad]\n"
	for _, suffix := range []string{"---\nscope: other\n", "---\n", "---\n[invalid\n"} {
		if _, err := ParseContract([]byte(contract + suffix)); err == nil {
			t.Errorf("expected trailing document %q to be rejected", suffix)
		}
	}
	if _, err := ParseContract([]byte(contract + "\n# comment\n")); err != nil {
		t.Fatalf("trailing comment should be accepted: %v", err)
	}
}

func TestCheckSkipsNilSubtrees(t *testing.T) {
	contract := mustParse(t, specContract)
	evidence := mustEvidence(t, meta+hitScope+missScope)
	evidence.Subtrees = append(evidence.Subtrees, nil)
	report, err := Check(contract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if report.Scopes != 2 || report.Code != 0 {
		t.Fatalf("got %d scopes and code %d, want 2 scopes and code 0: %+v", report.Scopes, report.Code, report.Rules)
	}
}
