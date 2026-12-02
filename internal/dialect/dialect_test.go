package dialect

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/xiaocang/tract/checker"
	"github.com/xiaocang/tract/dialects"
)

func mustLoad(t *testing.T, dir string) *Set {
	t.Helper()
	set, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return set
}

func writeDialect(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuiltinDialectsLoadWithDefaultAnchorPattern(t *testing.T) {
	set := mustLoad(t, "")
	if set.Len() < 3 {
		t.Fatalf("expected at least 3 built-in dialects, got %v", set.Names())
	}
	for _, name := range []string{"core", "service", "e2e"} {
		d, ok := set.Get(name)
		if !ok {
			t.Fatalf("built-in dialect %q missing", name)
		}
		if d.Anchor() == nil {
			t.Fatalf("dialect %q did not precompile its anchor pattern", name)
		}
	}
}

// TestBuiltinSugarsAreNotRenames keeps the built-in dialects honest: a sugar
// whose template is only placeholders is a one-to-one rename of a kernel
// primitive, which teaches users and agents the wrong thing.
func TestBuiltinSugarsAreNotRenames(t *testing.T) {
	entries, err := fs.ReadDir(dialects.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		data, err := fs.ReadFile(dialects.FS, entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Sugar map[string]struct {
				Template map[string]any `yaml:"template"`
			} `yaml:"sugar_primitives"`
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		for name, sugar := range doc.Sugar {
			if !hasLiteral(sugar.Template) {
				t.Errorf("%s: sugar %q only renames a kernel primitive; give it a literal domain constant or remove it", entry.Name(), name)
			}
		}
	}
}

func hasLiteral(value any) bool {
	switch v := value.(type) {
	case string:
		return !strings.HasPrefix(v, "$")
	case []any:
		for _, item := range v {
			if hasLiteral(item) {
				return true
			}
		}
	case map[string]any:
		for _, item := range v {
			if hasLiteral(item) {
				return true
			}
		}
	}
	return false
}

func TestDefaultAnchorPatternHandlesManyLanguages(t *testing.T) {
	set := mustLoad(t, "")
	d, _ := set.Get("core")
	for _, tc := range []struct{ anchor, file, fn, line string }{
		{"internal/edge/rate_limit.go::(*RateLimiter).Allow(ctx, req):84", "internal/edge/rate_limit.go", "(*RateLimiter).Allow(ctx, req)", "84"},
		{"dotnet/src/Svc.cs::Ns.Cls.CreateAsync<T>(Req)", "dotnet/src/Svc.cs", "Ns.Cls.CreateAsync<T>(Req)", ""},
		{"src/main.cc::Ns::Cls::Fn:12", "src/main.cc", "Ns::Cls::Fn", "12"},
		{"web/app.ts::Handler.handle", "web/app.ts", "Handler.handle", ""},
		{"py/mod.py::Klass.method:7", "py/mod.py", "Klass.method", "7"},
		{"checkout flow :: 2 items", "checkout flow ", " 2 items", ""},
	} {
		match, ok := d.ParseAnchor(tc.anchor)
		if !ok {
			t.Fatalf("anchor %q did not match", tc.anchor)
		}
		if match.File != tc.file || match.Func != tc.fn || match.Line != tc.line {
			t.Fatalf("anchor %q parsed as %+v", tc.anchor, match)
		}
	}
	if _, ok := d.ParseAnchor("no-separator"); ok {
		t.Fatal("anchor without :: matched")
	}
}

func TestExternalDialectOverridesBuiltinAndAddsNew(t *testing.T) {
	dir := t.TempDir()
	writeDialect(t, dir, "service.yaml", "name: service\nsugar_primitives:\n  custom:\n    desugar_to: requires\n    params:\n      steps: string_list\n    template:\n      requires: \"$steps\"\n")
	writeDialect(t, dir, "mine.yml", "name: my-runtime\nanchor_pattern: '^(?P<file>[^#]+)#(?P<func>[^#]+)$'\nsugar_primitives: {}\n")
	set := mustLoad(t, dir)
	service, _ := set.Get("service")
	if _, ok := service.Primitives["custom"]; !ok {
		t.Fatal("external dialect did not replace the built-in one")
	}
	if _, ok := service.Primitives["rpc_lineage"]; ok {
		t.Fatal("replacement kept a built-in sugar instead of overriding wholesale")
	}
	mine, ok := set.Get("my-runtime")
	if !ok {
		t.Fatal("new external dialect missing")
	}
	if match, ok := mine.ParseAnchor("src/a.go#Fn"); !ok || match.File != "src/a.go" || match.Func != "Fn" {
		t.Fatalf("custom anchor_pattern did not apply: %+v", match)
	}
}

func TestLoaderRejectsInvalidDialects(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"missing name", "sugar_primitives: {}\n"},
		{"bad regex", "name: bad\nanchor_pattern: '^(?P<file>'\n"},
		{"regex without file group", "name: bad\nanchor_pattern: '^(?P<func>.+)$'\n"},
		{"unknown top-level key", "name: bad\nbogus: 1\n"},
		{"sugar expands to a sugar", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: other_sugar\n    template:\n      requires: [x]\n"},
		{"sugar name collides with kernel key", "name: bad\nsugar_primitives:\n  requires:\n    desugar_to: requires\n    params:\n      steps: string_list\n    template:\n      requires: \"$steps\"\n"},
		{"sugar name collides with when", "name: bad\nsugar_primitives:\n  when:\n    desugar_to: requires\n    template:\n      requires: [x]\n"},
		{"declared but unused param", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      steps: string_list\n      extra: string\n    template:\n      requires: \"$steps\"\n"},
		{"undeclared placeholder", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    template:\n      requires: [\"$steps\"]\n"},
		{"zero-param sugar references a placeholder", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    template:\n      requires: [\"$x\"]\n"},
		{"string param cannot fill a whole list", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      step: string\n    template:\n      requires: \"$step\"\n"},
		{"string_list param cannot be a list item", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      steps: string_list\n    template:\n      requires: [\"$steps\"]\n"},
		{"interpolated placeholder is rejected", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      step: string\n    template:\n      requires: [\"pre_$step\"]\n"},
		{"precedes must expand to two events", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: precedes\n    params:\n      step: string\n    template:\n      precedes: [\"$step\"]\n"},
		{"unknown param type", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      step: number\n    template:\n      requires: [\"$step\"]\n"},
		{"params must not be null", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params: null\n    template:\n      requires: [x]\n"},
		{"field not allowed for primitive", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      step: string\n    template:\n      requires: [\"$step\"]\n      bound: \"<= 1\"\n"},
		{"on_error needs requires or forbids", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: on_error\n    params:\n      ev: string\n    template:\n      on_error: \"$ev\"\n"},
		{"preserve needs all three fields", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: preserve\n    params:\n      field: string\n    template:\n      preserve: [\"$field\"]\n      from: a\n"},
		{"assert template must be a scalar", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: assert\n    params:\n      expr: string\n    template:\n      assert: [\"$expr\"]\n"},
		{"non-string name", "name: 123\n"},
		{"non-string desugar_to", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: 1\n    template:\n      requires: [x]\n"},
		{"non-string param type", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    params:\n      step: true\n    template:\n      requires: [\"$step\"]\n"},
		{"non-string template literal", "name: bad\nsugar_primitives:\n  a:\n    desugar_to: requires\n    template:\n      requires: [123, true]\n"},
		{"blank anchor_pattern", "name: bad\nanchor_pattern: \"\"\n"},
		{"name with newline", "name: \"a\\nb\"\n"},
		{"blank default_timing key", "name: bad\ndefault_timing:\n  \" \": 1s\n"},
		{"multiple yaml documents", "name: bad\n---\nname: other\n"},
		{"trailing document separator", "name: bad\n---\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeDialect(t, dir, "bad.yaml", tc.body)
			if _, err := Load(dir); err == nil {
				t.Fatalf("Load accepted: %s", tc.body)
			}
		})
	}
}

func TestLoaderRejectsDuplicateExternalNamesAndMissingDir(t *testing.T) {
	dir := t.TempDir()
	writeDialect(t, dir, "a.yaml", "name: dup\n")
	writeDialect(t, dir, "b.yaml", "name: dup\n")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "duplicate dialect") {
		t.Fatalf("duplicate names: err=%v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing dialect dir was accepted")
	}
}

// fixtureDialect declares one test-only sugar per kernel target shape. The
// built-in dialects carry no one-to-one renames, so the template DSL is
// exercised through an external dialect directory instead.
const fixtureDialect = `name: fixture
sugar_primitives:
  scenario_order:
    desugar_to: precedes
    params:
      first_step: string
      next_step: string
    template:
      precedes: ["$first_step", "$next_step"]
  unchanged_between_steps:
    desugar_to: preserve
    params:
      fields: string_list
      first_step: string
      next_step: string
    template:
      preserve: "$fields"
      from: "$first_step"
      to: "$next_step"
  no_failure_when_successful:
    desugar_to: forbids
    params:
      failure_event: string
    template:
      forbids: ["$failure_event"]
  bounded_calls:
    desugar_to: count
    params:
      event: string
      limit: string
    template:
      count: "$event"
      bound: "$limit"
  rpc_lineage:
    desugar_to: async_from
    params: {}
    template:
      async_from: service.worker.request
      target: service.worker.response
  stage_error_blocks_output:
    desugar_to: on_error
    params:
      stage: string
    template:
      on_error: "$stage"
      forbids: [tract.verdict.summary, tract.graph.write]
  exit_matches_verdict:
    desugar_to: assert
    params:
      expr: string
    template:
      assert: "$expr"
`

func loadFixture(t *testing.T) *Set {
	t.Helper()
	dir := t.TempDir()
	writeDialect(t, dir, "fixture.yaml", fixtureDialect)
	return mustLoad(t, dir)
}

// sugarCase is one desugar expectation: either the expanded fields that must
// appear, or a rejection.
type sugarCase struct {
	name     string
	header   string
	body     string
	want     []string
	rejected bool
}

func runSugarCases(t *testing.T, cases []sugarCase) {
	t.Helper()
	set := loadFixture(t)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := tc.header + tc.body
			result, err := Desugar([]byte(source), set)
			if tc.rejected {
				if err == nil {
					t.Fatalf("Desugar accepted:\n%s", source)
				}
				return
			}
			if err != nil {
				t.Fatalf("Desugar: %v", err)
			}
			contract, err := checker.ParseContract(result.Data)
			if err != nil {
				t.Fatalf("desugared contract failed strict parsing: %v", err)
			}
			if len(contract.Invariants) != 1 {
				t.Fatalf("invariants = %+v", contract.Invariants)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(result.Data), want) {
					t.Fatalf("desugared YAML lost %q:\n%s", want, result.Data)
				}
			}
		})
	}
}

const (
	serviceHeader = "spec: tract/0.1\nscope: service.request\ndialect: fixture\ninvariants:\n"
	e2eHeader     = "spec: tract/0.1\nscope: e2e.scenario\ndialect: fixture\ninvariants:\n"
)

func TestDesugarExpandsSugarToKernelPrimitives(t *testing.T) {
	runSugarCases(t, []sugarCase{
		{
			name:   "string params fill scalar fields",
			header: serviceHeader,
			body:   "  - id: rate_cap\n    when: \"exists(service.worker.request)\"\n    bounded_calls:\n      event: service.worker.request\n      limit: \"<= 2\"\n",
			want:   []string{"when:", "count: service.worker.request", "bound: <= 2"},
		},
		{
			name:   "two string params fill a precedes list",
			header: e2eHeader,
			body:   "  - id: ordered\n    scenario_order:\n      first_step: step.open\n      next_step: step.pay\n",
			want:   []string{"precedes:", "step.open", "step.pay"},
		},
		{
			name:   "string_list param fills the whole list field",
			header: e2eHeader,
			body:   "  - id: keep\n    unchanged_between_steps:\n      fields: [cart, coupon]\n      first_step: open\n      next_step: pay\n",
			want:   []string{"preserve:", "cart", "coupon", "from: open", "to: pay"},
		},
		{
			name:   "zero-param sugar",
			header: serviceHeader,
			body:   "  - id: lineage\n    rpc_lineage: {}\n",
			want:   []string{"async_from: service.worker.request", "target: service.worker.response"},
		},
		{
			name:   "single string param becomes a one-item list",
			header: e2eHeader,
			body:   "  - id: clean\n    no_failure_when_successful:\n      failure_event: step.error\n",
			want:   []string{"forbids:", "step.error"},
		},
	})
}

func TestDesugarExpandsOnErrorAndAssertSugar(t *testing.T) {
	runSugarCases(t, []sugarCase{
		{
			name:   "on_error with literal forbids",
			header: serviceHeader,
			body:   "  - id: blocked\n    stage_error_blocks_output:\n      stage: tract.dialect.desugar\n",
			want:   []string{"on_error: tract.dialect.desugar", "forbids:", "tract.verdict.summary", "tract.graph.write"},
		},
		{
			name:   "assert takes the whole expression",
			header: serviceHeader,
			body:   "  - id: exit_ok\n    when: \"exists(tract.exit)\"\n    exit_matches_verdict:\n      expr: \"field(tract.exit, code) == 0\"\n",
			want:   []string{"assert: field(tract.exit, code) == 0"},
		},
	})
}

func TestDesugarRejectsMergeAndDuplicateKeysOnSugarInvariants(t *testing.T) {
	runSugarCases(t, []sugarCase{
		{
			name:     "merge key",
			header:   e2eHeader,
			body:     "  - id: a\n    <<: {whem: x}\n    scenario_order:\n      first_step: a\n      next_step: b\n",
			rejected: true,
		},
		{
			name:     "duplicate id",
			header:   e2eHeader,
			body:     "  - id: a\n    id: b\n    scenario_order:\n      first_step: a\n      next_step: b\n",
			rejected: true,
		},
		{
			name:     "duplicate sugar key",
			header:   e2eHeader,
			body:     "  - id: a\n    scenario_order:\n      first_step: a\n      next_step: b\n    scenario_order:\n      first_step: c\n      next_step: d\n",
			rejected: true,
		},
	})
}

func TestDesugarRejectsInvalidSugarCalls(t *testing.T) {
	runSugarCases(t, []sugarCase{
		{name: "typo key", header: e2eHeader, body: "  - id: a\n    whem: x\n    scenario_order:\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "mixed kernel field", header: e2eHeader, body: "  - id: a\n    requires: [x]\n    scenario_order:\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "two sugars", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: a\n      next_step: b\n    no_failure_when_successful:\n      failure_event: x\n", rejected: true},
		{name: "missing param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: a\n", rejected: true},
		{name: "extra param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: a\n      next_step: b\n      extra: c\n", rejected: true},
		{name: "null param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: null\n      next_step: b\n", rejected: true},
		{name: "blank param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: '  '\n      next_step: b\n", rejected: true},
		{name: "scalar sugar block", header: e2eHeader, body: "  - id: a\n    scenario_order: nope\n", rejected: true},
		{name: "list sugar block", header: e2eHeader, body: "  - id: a\n    scenario_order: [a, b]\n", rejected: true},
		{name: "null sugar block", header: e2eHeader, body: "  - id: a\n    scenario_order: null\n", rejected: true},
		{name: "string_list as scalar", header: e2eHeader, body: "  - id: a\n    unchanged_between_steps:\n      fields: cart\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "string_list with blank item", header: e2eHeader, body: "  - id: a\n    unchanged_between_steps:\n      fields: [cart, ' ']\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "empty string_list", header: e2eHeader, body: "  - id: a\n    unchanged_between_steps:\n      fields: []\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "zero-param sugar with a key", header: serviceHeader, body: "  - id: a\n    rpc_lineage:\n      request: x\n", rejected: true},
		{name: "zero-param sugar with null", header: serviceHeader, body: "  - id: a\n    rpc_lineage: null\n", rejected: true},
		{name: "zero-param sugar as scalar", header: serviceHeader, body: "  - id: a\n    rpc_lineage: x\n", rejected: true},
		{name: "non-string string param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: 1\n      next_step: b\n", rejected: true},
		{name: "boolean string param", header: e2eHeader, body: "  - id: a\n    scenario_order:\n      first_step: true\n      next_step: b\n", rejected: true},
		{name: "non-string string_list item", header: e2eHeader, body: "  - id: a\n    unchanged_between_steps:\n      fields: [1, true]\n      first_step: a\n      next_step: b\n", rejected: true},
		{name: "float bound param", header: serviceHeader, body: "  - id: a\n    bounded_calls:\n      event: service.worker.request\n      limit: 1.5\n", rejected: true},
	})
}

func TestDesugarAcceptsEmptyMappingForZeroParamSugar(t *testing.T) {
	runSugarCases(t, []sugarCase{{
		name:   "empty mapping",
		header: serviceHeader,
		body:   "  - id: a\n    rpc_lineage: {}\n",
		want:   []string{"async_from", "target"},
	}})
}

func TestDesugarMatchesHandwrittenKernelContract(t *testing.T) {
	set := loadFixture(t)
	sugar := e2eHeader + "  - id: order\n    scenario_order:\n      first_step: a\n      next_step: b\n"
	plain := "spec: tract/0.1\nscope: e2e.scenario\ninvariants:\n  - id: order\n    precedes:\n      - a\n      - b\n"
	result, err := Desugar([]byte(sugar), set)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := checker.LoadEvidence(writeEvidence(t))
	if err != nil {
		t.Fatal(err)
	}
	sugarContract, err := checker.ParseContract(result.Data)
	if err != nil {
		t.Fatal(err)
	}
	plainContract, err := checker.ParseContract([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	sugarReport, err := checker.Check(sugarContract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	plainReport, err := checker.Check(plainContract, evidence)
	if err != nil {
		t.Fatal(err)
	}
	if sugarReport.Code != plainReport.Code {
		t.Fatalf("desugared verdict %d != handwritten %d", sugarReport.Code, plainReport.Code)
	}
	for i := range sugarReport.Rules {
		if sugarReport.Rules[i].Status != plainReport.Rules[i].Status {
			t.Fatalf("verdict mismatch: %+v vs %+v", sugarReport.Rules[i], plainReport.Rules[i])
		}
	}
}

func TestDesugarLeavesDialectFreeContractsAlone(t *testing.T) {
	set := mustLoad(t, "")
	src := "spec: tract/0.1\nscope: work\ninvariants:\n  - id: a\n    requires: [x]\n"
	result, err := Desugar([]byte(src), set)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Data) != src {
		t.Fatal("dialect-free contract bytes changed")
	}
	if result.Dialect != nil {
		t.Fatal("dialect-free contract reported a dialect")
	}
}

func TestDesugarRejectsUnknownDialectAndBadAnchors(t *testing.T) {
	set := mustLoad(t, "")
	base := "spec: tract/0.1\nscope: work\ninvariants:\n  - id: a\n    requires: [x]\n"
	for _, tc := range []struct{ name, body string }{
		{"unknown dialect", "spec: tract/0.1\nscope: work\ndialect: nope\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"blank dialect", "spec: tract/0.1\nscope: work\ndialect: ' '\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"anchors without dialect", "spec: tract/0.1\nscope: work\nanchors:\n  x: 'a.go::f'\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"anchors with non-string value", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  x: 7\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"anchors with boolean value", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  x: true\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"non-string dialect", "spec: tract/0.1\nscope: work\ndialect: 123\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"aliased anchors with non-string value", "spec: tract/0.1\nscope: work\ndialect: core\nfacts: &f\n  x: {from: a, path: b}\nanchors: *f\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"anchors with blank value", "spec: tract/0.1\nscope: work\ndialect: core\nanchors:\n  x: '  '\ninvariants:\n  - id: a\n    requires: [x]\n"},
		{"multiple yaml documents", "spec: tract/0.1\nscope: work\ndialect: core\ninvariants:\n  - id: a\n    requires: [x]\n---\nscope: other\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Desugar([]byte(tc.body), set); err == nil {
				t.Fatalf("Desugar accepted:\n%s", tc.body)
			}
		})
	}
	// A sugar key on a contract with no dialect is a strict unknown key.
	result, err := Desugar([]byte(base), set)
	if err != nil || string(result.Data) != base {
		t.Fatalf("plain contract changed: err=%v", err)
	}
	noDialect := "spec: tract/0.1\nscope: work\ninvariants:\n  - id: a\n    scenario_order:\n      first_step: a\n      next_step: b\n"
	if _, err := checker.ParseContract([]byte(noDialect)); err == nil {
		t.Fatal("sugar without dialect passed the strict parser")
	}
}

func writeEvidence(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "evidence.jsonl")
	body := `{"type":"meta","spec":"tract-evidence/0.1","run_id":"r","sdk":"test","ts":0}
{"type":"event","id":"s","trace_id":"t","scope_id":"s","seq":1,"name":"e2e.scenario","kind":"scope"}
{"type":"event","id":"a","parent_id":"s","trace_id":"t","scope_id":"s","seq":2,"name":"a","kind":"emit"}
{"type":"event","id":"b","parent_id":"s","trace_id":"t","scope_id":"s","seq":3,"name":"b","kind":"emit"}
{"type":"close","trace_id":"t","scope_id":"s","complete":true,"pending_async":0}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoaderAcceptsPrecedesBoundToStringList(t *testing.T) {
	dir := t.TempDir()
	writeDialect(t, dir, "p.yaml", "name: p\nsugar_primitives:\n  order:\n    desugar_to: precedes\n    params:\n      pair: string_list\n    template:\n      precedes: \"$pair\"\n")
	mustLoad(t, dir)
}

// TestTractSelfDialectExpandsToKernel loads the self-check dialect directly and
// pins each of its four sugars to the kernel invariant it must expand to, so a
// template edit shows up here rather than only in the end-to-end CLI tests.
func TestTractSelfDialectExpandsToKernel(t *testing.T) {
	set := mustLoad(t, filepath.Join("..", "..", "examples", "self-check", "dialects"))
	if _, ok := set.Get("tract-self"); !ok {
		t.Fatalf("tract-self dialect missing; loaded %v", set.Names())
	}
	header := "spec: tract/0.1\nscope: tract.check.run\ndialect: tract-self\ninvariants:\n"
	for _, tc := range []struct{ name, sugar, kernel string }{
		{
			"desugar_before_strict_parse (no params)",
			"  - id: a\n    desugar_before_strict_parse: {}\n",
			"  - id: a\n    precedes: [tract.dialect.desugar, tract.contract.parse]\n",
		},
		{
			"verdict_code_preserved_to_exit (no params)",
			"  - id: a\n    verdict_code_preserved_to_exit: {}\n",
			"  - id: a\n    preserve: [code]\n    from: tract.verdict.summary\n    to: tract.exit\n",
		},
		{
			"stage_error_blocks_output (string)",
			"  - id: a\n    stage_error_blocks_output:\n      stage: tract.graph.guard\n",
			"  - id: a\n    on_error: tract.graph.guard\n    forbids: [tract.verdict.summary, tract.graph.render, tract.graph.write]\n",
		},
		{
			"overlay_preserves_raw_record (string_list)",
			"  - id: a\n    when: \"exists(tract.graph.snapshot)\"\n    overlay_preserves_raw_record:\n      fields: [x, y]\n",
			"  - id: a\n    when: \"exists(tract.graph.snapshot)\"\n    preserve: [x, y]\n    from: tract.evidence.snapshot\n    to: tract.graph.snapshot\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Desugar([]byte(header+tc.sugar), set)
			if err != nil {
				t.Fatalf("desugar: %v", err)
			}
			if _, err := checker.ParseContract(result.Data); err != nil {
				t.Fatalf("desugared contract fails the strict parser: %v\n%s", err, result.Data)
			}
			var got, want map[string]any
			if err := yaml.Unmarshal(result.Data, &got); err != nil {
				t.Fatal(err)
			}
			if err := yaml.Unmarshal([]byte(header+tc.kernel), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got["invariants"], want["invariants"]) {
				t.Fatalf("expanded to %v, want %v", got["invariants"], want["invariants"])
			}
		})
	}
}
