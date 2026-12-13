package coverage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBindingsUseFileIdentityAndValidateExternalReferences(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := write("first.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: same\n    description: The system MUST respond.\n")
	second := write("second.yaml", "spec: tract-behavior/0.1\nkind: behavior\nrules:\n  - id: same\n    description: The system MUST respond.\n")
	contract := write("contract.yaml", "behavior_ref:\n  - first.yaml#same\n  - ./first.yaml#same\n  - second.yaml#same\n")
	behaviors, bindings, excluded, err := LoadBindings([]string{first}, []string{contract})
	if err != nil {
		t.Fatal(err)
	}
	canonicalSecond, err := identity(second)
	if err != nil {
		t.Fatal(err)
	}
	if len(behaviors) != 1 || len(bindings[contract]) != 1 || len(excluded) != 1 || excluded[0].File != canonicalSecond {
		t.Fatalf("unexpected bindings: %v %v %v", behaviors, bindings, excluded)
	}
	write("contract.yaml", "behavior_ref:\n  - second.yaml#missing\n")
	if _, _, _, err := LoadBindings([]string{first}, []string{contract}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("invalid external reference accepted: %v", err)
	}
}

func TestBindingsRejectInvalidBehavior(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(path, []byte("spec: tract-behavior/0.1\nkind: behavior\nrules: []\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadBindings([]string{path}, nil); err == nil {
		t.Fatal("empty behavior accepted")
	}
}
