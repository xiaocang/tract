package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestGroupedInvariantsDryRun(t *testing.T) {
	header := "spec: tract/0.1\nscope: order.flow\ndialect: service\ninvariants:\n"
	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"valid", "  - when: 'true'\n    rules:\n      - id: one\n        count: pay.submit\n        bound: '<= 1'\n", ""},
		{"dialect sugar", "  - when: 'true'\n    rules:\n      - id: one\n        rpc_lineage: {}\n", ""},
		{"nested", "  - when: 'true'\n    rules:\n      - when: 'true'\n        rules:\n          - id: inner\n            forbids: [x]\n", "line 7: nested invariant groups"},
		{"child when", "  - when: 'true'\n    rules:\n      - id: one\n        when: 'true'\n        forbids: [x]\n", "line 7: grouped invariant must not declare when"},
		{"missing group when", "  - rules:\n      - id: one\n        forbids: [x]\n", "line 5: invariant group requires"},
		{"missing id", "  - when: 'true'\n    rules:\n      - forbids: [x]\n", "line 7:"},
		{"bad bound", "  - when: 'true'\n    rules:\n      - id: one\n        count: pay.submit\n        bound: '<= bad'\n", "line 7:"},
		{"bad bound after sugar", "  - when: 'true'\n    rules:\n      - id: sugar\n        rpc_lineage: {}\n      - id: one\n        count: pay.submit\n        bound: '<= bad'\n", "line 9:"},
		{"bad sugar after sugar", "  - when: 'true'\n    rules:\n      - id: sugar\n        rpc_lineage: {}\n      - id: one\n        rpc_lineage: [bad]\n", "line 9:"},
		{"unknown field after sugar", "  - when: 'true'\n    rules:\n      - id: sugar\n        rpc_lineage: {}\n      - id: one\n        count: pay.submit\n        bound: '<= 1'\n        typo: x\n", "line 9:"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), "group.tract.yaml", header+test.body)
			code, err := Run([]string{"check", path, "--dry-run"}, &bytes.Buffer{})
			if test.want == "" {
				if code != 0 || err != nil {
					t.Fatalf("code=%d err=%v", code, err)
				}
			} else if code != 3 || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("code=%d err=%v, want %q", code, err, test.want)
			}
		})
	}
}

func TestGroupedInvariantsMatchFlatContract(t *testing.T) {
	directory := t.TempDir()
	header := "spec: tract/0.1\nscope: order.flow\ninvariants:\n"
	grouped := header + "  - when: 'exists(pay.submit)'\n    rules:\n      - id: one\n        count: pay.submit\n        bound: '<= 1'\n      - id: two\n        forbids: [pay.refund]\n"
	flat := header + "  - id: one\n    when: 'exists(pay.submit)'\n    count: pay.submit\n    bound: '<= 1'\n  - id: two\n    when: 'exists(pay.submit)'\n    forbids: [pay.refund]\n"
	groupedPath := writeFile(t, directory, "grouped.yaml", grouped)
	flatPath := writeFile(t, directory, "flat.yaml", flat)
	evidence := filepath.Join("..", "..", "examples", "source", "source.jsonl")
	var groupedOutput, flatOutput bytes.Buffer
	groupedCode, groupedErr := Run([]string{"check", groupedPath, evidence, "--format", "json"}, &groupedOutput)
	flatCode, flatErr := Run([]string{"check", flatPath, evidence, "--format", "json"}, &flatOutput)
	groupedJSON := strings.ReplaceAll(groupedOutput.String(), groupedPath, "contract")
	flatJSON := strings.ReplaceAll(flatOutput.String(), flatPath, "contract")
	if groupedCode != flatCode || groupedErr != nil || flatErr != nil || groupedJSON != flatJSON {
		t.Fatalf("grouped: code=%d err=%v output=%s\nflat: code=%d err=%v output=%s",
			groupedCode, groupedErr, groupedOutput.String(), flatCode, flatErr, flatOutput.String())
	}
}
