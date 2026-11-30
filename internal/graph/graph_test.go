package graph

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestEscapesEvidence(t *testing.T) {
	event := &checker.Event{ID: "scope", Name: `</title><script>alert(1)</script>`, Kind: "scope"}
	evidence := &checker.Evidence{
		Meta:     &checker.Meta{RunID: `"><script/>`},
		Subtrees: []*checker.Subtree{{ScopeID: "scope", Root: event, Events: []*checker.Event{event}}},
	}
	data, err := Render([]Input{{Path: `a&b`, Evidence: evidence}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "<script") || !strings.Contains(string(data), "&lt;script") {
		t.Fatal("evidence was not escaped")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid SVG: %v", err)
		}
	}
}
