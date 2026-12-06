package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// The pattern examples are quoted in docs/patterns.md, so the outputs there are
// checked here. A change to the message wording is fine; a change to the verdict
// is not, because the doc explains the verdict.
func TestPatternExamplesMatchTheDocumentedVerdicts(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "patterns")
	cases := []struct {
		name    string
		dir     string
		args    []string
		code    int
		outputs []string
	}{
		{
			name:    "preserve reports the changed field",
			args:    []string{"check", "settings.tract.yaml", "settings.jsonl"},
			code:    1,
			outputs: []string{`field "threshold" changed between "settings.before" and "settings.after" (5 -> 9)`},
		},
		{
			name:    "preserve without the second event is insufficient",
			args:    []string{"check", "settings.tract.yaml", "settings-missing.jsonl"},
			code:    2,
			outputs: []string{`"settings.after" did not occur, preservation is unprovable`},
		},
		{
			name:    "split events fail through assert",
			args:    []string{"check", "split.tract.yaml", "split.jsonl"},
			code:    1,
			outputs: []string{"PASS enabled_preserved", `assert "threshold_before == threshold_after" evaluated to false`},
		},
		{
			name:    "split events without one field are insufficient",
			args:    []string{"check", "split.tract.yaml", "split-missing.jsonl"},
			code:    2,
			outputs: []string{`assert "threshold_before == threshold_after" could not be evaluated`},
		},
		{
			name:    "sampled measurements inside the bound pass",
			dir:     "sampled-measurements",
			args:    []string{"check", "jitter.tract.yaml", "frames-ok.jsonl"},
			code:    0,
			outputs: []string{"PASS height_jitter_within_2px"},
		},
		{
			name:    "a shrinking frame fails the two-sided bound",
			dir:     "sampled-measurements",
			args:    []string{"check", "jitter.tract.yaml", "frames-shrank.jsonl"},
			code:    1,
			outputs: []string{"FAIL height_jitter_within_2px", "evaluated to false"},
		},
		{
			name:    "no samples is insufficient, not zero",
			dir:     "sampled-measurements",
			args:    []string{"check", "jitter.tract.yaml", "frames-no-samples.jsonl"},
			code:    2,
			outputs: []string{"INSUF height_jitter_within_2px", "could not be evaluated"},
		},
		{
			name:    "a sample without the measured field is insufficient",
			dir:     "sampled-measurements",
			args:    []string{"check", "jitter.tract.yaml", "frames-missing-field.jsonl"},
			code:    2,
			outputs: []string{"INSUF height_jitter_within_2px", "could not be evaluated"},
		},
		{
			name:    "a one-sided bound passes the same shrinking frames",
			dir:     "sampled-measurements",
			args:    []string{"check", "max-only.tract.yaml", "frames-shrank.jsonl"},
			code:    0,
			outputs: []string{"PASS height_growth_within_2px"},
		},
		{
			name:    "a zero-parameter macro checks another contract's events",
			args:    []string{"check", "order-macro.tract.yaml", "error.jsonl", "--dialect-dir", "local"},
			code:    1,
			outputs: []string{`FAIL order_is_quiet: scope s: forbidden event "settings.after.error" present`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(root, "preserve-vs-split")
			if strings.Contains(tc.args[1], "macro") {
				dir = filepath.Join(root, "dialect-granularity")
			}
			if tc.dir != "" {
				dir = filepath.Join(root, tc.dir)
			}
			args := append([]string(nil), tc.args...)
			args[1] = filepath.Join(dir, args[1])
			args[2] = filepath.Join(dir, args[2])
			for i, arg := range args {
				if arg == "local" {
					args[i] = filepath.Join(dir, "local")
				}
			}
			var output bytes.Buffer
			code, err := Run(args, &output)
			if code != tc.code {
				t.Fatalf("want exit %d, got %d (err=%v, output=%q)", tc.code, code, err, output.String())
			}
			for _, want := range tc.outputs {
				if !strings.Contains(output.String(), want) {
					t.Fatalf("output does not contain %q: %q", want, output.String())
				}
			}
		})
	}
}
