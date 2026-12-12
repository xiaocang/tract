package checker

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The probe is a bypass, so its cost is the only thing to measure: how much does
// recording what was read add to a run. The numbers are reported, not asserted --
// a threshold here would encode today's machine into the test suite.
//
// Every candidate is false on purpose: a match would let any(...) stop after the
// first event and the benchmark would measure nothing.
const probeBenchEvents = 200000

const probeBenchContract = `
spec: tract/0.1
scope: work
invariants:
  - id: scan
    assert: "any(probe, it.data.ok)"
`

func probeBenchEvidence(b *testing.B) string {
	b.Helper()
	p := filepath.Join(b.TempDir(), "big.jsonl")
	f, err := os.Create(p)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	fmt.Fprint(f, `{"type":"meta","spec":"tract-evidence/0.1","run_id":"bench","sdk":"bench/0.1","ts":0}`+"\n")
	fmt.Fprint(f, `{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":0,"name":"work","kind":"scope"}`+"\n")
	for i := 0; i < probeBenchEvents; i++ {
		fmt.Fprintf(f, `{"type":"event","id":"p%d","trace_id":"t","scope_id":"s","seq":%d,"name":"probe","kind":"emit","parent_id":"s","data":{"ok":%v}}`+"\n",
			i, i+1, false)
	}
	fmt.Fprint(f, `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}`+"\n")
	return p
}

func benchRun(b *testing.B, opts Options) {
	b.Helper()
	c, err := ParseContract([]byte(probeBenchContract))
	if err != nil {
		b.Fatal(err)
	}
	ev, err := LoadEvidence(probeBenchEvidence(b))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := CheckWithOptions(c, ev, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkProbeOff(b *testing.B) { benchRun(b, Options{}) }
func BenchmarkProbeOn(b *testing.B)  { benchRun(b, Options{ObserveDeps: true}) }
