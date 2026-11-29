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

func TestTractChecksItsOwnObservedExitCodes(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	binary := filepath.Join(temp, "tract")
	build := exec.Command("go", "build", "-o", binary, "./cmd/tract")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	spec := filepath.Join(root, "examples", "self-check.tract.yaml")
	pass := filepath.Join(root, "examples", "self-check-all.jsonl")
	insuf := filepath.Join(root, "examples", "self-check-pass-only.jsonl")
	broken, err := os.ReadFile(insuf)
	if err != nil {
		t.Fatal(err)
	}
	broken = bytes.Replace(broken, []byte(`"name":"exit.zero"`), []byte(`"name":"exit.one"`), 1)
	fail := filepath.Join(temp, "fail.jsonl")
	if err := os.WriteFile(fail, broken, 0600); err != nil {
		t.Fatal(err)
	}
	var evidence bytes.Buffer
	write := func(record map[string]any) {
		t.Helper()
		if err := json.NewEncoder(&evidence).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	write(map[string]any{"type": "meta", "spec": "tract-evidence/0.1", "run_id": "self-check", "sdk": "go-test/0.1", "ts": 0})
	for index, run := range []struct {
		path   string
		status string
		code   int
	}{
		{pass, "PASS", 0},
		{fail, "FAIL", 1},
		{insuf, "INSUF", 2},
	} {
		command := exec.Command(binary, "check", spec, run.path)
		output, runErr := command.CombinedOutput()
		code := 0
		if runErr != nil {
			exit, ok := runErr.(*exec.ExitError)
			if !ok {
				t.Fatal(runErr)
			}
			code = exit.ExitCode()
		}
		status := "PASS"
		for _, line := range strings.Split(string(output), "\n") {
			if strings.HasPrefix(line, "FAIL ") {
				status = "FAIL"
				break
			}
			if strings.HasPrefix(line, "INSUF ") {
				status = "INSUF"
			}
		}
		if code != run.code || status != run.status {
			t.Fatalf("case %s: exit %d: %s", run.status, code, output)
		}
		scopeID := fmt.Sprintf("scope_%d", index)
		traceID := fmt.Sprintf("trace_%d", index)
		write(map[string]any{"type": "event", "id": scopeID, "scope_id": scopeID, "trace_id": traceID, "seq": 1, "name": "tract.run", "kind": "scope"})
		write(map[string]any{"type": "event", "id": scopeID + "_verdict", "scope_id": scopeID, "trace_id": traceID, "seq": 2, "name": "verdict", "kind": "emit", "data": map[string]any{"status": status}})
		exitName := map[int]string{0: "exit.zero", 1: "exit.one", 2: "exit.two"}[code]
		write(map[string]any{"type": "event", "id": scopeID + "_exit", "scope_id": scopeID, "trace_id": traceID, "seq": 3, "name": exitName, "kind": "emit"})
		write(map[string]any{"type": "close", "scope_id": scopeID, "trace_id": traceID, "complete": true, "pending_async": 0})
	}
	path := filepath.Join(temp, "self-check.jsonl")
	if err := os.WriteFile(path, evidence.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	selfSpec := filepath.Join(root, "examples", "self-check.tract.yaml")
	output, err := exec.Command(binary, "check", selfSpec, path).CombinedOutput()
	if err != nil || strings.Count(string(output), "PASS ") != 3 {
		t.Fatalf("self-check: %v: %s", err, output)
	}
	contradiction := bytes.Replace(evidence.Bytes(), []byte(`"name":"exit.zero"`), []byte(`"name":"exit.one"`), 1)
	if err := os.WriteFile(path, contradiction, 0600); err != nil {
		t.Fatal(err)
	}
	output, err = exec.Command(binary, "check", selfSpec, path).CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || !strings.Contains(string(output), "FAIL pass_exit") {
		t.Fatalf("self-check missed contradictory exit: %v: %s", err, output)
	}
}
