package cli

import (
	"bytes"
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
	if strings.Count(string(data), "hello_run") < 3 || !strings.Contains(string(data), "NO CLOSE RECORD") {
		t.Fatal("graph lost separate scopes or missing closure")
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
