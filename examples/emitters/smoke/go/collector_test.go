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

func TestSwallowedBadPayloadStaysIncomplete(t *testing.T) {
	tract.Scope("emitter.swallowed", func(emit tract.Emit) {
		defer func() { _ = recover() }()
		emit("emitter.bad", map[string]any{"value": make(chan int)})
	})
}
