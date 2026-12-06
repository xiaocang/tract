package graph

import (
	"testing"

	"github.com/xiaocang/tract/checker"
)

func TestPopulateFrameSources(t *testing.T) {
	line := int64(17)
	files := []graphFile{{Scopes: []graphScope{{Events: []timelineEvent{
		{Src: &checker.Source{Func: "run", File: "src/a.go", Line: &line}},
		{Src: &checker.Source{Func: "run", File: "src/a.go"}},
		{Src: &checker.Source{File: "src/b.go"}},
		{},
	}}}}}
	frames := []graphFrame{{Refs: []frameRefJSON{{Event: 0}, {Event: 1}, {Event: 2}, {Event: 3}, {Event: -1}}}}
	populateFrameSources(frames, files)
	frame := frames[0]
	if len(frame.Sources) != 2 || frame.Sources[0].Func != "run" || frame.Sources[1].File != "src/b.go" {
		t.Fatalf("sources: %+v", frame.Sources)
	}
	for index, want := range []int{1, 1, 2, 0, 0} {
		if frame.Refs[index].Source != want {
			t.Fatalf("ref %d source = %d, want %d", index, frame.Refs[index].Source, want)
		}
	}
	if frame.Refs[0].SourceLine != 17 || frame.Refs[1].SourceLine != 0 {
		t.Fatalf("source lines: %+v", frame.Refs)
	}
}
