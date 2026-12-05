package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/xiaocang/tract/checker"
)

// srcHygieneMode selects how strictly the evidence file is checked before any
// verdict is computed. Hygiene is an input gate, not a verdict: it never runs
// inside checker.Check, it never rewrites PASS into FAIL or INSUF, and it never
// leaves a graph behind.
type srcHygieneMode string

const (
	srcHygieneOff      srcHygieneMode = "off"
	srcHygienePortable srcHygieneMode = "portable"
	srcHygieneStrict   srcHygieneMode = "strict"
)

// parseSrcHygiene maps the --src-hygiene value onto a mode. The empty string is
// off so the flag can be omitted everywhere.
func parseSrcHygiene(value string) (srcHygieneMode, error) {
	switch srcHygieneMode(value) {
	case "", srcHygieneOff:
		return srcHygieneOff, nil
	case srcHygienePortable:
		return srcHygienePortable, nil
	case srcHygieneStrict:
		return srcHygieneStrict, nil
	}
	return "", fmt.Errorf("invalid src-hygiene %q (want portable or strict)", value)
}

// hygieneViolation is one record that breaks the requested hygiene mode.
type hygieneViolation struct {
	Line      int64
	EventID   string
	EventName string
	Reason    string
}

// String renders one violation the way the CLI prints it. The JSONL line comes
// first so an editor or an agent can jump straight to the record.
func (v hygieneViolation) String() string {
	where := fmt.Sprintf("event %q", v.EventID)
	if v.EventName != "" {
		where += fmt.Sprintf(", name %q", v.EventName)
	}
	if v.Line > 0 {
		return fmt.Sprintf("  line %d (%s): %s", v.Line, where, v.Reason)
	}
	return fmt.Sprintf("  (%s): %s", where, v.Reason)
}

// hygieneReportLimit caps how many violations one file prints. A broken path
// convention breaks every record, and 200 identical lines bury the first fix.
const hygieneReportLimit = 20

// validateEvidenceHygiene walks every event once and reports every violation.
//
// lines maps event id to its JSONL line number. The checker keeps line numbers
// for parse errors only, and adding a field to checker.Event would widen a
// public API for a display concern, so the caller indexes the file instead.
func validateEvidenceHygiene(evidence *checker.Evidence, mode srcHygieneMode, lines map[string]int64) []hygieneViolation {
	if evidence == nil || mode == srcHygieneOff {
		return nil
	}
	var out []hygieneViolation
	for _, subtree := range evidence.Subtrees {
		if subtree == nil {
			continue
		}
		for _, event := range subtree.Events {
			if event == nil {
				continue
			}
			reason := eventHygieneReason(event, mode)
			if reason == "" {
				continue
			}
			out = append(out, hygieneViolation{
				Line:      lines[event.ID],
				EventID:   event.ID,
				EventName: event.Name,
				Reason:    reason,
			})
		}
	}
	return out
}

// eventHygieneReason returns why one event breaks the mode, or "" when it does
// not. The two modes are cumulative: strict also applies the portable path rule.
func eventHygieneReason(event *checker.Event, mode srcHygieneMode) string {
	file := ""
	if event.Src != nil {
		file = event.Src.File
	}
	if file != "" {
		if reasons := sourcePathReasons(file); len(reasons) > 0 {
			return fmt.Sprintf("src.file %q %s", file, strings.Join(reasons, " and "))
		}
	}
	if mode != srcHygieneStrict || event.Kind != "emit" {
		return ""
	}
	missingFile := file == ""
	missingFunc := event.Src == nil || event.Src.Func == ""
	switch {
	case missingFile && missingFunc:
		return "emit event is missing both src.file and src.func"
	case missingFile:
		return "emit event is missing src.file"
	case missingFunc:
		return "emit event is missing src.func"
	}
	return ""
}

// sourcePathReasons lists every way a src.file would leak machine-specific
// information. The rules are deliberately string-only: filepath.IsAbs answers
// differently on each platform ("C:/a" is not absolute on Linux, "/home/a" is not
// absolute on Windows), and evidence must be judged the same everywhere.
func sourcePathReasons(file string) []string {
	var reasons []string
	if strings.TrimSpace(file) != file || file == "" {
		reasons = append(reasons, "has surrounding whitespace")
	}
	if strings.ContainsRune(file, '\\') {
		reasons = append(reasons, "contains a backslash")
	}
	switch {
	case strings.HasPrefix(file, "/"):
		reasons = append(reasons, "is an absolute path")
	case isWindowsDrivePath(file):
		reasons = append(reasons, "is a Windows drive path")
	}
	if hasDotSegment(file) {
		reasons = append(reasons, "contains a . or .. segment")
	}
	return reasons
}

func isWindowsDrivePath(file string) bool {
	if len(file) < 2 || file[1] != ':' {
		return false
	}
	first := file[0]
	return (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
}

func hasDotSegment(file string) bool {
	for _, segment := range strings.Split(file, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// evidenceLineIndex maps every event id in one evidence file to its 1-based
// JSONL line. Unreadable or malformed lines are skipped: the checker already
// parsed the same file, so a line it accepted is what matters here.
func evidenceLineIndex(path string) map[string]int64 {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	lines := map[string]int64{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	var number int64
	for scanner.Scan() {
		number++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var record struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil || record.Type != "event" || record.ID == "" {
			continue
		}
		if _, seen := lines[record.ID]; !seen {
			lines[record.ID] = number
		}
	}
	return lines
}

// writeHygieneReport prints every violation of one file, capped, and returns
// how many were reported. The caller turns a non-zero count into exit code 3.
func writeHygieneReport(output io.Writer, path string, violations []hygieneViolation) int {
	if len(violations) == 0 {
		return 0
	}
	fmt.Fprintf(output, "evidence hygiene error in %s:\n", path)
	shown := violations
	if len(shown) > hygieneReportLimit {
		shown = shown[:hygieneReportLimit]
	}
	for _, violation := range shown {
		fmt.Fprintln(output, violation.String())
	}
	if rest := len(violations) - len(shown); rest > 0 {
		fmt.Fprintf(output, "  ... and %d more violation(s)\n", rest)
	}
	return len(violations)
}

// loadHygieneEvidence validates every input before any verdict is computed.
// In the default mode the caller keeps the original streaming behavior.
func loadHygieneEvidence(paths []string, mode srcHygieneMode, output io.Writer, obs *stageObserver) ([]*checker.Evidence, error) {
	if mode == "" || mode == srcHygieneOff {
		return nil, nil
	}
	inputs := make([]*checker.Evidence, 0, len(paths))
	for index, path := range paths {
		evidence, err := checker.LoadEvidence(path)
		obs.stage("tract.evidence.load", map[string]any{"index": index}, err)
		if err != nil {
			return nil, fmt.Errorf("evidence %s: %w", path, err)
		}
		if violations := validateEvidenceHygiene(evidence, mode, evidenceLineIndex(path)); len(violations) > 0 {
			obs.stage("tract.evidence.hygiene", map[string]any{"index": index, "violations": len(violations)}, nil)
			writeHygieneReport(output, path, violations)
			return nil, fmt.Errorf("evidence hygiene: %d violation(s) in %s", len(violations), path)
		}
		inputs = append(inputs, evidence)
	}
	return inputs, nil
}
