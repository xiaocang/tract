package contract

import (
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		ok   bool
	}{
		{"example", "tract: 0.1\nscope: test\nrules:\n  - id: hit\n    when: 'cache.hit == true'\n    requires: [done]\n", true},
		{"empty", "tract: 0.1\nscope: test\n", false},
		{"duplicate", "tract: 0.1\nscope: test\ninvariants:\n  - id: same\n    requires: [a]\n  - id: same\n    forbids: [b]\n", false},
		{"mixed primitives", "tract: 0.1\nscope: test\ninvariants:\n  - id: mixed\n    requires: [a]\n    count: b\n    bound: '== 1'\n", false},
		{"invalid count bound", "tract: 0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: banana\n", false},
		{"invalid id", "tract: 0.1\nscope: test\ninvariants:\n  - id: Upper\n    requires: [a]\n", false},
		{"error action", "tract: 0.1\nscope: test\ninvariants:\n  - id: retry\n    on_error: request\n    requires: [retry]\n", true},
		{"multiple documents", "tract: 0.1\nscope: test\ninvariants:\n  - id: a\n    requires: [a]\n---\nscope: other\n", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Read(strings.NewReader(test.yaml))
			if (err == nil) != test.ok {
				t.Fatalf("Read error = %v, want success %v", err, test.ok)
			}
		})
	}
}
