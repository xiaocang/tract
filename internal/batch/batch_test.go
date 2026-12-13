package batch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestEvaluateRoutesAndPreservesReports(t *testing.T) {
	contract, err := checker.ParseContract([]byte("spec: tract/0.1\nscope: job\ninvariants:\n  - id: done\n    requires: [job.done]\n"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := checker.ParseContract([]byte("spec: tract/0.1\nscope: other\ninvariants:\n  - id: done\n    requires: [other.done]\n"))
	if err != nil {
		t.Fatal(err)
	}
	inputs := []EvidenceInput{
		{Path: "job.jsonl", Evidence: evidence("run", "trace-a", "one", "job")},
		{Path: "other.jsonl", Evidence: evidence("run", "trace-b", "two", "other")},
	}
	results, err := Evaluate([]ContractInput{{Path: "job.yaml", Contract: contract}, {Path: "other.yaml", Contract: other}}, inputs, checker.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].ScopeAbsent || results[1].ScopeAbsent {
		t.Fatalf("unexpected routes: %+v", results)
	}
	if !results[0].Evidence[0].Matched || results[0].Evidence[1].Matched || results[1].Evidence[0].Matched || !results[1].Evidence[1].Matched {
		t.Fatalf("matching files were not routed correctly: %+v", results)
	}
	if results[0].Evidence[1].Report == nil || results[0].Evidence[1].Input.Path != "other.jsonl" {
		t.Fatal("unmatched input lost its raw report or provenance")
	}
	absent, err := Evaluate([]ContractInput{{Path: "job.yaml", Contract: contract}}, inputs[1:], checker.Options{})
	if err != nil || len(absent) != 1 || !absent[0].ScopeAbsent || absent[0].Evidence[0].Matched {
		t.Fatalf("all-missing scope not identified: %+v, %v", absent, err)
	}
}

func TestEvaluateRejectsRepeatedScopesWithoutMerging(t *testing.T) {
	first := EvidenceInput{Path: "one.jsonl", Evidence: evidence("run", "trace-a", "scope", "job")}
	second := EvidenceInput{Path: "two.jsonl", Evidence: evidence("run", "trace-b", "scope", "job")}
	_, err := Evaluate(nil, []EvidenceInput{first, second}, checker.Options{})
	if err == nil {
		t.Fatal("same run and scope with different trace must conflict")
	}
	for _, text := range []string{"one.jsonl", "two.jsonl", "trace-a", "trace-b"} {
		if !strings.Contains(err.Error(), text) {
			t.Fatalf("conflict %q omits %q", err, text)
		}
	}
	second.Evidence.Meta.RunID = "another-run"
	if _, err := Evaluate(nil, []EvidenceInput{first, second}, checker.Options{}); err != nil {
		t.Fatalf("same scope in different runs must be accepted: %v", err)
	}
}

func TestEvaluateRejectsFileAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "evidence.jsonl")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias.jsonl")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	input := evidence("run", "trace", "scope", "job")
	if _, err := Evaluate(nil, []EvidenceInput{{Path: path, Evidence: input}, {Path: alias, Evidence: input}}, checker.Options{}); err == nil {
		t.Fatal("hard-linked duplicate must be rejected")
	}
}

func evidence(runID, traceID, scopeID, name string) *checker.Evidence {
	root := &checker.Event{ID: scopeID, ScopeID: scopeID, TraceID: traceID, Name: name, Kind: "scope", Seq: 1}
	return &checker.Evidence{
		Meta: &checker.Meta{Spec: "tract-evidence/0.1", RunID: runID},
		Subtrees: []*checker.Subtree{{
			ScopeID: scopeID, TraceID: traceID, Root: root, Events: []*checker.Event{root},
			Close: &checker.Close{ScopeID: scopeID, TraceID: traceID, Complete: true},
		}},
	}
}
