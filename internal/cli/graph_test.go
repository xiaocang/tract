package cli

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/graph"
)

func TestGraphAndCheckSVG(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "hello")
	output := filepath.Join(t.TempDir(), "graph.svg")
	files := []string{filepath.Join(root, "pass.jsonl"), filepath.Join(root, "fail.jsonl"), filepath.Join(root, "insuf.jsonl")}
	code, err := Run(append(append([]string{"graph"}, files...), "-o", output), io.Discard)
	if code != 0 || err != nil {
		t.Fatalf("graph: code=%d err=%v", code, err)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid SVG: %v", err)
		}
	}
	if strings.Count(string(data), "hello_run") < 3 || !strings.Contains(string(data), "no close record") {
		t.Fatal("graph lost file summaries or missing closure detail")
	}
	code, err = Run([]string{"check", filepath.Join(root, "hello.tract.yaml"), files[1], "--svg", output}, io.Discard)
	if code != 1 || err != nil {
		t.Fatalf("check: code=%d err=%v", code, err)
	}
	data, err = os.ReadFile(output)
	if err != nil || !strings.Contains(string(data), "FAIL pass_exits_zero") {
		t.Fatalf("missing actual verdict: %v", err)
	}
}

func TestGraphCreatesOutputDirectories(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "hello")
	contract := filepath.Join(root, "hello.tract.yaml")
	evidence := filepath.Join(root, "pass.jsonl")
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		path string
	}{
		{"check", []string{"check", contract, evidence, "--svg"}, filepath.Join(dir, "check", "nested", "report.svg")},
		{"graph", []string{"graph", evidence, "-o"}, filepath.Join(dir, "graph", "nested", "report.svg")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, err := Run(append(tc.args, tc.path), io.Discard); err != nil || code != 0 {
				t.Fatalf("code=%d err=%v", code, err)
			}
			if info, err := os.Stat(tc.path); err != nil || info.Size() == 0 {
				t.Fatalf("output missing or empty: %v", err)
			}
		})
	}
}

func TestGraphRejectsInputAsOutput(t *testing.T) {
	path := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	code, err := Run([]string{"graph", path, "-o", path}, io.Discard)
	if code != 3 || err == nil {
		t.Fatalf("got code=%d err=%v", code, err)
	}
}

func TestCheckRejectsContractAsSVGOutput(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "hello")
	dir := t.TempDir()
	contract := filepath.Join(dir, "hello.tract.yaml")
	original, err := os.ReadFile(filepath.Join(root, "hello.tract.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(contract, original, 0o644); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(root, "pass.jsonl")
	code, err := Run([]string{"check", contract, evidence, "--svg", contract}, io.Discard)
	if code != 3 || err == nil || !strings.Contains(err.Error(), "overwrite") {
		t.Fatalf("contract overwrite not rejected: code=%d err=%v", code, err)
	}
	if data, err := os.ReadFile(contract); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("contract was modified: err=%v", err)
	}
}

func TestCheckAcceptsMultipleEvidenceFiles(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "hello")
	output := filepath.Join(t.TempDir(), "three.svg")
	args := []string{"check", filepath.Join(root, "hello.tract.yaml")}
	for _, name := range []string{"pass.jsonl", "fail.jsonl", "insuf.jsonl"} {
		args = append(args, filepath.Join(root, name))
	}
	var outputText bytes.Buffer
	code, err := Run(append(args, "--svg", output), &outputText)
	if code != 1 || err != nil {
		t.Fatalf("check with three files: code=%d err=%v", code, err)
	}
	for _, want := range []string{"evidence " + args[2], "evidence " + args[3], "evidence " + args[4], "PASS pass_exits_zero", "FAIL pass_exits_zero", "INSUF pass_exits_zero"} {
		if !strings.Contains(outputText.String(), want) {
			t.Fatalf("missing %q in output %q", want, outputText.String())
		}
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, verdict := range []string{`"verdict":"PASS"`, `"verdict":"FAIL"`, `"verdict":"INSUF"`} {
		if !strings.Contains(string(data), verdict) {
			t.Fatalf("missing %s in combined graph", verdict)
		}
	}
}

func TestCheckSVGPreservesReportAndAggregatesScopeVerdicts(t *testing.T) {
	dir := t.TempDir()
	contract := filepath.Join(dir, "contract.yaml")
	evidence := filepath.Join(dir, "evidence.jsonl")
	svg := filepath.Join(dir, "graph.svg")
	if err := os.WriteFile(contract, []byte("spec: tract/0.1\nscope: run\ninvariants:\n  - id: completion\n    requires: [finish]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"meta","spec":"tract-evidence/0.1","run_id":"fixture","sdk":"test","ts":0}`,
		`{"type":"event","id":"p","seq":1,"name":"run","kind":"scope","trace_id":"t","scope_id":"p"}`,
		`{"type":"event","id":"pm","parent_id":"p","seq":2,"name":"mark","kind":"emit","trace_id":"t","scope_id":"p"}`,
		`{"type":"event","id":"pf","parent_id":"pm","seq":3,"name":"finish","kind":"emit","trace_id":"t","scope_id":"p"}`,
		`{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"p"}`,
		`{"type":"event","id":"f","seq":1,"name":"run","kind":"scope","trace_id":"t","scope_id":"f"}`,
		`{"type":"event","id":"fm","parent_id":"f","seq":2,"name":"mark","kind":"emit","trace_id":"t","scope_id":"f"}`,
		`{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"f"}`,
		`{"type":"event","id":"i","seq":1,"name":"run","kind":"scope","trace_id":"t","scope_id":"i"}`,
		`{"type":"event","id":"im","parent_id":"i","seq":2,"name":"mark","kind":"emit","trace_id":"t","scope_id":"i"}`,
		`{"type":"event","id":"other","seq":1,"name":"other","kind":"scope","trace_id":"t","scope_id":"other"}`,
		`{"type":"close","complete":true,"pending_async":0,"trace_id":"t","scope_id":"other"}`,
	}
	if err := os.WriteFile(evidence, []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var plain, withSVG bytes.Buffer
	plainCode, err := Run([]string{"check", contract, evidence}, &plain)
	if err != nil {
		t.Fatal(err)
	}
	svgCode, err := Run([]string{"check", contract, evidence, "--svg", svg}, &withSVG)
	if err != nil {
		t.Fatal(err)
	}
	if plainCode != svgCode || plain.String() != withSVG.String() {
		t.Fatalf("check changed with SVG: codes %d/%d, output %q/%q", plainCode, svgCode, plain.String(), withSVG.String())
	}
	data, err := os.ReadFile(svg)
	if err != nil {
		t.Fatal(err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			t.Fatal("missing graph-data")
		}
		if err != nil {
			t.Fatal(err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "script" {
			continue
		}
		found := false
		for _, attr := range start.Attr {
			if attr.Name.Local == "id" && attr.Value == "graph-data" {
				found = true
			}
		}
		if !found {
			continue
		}
		var raw string
		if err := decoder.DecodeElement(&raw, &start); err != nil {
			t.Fatal(err)
		}
		var model struct {
			Files []struct {
				Scopes []struct {
					Verdict string `json:"verdict"`
				} `json:"scopes"`
			} `json:"files"`
			Frames []struct {
				Name string `json:"name"`
				Refs []struct {
					Scope int `json:"scope"`
				} `json:"refs"`
			} `json:"frames"`
		}
		if err := json.Unmarshal([]byte(raw), &model); err != nil {
			t.Fatal(err)
		}
		if len(model.Files) != 1 || len(model.Files[0].Scopes) != 4 {
			t.Fatalf("files=%+v", model.Files)
		}
		for i, want := range []string{"PASS", "FAIL", "INSUF", ""} {
			if got := model.Files[0].Scopes[i].Verdict; got != want {
				t.Errorf("scope %d verdict=%q want %q", i, got, want)
			}
		}
		var document struct {
			Overviews []struct {
				Files []struct {
					Frames []struct {
						ID   *int `xml:"data-frame,attr"`
						Rect struct {
							Fill string `xml:"fill,attr"`
							Dash string `xml:"stroke-dasharray,attr"`
						} `xml:"rect"`
					} `xml:"g"`
				} `xml:"g"`
			} `xml:"g"`
		}
		if err := xml.Unmarshal(data, &document); err != nil {
			t.Fatal(err)
		}
		for _, group := range document.Overviews {
			for _, file := range group.Files {
				for _, f := range file.Frames {
					if f.ID == nil {
						continue
					}
					name := model.Frames[*f.ID].Name
					if (name == "run" || name == "mark") && (f.Rect.Fill != "#FFDCE0" || f.Rect.Dash == "") {
						t.Fatalf("%s mixed verdict appearance: %+v", name, f.Rect)
					}
					if name == "other" && f.Rect.Fill != "#EAEFF3" {
						t.Fatalf("unrated fill: %s", f.Rect.Fill)
					}
				}
			}
		}
		counts := map[string]int{}
		for _, frame := range model.Frames {
			if frame.Name == "run" || frame.Name == "mark" {
				counts[frame.Name]++
				if len(frame.Refs) != 3 {
					t.Errorf("%s refs=%d", frame.Name, len(frame.Refs))
				}
			}
		}
		if counts["run"] != 1 || counts["mark"] != 1 {
			t.Fatalf("frames=%v", counts)
		}
		return
	}
}

type failWriter struct{ err error }

func (w failWriter) Write([]byte) (int, error) { return 0, w.err }

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) > 1 {
		return len(p) - 1, nil
	}
	return 0, nil
}

func TestGraphStdoutFilteringGuardsAndErrors(t *testing.T) {
	dir := t.TempDir()
	file1Content := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r1","sdk":"test","ts":0}
{"type":"event","id":"skip1","trace_id":"t1","scope_id":"skip1","seq":1,"name":"skip.flow","kind":"scope"}
{"type":"close","trace_id":"t1","scope_id":"skip1","complete":true,"pending_async":0}
`
	file2Content := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r2","sdk":"test","ts":0}
{"type":"event","id":"by_id","trace_id":"t2","scope_id":"by_id","seq":1,"name":"alpha.flow","kind":"scope"}
{"type":"close","trace_id":"t2","scope_id":"by_id","complete":true,"pending_async":0}
{"type":"event","id":"by_name","trace_id":"t3","scope_id":"by_name","seq":1,"name":"beta.flow","kind":"scope"}
{"type":"close","trace_id":"t3","scope_id":"by_name","complete":true,"pending_async":0}
{"type":"close","trace_id":"t4","scope_id":"close_only","complete":true,"pending_async":0}
{"type":"event","id":"omitted","trace_id":"t5","scope_id":"omitted","seq":1,"name":"gamma.flow","kind":"scope"}
{"type":"close","trace_id":"t5","scope_id":"omitted","complete":true,"pending_async":0}
`
	f1 := writeFile(t, dir, "f1.jsonl", file1Content)
	f2 := writeFile(t, dir, "f2.jsonl", file2Content)

	var buf bytes.Buffer
	code, err := Run([]string{
		"graph", f1, f2, "--output=-",
		"--scope", "by_id", "--scope", "beta.flow", "--scope", "close_only", "--scope", "by_id",
	}, &buf)
	if code != 0 || err != nil {
		t.Fatalf("graph stdout: code=%d err=%v", code, err)
	}
	svg := buf.Bytes()
	if !strings.Contains(string(svg), "No scopes match the selection") {
		t.Fatal("expected empty filter message for file 1")
	}
	model := readSVGModelBytes(t, svg)
	if len(model.Files) != 2 || len(model.Files[0].Scopes) != 0 || len(model.Files[1].Scopes) != 3 {
		t.Fatalf("unexpected filtered scopes: file0=%d file1=%d", len(model.Files[0].Scopes), len(model.Files[1].Scopes))
	}
	wantIDs := []string{"by_id", "by_name", "close_only"}
	for i, want := range wantIDs {
		if got := model.Files[1].Scopes[i].ID; got != want {
			t.Errorf("scope[%d].ID = %q, want %q", i, got, want)
		}
		if model.Files[1].Scopes[i].Close == nil {
			t.Errorf("scope[%d] lost close record", i)
		}
	}
	recs, err := graph.EventRecords(svg)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 {
		t.Fatalf("expected 2 event records, got %d", len(recs))
	}
	for _, r := range recs {
		var ev struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(r.JSON), &ev); err != nil {
			t.Fatal(err)
		}
		if r.File != 1 {
			t.Errorf("record %q has File=%d, want 1", ev.ID, r.File)
		}
		if ev.ID == "skip1" || ev.ID == "omitted" {
			t.Errorf("unselected record %q leaked into SVG", ev.ID)
		}
	}

	// Output guard rejects omitted evidence file, hard link to it, and contract file.
	link := filepath.Join(dir, "f1_link.jsonl")
	if err := os.Link(f1, link); err != nil {
		t.Fatal(err)
	}
	contractPath := writeFile(t, dir, "c.yaml", plainContract)
	for _, target := range []string{f1, link, contractPath} {
		args := []string{"graph", f1, f2, "--scope", "by_id", "-o", target}
		if target == contractPath {
			args = append(args, "--contract", contractPath)
		}
		code, err := Run(args, io.Discard)
		if code != 3 || err == nil || !strings.Contains(err.Error(), "overwrite") {
			t.Fatalf("target %s: code=%d err=%v", target, code, err)
		}
	}
	if got, err := os.ReadFile(f1); err != nil || string(got) != file1Content {
		t.Fatalf("f1 modified: err=%v", err)
	}
	if got, err := os.ReadFile(contractPath); err != nil || string(got) != plainContract {
		t.Fatalf("contract modified: err=%v", err)
	}

	// Invalid src.stack element is rejected even when selector omits the file, and in check.
	badEvidence := writeFile(t, dir, "bad.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"bad","sdk":"test","ts":0}
{"type":"event","id":"b","trace_id":"t","scope_id":"b","seq":1,"name":"order.flow","kind":"scope","src":{"stack":[null]}}
{"type":"close","trace_id":"t","scope_id":"b","complete":true,"pending_async":0}
`)
	if code, err := Run([]string{"graph", badEvidence, "--scope", "nonexistent", "--output=-"}, io.Discard); code != 3 || err == nil || !strings.Contains(err.Error(), "src.stack[0]") {
		t.Fatalf("graph invalid stack: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"check", contractPath, badEvidence}, io.Discard); code != 3 || err == nil || !strings.Contains(err.Error(), "src.stack[0]") {
		t.Fatalf("check invalid stack: code=%d err=%v", code, err)
	}

	// Stdout writer errors return exit 3.
	if code, err := Run([]string{"graph", f2, "-o", "-"}, failWriter{err: errors.New("boom")}); code != 3 || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("failWriter: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"graph", f2, "-o", "-"}, shortWriter{}); code != 3 || err == nil || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("shortWriter: code=%d err=%v", code, err)
	}
}

func TestGraphContractModeAnchorsAndProofOnly(t *testing.T) {
	dir := t.TempDir()
	dd := sugarDialectDir(t)
	contract := writeFile(t, dir, "sugar.yaml", sugarContract)
	combined := failEvidence +
		`{"type":"event","id":"other","trace_id":"o","scope_id":"other","seq":1,"name":"other.flow","kind":"scope"}` + "\n" +
		`{"type":"close","trace_id":"o","scope_id":"other","complete":true,"pending_async":0}` + "\n"
	ev := writeFile(t, dir, "combined.jsonl", combined)

	var buf bytes.Buffer
	code, err := Run([]string{"graph", ev, "--contract", contract, "--dialect-dir", dd, "-o", "-"}, &buf)
	if code != 0 || err != nil {
		t.Fatalf("graph contract: code=%d err=%v", code, err)
	}
	model := readSVGModelBytes(t, buf.Bytes())
	if len(model.Files) != 1 || len(model.Files[0].Scopes) != 1 || model.Files[0].Scopes[0].ID != "s" {
		t.Fatalf("expected only order.flow scope: %+v", model.Files)
	}
	rep := model.Files[0].Report
	if rep == nil || rep.Code != 1 || len(rep.Rules) != 1 || rep.Rules[0].ID != "open_before_pay" || rep.Rules[0].Status != checker.Fail {
		t.Fatalf("unexpected report: %+v", rep)
	}

	// Intersecting --scope other with contract scope yields empty selection + INSUF report.
	buf.Reset()
	code, err = Run([]string{"graph", ev, "--contract", contract, "--dialect-dir", dd, "--scope", "other", "-o", "-"}, &buf)
	if code != 0 || err != nil {
		t.Fatalf("graph contract empty intersection: code=%d err=%v", code, err)
	}
	if !strings.Contains(buf.String(), "No scopes match the selection") {
		t.Fatal("missing empty selection message")
	}
	emptyModel := readSVGModelBytes(t, buf.Bytes())
	if emptyModel.Files[0].Report == nil || emptyModel.Files[0].Report.Code != 2 {
		t.Fatalf("expected INSUF report, got %+v", emptyModel.Files[0].Report)
	}

	// --proof-only prunes unrelated events while preserving proving events and lineage ancestors.
	proofEv := writeFile(t, dir, "proof.jsonl", `{"type":"meta","spec":"tract-evidence/0.1","run_id":"p","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"mid","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"step.mid","kind":"emit"}
{"type":"event","id":"open","parent_id":"mid","trace_id":"t","scope_id":"s","seq":3,"name":"cart.open","kind":"emit"}
{"type":"event","id":"noise","parent_id":"s","trace_id":"t","scope_id":"s","seq":4,"name":"step.noise","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`)
	plainPath := writeFile(t, dir, "plain.yaml", plainContract)
	buf.Reset()
	code, err = Run([]string{"graph", proofEv, "--contract", plainPath, "--proof-only", "-o", "-"}, &buf)
	if code != 0 || err != nil {
		t.Fatalf("graph --proof-only: code=%d err=%v", code, err)
	}
	proofRecs, err := graph.EventRecords(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := map[string]bool{}
	for _, r := range proofRecs {
		var ev struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(r.JSON), &ev); err != nil {
			t.Fatal(err)
		}
		gotIDs[ev.ID] = true
	}
	if !gotIDs["s"] || !gotIDs["mid"] || !gotIDs["open"] || gotIDs["noise"] {
		t.Fatalf("unexpected --proof-only events: %+v", gotIDs)
	}

	// Built-in anchor example resolves anchored_pay to (*Pay).SubmitFromAnchor.
	srcRoot := filepath.Join("..", "..", "examples", "source")
	buf.Reset()
	code, err = Run([]string{"graph", filepath.Join(srcRoot, "anchors.jsonl"), "--contract", filepath.Join(srcRoot, "anchors.tract.yaml"), "-o", "-"}, &buf)
	if code != 0 || err != nil {
		t.Fatalf("graph source example: code=%d err=%v", code, err)
	}
	if !strings.Contains(buf.String(), "(*Pay).SubmitFromAnchor") {
		t.Fatal("built-in anchor did not resolve in graph contract mode")
	}

	// Missing external dialect and invalid contract path exit 3.
	if code, err := Run([]string{"graph", ev, "--contract", contract, "-o", "-"}, io.Discard); code != 3 || err == nil {
		t.Fatalf("missing dialect: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"graph", ev, "--contract", filepath.Join(dir, "missing.yaml"), "-o", "-"}, io.Discard); code != 3 || err == nil {
		t.Fatalf("missing contract: code=%d err=%v", code, err)
	}
}
