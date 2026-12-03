package smoke_test

import (
	"testing"

	tract "github.com/xiaocang/tract/examples/emitters/go"
)

func TestRecordsEvidence(t *testing.T) {
	tract.Scope("emitter.smoke", func(emit tract.Emit) {
		emit("emitter.done", map[string]any{"ok": true})
		emit("emitter.empty", map[string]any{})
	})
}
