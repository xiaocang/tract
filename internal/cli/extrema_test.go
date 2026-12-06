package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestExtremaCheckAndDryRun(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "contract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: jitter
    assert: "abs(max(frame, delta)) <= 2 && abs(min(frame, delta)) <= 2"
`)
	evidence := writeFile(t, dir, "evidence.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a","trace_id":"t","scope_id":"s","seq":2,"name":"frame","kind":"emit","data":{"delta":-3}}
{"type":"event","id":"b","trace_id":"t","scope_id":"s","seq":3,"name":"frame","kind":"emit","data":{"delta":2}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	if code, err := Run([]string{"check", contract, "--dry-run"}, &bytes.Buffer{}); code != 0 || err != nil {
		t.Fatalf("dry-run: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contract, evidence}, &bytes.Buffer{}); code != 1 || err != nil {
		t.Fatalf("check: code=%d err=%v, want FAIL", code, err)
	}
}

func TestExtremaReservedNamesReportOriginalLine(t *testing.T) {
	for _, section := range []string{"facts", "predicates"} {
		for _, name := range []string{"min", "max", "abs"} {
			value := "'true'"
			if section == "facts" {
				value = "{from: input, path: value}"
			}
			content := fmt.Sprintf("spec: tract/0.1\nscope: work\n%s:\n  %s: %s\ninvariants:\n  - id: check\n    requires: [input]\n", section, name, value)
			path := writeFile(t, t.TempDir(), "contract.yaml", content)
			code, err := Run([]string{"check", path, "--dry-run"}, &bytes.Buffer{})
			if code != 3 || err == nil || !strings.Contains(err.Error(), "line 4:") || !strings.Contains(err.Error(), name) {
				t.Errorf("%s %s: code=%d err=%v", section, name, code, err)
			}
		}
	}
}
