package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failingBatchWriter struct{}

func (failingBatchWriter) Write([]byte) (int, error) {
	return 0, errors.New("writer failed")
}

func TestBatchCheckReportsWriterFailure(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	pass := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	for _, format := range []string{"text", "json"} {
		code, err := Run([]string{"check", "--contract", contract, "--evidence", pass, "--format", format}, failingBatchWriter{})
		if code != 3 || err == nil || !strings.Contains(err.Error(), "writer failed") {
			t.Errorf("%s: code %d error %v", format, code, err)
		}
	}
}

func TestBatchCheckKeepsFailureAcrossShards(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	pass := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	fail := filepath.Join("..", "..", "examples", "hello", "fail.jsonl")
	for _, paths := range [][]string{{pass, fail}, {fail, pass}} {
		var output bytes.Buffer
		code, err := Run([]string{"check", "--contract", contract, "--evidence", paths[0], "--evidence", paths[1], "--format", "json"}, &output)
		if err != nil || code != 1 {
			t.Fatalf("paths %v: code %d error %v output %s", paths, code, err, output.String())
		}
		var document batchDocument
		if err := json.Unmarshal(output.Bytes(), &document); err != nil {
			t.Fatal(err)
		}
		if document.Code != 1 || len(document.Contracts) != 1 || document.Contracts[0].ScopeAbsent || len(document.Contracts[0].Evidence) != 2 {
			t.Fatalf("unexpected output: %+v", document)
		}
		for _, item := range document.Contracts[0].Evidence {
			if !item.Matched || item.Report == nil {
				t.Fatalf("missing raw report: %+v", item)
			}
		}
	}
}

func TestBatchCheckMissingScopeAndConflictingShard(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	other := filepath.Join("..", "..", "examples", "order-all.jsonl")
	var output bytes.Buffer
	code, err := Run([]string{"check", "--contract", contract, "--evidence", other, "--format", "json"}, &output)
	var document batchDocument
	if err != nil || code != 2 || json.Unmarshal(output.Bytes(), &document) != nil || len(document.Contracts) != 1 || !document.Contracts[0].ScopeAbsent {
		t.Fatalf("missing scope: code %d error %v output %s", code, err, output.String())
	}

	pass := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	raw, err := os.ReadFile(pass)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(t.TempDir(), "another-trace.jsonl")
	if err := os.WriteFile(duplicate, []byte(strings.ReplaceAll(string(raw), "hello_trace", "other_trace")), 0600); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	code, err = Run([]string{"check", "--contract", contract, "--evidence", pass, "--evidence", duplicate}, &output)
	if code != 3 || err == nil || !strings.Contains(err.Error(), "hello_trace") || !strings.Contains(err.Error(), "other_trace") || output.Len() != 0 {
		t.Fatalf("conflicting shard: code %d error %v output %s", code, err, output.String())
	}
}

func TestBatchCheckRejectsDuplicateAndMissingInputs(t *testing.T) {
	contract := filepath.Join("..", "..", "examples", "hello", "hello.tract.yaml")
	pass := filepath.Join("..", "..", "examples", "hello", "pass.jsonl")
	for _, args := range [][]string{
		{"check", "--contract", contract},
		{"check", "--contract", contract, "--evidence", pass, "--evidence", pass},
		{"check", "--contract", contract, "--evidence", pass, "--evidence", "missing.jsonl"},
	} {
		var output bytes.Buffer
		code, err := Run(args, &output)
		if code != 3 || err == nil || output.Len() != 0 {
			t.Fatalf("args %v: code %d error %v output %s", args, code, err, output.String())
		}
	}
}
