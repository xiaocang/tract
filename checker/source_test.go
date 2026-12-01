package checker

import (
	"encoding/json"
	"strings"
	"testing"
)

func eventLine(extra string) string {
	return meta + "\n" + `{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"work","kind":"scope"` + extra + "}\n" +
		`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`
}

func TestSourceAcceptsValidShapes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
		want  *Source
	}{
		{name: "missing", extra: "", want: nil},
		{name: "null", extra: `,"src":null`, want: nil},
		{name: "full", extra: `,"src":{"file":"a/b.go","line":84,"func":"(*L).Allow"}`, want: &Source{File: "a/b.go", Line: ptrInt64(84), Func: "(*L).Allow"}},
		{name: "subfields null", extra: `,"src":{"file":null,"line":null,"func":null}`, want: &Source{}},
		{name: "zero line", extra: `,"src":{"file":"a.go","line":0}`, want: &Source{File: "a.go", Line: ptrInt64(0)}},
		{name: "unknown extra fields", extra: `,"src":{"file":"a.go","line":3,"func":"f","column":12,"module":"m"}`, want: &Source{File: "a.go", Line: ptrInt64(3), Func: "f"}},
		{name: "large int64", extra: `,"src":{"line":9223372036854775807}`, want: &Source{Line: ptrInt64(9223372036854775807)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := mustEvidence(t, eventLine(tc.extra))
			got := ev.Subtrees[0].Events[0].Src
			if tc.want == nil {
				if got != nil {
					t.Fatalf("Src = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("Src = nil, want %+v", tc.want)
			}
			if got.File != tc.want.File || got.Func != tc.want.Func {
				t.Fatalf("Src = %+v, want %+v", got, tc.want)
			}
			switch {
			case tc.want.Line == nil && got.Line != nil:
				t.Fatalf("Line = %d, want nil", *got.Line)
			case tc.want.Line != nil && got.Line == nil:
				t.Fatalf("Line = nil, want %d", *tc.want.Line)
			case tc.want.Line != nil && *got.Line != *tc.want.Line:
				t.Fatalf("Line = %d, want %d", *got.Line, *tc.want.Line)
			}
		})
	}
}

func TestSourceRejectsInvalidShapes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"src is a string", `,"src":"a.go"`},
		{"src is a list", `,"src":[1]`},
		{"src is a number", `,"src":7`},
		{"file is a number", `,"src":{"file":7}`},
		{"file is an object", `,"src":{"file":{}}`},
		{"func is a boolean", `,"src":{"func":true}`},
		{"line is a string", `,"src":{"line":"84"}`},
		{"line is a float", `,"src":{"line":84.5}`},
		{"line is an exponent", `,"src":{"line":1e2}`},
		{"line is negative", `,"src":{"line":-1}`},
		{"line overflows int64", `,"src":{"line":9223372036854775808}`},
		{"line is an object", `,"src":{"line":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEvidence(strings.NewReader(eventLine(tc.extra)))
			if err == nil {
				t.Fatalf("parseEvidence accepted %s", tc.extra)
			}
		})
	}
}

func TestHistoricalEvidenceWithoutSrcStillParses(t *testing.T) {
	ev := mustEvidence(t, eventLine(""))
	if ev.Subtrees[0].Events[0].Src != nil {
		t.Fatal("historical evidence gained a src")
	}
}

func TestRawJSONPreservesUnknownFields(t *testing.T) {
	line := `{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"work","kind":"scope","custom":{"nested":true},"src":{"file":"a.go","line":2}}`
	ev := mustEvidence(t, meta+"\n"+line+"\n"+`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0,"note":"kept"}`)
	event := ev.Subtrees[0].Events[0]
	if !strings.Contains(event.RawJSON, `"custom":{"nested":true}`) {
		t.Fatalf("RawJSON lost an unknown field: %s", event.RawJSON)
	}
	var roundTrip map[string]any
	if err := json.Unmarshal([]byte(event.RawJSON), &roundTrip); err != nil {
		t.Fatalf("RawJSON is not valid JSON: %v", err)
	}
	if !strings.Contains(ev.Subtrees[0].Close.RawJSON, `"note":"kept"`) {
		t.Fatalf("close RawJSON lost an unknown field: %s", ev.Subtrees[0].Close.RawJSON)
	}
}

func TestRawJSONKeepsNestedSeqBeforeTopLevelSeq(t *testing.T) {
	line := `{"type":"event","id":"s_1","data":{"seq":99},"trace_id":"t_1","scope_id":"s_1","seq":2,"name":"work","kind":"scope"}`
	ev := mustEvidence(t, meta+"\n"+line+"\n"+`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)
	event := ev.Subtrees[0].Events[0]
	if event.Seq != 2 {
		t.Fatalf("Seq = %d, want 2", event.Seq)
	}
	if !strings.HasPrefix(event.RawJSON, `{"type":"event","id":"s_1","data":{"seq":99}`) {
		t.Fatalf("RawJSON order changed: %s", event.RawJSON)
	}
}

func TestAnchorsRequireDialect(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"anchors without dialect", "spec: tract/0.1\nscope: work\nanchors:\n  work: 'a.go::f:1'\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"empty anchors without dialect", "spec: tract/0.1\nscope: work\nanchors: {}\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"blank anchor", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  work: '  '\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"non-string anchor", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  work: 123\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"boolean anchor", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  work: true\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"non-string dialect", "spec: tract/0.1\nscope: work\ndialect: 123\ninvariants:\n  - id: a\n    requires: [x]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseContract([]byte(tc.yaml)); err == nil {
				t.Fatal("ParseContract accepted invalid anchor metadata")
			}
		})
	}
}

func ptrInt64(v int64) *int64 { return &v }
