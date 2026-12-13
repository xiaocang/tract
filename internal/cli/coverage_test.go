package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type coverageErrorWriter struct{}

func (coverageErrorWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestCoverageInputMatrixAndExecution(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "spec: tract/0.1\nscope: job\nbehavior_ref:\n  - behavior.yaml#response\ninvariants:\n  - id: done\n    requires: [job.done]\n")
	evidence := write("evidence.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
{"type":"event","id":"done","parent_id":"s","seq":2,"name":"job.done","kind":"emit","trace_id":"t","scope_id":"s"}
{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}
`)
	cases := []struct {
		name  string
		args  []string
		code  int
		state string
	}{
		{"no behavior", nil, 3, ""},
		{"unbound", []string{"--behavior", behavior}, 2, "UNBOUND"},
		{"no evidence", []string{"--behavior", behavior, "--contract", contract}, 2, "INSUFFICIENT"},
		{"verified", []string{"--behavior", behavior, "--contract", contract, "--evidence", evidence}, 0, "VERIFIED"},
		{"bad evidence", []string{"--behavior", behavior, "--contract", contract, "--evidence", filepath.Join(dir, "missing")}, 3, ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			args := append([]string{"coverage", "--format", "json"}, test.args...)
			code, err := Run(args, &output)
			if code != test.code || (test.code == 3) != (err != nil) {
				t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
			}
			if test.code == 3 {
				if output.Len() != 0 {
					t.Fatalf("error produced partial output: %s", output.String())
				}
				return
			}
			var document coverageDocument
			if err := json.Unmarshal(output.Bytes(), &document); err != nil {
				t.Fatal(err)
			}
			if len(document.Behaviors) != 1 || string(document.Behaviors[0].State) != test.state {
				t.Fatalf("wrong state: %s", output.String())
			}
		})
	}
}

func TestCoverageMergedBehaviorReferences(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	evidence := write("evidence.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
{"type":"event","id":"done","parent_id":"s","seq":2,"name":"job.done","kind":"emit","trace_id":"t","scope_id":"s"}
{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}
`)
	for _, test := range []struct {
		name     string
		metadata string
		code     int
	}{
		{"merged valid", "<<: {behavior_ref: [behavior.yaml#response]}", 0},
		{"merged missing rule", "<<: {behavior_ref: [behavior.yaml#missing]}", 3},
		{"explicit override", "<<: {behavior_ref: [behavior.yaml#missing]}\nbehavior_ref: [behavior.yaml#response]", 0},
		{"explicit invalid override", "<<: {behavior_ref: [behavior.yaml#response]}\nbehavior_ref: [behavior.yaml#missing]", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			contract := write("contract.yaml", "spec: tract/0.1\nscope: job\n"+test.metadata+"\ninvariants:\n  - id: done\n    requires: [job.done]\n")
			var output bytes.Buffer
			code, err := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", evidence}, &output)
			if code != test.code || (err != nil) != (test.code == 3) {
				t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
			}
			if test.code == 3 {
				if !strings.Contains(err.Error(), "missing") || output.Len() != 0 {
					t.Fatalf("invalid reference: err=%v output=%s", err, output.String())
				}
				return
			}
			var document coverageDocument
			if err := json.Unmarshal(output.Bytes(), &document); err != nil {
				t.Fatal(err)
			}
			if len(document.Behaviors) != 1 || string(document.Behaviors[0].State) != "VERIFIED" {
				t.Fatalf("wrong state: %s", output.String())
			}
		})
	}
}

func TestCoverageRejectsBadFormat(t *testing.T) {
	var output bytes.Buffer
	code, err := Run([]string{"coverage", "--format", "tree"}, &output)
	if code != 3 || err == nil || !strings.Contains(err.Error(), "format") {
		t.Fatalf("code=%d err=%v", code, err)
	}
}

func TestCoveragePropagatesOutputFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "behavior.yaml")
	if err := os.WriteFile(path, []byte("spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"text", "json"} {
		code, err := Run([]string{"coverage", "--behavior", path, "--format", format}, coverageErrorWriter{})
		if code != 3 || err == nil {
			t.Fatalf("%s: code=%d err=%v", format, code, err)
		}
	}
}

func TestCoverageOnErrorShardAndUnknown(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "spec: tract/0.1\nscope: job\nbehavior_ref:\n  - behavior.yaml#response\ninvariants:\n  - id: retry\n    on_error: call\n    when: \"err.code == 'retry'\"\n    requires: [retry]\n")
	shard := func(name, run, events string, closed bool) string {
		content := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"` + run + `","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
` + events
		if closed {
			content += `{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}` + "\n"
		}
		return write(name, content)
	}
	empty := shard("empty.jsonl", "one", "", true)
	pass := shard("pass.jsonl", "two", `{"type":"event","id":"call","parent_id":"s","seq":2,"name":"call","kind":"emit","err":{"code":"retry"},"trace_id":"t","scope_id":"s"}
{"type":"event","id":"retry","parent_id":"s","seq":3,"name":"retry","kind":"emit","trace_id":"t","scope_id":"s"}
`, true)
	open := shard("open.jsonl", "three", "", false)
	multiple := shard("multiple.jsonl", "four", `{"type":"event","id":"call1","parent_id":"s","seq":2,"name":"call","kind":"emit","err":{"code":"other"},"trace_id":"t","scope_id":"s"}
{"type":"event","id":"call2","parent_id":"s","seq":3,"name":"call","kind":"emit","err":{"code":"other"},"trace_id":"t","scope_id":"s"}
`, true)
	noError := shard("no-error.jsonl", "five", `{"type":"event","id":"call","parent_id":"s","seq":2,"name":"call","kind":"emit","trace_id":"t","scope_id":"s"}
`, true)
	filtered := shard("filtered.jsonl", "six", `{"type":"event","id":"call","parent_id":"s","seq":2,"name":"call","kind":"emit","err":{"code":"other"},"trace_id":"t","scope_id":"s"}
`, true)
	unreadable := shard("unreadable.jsonl", "seven", `{"type":"event","id":"call","parent_id":"s","seq":2,"name":"call","kind":"emit","err":{"other":"x"},"trace_id":"t","scope_id":"s"}
`, true)
	for _, test := range []struct {
		name   string
		shard  string
		code   int
		state  string
		reason string
	}{
		{"closed no trigger", empty, 0, "VERIFIED", "target_absent"},
		{"no error", noError, 0, "VERIFIED", "no_error"},
		{"filter false", filtered, 0, "VERIFIED", "filter_false"},
		{"filter unreadable", unreadable, 2, "INSUFFICIENT", ""},
		{"open no trigger", open, 2, "INSUFFICIENT", "unknown"},
		{"multiple targets", multiple, 2, "INSUFFICIENT", "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			code, err := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", pass, "--evidence", test.shard}, &output)
			if err != nil || code != test.code {
				t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
			}
			var document coverageDocument
			if err := json.Unmarshal(output.Bytes(), &document); err != nil {
				t.Fatal(err)
			}
			if string(document.Behaviors[0].State) != test.state || len(document.Reports) != 2 {
				t.Fatalf("wrong state or missing raw reports: %s", output.String())
			}
			if test.reason != "" && !strings.Contains(output.String(), `"reason": "`+test.reason+`"`) {
				t.Fatalf("missing trigger reason %s: %s", test.reason, output.String())
			}
			if test.reason != "" {
				var text bytes.Buffer
				textCode, textErr := Run([]string{"coverage", "--behavior", behavior, "--contract", contract, "--evidence", pass, "--evidence", test.shard}, &text)
				if textErr != nil || textCode != code || !strings.Contains(text.String(), "trigger="+test.reason) {
					t.Fatalf("text missing trigger reason %s: code=%d err=%v output=%s", test.reason, textCode, textErr, text.String())
				}
			}
			var reversed bytes.Buffer
			reversedCode, reversedErr := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", test.shard, "--evidence", pass}, &reversed)
			if reversedErr != nil || reversedCode != code || !bytes.Equal(output.Bytes(), reversed.Bytes()) {
				t.Fatalf("input order changed result: code=%d err=%v\n%s", reversedCode, reversedErr, reversed.String())
			}
		})
	}
}

func TestCoverageKeepsFailureAndInsufficientAcrossShards(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "spec: tract/0.1\nscope: job\nbehavior_ref:\n  - behavior.yaml#response\ninvariants:\n  - id: done\n    requires: [job.done]\n")
	shard := func(name, run, event string, close bool) string {
		content := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"` + run + `","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
` + event
		if close {
			content += `{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}` + "\n"
		}
		return write(name, content)
	}
	done := `{"type":"event","id":"done","parent_id":"s","seq":2,"name":"job.done","kind":"emit","trace_id":"t","scope_id":"s"}` + "\n"
	pass := shard("pass.jsonl", "pass", done, true)
	fail := shard("fail.jsonl", "fail", "", true)
	unknown := shard("unknown.jsonl", "unknown", "", false)
	unclosedPass := shard("unclosed-pass.jsonl", "unclosed-pass", done, false)
	for _, test := range []struct {
		name  string
		shard string
		code  int
		state string
	}{
		{"failure", fail, 1, "VIOLATED"},
		{"insufficient", unknown, 2, "INSUFFICIENT"},
		{"unclosed but present", unclosedPass, 0, "VERIFIED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			code, err := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", pass, "--evidence", test.shard}, &output)
			if err != nil || code != test.code {
				t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
			}
			var document coverageDocument
			if err := json.Unmarshal(output.Bytes(), &document); err != nil {
				t.Fatal(err)
			}
			if string(document.Behaviors[0].State) != test.state || document.Metrics.Execution.Numerator != 1 {
				t.Fatalf("wrong state or execution metric: %s", output.String())
			}
			if test.name == "unclosed but present" {
				var text bytes.Buffer
				textCode, textErr := Run([]string{"coverage", "--behavior", behavior, "--contract", contract, "--evidence", pass, "--evidence", test.shard}, &text)
				if textCode != 0 || textErr != nil || !strings.Contains(text.String(), "VERIFIED") || !strings.Contains(text.String(), "missing closure:") || !strings.Contains(text.String(), "run=unclosed-pass scope=s") {
					t.Fatalf("missing closure fact lost: code=%d err=%v output=%s", textCode, textErr, text.String())
				}
			}
		})
	}
}

func TestCoverageUniqueConflict(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "spec: tract/0.1\nscope: job\nhit_policy: unique\nbehavior_ref:\n  - behavior.yaml#response\nrules:\n  - id: first\n    when: 'exists(job.done)'\n    requires: [job.done]\n  - id: second\n    when: 'exists(job.done)'\n    requires: [job.done]\n")
	evidence := write("evidence.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
{"type":"event","id":"done","parent_id":"s","seq":2,"name":"job.done","kind":"emit","trace_id":"t","scope_id":"s"}
{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}
`)
	var output bytes.Buffer
	code, err := Run([]string{"coverage", "--format", "json", "--behavior", behavior, "--contract", contract, "--evidence", evidence}, &output)
	if code != 1 || err != nil || !strings.Contains(output.String(), `"policy_violation"`) || !strings.Contains(output.String(), `"VIOLATED"`) {
		t.Fatalf("unique conflict lost: code=%d err=%v output=%s", code, err, output.String())
	}
}

func TestCoverageKeepsEachScopeTriggerReason(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	behavior := write("behavior.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "spec: tract/0.1\nscope: job\nbehavior_ref: [behavior.yaml#response]\ninvariants:\n  - id: retry\n    on_error: call\n    when: \"err.code == 'retry'\"\n    requires: [retry]\n")
	evidence := write("mixed.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","seq":1,"name":"job","kind":"scope","trace_id":"t","scope_id":"s"}
{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"s"}
{"type":"event","id":"s2","seq":3,"name":"job","kind":"scope","trace_id":"t2","scope_id":"s2"}
{"type":"event","id":"call","parent_id":"s2","seq":4,"name":"call","kind":"emit","trace_id":"t2","scope_id":"s2"}
{"type":"close","complete":true,"pending_async":0,"trace_id":"t2","scope_id":"s2"}
`)
	args := []string{"coverage", "--behavior", behavior, "--contract", contract, "--evidence", evidence}
	var jsonOutput bytes.Buffer
	code, err := Run(append(append([]string(nil), args...), "--format", "json"), &jsonOutput)
	if code != 2 || err != nil {
		t.Fatalf("code=%d err=%v output=%s", code, err, jsonOutput.String())
	}
	var document coverageDocument
	if err := json.Unmarshal(jsonOutput.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	reasons := document.Behaviors[0].Bindings[0].Checks[0].Outcomes[0].TriggerReasons
	if len(reasons) != 2 || reasons[0].ScopeID != "s" || reasons[0].Reason != "target_absent" || reasons[1].ScopeID != "s2" || reasons[1].Reason != "no_error" {
		t.Fatalf("lost scope reasons: %+v", reasons)
	}
	var textOutput bytes.Buffer
	code, err = Run(args, &textOutput)
	if code != 2 || err != nil || !strings.Contains(textOutput.String(), "scope=s trace=t trigger=target_absent") || !strings.Contains(textOutput.String(), "scope=s2 trace=t2 trigger=no_error") {
		t.Fatalf("text lost scope reasons: code=%d err=%v output=%s", code, err, textOutput.String())
	}
}
