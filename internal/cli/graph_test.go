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
