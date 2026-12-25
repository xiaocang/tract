package testbacked_test

import (
	"testing"

	tract "github.com/xiaocang/tract/examples/emitters/go"
)

// saveLimit stands in for the application boundary in this example.
func saveLimit(limit any) (response map[string]any, accepted bool) {
	number, ok := limit.(int)
	if !ok {
		return map[string]any{"error": "invalid_limit", "accepted": false}, false
	}
	return map[string]any{"limit": number, "warning": nil, "accepted": true}, true
}

func TestSettingsFixtures(t *testing.T) {
	// The fixture table supplies expectations independently of application
	// output. scenario_coverage lists the IDs from this table.
	fixtures := []struct {
		id       string
		input    any
		expected map[string]any
	}{
		{"accept_limit", 42, map[string]any{"limit": 42, "warning": nil, "accepted": true}},
		{"reject_string", "42", map[string]any{"error": "invalid_limit", "accepted": false}},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.id, func(t *testing.T) {
			tract.Scope("settings.fixture", func(emit tract.Emit) {
				emit("fixture.identity", map[string]any{"id": fixture.id, "input": fixture.input})
				emit("fixture.expected", map[string]any{"response": fixture.expected})

				response, accepted := saveLimit(fixture.input)
				emit("settings.observed", map[string]any{"response": response})
				if accepted {
					emit("settings.accepted", nil)
				} else {
					emit("settings.rejected", nil)
				}
			})
		})
	}
}
