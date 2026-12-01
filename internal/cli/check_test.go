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

const sugarContract = `spec: tract/0.1
scope: order.flow
dialect: e2e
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

func TestCheckValidatesDialectWithoutSVG(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence}, &output)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v out=%s", code, err, output.String())
	}
	if !strings.Contains(output.String(), "PASS open_before_pay") {
		t.Fatalf("desugared sugar did not run: %s", output.String())
	}

	// A typo inside the sugar block must fail even without --svg.
	bad := writeFile(t, dir, "bad.yaml", strings.Replace(sugarContract, "next_step: pay.submit", "next_step: pay.submit\n      typo: 1", 1))
	if code, err := Run([]string{"check", bad, evidence}, io.Discard); err == nil || code != 3 {
		t.Fatalf("bad sugar: code=%d err=%v", code, err)
	}

	// An unknown dialect is a contract error.
	unknown := writeFile(t, dir, "unknown.yaml", strings.Replace(sugarContract, "dialect: e2e", "dialect: nope", 1))
	if code, err := Run([]string{"check", unknown, evidence}, io.Discard); err == nil || code != 3 {
		t.Fatalf("unknown dialect: code=%d err=%v", code, err)
	}

	// Anchors without a dialect is a contract error.
	anchorsOnly := writeFile(t, dir, "anchors.yaml", "spec: tract/0.1\nscope: order.flow\nanchors:\n  a: 'b.go::f'\ninvariants:\n  - id: a\n    requires: [cart.open]\n")
	if code, err := Run([]string{"check", anchorsOnly, evidence}, io.Discard); err == nil || code != 3 {
		t.Fatalf("anchors without dialect: code=%d err=%v", code, err)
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
	contract := writeFile(t, dir, "c.yaml", sugarContract)
	evidence := writeFile(t, dir, "e.jsonl", serviceEvidence)
	if code, err := Run([]string{"check", contract, evidence, "--svg", evidence}, io.Discard); err == nil || code != 3 {
		t.Fatalf("evidence overwritten: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contract, evidence, "--svg", contract}, io.Discard); err == nil || code != 3 {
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
{"type":"event","id":"pay","parent_id":"s","data":{"seq":99},"trace_id":"t","scope_id":"s","seq":3,"name":"pay.submit","kind":"emit","unknown":"kept"}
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
		Scopes []struct {
			Events []struct {
				JSON string          `json:"json"`
				Seq  string          `json:"seq"`
				Src  *checker.Source `json:"src"`
			} `json:"events"`
		} `json:"scopes"`
	} `json:"files"`
}

func readSVGModel(t *testing.T, path string) svgModel {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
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
	contract := filepath.Join(root, "source.tract.yaml")
	evidence := filepath.Join(root, "source.jsonl")
	if code, err := Run([]string{"check", contract, evidence, "--svg", output}, io.Discard); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	model := readSVGModel(t, output)
	if len(model.Files) != 1 || len(model.Files[0].Scopes) != 2 {
		t.Fatalf("scopes=%d", len(model.Files[0].Scopes))
	}
	want := map[string]string{
		"native_pay":   "svc/pay.go",   // native src wins
		"anchored_pay": "svc/pay.go",   // anchor fills the missing src
		"anchored":     "svc/order.go", // anchor fills a scope root
	}
	for _, scope := range model.Files[0].Scopes {
		for _, event := range scope.Events {
			if event.Src == nil {
				continue
			}
			var record struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal([]byte(event.JSON), &record); err != nil {
				t.Fatal(err)
			}
			if file, ok := want[record.ID]; ok && event.Src.File != file {
				t.Fatalf("%s src file = %q, want %q", record.ID, event.Src.File, file)
			}
			if record.ID == "anchored_pay" && (event.Src.Func != "(*Pay).Submit" || event.Src.Line == nil || *event.Src.Line != 84) {
				t.Fatalf("anchored pay src = %+v", event.Src)
			}
		}
	}
}
