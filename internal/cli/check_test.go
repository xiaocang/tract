package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/dialect"
	"github.com/xiaocang/tract/internal/graph"
)

// sugarDialect is a test-only external dialect: the built-in dialects carry no
// one-to-one renames, so sugar is exercised through --dialect-dir.
const sugarDialect = `name: flow
sugar_primitives:
  scenario_order:
    desugar_to: precedes
    params:
      first_step: string
      next_step: string
    template:
      precedes: ["$first_step", "$next_step"]
`

func sugarDialectDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "dialects")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "flow.yaml", sugarDialect)
	return dir
}

const sugarContract = `spec: tract/0.1
scope: order.flow
dialect: flow
invariants:
  - id: open_before_pay
    when: "exists(pay.submit)"
    scenario_order:
      first_step: cart.open
      next_step: pay.submit
`

const serviceEvidence = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit","src":{"file":"web/cart.ts","line":12,"func":"Cart.open"}}
{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`

const plainContract = `spec: tract/0.1
scope: order.flow
invariants:
  - id: has_open
    requires: [cart.open]
`

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseCheckArgsAcceptsFlagsAnywhere(t *testing.T) {
	for _, args := range [][]string{
		{"c.yaml", "e.jsonl", "--svg", "out.svg", "--dialect-dir", "d"},
		{"--svg", "out.svg", "--dialect-dir=d", "c.yaml", "e.jsonl"},
		{"c.yaml", "--dialect-dir", "d", "e.jsonl", "--svg=out.svg"},
		{"c.yaml", "e.jsonl", "e2.jsonl", "--svg", "out.svg"},
	} {
		options, err := parseCheckArgs(args)
		if err != nil {
			t.Fatalf("parseCheckArgs(%v): %v", args, err)
		}
		if options.contractPath != "c.yaml" || options.evidencePath[0] != "e.jsonl" {
			t.Fatalf("parseCheckArgs(%v) = %+v", args, options)
		}
	}
}

func TestParseCheckArgsRejectsBadFlags(t *testing.T) {
	for _, args := range [][]string{
		{"c.yaml", "e.jsonl", "--svg"},
		{"c.yaml", "e.jsonl", "--svg", "--dialect-dir", "d"},
		{"c.yaml", "e.jsonl", "--svg="},
		{"c.yaml", "e.jsonl", "--bogus", "x"},
		{"c.yaml", "e.jsonl", "--svg", "a.svg", "--svg", "b.svg"},
		{"c.yaml", "e.jsonl", "-o", "out.svg"},
		{"c.yaml", "e.jsonl", "--dialect-dir", ""},
	} {
		if _, err := parseCheckArgs(args); err == nil {
			t.Fatalf("parseCheckArgs(%v) accepted a bad command line", args)
		}
	}
}

func TestParseGraphArgs(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantFiles  []string
		wantOutput string
		wantView   graph.View
		wantScopes []string
		wantProof  bool
	}{
		{
			name:       "flags before and interleaved",
			args:       []string{"--view=stack", "a.jsonl", "--scope", "s1", "b.jsonl", "--output=-", "--scope=order.flow", "--contract", "c.yaml", "--dialect-dir=d", "--proof-only"},
			wantFiles:  []string{"a.jsonl", "b.jsonl"},
			wantOutput: "-",
			wantView:   graph.ViewStack,
			wantScopes: []string{"s1", "order.flow"},
			wantProof:  true,
		},
		{
			name:       "defaults and short -o",
			args:       []string{"a.jsonl", "-o", "out.svg"},
			wantFiles:  []string{"a.jsonl"},
			wantOutput: "out.svg",
			wantView:   graph.ViewEvents,
		},
		{
			name:       "literal dash positional filename",
			args:       []string{"-", "-o", "out.svg"},
			wantFiles:  []string{"-"},
			wantOutput: "out.svg",
			wantView:   graph.ViewEvents,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseGraphArgs(tc.args)
			if err != nil {
				t.Fatalf("parseGraphArgs(%v): %v", tc.args, err)
			}
			if len(got.evidencePaths) != len(tc.wantFiles) || got.outputPath != tc.wantOutput || got.view != tc.wantView || got.proofOnly != tc.wantProof {
				t.Fatalf("parseGraphArgs(%v) = %+v", tc.args, got)
			}
			for i, f := range tc.wantFiles {
				if got.evidencePaths[i] != f {
					t.Fatalf("file[%d] = %q, want %q", i, got.evidencePaths[i], f)
				}
			}
			for _, s := range tc.wantScopes {
				if _, ok := got.scopeSelectors[s]; !ok {
					t.Fatalf("missing scope selector %q in %+v", s, got.scopeSelectors)
				}
			}
		})
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing evidence", []string{"-o", "out.svg"}, "at least one evidence file"},
		{"missing output", []string{"a.jsonl"}, "needs -o or --output"},
		{"duplicate output alias", []string{"a.jsonl", "-o", "a.svg", "--output", "b.svg"}, "more than once"},
		{"duplicate view", []string{"a.jsonl", "-o", "a.svg", "--view", "events", "--view=stack"}, "more than once"},
		{"invalid view", []string{"a.jsonl", "-o", "a.svg", "--view", "flame"}, "invalid graph view"},
		{"unknown flag", []string{"a.jsonl", "-o", "a.svg", "--svg", "b.svg"}, "unknown flag"},
		{"missing value", []string{"a.jsonl", "-o"}, "needs a value"},
		{"missing value before next flag", []string{"a.jsonl", "--scope", "-o", "a.svg"}, "needs a value"},
		{"blank value", []string{"a.jsonl", "-o", "   "}, "non-empty value"},
		{"dialect-dir without contract", []string{"a.jsonl", "-o", "a.svg", "--dialect-dir", "d"}, "--dialect-dir requires --contract"},
		{"proof-only without contract", []string{"a.jsonl", "-o", "a.svg", "--proof-only"}, "--proof-only requires --contract"},
		{"proof-only with value", []string{"a.jsonl", "-o", "a.svg", "--contract", "c.yaml", "--proof-only=true"}, "does not take a value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseGraphArgs(tc.args)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseGraphArgs(%v) err=%v, want substring %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestCheckValidatesDialectWithoutSVG(t *testing.T) {
	dir := t.TempDir()
	dd := sugarDialectDir(t)
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--dialect-dir", dd}, &output)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v out=%s", code, err, output.String())
	}
	if !strings.Contains(output.String(), "PASS open_before_pay") {
		t.Fatalf("desugared sugar did not run: %s", output.String())
	}

	// A typo inside the sugar block must fail even without --svg.
	bad := writeFile(t, dir, "bad.yaml", strings.Replace(sugarContract, "next_step: pay.submit", "next_step: pay.submit\n      typo: 1", 1))
	if code, err := Run([]string{"check", bad, evidence, "--dialect-dir", dd}, io.Discard); err == nil || code != 3 {
		t.Fatalf("bad sugar: code=%d err=%v", code, err)
	}

	// An unknown dialect is a contract error.
	unknown := writeFile(t, dir, "unknown.yaml", strings.Replace(sugarContract, "dialect: flow", "dialect: nope", 1))
	if code, err := Run([]string{"check", unknown, evidence, "--dialect-dir", dd}, io.Discard); err == nil || code != 3 {
		t.Fatalf("unknown dialect: code=%d err=%v", code, err)
	}

	// Anchors without a dialect is a contract error, even when the mapping is
	// empty and even when the sugar pass never runs.
	for name, body := range map[string]string{
		"anchors.yaml":       "spec: tract/0.1\nscope: order.flow\nanchors:\n  a: 'b.go::f'\ninvariants:\n  - id: a\n    requires: [cart.open]\n",
		"empty-anchors.yaml": "spec: tract/0.1\nscope: order.flow\nanchors: {}\ninvariants:\n  - id: a\n    requires: [cart.open]\n",
		"null-anchors.yaml":  "spec: tract/0.1\nscope: order.flow\nanchors:\ninvariants:\n  - id: a\n    requires: [cart.open]\n",
	} {
		path := writeFile(t, dir, name, body)
		if code, err := Run([]string{"check", path, evidence}, io.Discard); err == nil || code != 3 {
			t.Fatalf("%s: code=%d err=%v", name, code, err)
		}
	}

	// A multi-document contract must fail even when a dialect triggers the
	// desugar re-encode, which would otherwise drop the second document.
	extra := writeFile(t, dir, "extra.yaml", sugarContract+"---\nscope: other\n")
	if code, err := Run([]string{"check", extra, evidence, "--dialect-dir", dd}, io.Discard); err == nil || code != 3 {
		t.Fatalf("extra document: code=%d err=%v", code, err)
	}
}

func TestCheckUsesExternalDialectDir(t *testing.T) {
	dir := t.TempDir()
	dialects := filepath.Join(dir, "dialects")
	if err := os.MkdirAll(dialects, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dialects, "custom.yaml", `name: custom
sugar_primitives:
  ordered:
    desugar_to: precedes
    params:
      first: string
      second: string
    template:
      precedes: ["$first", "$second"]
`)
	contract := writeFile(t, dir, "c.yaml", "spec: tract/0.1\nscope: order.flow\ndialect: custom\ninvariants:\n  - id: order\n    ordered:\n      first: cart.open\n      second: pay.submit\n")
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", "--dialect-dir", dialects, contract, evidence}, &output)
	if err != nil || code != 0 || !strings.Contains(output.String(), "PASS order") {
		t.Fatalf("code=%d err=%v out=%s", code, err, output.String())
	}
	// Without the directory the dialect is unknown.
	if code, err := Run([]string{"check", contract, evidence}, io.Discard); err == nil || code != 3 {
		t.Fatalf("missing dialect dir: code=%d err=%v", code, err)
	}
}

func TestCheckDoesNotTreatDialectDirAsAnInputFile(t *testing.T) {
	dir := t.TempDir()
	dialects := filepath.Join(dir, "dialects")
	if err := os.MkdirAll(dialects, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dialects, "flow.yaml", sugarDialect)
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	svg := filepath.Join(dir, "out.svg")
	code, err := Run([]string{"check", contract, evidence, "--svg", svg, "--dialect-dir", dialects}, io.Discard)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if _, err := os.Stat(svg); err != nil {
		t.Fatalf("svg not written: %v", err)
	}
}

func TestCheckRejectsOutputOverwritingAnInput(t *testing.T) {
	dir := t.TempDir()
	dd := sugarDialectDir(t)
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	if code, err := Run([]string{"check", contract, evidence, "--svg", evidence, "--dialect-dir", dd}, io.Discard); err == nil || code != 3 {
		t.Fatalf("evidence overwritten: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contract, evidence, "--svg", contract, "--dialect-dir", dd}, io.Discard); err == nil || code != 3 {
		t.Fatalf("contract overwritten: code=%d err=%v", code, err)
	}
}

func TestPlainContractNeedsNoDialect(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", plainContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	if code, err := Run([]string{"check", contract, evidence}, io.Discard); err != nil || code != 0 {
		t.Fatalf("plain contract: code=%d err=%v", code, err)
	}
	// An explicitly requested dialect directory must still be readable.
	if code, err := Run([]string{"check", contract, evidence, "--dialect-dir", filepath.Join(dir, "missing")}, io.Discard); err == nil || code != 3 {
		t.Fatalf("missing dialect dir: code=%d err=%v", code, err)
	}
}

func TestAnchorBackfillIsPerFileAndPartial(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "c.yaml", `spec: tract/0.1
scope: order.flow
dialect: e2e
anchors:
  cart.open: "web/cart.ts::Cart.open:12"
  pay.submit: "web/pay.ts::Pay.submit:84"
invariants:
  - id: has_open
    requires: [cart.open]
`)
	// File one: a partial native src (file only) keeps its own file and gains
	// the missing func/line from the anchor.
	writeFile(t, dir, "one.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"one","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit","src":{"file":"native/cart.ts"}}
{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	// File two: the same scope/event ids with a fully native src (must win).
	writeFile(t, dir, "two.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"two","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit","src":{"file":"native/cart.ts","func":"Native.Open","line":7}}
{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	set, err := dialect.Load("")
	if err != nil {
		t.Fatal(err)
	}
	d, _ := set.Get("e2e")
	contract, err := checker.LoadContract(path)
	if err != nil {
		t.Fatal(err)
	}
	anchors := parseAnchors(contract, d)
	for _, tc := range []struct {
		file string
		want checker.Source
	}{
		{"one.jsonl", checker.Source{File: "native/cart.ts", Func: "Cart.open", Line: ptr(12)}},
		{"two.jsonl", checker.Source{File: "native/cart.ts", Func: "Native.Open", Line: ptr(7)}},
	} {
		evidence, err := checker.LoadEvidence(filepath.Join(dir, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		sources := buildSources(evidence, anchors)
		got := sources[graph.SourceKey{ScopeID: "s", EventID: "open"}]
		if got == nil || got.File != tc.want.File || got.Func != tc.want.Func || got.Line == nil || *got.Line != *tc.want.Line {
			t.Fatalf("%s cart src = %+v, want %+v", tc.file, got, tc.want)
		}
		pay := sources[graph.SourceKey{ScopeID: "s", EventID: "pay"}]
		if pay == nil || pay.Func != "Pay.submit" || pay.Line == nil || *pay.Line != 84 {
			t.Fatalf("%s pay src = %+v", tc.file, pay)
		}
		// Backfill must not touch the parsed events.
		for _, scope := range evidence.Subtrees {
			for _, event := range scope.Events {
				if event.ID == "pay" && event.Src != nil {
					t.Fatal("backfill mutated checker.Event")
				}
			}
		}
	}
}

func TestUnmatchedAnchorDegradesWithoutChangingVerdict(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "c.yaml", `spec: tract/0.1
scope: order.flow
dialect: e2e
anchors:
  cart.open: "not-a-matching-anchor"
invariants:
  - id: has_open
    requires: [cart.open]
`)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	svg := filepath.Join(dir, "out.svg")
	code, err := Run([]string{"check", path, evidence, "--svg", svg}, io.Discard)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	model := readSVGModel(t, svg)
	for _, scope := range model.Files[0].Scopes {
		for _, event := range scope.Events {
			var record checker.Event
			if err := json.Unmarshal([]byte(event.JSON), &record); err != nil {
				t.Fatal(err)
			}
			if record.ID == "pay" && event.Src != nil {
				t.Fatalf("unmatched anchor still produced a source: %+v", event.Src)
			}
			if record.ID == "open" && (event.Src == nil || event.Src.Func != "Cart.open") {
				t.Fatalf("native src lost: %+v", event.Src)
			}
		}
	}
}

func TestCheckSVGKeepsRawJSONAndShowsBackfilledSource(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "c.yaml", `spec: tract/0.1
scope: order.flow
dialect: e2e
anchors:
  pay.submit: "web/pay.ts::Pay.submit:84"
invariants:
  - id: has_open
    requires: [cart.open]
`)
	// The nested data.seq appears before the top-level seq on purpose.
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit"}
{"type":"event","id":"pay","parent_id":"s","data":{"seq":99},"trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit","unknown":"kept","src":{"stack":[{"file":"app/checkout.ts","func":"Checkout.submit","line":21,"note":"keep"}],"stack_truncated":true}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	svg := filepath.Join(dir, "out.svg")
	if code, err := Run([]string{"check", path, evidence, "--svg", svg}, io.Discard); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	model := readSVGModel(t, svg)
	for _, scope := range model.Files[0].Scopes {
		for _, event := range scope.Events {
			var record map[string]any
			if err := json.Unmarshal([]byte(event.JSON), &record); err != nil {
				t.Fatal(err)
			}
			if record["id"] != "pay" {
				continue
			}
			if record["unknown"] != "kept" {
				t.Fatalf("raw JSON lost an unknown field: %s", event.JSON)
			}
			if event.Seq != "3" {
				t.Fatalf("seq = %q, want \"3\"", event.Seq)
			}
			if event.Src == nil || event.Src.Func != "Pay.submit" || event.Src.Line == nil || *event.Src.Line != 84 {
				t.Fatalf("backfilled source = %+v", event.Src)
			}
			if !event.Src.StackTruncated || len(event.Src.Stack) != 1 || event.Src.Stack[0].Func != "Checkout.submit" || event.Src.Stack[0].Line == nil || *event.Src.Stack[0].Line != 21 {
				t.Fatalf("native callers lost during backfill: %+v", event.Src)
			}
			if !strings.Contains(event.JSON, `"note":"keep"`) {
				t.Fatalf("raw JSON lost unknown caller field: %s", event.JSON)
			}
		}
	}
}

func TestGraphModeIgnoresContractsAndDialects(t *testing.T) {
	dir := t.TempDir()
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	svg := filepath.Join(dir, "out.svg")
	if code, err := Run([]string{"graph", evidence, "-o", svg}, io.Discard); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	model := readSVGModel(t, svg)
	found := false
	for _, scope := range model.Files[0].Scopes {
		for _, event := range scope.Events {
			if event.Src != nil && event.Src.Func == "Cart.open" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("pure evidence graph lost the native event.src")
	}
}

// svgModel mirrors the JSON the graph emits; the graph package keeps its own
// types unexported.
type svgModel struct {
	Files []struct {
		Report *checker.Report `json:"report"`
		Scopes []struct {
			ID     string  `json:"id"`
			Close  *string `json:"close"`
			Events []struct {
				JSON  string          `json:"json"`
				Seq   string          `json:"seq"`
				Src   *checker.Source `json:"src"`
				Flags int             `json:"flags"`
			} `json:"events"`
		} `json:"scopes"`
	} `json:"files"`
	Frames []struct {
		Name      string `json:"name"`
		Parent    int    `json:"parent"`
		Synthetic string `json:"synthetic"`
		Refs      []struct {
			Scope  int `json:"scope"`
			Event  int `json:"event"`
			Caller int `json:"caller"`
		} `json:"refs"`
	} `json:"frames"`
}

func readSVGModel(t *testing.T, path string) svgModel {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return readSVGModelBytes(t, data)
}

func readSVGModelBytes(t *testing.T, data []byte) svgModel {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			t.Fatal("graph-data script missing")
		}
		if err != nil {
			t.Fatalf("invalid SVG: %v", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "script" {
			continue
		}
		id := ""
		for _, attr := range start.Attr {
			if attr.Name.Local == "id" {
				id = attr.Value
			}
		}
		if id != "graph-data" {
			continue
		}
		var raw strings.Builder
		for {
			token, err = decoder.Token()
			if err != nil {
				t.Fatal(err)
			}
			if end, ok := token.(xml.EndElement); ok && end.Name.Local == "script" {
				break
			}
			if text, ok := token.(xml.CharData); ok {
				raw.Write([]byte(text))
			}
		}
		var model svgModel
		if err := json.Unmarshal([]byte(raw.String()), &model); err != nil {
			t.Fatalf("decode graph data: %v", err)
		}
		return model
	}
}

func ptr(v int64) *int64 { return &v }

func TestSourceExampleRunsAndRenders(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "source")
	output := filepath.Join(t.TempDir(), "source.svg")
	contract := filepath.Join(root, "anchors.tract.yaml")
	evidence := filepath.Join(root, "anchors.jsonl")
	if code, err := Run([]string{"check", contract, evidence, "--svg", output}, io.Discard); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	model := readSVGModel(t, output)
	if len(model.Files) != 1 || len(model.Files[0].Scopes) != 2 {
		t.Fatalf("scopes=%d", len(model.Files[0].Scopes))
	}
	// Every entry is a distinct case: a fully native src the anchor contradicts,
	// a partial src that only gains the missing line, an empty src filled per
	// field, and a scope root filled entirely by its anchor.
	want := map[string]checker.Source{
		"native_pay":    {File: "svc/native_pay.go", Func: "(*NativePay).Submit", Line: ptr(91)},
		"native_cart":   {File: "svc/native_cart.go", Func: "(*NativeCart).Open", Line: ptr(7)},
		"anchored_cart": {File: "native/cart.go", Func: "Cart.Open", Line: ptr(22)},
		"anchored_pay":  {File: "svc/anchored_pay.go", Func: "(*Pay).SubmitFromAnchor", Line: ptr(84)},
		"anchored":      {File: "svc/order.go", Func: "(*Order).Run", Line: ptr(10)},
	}
	seen := map[string]bool{}
	for _, scope := range model.Files[0].Scopes {
		for _, event := range scope.Events {
			var record struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(event.JSON), &record); err != nil {
				t.Fatal(err)
			}
			expected, ok := want[record.ID]
			if !ok {
				continue
			}
			seen[record.ID] = true
			if event.Src == nil {
				t.Fatalf("%s lost its source: %s", record.ID, event.JSON)
			}
			if event.Src.File != expected.File || event.Src.Func != expected.Func ||
				event.Src.Line == nil || expected.Line == nil || *event.Src.Line != *expected.Line {
				t.Fatalf("%s src = %+v, want %+v", record.ID, *event.Src, expected)
			}
		}
	}
	if len(seen) != len(want) {
		t.Fatalf("checked %d events, want %d: %v", len(seen), len(want), seen)
	}
}

func TestDialectContractExitCodesFailAndInsuf(t *testing.T) {
	dir := t.TempDir()
	dd := sugarDialectDir(t)
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	header := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
`
	closing := `{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`
	// pay.submit happens before cart.open, so the sugar's precedes fails.
	fail := writeFile(t, dir, "fail.jsonl", header+
		`{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"pay.submit","kind":"emit"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"cart.open","kind":"emit"}
`+closing)
	// pay.submit never occurs, so the invariant's when never applies.
	insuf := writeFile(t, dir, "insuf.jsonl", header+
		`{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit"}
`+closing)
	for _, tc := range []struct {
		name     string
		evidence string
		code     int
		want     string
	}{
		{"fail", fail, 1, "FAIL open_before_pay"},
		{"insuf", insuf, 2, "INSUF open_before_pay"},
	} {
		var output bytes.Buffer
		code, err := Run([]string{"check", contract, tc.evidence, "--dialect-dir", dd}, &output)
		if err != nil || code != tc.code {
			t.Fatalf("%s: code=%d err=%v out=%s", tc.name, code, err, output.String())
		}
		if !strings.Contains(output.String(), tc.want) {
			t.Fatalf("%s: output %q lacks %q", tc.name, output.String(), tc.want)
		}
	}
}

func TestLineZeroIsBackfilledFromTheAnchor(t *testing.T) {
	zero := int64(0)
	evidence := &checker.Evidence{Subtrees: []*checker.Subtree{{
		ScopeID: "s",
		Events: []*checker.Event{
			{ID: "open", Name: "cart.open", Src: &checker.Source{File: "native/cart.ts", Func: "Native.Open", Line: &zero}},
		},
	}}}
	line := int64(22)
	anchors := map[string]*checker.Source{"cart.open": {File: "anchor/cart.ts", Func: "Anchor.Open", Line: &line}}
	merged := buildSources(evidence, anchors)[graph.SourceKey{ScopeID: "s", EventID: "open"}]
	if merged == nil || merged.Line == nil || *merged.Line != 22 {
		t.Fatalf("line 0 was not treated as unknown: %+v", merged)
	}
	if merged.File != "native/cart.ts" || merged.Func != "Native.Open" {
		t.Fatalf("anchor overwrote native fields: %+v", merged)
	}
	if *evidence.Subtrees[0].Events[0].Src.Line != 0 {
		t.Fatal("backfill mutated the original event")
	}
}

const jsonContract = `spec: tract/0.1
scope: work
invariants:
  - id: needs_done
    requires: [work.done]
`

const jsonPass = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"pass","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"done","trace_id":"t","scope_id":"s","seq":2,"name":"work.done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`

// No close record: the verdict is INSUF, not FAIL, and the missing scope is
// reported in missing_closure rather than as a violation.
const jsonInsuf = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"insuf","sdk":"test","ts":0}
{"type":"event","id":"u","trace_id":"tu","scope_id":"u","seq":1,"name":"work","kind":"scope"}
`

// One healthy scope, then one that never recorded work.done.
const jsonMixed = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"mixed","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a_done","trace_id":"ta","scope_id":"a","seq":2,"name":"work.done","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`

func TestCheckJSONReport(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	pass := writeFile(t, dir, "pass.jsonl", jsonPass)
	insuf := writeFile(t, dir, "insuf.jsonl", jsonInsuf)

	var output bytes.Buffer
	code, err := Run([]string{"check", contract, pass, insuf, "--format", "json"}, &output)
	if err != nil || code != 2 {
		t.Fatalf("code=%d err=%v out=%s", code, err, output.String())
	}
	var doc checkDocument
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatalf("output is not one JSON document: %v\n%s", err, output.String())
	}
	if doc.Spec != checkSpec || doc.Contract != contract || doc.Code != 2 {
		t.Fatalf("document header = %+v", doc)
	}
	if len(doc.Evidence) != 2 {
		t.Fatalf("%d evidence entries, want 2: %+v", len(doc.Evidence), doc.Evidence)
	}
	first, second := doc.Evidence[0], doc.Evidence[1]
	if first.Path != pass || first.Code != 0 || first.Scope != "work" || first.Scopes != 1 || first.Events != 2 {
		t.Fatalf("first entry = %+v", first)
	}
	if first.MissingClosure == nil || len(first.MissingClosure) != 0 {
		t.Fatalf("missing_closure = %#v, want an empty array", first.MissingClosure)
	}
	if len(first.Rules) != 1 || first.Rules[0].Status != checker.Pass || first.Rules[0].Violations != nil {
		t.Fatalf("first rules = %+v", first.Rules)
	}
	if second.Code != 2 || len(second.MissingClosure) != 1 || second.MissingClosure[0] != "u" {
		t.Fatalf("second entry = %+v", second)
	}
	if len(second.Rules) != 1 || second.Rules[0].Status != checker.Insuf {
		t.Fatalf("second rules = %+v", second.Rules)
	}
	// The human report must not leak into the structured document.
	if strings.Contains(output.String(), "\nmissing_closure: ") {
		t.Fatalf("text report mixed into JSON:\n%s", output.String())
	}
}

func TestCheckJSONNamesTheFailingScope(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	evidence := writeFile(t, dir, "mixed.jsonl", jsonMixed)

	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format=json"}, &output)
	if err != nil || code != 1 {
		t.Fatalf("code=%d err=%v out=%s", code, err, output.String())
	}
	var doc checkDocument
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, output.String())
	}
	verdict := doc.Evidence[0].Rules[0]
	if verdict.Status != checker.Fail || verdict.ScopeID != "b" {
		t.Fatalf("verdict = %+v, want FAIL attributed to scope b", verdict)
	}
	if len(verdict.Violations) != 1 || verdict.Violations[0].ScopeID != "b" || verdict.Violations[0].TraceID != "tb" {
		t.Fatalf("violations = %+v", verdict.Violations)
	}
}

func TestCheckFormatFlagValidation(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	evidence := writeFile(t, dir, "e.jsonl", jsonPass)
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"unknown format", []string{"check", contract, evidence, "--format", "yaml"}},
		{"missing value", []string{"check", contract, evidence, "--format"}},
		{"blank value", []string{"check", contract, evidence, "--format="}},
		{"repeated flag", []string{"check", contract, evidence, "--format", "json", "--format=json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			if code, err := Run(tc.args, &output); err == nil || code != 3 {
				t.Fatalf("code=%d err=%v out=%s, want exit 3", code, err, output.String())
			}
			if output.Len() != 0 {
				t.Fatalf("stdout = %s, want no report on a usage error", output.String())
			}
		})
	}
	// --format text keeps the human report and stays the default.
	for _, args := range [][]string{
		{"check", contract, evidence, "--format", "text"},
		{"check", contract, evidence},
	} {
		var output bytes.Buffer
		if code, err := Run(args, &output); err != nil || code != 0 || !strings.Contains(output.String(), "PASS needs_done") {
			t.Fatalf("args %q: code=%d err=%v out=%s", args, code, err, output.String())
		}
	}
}

// A failed SVG write returns 3, so no document may already claim a verdict on
// stdout: the root code has to be the exit code the process actually returns.
func TestCheckJSONWaitsForSVG(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	evidence := writeFile(t, dir, "e.jsonl", jsonPass)
	unwritable := filepath.Join(contract, "report.svg")

	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format", "json", "--svg", unwritable}, &output)
	if err == nil || code != 3 {
		t.Fatalf("code=%d err=%v, want exit 3", code, err)
	}
	if output.Len() != 0 {
		t.Fatalf("stdout = %s, want no document when the SVG write fails", output.String())
	}

	// With a writable path the document is still emitted and keeps its code.
	var ok bytes.Buffer
	svg := filepath.Join(dir, "report.svg")
	if code, err := Run([]string{"check", contract, evidence, "--format", "json", "--svg", svg}, &ok); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v out=%s", code, err, ok.String())
	}
	var doc checkDocument
	if err := json.Unmarshal(ok.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, ok.String())
	}
	if doc.Code != 0 || len(doc.Evidence) != 1 {
		t.Fatalf("document = %+v", doc)
	}
	if info, err := os.Stat(svg); err != nil || info.Size() == 0 {
		t.Fatalf("svg not written: %v", err)
	}
}

const treeEvidence = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit","src":{"file":"web/cart.ts","line":12,"func":"Cart.open"}}
{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit","src":{"file":"web/pay.ts","line":30,"func":"Pay.submit"},"data":{"amount":12}}
{"type":"event","id":"noise","parent_id":"s","trace_id":"t","scope_id":"s","seq":4,"name":"debug.ping","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`

func TestTreeFormatShowsReferencedPaths(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: order.flow
invariants:
  - id: has_pay
    when: "exists(pay.submit)"
    requires: [pay.submit]
`)
	evidence := writeFile(t, dir, "e.jsonl", treeEvidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format=tree"}, &output)
	if err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	for _, want := range []string{
		"PASS has_pay",
		"order.flow (scope) → pay.submit  Pay.submit · web/pay.ts:30",
		"data: amount=12",
		"refs: has_pay(when+required)",
		"`- ... 2 more event(s)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("tree output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "cart.open") || strings.Contains(out, "debug.ping") {
		t.Fatalf("unreferenced events were not pruned:\n%s", out)
	}
}

func TestTreeFormatKeepsFullTreeWithoutReferences(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: order.flow
invariants:
  - id: skipped
    when: "false"
    requires: [pay.submit]
`)
	evidence := writeFile(t, dir, "e.jsonl", treeEvidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", "--format", "tree", contract, evidence}, &output)
	if err != nil || code != 2 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	for _, want := range []string{"order.flow (scope) → cart.open → pay.submit  Pay.submit · web/pay.ts:30", "→  debug.ping", "uncovered: 1 check(s)", "- skipped  when: false"} {
		if !strings.Contains(out, want) {
			t.Fatalf("tree output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "more event(s)") {
		t.Fatalf("unreferenced scope should keep its whole tree:\n%s", out)
	}
}

func TestTreeFormatScopeStatusIncludesUnevaluable(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: has_done
    requires: [done]
  - id: unknown
    when: "missing.field == 1"
    requires: [done]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"d","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output)
	if err != nil || code != 2 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	if !strings.Contains(out, "`- work (scope) → done  INSUF") {
		t.Fatalf("node status must reduce unreadable checks to INSUF:\n%s", out)
	}
	for _, want := range []string{"PASS has_done", "INSUF unknown", "- unknown  when: missing.field == 1", "reason: scope s: when \"missing.field == 1\" could not be evaluated"} {
		if !strings.Contains(out, want) {
			t.Fatalf("tree output missing %q:\n%s", want, out)
		}
	}
}

func TestTreeFormatCountsPrunedRoots(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: has_done
    requires: [done]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"done","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}
{"type":"event","id":"c1","parent_id":"late","trace_id":"t","scope_id":"s","seq":3,"name":"orphan.first","kind":"emit"}
{"type":"event","id":"late","trace_id":"t","scope_id":"s","seq":4,"name":"late.parent","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	if !strings.Contains(out, "`- ... 2 more event(s)") {
		t.Fatalf("pruned root subtrees were dropped without a count:\n%s", out)
	}
	for _, name := range []string{"orphan.first", "late.parent"} {
		if strings.Contains(out, name) {
			t.Fatalf("pruned root %q was rendered:\n%s", name, out)
		}
	}
}

func TestTreeFormatOmitsUnselectedScopes(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: has_done
    requires: [done]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"done","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
{"type":"event","id":"x","trace_id":"u","scope_id":"x","seq":1,"name":"other.scope","kind":"scope"}
{"type":"event","id":"xo","parent_id":"x","trace_id":"u","scope_id":"x","seq":2,"name":"other.step","kind":"emit"}
{"type":"close","trace_id":"u","scope_id":"x","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	for _, unwanted := range []string{"other.scope", "other.step", "in 2 scopes"} {
		if strings.Contains(out, unwanted) {
			t.Fatalf("unselected scope leaked into the tree (%q):\n%s", unwanted, out)
		}
	}
	if !strings.Contains(out, "work (scope)") {
		t.Fatalf("selected scope missing:\n%s", out)
	}
}

func TestTreeFormatWrapsLongNotes(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: first_long_check_name
    when: "exists(done)"
    requires: [done]
  - id: second_long_check_name
    when: "exists(done)"
    requires: [done]
  - id: third_long_check_name
    when: "exists(done)"
    requires: [done]
  - id: fourth_long_check_name
    when: "exists(done)"
    requires: [done]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"d","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	lines := strings.Split(strings.TrimRight(output.String(), "\n"), "\n")
	for _, line := range lines {
		if len([]rune(line)) > noteWidth {
			t.Fatalf("line exceeds %d columns (%d): %q", noteWidth, len([]rune(line)), line)
		}
	}
	refsLines, continuations := 0, 0
	for i, line := range lines {
		if !strings.Contains(line, "refs: ") {
			continue
		}
		refsLines++
		if i+1 < len(lines) && !strings.Contains(lines[i+1], "refs: ") && strings.Contains(lines[i+1], "(when+required)") {
			continuations++
		}
	}
	if refsLines != 1 || continuations != 1 {
		t.Fatalf("long refs note was not wrapped with a hanging continuation:\n%s", output.String())
	}
}

func TestTreeFormatMergesScopesAndLabelsForks(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
rules:
  - id: ok_path
    when: "work.dialect == true"
    requires: [desugar]
  - id: err_path
    when: "work.dialect == false"
    requires: [desugar]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope","data":{"dialect":true}}
{"type":"event","id":"ad","parent_id":"a","trace_id":"ta","scope_id":"a","seq":2,"name":"desugar","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope","data":{"dialect":false}}
{"type":"event","id":"bd","parent_id":"b","trace_id":"tb","scope_id":"b","seq":2,"name":"desugar","kind":"emit","err":{"message":"boom"}}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	for _, want := range []string{
		"work (scope)  in 2 scopes",
		"|- desugar",
		"`- desugar (err)",
		"branch: ok_path · dialect=true",
		"branch: err_path · dialect=false",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("merged tree missing %q:\n%s", want, out)
		}
	}
}

func TestTreeFormatListsUncoveredChecks(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
rules:
  - id: never_runs
    when: "false"
    requires: [done]
  - id: always_runs
    when: "true"
    requires: [done]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"d","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"done","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output)
	if err != nil || code != 2 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	for _, want := range []string{"PASS always_runs", "uncovered: 1 check(s) never ran in a selected scope", "- never_runs  when: false"} {
		if !strings.Contains(out, want) {
			t.Fatalf("tree output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "- always_runs") {
		t.Fatalf("a check that ran was listed as uncovered:\n%s", out)
	}
}

func TestTreeFormatKeepsStepOrderAcrossScopes(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: r_pub
    when: "exists(publish)"
    requires: [publish]
  - id: r_done
    when: "exists(done)"
    requires: [done]
  - id: r_des
    when: "exists(desugar)"
    requires: [desugar]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a2","parent_id":"a","trace_id":"ta","scope_id":"a","seq":2,"name":"prepare","kind":"emit"}
{"type":"event","id":"a3","parent_id":"a","trace_id":"ta","scope_id":"a","seq":3,"name":"publish","kind":"emit"}
{"type":"event","id":"a4","parent_id":"a","trace_id":"ta","scope_id":"a","seq":4,"name":"done","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b1","parent_id":"b","trace_id":"tb","scope_id":"b","seq":2,"name":"desugar","kind":"emit"}
{"type":"event","id":"b2","parent_id":"b","trace_id":"tb","scope_id":"b","seq":3,"name":"prepare","kind":"emit"}
{"type":"event","id":"b3","parent_id":"b","trace_id":"tb","scope_id":"b","seq":4,"name":"publish","kind":"emit"}
{"type":"event","id":"b4","parent_id":"b","trace_id":"tb","scope_id":"b","seq":5,"name":"done","kind":"emit"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output)
	if err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	// The desugar branch keeps its recorded step order, and desugar is not
	// pushed after the shared tail steps.
	tail := out[strings.Index(out, "desugar"):]
	publish := strings.Index(tail, "publish")
	done := strings.Index(tail, "done")
	if publish < 0 || done < 0 || !(publish < done) {
		t.Fatalf("steps after desugar are out of order (publish=%d done=%d):\n%s", publish, done, out)
	}
}

func TestTreeFormatReportsScopeEndingMidTree(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: has_step
    requires: [step]
  - id: has_more
    requires: [more]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a2","parent_id":"a","trace_id":"ta","scope_id":"a","seq":2,"name":"step","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b2","parent_id":"b","trace_id":"tb","scope_id":"b","seq":2,"name":"step","kind":"emit"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
{"type":"event","id":"c","trace_id":"tc","scope_id":"c","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"c2","parent_id":"c","trace_id":"tc","scope_id":"c","seq":2,"name":"step","kind":"emit"}
{"type":"event","id":"c3","parent_id":"c","trace_id":"tc","scope_id":"c","seq":3,"name":"more","kind":"emit"}
{"type":"close","trace_id":"tc","scope_id":"c","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output)
	if err != nil || code != 1 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	if !strings.Contains(out, "step  FAIL") {
		t.Fatalf("mid-tree node must carry the failing scope's status:\n%s", out)
	}
	for _, scope := range []string{"a", "b"} {
		if !strings.Contains(out, `reason: scope `+scope+`: required event "more" missing`) {
			t.Fatalf("reason of scope %s, which ends mid-tree, was dropped:\n%s", scope, out)
		}
	}
	if strings.Contains(out, "reason: scope c") {
		t.Fatalf("passing scope was reported as failing:\n%s", out)
	}
}

func TestTreeFormatKeepsGuidesWhenNotesWrap(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: first_long_check_name
    requires: [step]
  - id: second_long_check_name
    requires: [step]
  - id: third_long_check_name
    requires: [step]
  - id: fourth_long_check_name
    requires: [step]
  - id: fifth_long_check_name
    requires: [step]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"a2","parent_id":"a","trace_id":"ta","scope_id":"a","seq":2,"name":"step","kind":"emit"}
{"type":"event","id":"a3","parent_id":"a","trace_id":"ta","scope_id":"a","seq":3,"name":"end_a","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"b2","parent_id":"b","trace_id":"tb","scope_id":"b","seq":2,"name":"step","kind":"emit"}
{"type":"event","id":"b3","parent_id":"b","trace_id":"tb","scope_id":"b","seq":3,"name":"end_b","kind":"emit"}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	lines := strings.Split(strings.TrimRight(output.String(), "\n"), "\n")
	wrapped := false
	for i, line := range lines {
		at := strings.Index(line, "refs: ")
		if at < 0 || i+1 >= len(lines) {
			continue
		}
		next := lines[i+1]
		if strings.Contains(next, "refs: ") || len(next) < at {
			continue
		}
		wrapped = true
		if next[:at] != line[:at] {
			t.Fatalf("continuation lost the tree guides:\n%q\n%q", line, next)
		}
	}
	if !wrapped {
		t.Fatalf("refs note did not wrap:\n%s", output.String())
	}
}

func TestTreeFormatOmitsFieldSharedByTwins(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.tract.yaml", `spec: tract/0.1
scope: work
invariants:
  - id: has_desugar
    when: "exists(desugar)"
    requires: [desugar]
  - id: has_other
    when: "exists(other)"
    requires: [other]
`)
	evidence := writeFile(t, dir, "e.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"a","trace_id":"ta","scope_id":"a","seq":1,"name":"work","kind":"scope","data":{"dialect":false}}
{"type":"event","id":"a2","parent_id":"a","trace_id":"ta","scope_id":"a","seq":2,"name":"desugar","kind":"emit"}
{"type":"close","trace_id":"ta","scope_id":"a","complete":true,"pending_async":0}
{"type":"event","id":"b","trace_id":"tb","scope_id":"b","seq":1,"name":"work","kind":"scope","data":{"dialect":false}}
{"type":"event","id":"b2","parent_id":"b","trace_id":"tb","scope_id":"b","seq":2,"name":"desugar","kind":"emit","err":{"message":"boom"}}
{"type":"close","trace_id":"tb","scope_id":"b","complete":true,"pending_async":0}
{"type":"event","id":"c","trace_id":"tc","scope_id":"c","seq":1,"name":"work","kind":"scope","data":{"dialect":true}}
{"type":"event","id":"c3","parent_id":"c","trace_id":"tc","scope_id":"c","seq":3,"name":"other","kind":"emit"}
{"type":"close","trace_id":"tc","scope_id":"c","complete":true,"pending_async":0}
`)
	var output bytes.Buffer
	if code, err := Run([]string{"check", contract, evidence, "--format", "tree"}, &output); err != nil || code != 0 {
		t.Fatalf("check: code=%d err=%v\n%s", code, err, output.String())
	}
	out := output.String()
	if strings.Contains(out, "dialect=false") {
		t.Fatalf("a field both same-named twins share was shown as a branch label:\n%s", out)
	}
	if !strings.Contains(out, "dialect=true") {
		t.Fatalf("the differing branch lost its field label:\n%s", out)
	}
}
