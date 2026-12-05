package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// hygieneEvidence builds a PASSing evidence file whose emit carries the given
// src object body (already JSON), so each case states only what it varies.
func hygieneEvidence(srcJSON string) string {
	src := ""
	if srcJSON != "" {
		src = `,"src":` + srcJSON
	}
	return `{"type":"meta","spec":"tract-evidence/0.1","run_id":"pass","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"done","trace_id":"t","scope_id":"s","seq":2,"name":"work.done","kind":"emit"` + src + `}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`
}

// Every message for a missing source field has to stay distinguishable from the
// others: a reviewer or a CI control greps for one of them, and a message that is
// a prefix of another answers for both.
func TestHygieneMissingSourceMessagesAreDistinguishable(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"file", `{"func":"run","line":3}`, "emit event is missing src.file"},
		{"func", `{"file":"dotnet/a.cs","line":3}`, "emit event is missing src.func"},
		{"both", `{"line":3}`, "emit event is missing both src.file and src.func"},
	}
	messages := make([]string, 0, len(cases))
	for _, tc := range cases {
		code, err, output := runCheckWithHygiene(t, hygieneEvidence(tc.src), "strict")
		if code != 3 || err == nil {
			t.Fatalf("%s: expected a hygiene failure, got %d, %v", tc.name, code, err)
		}
		if !strings.Contains(output, tc.want) {
			t.Fatalf("%s: missing %q in %q", tc.name, tc.want, output)
		}
		messages = append(messages, tc.want)
	}
	for i, a := range messages {
		for j, b := range messages {
			if i != j && strings.Contains(a, b) {
				t.Fatalf("%q is a prefix of %q, so a caller cannot tell them apart", b, a)
			}
		}
	}
}

func runCheckWithHygiene(t *testing.T, evidenceJSON, mode string) (int, error, string) {
	t.Helper()
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	evidence := writeFile(t, dir, "e.jsonl", evidenceJSON)
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--src-hygiene", mode}, &output)
	return code, err, output.String()
}

func TestSrcHygieneRejectsNonPortablePaths(t *testing.T) {
	for _, path := range []string{
		`C:\repo\a.cs`,
		`C:/repo/a.cs`,
		`/home/runner/a.go`,
		`//server/share/a.cs`,
		`dotnet\src\a.cs`,
		`../outside.go`,
		`a/../b.go`,
	} {
		for _, mode := range []string{"portable", "strict"} {
			t.Run(mode+" "+path, func(t *testing.T) {
				code, err, output := runCheckWithHygiene(t, hygieneEvidence(`{"file":`+quoteJSON(path)+`,"func":"f"}`), mode)
				if err == nil || code != 3 {
					t.Fatalf("want exit 3, got code=%d err=%v output=%q", code, err, output)
				}
				if !strings.Contains(output, "evidence hygiene error in") {
					t.Fatalf("output does not identify the file: %q", output)
				}
				if !strings.Contains(output, `line 3`) {
					t.Fatalf("output does not carry the JSONL line: %q", output)
				}
				if strings.Contains(output, "PASS") {
					t.Fatalf("a rejected file must not print a verdict: %q", output)
				}
			})
		}
	}
}

func TestSrcHygieneAcceptsPortablePaths(t *testing.T) {
	for _, path := range []string{
		"dotnet/tests/SettingsTests.cs",
		"internal/cli/cli.go",
		"main.go",
	} {
		for _, mode := range []string{"portable", "strict"} {
			t.Run(mode+" "+path, func(t *testing.T) {
				code, err, output := runCheckWithHygiene(t, hygieneEvidence(`{"file":`+quoteJSON(path)+`,"func":"f"}`), mode)
				if err != nil || code != 0 {
					t.Fatalf("want exit 0, got code=%d err=%v output=%q", code, err, output)
				}
			})
		}
	}
}

func TestSrcHygieneMissingSourceBoundary(t *testing.T) {
	for _, tc := range []struct {
		name     string
		src      string
		portable int
		strict   int
	}{
		{"no src at all", "", 0, 3},
		{"empty file", `{"file":"","func":"f"}`, 0, 3},
		{"missing func", `{"file":"main.go"}`, 0, 3},
		{"file and func", `{"file":"main.go","func":"f"}`, 0, 0},
		{"line zero allowed", `{"file":"main.go","func":"f","line":0}`, 0, 0},
		{"line omitted allowed", `{"file":"main.go","func":"f"}`, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, err, output := runCheckWithHygiene(t, hygieneEvidence(tc.src), "portable")
			if code != tc.portable || (err != nil) != (tc.portable != 0) {
				t.Fatalf("portable: want %d, got code=%d err=%v output=%q", tc.portable, code, err, output)
			}
			code, err, output = runCheckWithHygiene(t, hygieneEvidence(tc.src), "strict")
			if code != tc.strict || (err != nil) != (tc.strict != 0) {
				t.Fatalf("strict: want %d, got code=%d err=%v output=%q", tc.strict, code, err, output)
			}
		})
	}
}

func TestSrcHygieneOnlyDemandsSourceFromEmits(t *testing.T) {
	evidence := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"pass","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"work","kind":"scope"}
{"type":"event","id":"p","trace_id":"t","scope_id":"s","seq":2,"name":"child","kind":"spawn"}
{"type":"event","id":"done","trace_id":"t","scope_id":"s","seq":3,"name":"work.done","kind":"emit","src":{"file":"main.go","func":"f"}}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`
	code, err, output := runCheckWithHygiene(t, evidence, "strict")
	if err != nil || code != 0 {
		t.Fatalf("scope and spawn records carry no call site by design, got code=%d err=%v output=%q", code, err, output)
	}
}

func TestSrcHygieneOffChecksNothing(t *testing.T) {
	code, err, output := runCheckWithHygiene(t, hygieneEvidence(`{"file":"/home/runner/a.go","func":"f"}`), "off")
	if err != nil || code != 0 {
		t.Fatalf("off must behave exactly as before, got code=%d err=%v output=%q", code, err, output)
	}
}

func TestSrcHygieneFailureLeavesNoGraph(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	evidence := writeFile(t, dir, "e.jsonl", hygieneEvidence(`{"file":"/abs/a.go","func":"f"}`))
	svg := dir + "/report.svg"
	var output bytes.Buffer
	code, err := Run([]string{"check", contract, evidence, "--src-hygiene", "strict", "--svg", svg}, &output)
	if err == nil || code != 3 {
		t.Fatalf("want exit 3, got code=%d err=%v", code, err)
	}
	if _, statErr := os.Stat(svg); statErr == nil {
		t.Fatalf("a failed hygiene check must not write %s", svg)
	}
}

func TestSrcHygieneGraphCommandRejectsToo(t *testing.T) {
	dir := t.TempDir()
	evidence := writeFile(t, dir, "e.jsonl", hygieneEvidence(`{"file":"C:\\repo\\a.cs","func":"f"}`))
	svg := dir + "/report.svg"
	var output bytes.Buffer
	code, err := Run([]string{"graph", evidence, "-o", svg, "--src-hygiene", "portable"}, &output)
	if err == nil || code != 3 {
		t.Fatalf("want exit 3, got code=%d err=%v output=%q", code, err, output)
	}
	if _, statErr := os.Stat(svg); statErr == nil {
		t.Fatalf("graph must not write the SVG after a hygiene failure")
	}
}

func TestSrcHygieneFlagParsing(t *testing.T) {
	for _, args := range [][]string{
		{"c.yaml", "e.jsonl", "--src-hygiene", "strict"},
		{"c.yaml", "e.jsonl", "--src-hygiene=portable"},
		{"--src-hygiene", "strict", "c.yaml", "e.jsonl"},
	} {
		options, err := parseCheckArgs(args)
		if err != nil {
			t.Fatalf("parseCheckArgs(%v): %v", args, err)
		}
		if options.srcHygiene != srcHygieneStrict && options.srcHygiene != srcHygienePortable {
			t.Fatalf("mode not recorded for %v: %q", args, options.srcHygiene)
		}
	}
	for _, args := range [][]string{
		{"c.yaml", "e.jsonl", "--src-hygiene", "loose"},
		{"c.yaml", "e.jsonl", "--src-hygiene", ""},
		{"c.yaml", "e.jsonl", "--src-hygiene", "strict", "--src-hygiene", "portable"},
	} {
		if _, err := parseCheckArgs(args); err == nil {
			t.Fatalf("parseCheckArgs(%v) should fail", args)
		}
	}
}

func quoteJSON(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func TestHygieneChecksAllInputsBeforeVerdict(t *testing.T) {
	dir := t.TempDir()
	contract := writeFile(t, dir, "c.yaml", jsonContract)
	good := writeFile(t, dir, "good.jsonl", hygieneEvidence(`{"file":"src/main.go","func":"run"}`))
	bad := writeFile(t, dir, "bad.jsonl", hygieneEvidence(`{"file":"/home/private.go","func":"run"}`))
	for _, command := range []string{"check", "check-json", "graph"} {
		t.Run(command, func(t *testing.T) {
			svg := dir + "/" + command + ".svg"
			var args []string
			if command == "check" {
				args = []string{"check", contract, good, bad, "--svg", svg, "--src-hygiene=strict"}
			} else if command == "check-json" {
				args = []string{"check", contract, good, bad, "--format", "json", "--src-hygiene=strict"}
			} else {
				args = []string{"graph", good, bad, "--contract", contract, "-o", svg, "--src-hygiene=strict"}
			}
			var output bytes.Buffer
			code, err := Run(args, &output)
			if code != 3 || err == nil {
				t.Fatalf("expected hygiene error, got %d, %v, %q", code, err, output.String())
			}
			if command == "check-json" {
				// A consumer parses stdout as a JSON document, so diagnostics go to
				// stderr and the failure itself names the gate.
				if output.String() != "" {
					t.Fatalf("JSON mode must keep stdout free of diagnostics: %q", output.String())
				}
				if !strings.Contains(err.Error(), "evidence hygiene") {
					t.Fatalf("failure does not name the hygiene gate: %v", err)
				}
			} else if !strings.Contains(output.String(), "evidence hygiene error") {
				t.Fatalf("output does not identify the file: %q", output.String())
			}
			for _, verdict := range []string{"PASS", "FAIL", "INSUF"} {
				if strings.Contains(output.String(), verdict) {
					t.Fatalf("premature verdict: %q", output.String())
				}
			}
			if _, err := os.Stat(svg); !os.IsNotExist(err) {
				t.Fatalf("unexpected SVG or stat error: %v", err)
			}
		})
	}
}
