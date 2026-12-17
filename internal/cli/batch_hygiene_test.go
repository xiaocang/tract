package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The child exercises the actual stdout/stderr split without changing global
// process streams in the parent test process.
func TestBatchHygieneChild(t *testing.T) {
	if os.Getenv("TRACT_BATCH_HYGIENE_CHILD") != "1" {
		return
	}
	args := strings.Split(os.Getenv("TRACT_BATCH_HYGIENE_ARGS"), "\x1f")
	code, err := Run(args, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func TestBatchHygiene(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	good := writeFile(t, dir, "good.jsonl", hygieneEvidence(`{"file":"src/main.go","func":"run"}`))
	badPath := writeFile(t, dir, "bad-path.jsonl", hygieneEvidence(`{"file":"/private/main.go","func":"run"}`))
	missing := writeFile(t, dir, "missing.jsonl", hygieneEvidence(""))

	for _, tc := range []struct {
		name, path, mode, format string
		wantCode                 int
		wantDiagnostic           bool
	}{
		{"portable accepts missing src", missing, "portable", "json", 0, false},
		{"strict accepts valid src", good, "strict", "json", 0, false},
		{"portable rejects absolute path", badPath, "portable", "text", 3, true},
		{"strict rejects missing src", missing, "strict", "json", 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"check", "--contract", contract, "--evidence", tc.path, "--format", tc.format, "--src-hygiene=" + tc.mode}
			cmd := exec.Command(os.Args[0], "-test.run=^TestBatchHygieneChild$")
			cmd.Env = append(os.Environ(), "TRACT_BATCH_HYGIENE_CHILD=1", "TRACT_BATCH_HYGIENE_ARGS="+strings.Join(args, "\x1f"))
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if got := cmd.ProcessState.ExitCode(); got != tc.wantCode {
				t.Fatalf("exit %d, error %v, stdout %q, stderr %q", got, err, stdout.String(), stderr.String())
			}
			if tc.wantDiagnostic {
				diagnostic := stdout.String()
				if tc.format == "json" {
					if stdout.Len() != 0 {
						t.Fatalf("JSON stdout polluted: %q", stdout.String())
					}
					diagnostic = stderr.String()
				}
				if !strings.Contains(diagnostic, tc.path) || !strings.Contains(diagnostic, "line 3") {
					t.Fatalf("missing evidence path or line: %q", diagnostic)
				}
			} else if tc.format == "json" && !json.Valid(stdout.Bytes()) {
				t.Fatalf("invalid JSON: %q", stdout.String())
			}
		})
	}
}

func TestBatchHygieneChecksAllEvidenceBeforeEvaluation(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	good := writeFile(t, dir, "good.jsonl", hygieneEvidence(`{"file":"src/main.go","func":"run"}`))
	bad := writeFile(t, dir, "bad.jsonl", hygieneEvidence(`{"file":"/private/main.go","func":"run"}`))
	var output bytes.Buffer
	code, err := Run([]string{"check", "--contract", contract, "--evidence", good, "--evidence", bad, "--src-hygiene", "strict"}, &output)
	if code != 3 || err == nil || !strings.Contains(output.String(), bad) || !strings.Contains(output.String(), "line 3") {
		t.Fatalf("code %d, err %v, output %q", code, err, output.String())
	}
	if strings.Contains(output.String(), "contract ") {
		t.Fatalf("partial report: %q", output.String())
	}

	// All files are loaded before hygiene starts: a later unreadable file is
	// detected without emitting a diagnostic for an earlier invalid file.
	output.Reset()
	code, err = Run([]string{"check", "--contract", contract, "--evidence", bad, "--evidence", filepath.Join(dir, "absent.jsonl"), "--src-hygiene", "strict"}, &output)
	if code != 3 || err == nil || !strings.Contains(err.Error(), "absent.jsonl") || output.Len() != 0 {
		t.Fatalf("code %d, err %v, output %q", code, err, output.String())
	}
}

func TestBatchHygieneRejectsInvalidFlags(t *testing.T) {
	for _, extra := range [][]string{{"--src-hygiene", ""}, {"--src-hygiene", "loose"}, {"--src-hygiene", "strict", "--src-hygiene", "portable"}} {
		args := append([]string{"check", "--contract", "c", "--evidence", "e"}, extra...)
		var output bytes.Buffer
		if code, err := Run(args, &output); code != 3 || err == nil || output.Len() != 0 {
			t.Fatalf("%v: code %d, err %v, output %q", extra, code, err, output.String())
		}
	}
}

func TestBatchHygieneJSONWithSVGHasNoStdoutOrFiles(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	good := writeFile(t, dir, "good.jsonl", hygieneEvidence(`{"file":"src/main.go","func":"run"}`))
	bad := writeFile(t, dir, "bad.jsonl", hygieneEvidence(`{"file":"/private/main.go","func":"run"}`))
	outdir := filepath.Join(dir, "svg")
	args := []string{"check", "--contract", contract, "--evidence", good, "--evidence", bad, "--format", "json", "--src-hygiene", "strict", "--svg-dir", outdir}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBatchHygieneChild$")
	cmd.Env = append(os.Environ(), "TRACT_BATCH_HYGIENE_CHILD=1", "TRACT_BATCH_HYGIENE_ARGS="+strings.Join(args, "\x1f"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_ = cmd.Run()
	if cmd.ProcessState.ExitCode() != 3 || stdout.Len() != 0 || !strings.Contains(stderr.String(), bad) || !strings.Contains(stderr.String(), "line 3") {
		t.Fatalf("exit %d stdout %q stderr %q", cmd.ProcessState.ExitCode(), stdout.String(), stderr.String())
	}
	if _, err := os.Stat(outdir); !os.IsNotExist(err) {
		t.Fatalf("SVG output exists: %v", err)
	}
}
