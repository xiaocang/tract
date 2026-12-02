package checker

import (
	"encoding/json"
	"reflect"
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
		{name: "subfields null", extra: `,"src":{"file":null,"line":null,"func":null,"stack":null,"stack_truncated":null}`, want: &Source{}},
		{name: "zero line", extra: `,"src":{"file":"a.go","line":0}`, want: &Source{File: "a.go", Line: ptrInt64(0)}},
		{name: "unknown extra and case-variant fields", extra: `,"src":{"file":"a.go","line":3,"func":"f","FILE":"ignored","Stack":[1],"column":12,"module":"m"}`, want: &Source{File: "a.go", Line: ptrInt64(3), Func: "f"}},
		{name: "large int64", extra: `,"src":{"line":9223372036854775807}`, want: &Source{Line: ptrInt64(9223372036854775807)}},
		{name: "empty stack and false truncated", extra: `,"src":{"file":"a.go","stack":[],"stack_truncated":false}`, want: &Source{File: "a.go"}},
		{name: "truncated without stack", extra: `,"src":{"stack_truncated":true}`, want: &Source{StackTruncated: true}},
		{
			name:  "ordered callers with partial empty zero and max line",
			extra: `,"src":{"file":"emit.go","func":"Emit","stack":[{"file":"inner.go","line":0,"func":"Inner","extra":"ignored","Line":"ignored"},{},{"line":9223372036854775807,"file":null,"func":"Outer"}],"stack_truncated":true}`,
			want: &Source{
				File: "emit.go",
				Func: "Emit",
				Stack: []StackFrame{
					{File: "inner.go", Line: ptrInt64(0), Func: "Inner"},
					{},
					{Line: ptrInt64(9223372036854775807), Func: "Outer"},
				},
				StackTruncated: true,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := mustEvidence(t, eventLine(tc.extra))
			got := ev.Subtrees[0].Events[0].Src
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Src = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestSourceRejectsInvalidShapes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		extra    string
		wantPath string
	}{
		{"src is a string", `,"src":"a.go"`, `"src"`},
		{"src is a list", `,"src":[1]`, `"src"`},
		{"src is a number", `,"src":7`, `"src"`},
		{"file is a number", `,"src":{"file":7}`, `"src.file"`},
		{"file is an object", `,"src":{"file":{}}`, `"src.file"`},
		{"func is a boolean", `,"src":{"func":true}`, `"src.func"`},
		{"line is a string", `,"src":{"line":"84"}`, `"src.line"`},
		{"line is a float", `,"src":{"line":84.5}`, `"src.line"`},
		{"line is an exponent", `,"src":{"line":1e2}`, `"src.line"`},
		{"line is negative", `,"src":{"line":-1}`, `"src.line"`},
		{"line overflows int64", `,"src":{"line":9223372036854775808}`, `"src.line"`},
		{"line is an object", `,"src":{"line":{}}`, `"src.line"`},
		{"stack is an object", `,"src":{"stack":{}}`, `"src.stack"`},
		{"stack is a string", `,"src":{"stack":"bad"}`, `"src.stack"`},
		{"stack element is null", `,"src":{"stack":[null]}`, `"src.stack[0]"`},
		{"stack element is a number", `,"src":{"stack":[1]}`, `"src.stack[0]"`},
		{"stack frame file is number", `,"src":{"stack":[{"file":7}]}`, `"src.stack[0].file"`},
		{"stack frame func is bool", `,"src":{"stack":[{"func":false}]}`, `"src.stack[0].func"`},
		{"stack frame line is string", `,"src":{"stack":[{"line":"10"}]}`, `"src.stack[0].line"`},
		{"stack frame line is float", `,"src":{"stack":[{"line":1.5}]}`, `"src.stack[0].line"`},
		{"stack frame line is exponent", `,"src":{"stack":[{"line":1e2}]}`, `"src.stack[0].line"`},
		{"stack frame line is negative", `,"src":{"stack":[{"line":-2}]}`, `"src.stack[0].line"`},
		{"stack frame line overflows int64", `,"src":{"stack":[{"line":9223372036854775808}]}`, `"src.stack[0].line"`},
		{"stack_truncated is string", `,"src":{"stack_truncated":"true"}`, `"src.stack_truncated"`},
		{"stack_truncated is number", `,"src":{"stack_truncated":1}`, `"src.stack_truncated"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseEvidence(strings.NewReader(eventLine(tc.extra)))
			if err == nil {
				t.Fatalf("parseEvidence accepted %s", tc.extra)
			}
			if !strings.Contains(err.Error(), tc.wantPath) {
				t.Fatalf("err = %q, want path %s", err.Error(), tc.wantPath)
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
	line := `{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"work","kind":"scope","custom":{"nested":true},"src":{"file":"a.go","line":2,"stack":[{"file":"b.go","func":"Inner","note":"first"},{"file":"c.go","func":"Outer","note":"second"}]}}`
	ev := mustEvidence(t, meta+"\n"+line+"\n"+`{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0,"note":"kept"}`)
	event := ev.Subtrees[0].Events[0]
	if !strings.Contains(event.RawJSON, `"custom":{"nested":true}`) {
		t.Fatalf("RawJSON lost an unknown field: %s", event.RawJSON)
	}
	wantStack := `"stack":[{"file":"b.go","func":"Inner","note":"first"},{"file":"c.go","func":"Outer","note":"second"}]`
	if !strings.Contains(event.RawJSON, wantStack) {
		t.Fatalf("RawJSON lost stack order or unknown frame members: %s", event.RawJSON)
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
