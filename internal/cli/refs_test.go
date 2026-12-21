package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRefsReportsResolvedBehaviorTargets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("contracts/shared.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: response\n    description: The system MUST respond.\n")
	write("shared/common.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: settled\n    description: The job MUST settle.\n")
	contract := write("contracts/job.tract.yaml", `spec: tract/0.1
scope: job
behavior_ref:
  - shared.yaml#response
  - ../shared/common.yaml#settled
invariants:
  - id: done
    requires: [job.done]
`)

	var output bytes.Buffer
	code, err := Run([]string{"refs", contract}, &output)
	if code != 0 || err != nil {
		t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
	}
	var document refsDocument
	if err := json.Unmarshal(output.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if document.Schema != "tract-refs/0.1" || len(document.References) != 2 {
		t.Fatalf("unexpected document: %+v", document)
	}
	if got, want := document.References[0].Path, filepath.Join(dir, "contracts", "shared.yaml"); got != want {
		t.Fatalf("first path=%q want %q", got, want)
	}
	if got, want := document.References[0].Rule, "response"; got != want {
		t.Fatalf("first rule=%q want %q", got, want)
	}
	// A contracts-relative path outside the contract directory resolves there.
	if got, want := document.References[1].Path, filepath.Join(dir, "shared", "common.yaml"); got != want {
		t.Fatalf("second path=%q want %q", got, want)
	}
	if got, want := document.References[1].Contract, contract; got != want {
		t.Fatalf("second contract=%q want %q", got, want)
	}
}

func TestRefsHonoursYAMLMergeKeys(t *testing.T) {
	dir := t.TempDir()
	contract := filepath.Join(dir, "merged.tract.yaml")
	contents := `spec: tract/0.1
scope: job
base: &base
  behavior_ref:
    - shared.yaml#response
<<: *base
`
	if err := os.WriteFile(contract, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"refs", contract}, &output)
	if code != 0 || err != nil {
		t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
	}
	var document refsDocument
	if err := json.Unmarshal(output.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.References) != 1 || document.References[0].Raw != "shared.yaml#response" {
		t.Fatalf("merged behavior_ref not reported: %+v", document)
	}
}

func TestRefsWithoutBehaviorRefIsAnEmptyList(t *testing.T) {
	dir := t.TempDir()
	contract := filepath.Join(dir, "plain.tract.yaml")
	if err := os.WriteFile(contract, []byte("spec: tract/0.1\nscope: job\ninvariants:\n  - id: done\n    requires: [job.done]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := Run([]string{"refs", contract}, &output)
	if code != 0 || err != nil {
		t.Fatalf("code=%d err=%v output=%s", code, err, output.String())
	}
	if got := output.String(); !bytes.Contains([]byte(got), []byte(`"references": []`)) {
		t.Fatalf("references should be an empty list, got %s", got)
	}
}

func TestRefsRejectsMissingArgumentsAndBrokenReferences(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.tract.yaml")
	if err := os.WriteFile(broken, []byte("spec: tract/0.1\nscope: job\nbehavior_ref:\n  - '#rule'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"refs"}, {"refs", broken}, {"refs", filepath.Join(dir, "missing.tract.yaml")}} {
		var output bytes.Buffer
		if code, err := Run(args, &output); code != 3 || err == nil || output.Len() != 0 {
			t.Fatalf("args=%v code=%d err=%v output=%s", args, code, err, output.String())
		}
	}
}
