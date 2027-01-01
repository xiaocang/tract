package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceAssertionsRejectMisattributedEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "evidence.jsonl")
	pairs := []struct{ name, function string }{
		{"tck03.start", "main.start"},
		{"tck03.nested", "main.nested"},
		{"tck03.async_done", "main.asyncDone"},
		{"tck03.done", "main.finish"},
	}
	write := func(wrong bool) {
		t.Helper()
		var output strings.Builder
		for _, p := range pairs {
			function := p.function
			if wrong {
				function = "main.main"
			}
			record := map[string]any{"type": "event", "kind": "emit", "name": p.name, "src": map[string]string{"file": "conformance/emitter/drivers/go/main.go", "func": function}}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			output.Write(data)
			output.WriteByte('\n')
		}
		if err := os.WriteFile(path, []byte(output.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(false)
	if err := verifySourceRecords(path); err != nil {
		t.Fatal(err)
	}
	write(true)
	if err := verifySourceRecords(path); err == nil {
		t.Fatal("accepted incorrect function names")
	}
}
