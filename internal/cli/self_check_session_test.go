package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/internal/graph"
)

const lintClean = `spec: tract-behavior/0.1
kind: behavior
domain: orders
rules:
  - id: reject_unknown_item
    description: "When a line item names an unknown SKU, the service MUST reject the order and MUST NOT attempt payment for that order."
`

// lintWarning has no error but trips the missing-condition warning.
const lintWarning = `spec: tract-behavior/0.1
kind: behavior
domain: orders
rules:
  - id: respond_promptly
    description: "The service MUST respond to every request."
`

// lintError names no RFC 2119 keyword, which is an error.
const lintError = `spec: tract-behavior/0.1
kind: behavior
domain: orders
rules:
  - id: respond_promptly
    description: "When a request arrives, the service responds."
`

const lintBroken = "spec: [unterminated\n"

const failEvidence = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"pay","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"pay.submit","kind":"emit"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"cart.open","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`

const insufEvidence = `{"type":"meta","spec":"tract-evidence/0.1","run_id":"flow","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"order.flow","kind":"scope"}
{"type":"event","id":"open","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"cart.open","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`

// fixtures are the contracts and evidence the observed runs are made from.
type fixtures struct {
	root       string
	dir        string
	dialectDir string
	plain      string
	flow       string
	ok         string
	fail       string
	insuf      string
}

func newFixtures(t *testing.T) *fixtures {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	return &fixtures{
		root:       root,
		dir:        dir,
		dialectDir: sugarDialectDir(t),
		plain:      writeFile(t, dir, "plain.yaml", plainContract),
		flow:       writeFile(t, dir, "flow.yaml", sugarContract),
		ok:         writeFile(t, dir, "ok.jsonl", serviceEvidence),
		fail:       writeFile(t, dir, "fail.jsonl", failEvidence),
		insuf:      writeFile(t, dir, "insuf.jsonl", insufEvidence),
	}
}

func (f *fixtures) selfDialectDir() string {
	return filepath.Join(f.root, "examples", "self-check", "dialects")
}

func (f *fixtures) selfContract(name string) string {
	return filepath.Join(f.root, "examples", "self-check", "contracts", name+".tract.yaml")
}

// scenario is one real CLI invocation made under an observer.
type scenario struct {
	name string
	args []string
	code int
}

func runScenarios(t *testing.T, obs *stageObserver, scenarios []scenario) {
	t.Helper()
	for _, sc := range scenarios {
		code, _ := runWithObserver(sc.args, io.Discard, obs)
		if code != sc.code {
			t.Fatalf("scenario %q: exit %d, want %d", sc.name, code, sc.code)
		}
	}
}

func (f *fixtures) checkScenarios(out string) []scenario {
	dd := f.dialectDir
	return []scenario{
		{"plain contract passes", []string{"check", f.plain, f.ok}, 0},
		{"dialect contract passes", []string{"check", f.flow, f.ok, "--dialect-dir", dd}, 0},
		{"two evidence files, one fails, svg", []string{"check", f.flow, f.ok, f.fail, "--svg", filepath.Join(out, "multi.svg"), "--dialect-dir", dd}, 1},
		{"dialect contract is insufficient", []string{"check", f.flow, f.insuf, "--dialect-dir", dd}, 2},
		{"dialect contract passes with svg", []string{"check", f.flow, f.ok, "--svg", filepath.Join(out, "single.svg"), "--dialect-dir", dd}, 0},
		{"unknown dialect fails desugar", []string{"check", f.flow, f.ok}, 3},
		{"svg would overwrite the contract", []string{"check", f.flow, f.ok, "--svg", f.flow, "--dialect-dir", dd}, 3},
		{"bad arguments", []string{"check", f.flow}, 3},
		{"missing evidence file", []string{"check", f.plain, filepath.Join(out, "missing.jsonl")}, 3},
	}
}

func (f *fixtures) graphScenarios(out string) []scenario {
	return []scenario{
		{"graph one file", []string{"graph", f.ok, "-o", filepath.Join(out, "g1.svg")}, 0},
		{"graph two files", []string{"graph", f.ok, f.fail, "-o", filepath.Join(out, "g2.svg")}, 0},
		{"graph scoped stdout", []string{"graph", f.ok, "--scope", "order.flow", "-o", "-"}, 0},
		{"graph would overwrite its input", []string{"graph", f.ok, "-o", f.ok}, 3},
		{"graph bad arguments", []string{"graph", f.ok}, 3},
		{"graph missing evidence", []string{"graph", filepath.Join(out, "missing.jsonl"), "-o", filepath.Join(out, "g3.svg")}, 3},
	}
}

func (f *fixtures) lintScenarios(t *testing.T) []scenario {
	clean := writeFile(t, f.dir, "clean.behavior.yaml", lintClean)
	warn := writeFile(t, f.dir, "warn.behavior.yaml", lintWarning)
	bad := writeFile(t, f.dir, "bad.behavior.yaml", lintError)
	broken := writeFile(t, f.dir, "broken.behavior.yaml", lintBroken)
	return []scenario{
		{"clean", []string{"lint", clean}, 0},
		{"warning, not strict", []string{"lint", warn}, 0},
		{"warning, strict", []string{"lint", "--strict", warn}, 1},
		{"lint error", []string{"lint", bad}, 1},
		{"yaml parse error", []string{"lint", broken}, 3},
		{"lint bad arguments", []string{"lint"}, 3},
	}
}

// session is one observed run of every scenario for one contract.
type session struct {
	f        *fixtures
	obs      *stageObserver
	evidence string
	contract string
}

func baseline(t *testing.T, f *fixtures, kind string) *session {
	t.Helper()
	obs := newStageObserver("self-check-" + kind)
	out := t.TempDir()
	switch kind {
	case "check":
		runScenarios(t, obs, f.checkScenarios(out))
	case "graph":
		runScenarios(t, obs, f.graphScenarios(out))
	case "lint":
		runScenarios(t, obs, f.lintScenarios(t))
	}
	return &session{f: f, obs: obs, contract: map[string]string{"check": "check-pipeline", "graph": "graph-render", "lint": "lint-cli"}[kind]}
}

// write stores the session's evidence in a temp file and returns its path.
func (s *session) write(t *testing.T, name string) string {
	t.Helper()
	data, err := s.obs.Evidence()
	if err != nil {
		t.Fatal(err)
	}
	return writeFile(t, t.TempDir(), name, string(data))
}

// verdicts runs a self-check contract over evidence and parses "STATUS id".
func (f *fixtures) verdicts(t *testing.T, contract, evidence string, extra ...string) (int, map[string]string, string) {
	t.Helper()
	args := append([]string{"check", f.selfContract(contract), evidence, "--dialect-dir", f.selfDialectDir()}, extra...)
	var output bytes.Buffer
	code, err := Run(args, &output)
	if err != nil {
		t.Fatalf("check %s: code=%d err=%v out=%s", contract, code, err, output.String())
	}
	statuses := map[string]string{}
	for _, line := range strings.Split(output.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && (fields[0] == "PASS" || fields[0] == "FAIL" || fields[0] == "INSUF") {
			statuses[strings.TrimSuffix(fields[1], ":")] = fields[0]
		}
	}
	return code, statuses, output.String()
}

func TestSelfCheckContractsPassOnTheObservedPipeline(t *testing.T) {
	f := newFixtures(t)
	for _, kind := range []string{"check", "graph", "lint"} {
		s := baseline(t, f, kind)
		evidence := s.write(t, kind+".jsonl")
		code, statuses, output := f.verdicts(t, s.contract, evidence)
		if code != 0 {
			t.Fatalf("%s: exit %d\n%s", kind, code, output)
		}
		if len(statuses) == 0 {
			t.Fatalf("%s: no verdicts in %q", kind, output)
		}
		for id, status := range statuses {
			if status != "PASS" {
				t.Errorf("%s: %s is %s\n%s", kind, id, status, output)
			}
		}
	}
}

// The tract-self dialect is external: without --dialect-dir the contract names
// an unknown dialect, which proves nothing leaked into the built-in set.
func TestSelfCheckDialectIsExternal(t *testing.T) {
	f := newFixtures(t)
	evidence := baseline(t, f, "check").write(t, "check.jsonl")
	code, err := Run([]string{"check", f.selfContract("check-pipeline"), evidence}, io.Discard)
	if err == nil || code != 3 {
		t.Fatalf("missing --dialect-dir: code=%d err=%v", code, err)
	}
}

// The dialect contract and its handwritten kernel twin must give the same
// verdict for every rule on the same evidence.
func TestSelfCheckDesugarMatchesHandwrittenKernelContract(t *testing.T) {
	f := newFixtures(t)
	evidence := baseline(t, f, "check").write(t, "check.jsonl")
	_, sugar, _ := f.verdicts(t, "check-pipeline", evidence)
	var output bytes.Buffer
	code, err := Run([]string{"check", filepath.Join("testdata", "check-pipeline.kernel.tract.yaml"), evidence}, &output)
	if err != nil || code != 0 {
		t.Fatalf("kernel twin: code=%d err=%v\n%s", code, err, output.String())
	}
	kernel := map[string]string{}
	for _, line := range strings.Split(output.String(), "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && (fields[0] == "PASS" || fields[0] == "FAIL" || fields[0] == "INSUF") {
			kernel[strings.TrimSuffix(fields[1], ":")] = fields[0]
		}
	}
	if len(sugar) != len(kernel) {
		t.Fatalf("rule sets differ: sugar=%v kernel=%v", sugar, kernel)
	}
	for id, want := range kernel {
		if sugar[id] != want {
			t.Errorf("%s: sugar %s, kernel %s", id, sugar[id], want)
		}
	}
}

// Each mutation breaks a real code path and is run alongside the clean
// baseline, so only the rule that guards that path may turn FAIL.
func TestSelfCheckCatchesRealBehaviorMutations(t *testing.T) {
	f := newFixtures(t)
	for _, tc := range []struct {
		name     string
		kind     string
		mutation string
		rule     string
		run      func(f *fixtures, out string) scenario
	}{
		{
			name: "strict parse before desugar", kind: "check", mutation: mutateParseBeforeDesugar, rule: "strict_parse_requires_desugar",
			run: func(f *fixtures, out string) scenario {
				return scenario{"sugar parsed too early", []string{"check", f.flow, f.ok, "--dialect-dir", f.dialectDir}, 3}
			},
		},
		{
			name: "parse and desugar out of order", kind: "check", mutation: mutateParseThenDesugar, rule: "desugar_runs_before_strict_parse",
			run: func(f *fixtures, out string) scenario {
				kernelOnly := writeFile(t, out, "kernel-only.yaml", "spec: tract/0.1\nscope: order.flow\ndialect: flow\ninvariants:\n  - id: has_open\n    requires: [cart.open]\n")
				return scenario{"parse then desugar", []string{"check", kernelOnly, f.ok, "--dialect-dir", f.dialectDir}, 0}
			},
		},
		{
			name: "svg write skipped", kind: "graph", mutation: mutateSkipWrite, rule: "graph_success_completes_pipeline",
			run: func(f *fixtures, out string) scenario {
				return scenario{"write skipped", []string{"graph", f.ok, "-o", filepath.Join(out, "skipped.svg")}, 0}
			},
		},
		{
			name: "overwrite guard ignored", kind: "check", mutation: mutateIgnoreGuard, rule: "overwrite_guard_blocks_write",
			run: func(f *fixtures, out string) scenario {
				victim := writeFile(t, out, "victim.jsonl", serviceEvidence)
				return scenario{"guard ignored", []string{"check", f.flow, victim, "--svg", victim, "--dialect-dir", f.dialectDir}, 0}
			},
		},
		{
			name: "graph-data tampered", kind: "check", mutation: mutateTamperGraphData, rule: "svg_overlay_keeps_raw_record",
			run: func(f *fixtures, out string) scenario {
				return scenario{"graph-data tampered", []string{"check", f.flow, f.ok, "--svg", filepath.Join(out, "tampered.svg"), "--dialect-dir", f.dialectDir}, 0}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := baseline(t, f, tc.kind)
			s.obs.mutations[tc.mutation] = true
			out := t.TempDir()
			sc := tc.run(f, out)
			code, _ := runWithObserver(sc.args, io.Discard, s.obs)
			if code != sc.code {
				t.Fatalf("mutated run exit %d, want %d", code, sc.code)
			}
			delete(s.obs.mutations, tc.mutation)
			exit, statuses, output := f.verdicts(t, s.contract, s.write(t, "mutated.jsonl"))
			if statuses[tc.rule] != "FAIL" || exit != 1 {
				t.Fatalf("mutation %s: %s is %q, exit %d\n%s", tc.mutation, tc.rule, statuses[tc.rule], exit, output)
			}
		})
	}
}

// editSession rewrites the observed JSONL records for the counterexample tests.
func editSession(t *testing.T, data []byte, edit func([]map[string]any) []map[string]any) string {
	t.Helper()
	var records []map[string]any
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	var out bytes.Buffer
	for _, record := range edit(records) {
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	return writeFile(t, t.TempDir(), "edited.jsonl", out.String())
}

func TestSelfCheckJSONLCounterexamples(t *testing.T) {
	f := newFixtures(t)
	checkData, err := baseline(t, f, "check").obs.Evidence()
	if err != nil {
		t.Fatal(err)
	}
	graphData, err := baseline(t, f, "graph").obs.Evidence()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("tampered exit code", func(t *testing.T) {
		done := false
		path := editSession(t, checkData, func(records []map[string]any) []map[string]any {
			for _, record := range records {
				if record["name"] == "tract.exit" && !done {
					record["data"] = map[string]any{"code": 2}
					done = true
				}
			}
			return records
		})
		code, statuses, output := f.verdicts(t, "check-pipeline", path)
		if code != 1 || statuses["verdict_code_matches_exit"] != "FAIL" {
			t.Fatalf("exit %d, statuses %v\n%s", code, statuses, output)
		}
	})

	t.Run("missing close record", func(t *testing.T) {
		dropped := false
		path := editSession(t, checkData, func(records []map[string]any) []map[string]any {
			var kept []map[string]any
			for _, record := range records {
				if record["type"] == "close" && !dropped {
					dropped = true
					continue
				}
				kept = append(kept, record)
			}
			return kept
		})
		code, _, output := f.verdicts(t, "check-pipeline", path)
		if code != 2 {
			t.Fatalf("a scope without a close record must be insufficient, got exit %d\n%s", code, output)
		}
	})

	t.Run("a single passing scope leaves other branches insufficient", func(t *testing.T) {
		path := editSession(t, checkData, func(records []map[string]any) []map[string]any {
			var kept []map[string]any
			for _, record := range records {
				scope, _ := record["scope_id"].(string)
				if record["type"] == "meta" || scope == "scope_1" {
					kept = append(kept, record)
				}
			}
			return kept
		})
		code, _, output := f.verdicts(t, "check-pipeline", path)
		if code != 2 {
			t.Fatalf("exit %d, want 2\n%s", code, output)
		}
	})

	t.Run("dialect load injected into a graph scope", func(t *testing.T) {
		injected := false
		path := editSession(t, graphData, func(records []map[string]any) []map[string]any {
			var out []map[string]any
			for _, record := range records {
				out = append(out, record)
				if record["name"] == "tract.args.parse" && !injected {
					injected = true
					out = append(out, map[string]any{
						"type": "event", "id": "injected", "parent_id": record["scope_id"], "trace_id": record["trace_id"],
						"scope_id": record["scope_id"], "seq": 99, "name": "tract.dialect.load", "kind": "emit",
					})
				}
			}
			return out
		})
		code, statuses, output := f.verdicts(t, "graph-render", path)
		if code != 1 || statuses["pure_graph_ignores_dialect"] != "FAIL" {
			t.Fatalf("exit %d, statuses %v\n%s", code, statuses, output)
		}
	})
}

// A real run writes the SVG, and the file on disk must carry exactly the
// records the input evidence had.
func TestSelfCheckSVGReadBackMatchesInput(t *testing.T) {
	f := newFixtures(t)
	dir := t.TempDir()
	checkSVG := filepath.Join(dir, "check.svg")
	graphSVG := filepath.Join(dir, "graph.svg")
	if code, err := Run([]string{"check", f.flow, f.ok, f.fail, "--svg", checkSVG, "--dialect-dir", f.dialectDir}, io.Discard); err != nil || code != 1 {
		t.Fatalf("check: code=%d err=%v", code, err)
	}
	if code, err := Run([]string{"graph", f.ok, f.fail, "-o", graphSVG}, io.Discard); err != nil || code != 0 {
		t.Fatalf("graph: code=%d err=%v", code, err)
	}
	var loaded [][]*checker.Subtree
	total := 0
	for _, path := range []string{f.ok, f.fail} {
		evidence, err := checker.LoadEvidence(path)
		if err != nil {
			t.Fatal(err)
		}
		loaded = append(loaded, evidence.Subtrees)
		for _, scope := range evidence.Subtrees {
			total += len(scope.Events)
		}
	}
	want := inputSnapshot(loaded)
	if want["record_count"] != total {
		t.Fatalf("input snapshot counted %v records, evidence has %d", want["record_count"], total)
	}
	for _, path := range []string{checkSVG, graphSVG} {
		svg, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("svg not written: %v", err)
		}
		got, err := renderedSnapshot(svg)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"raw_records_sha256", "top_seq_digest", "record_count"} {
			if got[key] != want[key] {
				t.Errorf("%s: %s = %v, input has %v", filepath.Base(path), key, got[key], want[key])
			}
		}
	}
}

var absolutePathValue = regexp.MustCompile(`"(?:/|[A-Za-z]:[\\/])[^"]*"`)

func TestSelfCheckEvidenceCarriesNoMachinePaths(t *testing.T) {
	f := newFixtures(t)
	home, _ := os.UserHomeDir()
	for _, kind := range []string{"check", "graph", "lint"} {
		data, err := baseline(t, f, kind).obs.Evidence()
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if m := absolutePathValue.FindString(text); m != "" {
			t.Errorf("%s evidence has an absolute path value %s", kind, m)
		}
		for _, leak := range []string{f.root, f.dir, os.TempDir(), home} {
			if leak != "" && leak != "/" && strings.Contains(text, leak) {
				t.Errorf("%s evidence leaks %q", kind, leak)
			}
		}
	}
}

// Every observed stage records its native call site and its in-repository
// caller chain, so the stack view can draw the path that produced the evidence.
func TestSelfCheckSourcesCarryNativeCallStacks(t *testing.T) {
	f := newFixtures(t)
	data, err := baseline(t, f, "check").obs.Evidence()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	events := 0
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record["type"] != "event" {
			continue
		}
		events++
		name, _ := record["name"].(string)
		src, _ := record["src"].(map[string]any)
		if src == nil {
			t.Fatalf("%s has no native src", name)
		}
		byName[name] = src
		file, _ := src["file"].(string)
		fn, _ := src["func"].(string)
		line, lineOK := src["line"].(float64)
		if file == "" || filepath.IsAbs(file) || fn == "" || !lineOK || line <= 0 {
			t.Errorf("%s has an incomplete native src: %v", name, src)
		}
		stack, ok := src["stack"].([]any)
		if !ok || len(stack) == 0 {
			t.Fatalf("%s has no caller stack: %v", name, src)
		}
		for i, rawFrame := range stack {
			frame, ok := rawFrame.(map[string]any)
			if !ok {
				t.Fatalf("stack[%d] is not an object: %v", i, rawFrame)
			}
			frameFile, _ := frame["file"].(string)
			frameFunc, _ := frame["func"].(string)
			frameLine, frameLineOK := frame["line"].(float64)
			if frameFile == "" || filepath.IsAbs(frameFile) || frameFunc == "" || !frameLineOK || frameLine < 0 {
				t.Errorf("stack[%d] has invalid frame: %v", i, frame)
			}
		}
	}
	if events == 0 {
		t.Fatal("no events recorded")
	}
	for _, name := range []string{"tract.check.run", "tract.exit"} {
		if src := byName[name]; src == nil || src["func"] != "runWithObserver" {
			t.Errorf("%s must point at the dispatch site: %v", name, src)
		}
	}
	guard := byName["tract.graph.guard"]
	if guard == nil {
		t.Fatal("graph.guard missing")
	}
	guardFrames, _ := guard["stack"].([]any)
	if len(guardFrames) == 0 {
		t.Fatalf("graph.guard has no caller stack: %v", guard)
	}
	first, _ := guardFrames[0].(map[string]any)
	if first["func"] != "checkCommand" || first["file"] != "internal/cli/cli.go" || first["line"] == nil {
		t.Errorf("graph.guard stack[0] must be its immediate caller checkCommand, got %v", first)
	}

	// The rendered self-check graph shows the native call sites.
	evidence := writeFile(t, t.TempDir(), "check.jsonl", string(data))
	svgPath := filepath.Join(t.TempDir(), "self.svg")
	code, _, output := f.verdicts(t, "check-pipeline", evidence, "--svg", svgPath)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, output)
	}
	svg, err := os.ReadFile(svgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(svg)
	for _, want := range []string{"internal/cli/check.go", "loadContract", "internal/cli/cli.go", "writeGraph"} {
		if !strings.Contains(text, want) {
			t.Errorf("self-check SVG lacks %q", want)
		}
	}
	if _, err := graph.EventRecords(svg); err != nil {
		t.Fatal(err)
	}

	// Render the freshly observed check session in stack view for scope_3.
	var stackBuf bytes.Buffer
	if code, err := Run([]string{"graph", evidence, "--view", "stack", "--scope", "scope_3", "-o", "-"}, &stackBuf); err != nil || code != 0 {
		t.Fatalf("graph stack view: code=%d err=%v", code, err)
	}
	stackModel := readSVGModelBytes(t, stackBuf.Bytes())
	if len(stackModel.Files) != 1 || len(stackModel.Files[0].Scopes) != 1 {
		t.Fatalf("expected 1 scoped session, got %+v", stackModel.Files)
	}
	guardCount := 0
	guardEventIdx := -1
	for i, ev := range stackModel.Files[0].Scopes[0].Events {
		var rec struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(ev.JSON), &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Name == "tract.graph.guard" {
			guardCount++
			guardEventIdx = i
			if ev.Src == nil || len(ev.Src.Stack) == 0 || ev.Src.Stack[0].Func != "checkCommand" {
				t.Fatalf("tract.graph.guard timeline src = %+v", ev.Src)
			}
		}
	}
	if guardCount != 1 {
		t.Fatalf("tract.graph.guard appeared %d times in timeline, want 1", guardCount)
	}
	var guardStack []string
	for _, frame := range stackModel.Frames {
		for _, ref := range frame.Refs {
			if ref.Event != guardEventIdx || ref.Caller != 0 {
				continue
			}
			guardStack = append(guardStack, frame.Name)
			for parent := frame.Parent; parent >= 0; parent = stackModel.Frames[parent].Parent {
				guardStack = append(guardStack, stackModel.Frames[parent].Name)
			}
		}
	}
	guardSource := stackModel.Files[0].Scopes[0].Events[guardEventIdx].Src
	if len(guardStack) != len(guardSource.Stack)+1 || guardStack[0] != "writeGraph" {
		t.Fatalf("guard should have one emit site and its caller path, got %v", guardStack)
	}
	for i, caller := range guardSource.Stack {
		if guardStack[i+1] != caller.Func {
			t.Errorf("guard caller %d = %s, want %s", i, guardStack[i+1], caller.Func)
		}
	}
}

// writeEvidenceEnv makes TestSelfCheckSamples write into the source tree.
const writeEvidenceEnv = "TRACT_WRITE_SELF_CHECK_EVIDENCE"

// TestSelfCheckSamples records a fresh observed session of the real pipeline
// per command and requires each to pass its contract. TRACT_EVIDENCE_DIR, when
// set, selects the caller-owned output directory. Otherwise the evidence
// goes to a temp dir. With TRACT_WRITE_SELF_CHECK_EVIDENCE=1 it goes to the
// git-ignored examples/self-check/evidence/*.jsonl, which is how the CI action
// job gets evidence for the composite action to check.
func TestSelfCheckSamples(t *testing.T) {
	f := newFixtures(t)
	dir := t.TempDir()
	if output := os.Getenv("TRACT_EVIDENCE_DIR"); output != "" {
		dir = output
	} else if os.Getenv(writeEvidenceEnv) == "1" {
		dir = filepath.Join(f.root, "examples", "self-check", "evidence")
	}
	for _, kind := range []string{"check", "graph", "lint"} {
		s := baseline(t, f, kind)
		path := filepath.Join(dir, kind+".jsonl")
		data, err := s.obs.Evidence()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		code, statuses, output := f.verdicts(t, s.contract, path)
		if code != 0 {
			t.Fatalf("%s sample: exit %d\n%s", kind, code, output)
		}
		for id, status := range statuses {
			if status != "PASS" {
				t.Errorf("%s sample: %s is %s", kind, id, status)
			}
		}
	}
}
