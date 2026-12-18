package coverage

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestContractBehaviorReferencesMatchesCoverageMergeAndLinkResolution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require Windows privileges")
	}
	dir := t.TempDir()
	contracts := filepath.Join(dir, "contracts")
	external := filepath.Join(dir, "external")
	if err := os.Mkdir(contracts, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(external, 0700); err != nil {
		t.Fatal(err)
	}
	behavior := filepath.Join(external, "behavior.yaml")
	text := "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: rule\n    description: The system MUST respond.\n"
	if err := os.WriteFile(behavior, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(external, "link.yaml")
	if err := os.Symlink("behavior.yaml", link); err != nil {
		t.Fatal(err)
	}
	contract := filepath.Join(contracts, "contract.yaml")
	content := "defaults: &defaults\n  behavior_ref: ['../external/link.yaml#rule']\n<<: *defaults\n"
	if err := os.WriteFile(contract, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	refs, err := ContractBehaviorReferences(contract)
	if err != nil || len(refs) != 1 {
		t.Fatalf("refs %v: %v", refs, err)
	}
	path, id, err := BehaviorReferencePath(contract, refs[0])
	if err != nil || path != link || id != "rule" {
		t.Fatalf("path %q id %q err %v", path, id, err)
	}
	_, bindings, _, err := LoadBindings([]string{behavior}, []string{contract})
	if err != nil || len(bindings[contract]) != 1 {
		t.Fatalf("bindings %v: %v", bindings, err)
	}
	canonical, err := identity(path)
	if err != nil || bindings[contract][0].File != canonical {
		t.Fatalf("canonical %q bindings %v: %v", canonical, bindings, err)
	}

	// The original lexical path remains available when a root-external link is
	// replaced; the CLI then reports the new target as an excluded reference.
	other := filepath.Join(external, "other.yaml")
	if err := os.WriteFile(other, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.yaml", link); err != nil {
		t.Fatal(err)
	}
	replacement, err := identity(path)
	if err != nil || replacement == canonical {
		t.Fatalf("replacement %q, previous %q: %v", replacement, canonical, err)
	}
	_, bindings, excluded, err := LoadBindings([]string{behavior}, []string{contract})
	if err != nil || len(bindings[contract]) != 0 || len(excluded) != 1 || excluded[0].File != replacement {
		t.Fatalf("replacement bindings %v excluded %v: %v", bindings, excluded, err)
	}

	// An explicit empty list overrides the merged reference for both callers.
	if err := os.WriteFile(contract, []byte(content+"behavior_ref: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	refs, err = ContractBehaviorReferences(contract)
	if err != nil || len(refs) != 0 {
		t.Fatalf("override refs %v: %v", refs, err)
	}
	_, bindings, _, err = LoadBindings([]string{behavior}, []string{contract})
	if err != nil || len(bindings[contract]) != 0 {
		t.Fatalf("override bindings %v: %v", bindings, err)
	}
}

func TestBehaviorReferenceErrorsAndOrdering(t *testing.T) {
	dir := t.TempDir()
	behavior := filepath.Join(dir, "behavior.yaml")
	contract := filepath.Join(dir, "contract.yaml")
	if err := os.WriteFile(behavior, []byte("spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: rule\n    description: The system MUST respond.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := BehaviorReferencePath(contract, "#rule"); err == nil {
		t.Fatal("empty path accepted")
	}
	if _, _, err := BehaviorReferencePath(contract, "behavior.yaml#"); err == nil {
		t.Fatal("empty id accepted")
	}
	// The missing first target must still be diagnosed before an invalid later reference.
	if err := os.WriteFile(contract, []byte("behavior_ref: [missing.yaml#rule, '#rule']\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := LoadBindings([]string{behavior}, []string{contract})
	if err == nil || !strings.Contains(err.Error(), "missing.yaml#rule") {
		t.Fatalf("unexpected error: %v", err)
	}
}
