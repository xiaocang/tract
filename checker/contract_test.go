package checker

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestContractValidationParity(t *testing.T) {
	ev := mustEvidence(t, meta+`
{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"test","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)

	cases := []struct {
		name     string
		yaml     string
		contract *Contract
		ok       bool
	}{
		{
			name: "valid rule",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: hit\n    when: 'cache.hit == true'\n    requires: [done]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "hit", When: "cache.hit == true", Requires: []string{"done"}}},
			},
			ok: true,
		},
		{
			name: "missing spec header",
			yaml: "scope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "unsupported spec header",
			yaml: "spec: tract/0.2\nscope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.2",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "legacy tract header rejected",
			yaml: "tract: '0.1'\nscope: test\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Scope:      "test",
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "empty rules and invariants",
			yaml: "spec: tract/0.1\nscope: test\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
			},
			ok: false,
		},
		{
			name: "duplicate id across rule and invariant",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: same\n    when: 'true'\n    requires: [a]\ninvariants:\n  - id: same\n    forbids: [b]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Rules:      []Rule{{ID: "same", When: "true", Requires: []string{"a"}}},
				Invariants: []Invariant{{ID: "same", Forbids: []string{"b"}}},
			},
			ok: false,
		},
		{
			name: "invalid id syntax",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: Upper\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "Upper", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "rule missing when",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: no_when\n    requires: [a]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "no_when", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "bad when syntax",
			yaml: "spec: tract/0.1\nscope: test\nrules:\n  - id: bad_when\n    when: 'a == = b'\n    requires: [a]\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Rules: []Rule{{ID: "bad_when", When: "a == = b", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "mixed primitives",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: mixed\n    requires: [a]\n    count: b\n    bound: '== 1'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "mixed", Requires: []string{"a"}, Count: "b", Bound: "== 1"}},
			},
			ok: false,
		},
		{
			name: "invalid count bound text",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: banana\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "banana"}},
			},
			ok: false,
		},
		{
			name: "negative count bound",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: '<= -1'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "<= -1"}},
			},
			ok: false,
		},
		{
			name: "overflowing count bound",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: count\n    count: request\n    bound: '<= 99999999999999999999999999999'\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "count", Count: "request", Bound: "<= 99999999999999999999999999999"}},
			},
			ok: false,
		},
		{
			name: "precedes wrong arity",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: ord\n    precedes: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ord", Precedes: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "preserve missing from",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: pres\n    preserve: [x]\n    to: b\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "pres", Preserve: []string{"x"}, To: "b"}},
			},
			ok: false,
		},
		{
			name: "preserve missing to",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: pres\n    preserve: [x]\n    from: a\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "pres", Preserve: []string{"x"}, From: "a"}},
			},
			ok: false,
		},
		{
			name: "async_from missing target",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: lin\n    async_from: spawn\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "lin", AsyncFrom: "spawn"}},
			},
			ok: false,
		},
		{
			name: "foreign operand on precedes",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: ord\n    precedes: [a, b]\n    from: a\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "ord", Precedes: []string{"a", "b"}, From: "a"}},
			},
			ok: false,
		},
		{
			name: "on_error with both requires and forbids",
			yaml: "spec: tract/0.1\nscope: test\ninvariants:\n  - id: retry\n    on_error: request\n    requires: [retry]\n    forbids: [drop]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Invariants: []Invariant{{ID: "retry", OnError: "request", Requires: []string{"retry"}, Forbids: []string{"drop"}}},
			},
			ok: true,
		},
		{
			name: "valid facts declaration",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  sig:\n    from: input\n    path: payload.signature\ninvariants:\n  - id: ok\n    assert: 'sig == null'\n",
			contract: &Contract{
				Spec:  "tract/0.1",
				Scope: "test",
				Facts: FactBindings{
					"sig": {From: "input", Path: "payload.signature"},
				},
				Invariants: []Invariant{{ID: "ok", Assert: "sig == null"}},
			},
			ok: true,
		},
		{
			name: "valid empty facts map",
			yaml: "spec: tract/0.1\nscope: test\nfacts: {}\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: true,
		},
		{
			name: "invalid fact name syntax",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  Upper: { from: input, path: sig }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"Upper": {From: "input", Path: "sig"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "reserved fact name",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  not: { from: input, path: sig }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"not": {From: "input", Path: "sig"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "fact blank from",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  sig: { from: '   ', path: payload.sig }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"sig": {From: "   ", Path: "payload.sig"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "fact invalid path",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  sig: { from: input, path: payload..sig }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"sig": {From: "input", Path: "payload..sig"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "fact empty path",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  sig: { from: input, path: '' }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"sig": {From: "input"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
		{
			name: "fact empty from",
			yaml: "spec: tract/0.1\nscope: test\nfacts:\n  sig: { from: '', path: sig }\ninvariants:\n  - id: ok\n    requires: [a]\n",
			contract: &Contract{
				Spec:       "tract/0.1",
				Scope:      "test",
				Facts:      FactBindings{"sig": {Path: "sig"}},
				Invariants: []Invariant{{ID: "ok", Requires: []string{"a"}}},
			},
			ok: false,
		},
	}

	dir := t.TempDir()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, parseErr := ParseContract([]byte(tc.yaml))
			if (parseErr == nil) != tc.ok {
				t.Errorf("ParseContract err = %v, want ok=%v", parseErr, tc.ok)
			}

			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			_, loadErr := LoadContract(path)
			if (loadErr == nil) != tc.ok {
				t.Errorf("LoadContract err = %v, want ok=%v", loadErr, tc.ok)
			}

			_, checkErr := Check(tc.contract, ev)
			if (checkErr == nil) != tc.ok {
				t.Errorf("Check err = %v, want ok=%v", checkErr, tc.ok)
			}
		})
	}
}

func TestInvariantYAMLBoundaryErrors(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantKey  string
		wantLine string
	}{
		{
			name:     "unknown key",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    bogus: 1\n",
			wantKey:  "bogus",
			wantLine: "line 6",
		},
		{
			name:     "merge key rejected",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    <<: {}\n    requires: [x]\n",
			wantKey:  "<<",
			wantLine: "line 5",
		},
		{
			name:     "duplicate key",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    requires: [y]\n",
			wantKey:  "requires",
			wantLine: "line 6",
		},
		{
			name:     "explicit blank scalar",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    count: '   '\n    bound: '<= 1'\n",
			wantKey:  "count",
			wantLine: "line 5",
		},
		{
			name:     "explicit empty list",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: []\n",
			wantKey:  "requires",
			wantLine: "line 5",
		},
		{
			name:     "explicit null operand",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n    when: null\n",
			wantKey:  "when",
			wantLine: "line 6",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseContract([]byte(tc.yaml))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantKey) || !strings.Contains(msg, tc.wantLine) {
				t.Fatalf("error %q must contain key %q and %q", msg, tc.wantKey, tc.wantLine)
			}
		})
	}
}

func TestFactYAMLBoundaryErrors(t *testing.T) {
	errCases := []struct {
		name     string
		yaml     string
		wantKey  string
		wantLine string
	}{
		{
			name:     "facts is a sequence",
			yaml:     "spec: tract/0.1\nscope: s\nfacts: []\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "facts",
			wantLine: "line 3",
		},
		{
			name:     "facts is a scalar",
			yaml:     "spec: tract/0.1\nscope: s\nfacts: nope\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "facts",
			wantLine: "line 3",
		},
		{
			name:     "non-string fact key int",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  123: { from: ev, path: a }\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "123",
			wantLine: "line 4",
		},
		{
			name:     "non-string fact key bool",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  true: { from: ev, path: a }\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "true",
			wantLine: "line 4",
		},
		{
			name:     "duplicate fact name",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig: { from: ev, path: a }\n  sig: { from: ev, path: b }\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "sig",
			wantLine: "line 5",
		},
		{
			name:     "merge key in facts map",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  <<: {}\n  sig: { from: ev, path: a }\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "<<",
			wantLine: "line 4",
		},
		{
			name:     "null fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig: null\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "sig",
			wantLine: "line 4",
		},
		{
			name:     "non-mapping fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig: [ev, a]\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "sig",
			wantLine: "line 4",
		},
		{
			name:     "merge key in fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    <<: {}\n    from: ev\n    path: a\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "<<",
			wantLine: "line 5",
		},
		{
			name:     "unknown key in fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev\n    path: a\n    bogus: 1\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "bogus",
			wantLine: "line 7",
		},
		{
			name:     "duplicate from key in fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev1\n    from: ev2\n    path: a\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "from",
			wantLine: "line 6",
		},
		{
			name:     "duplicate path key in fact declaration",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev\n    path: a\n    path: b\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "path",
			wantLine: "line 7",
		},
		{
			name:     "missing from key",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    path: a\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "from",
			wantLine: "line 5",
		},
		{
			name:     "missing path key",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "path",
			wantLine: "line 5",
		},
		{
			name:     "non-string from scalar",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: 123\n    path: a\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "from",
			wantLine: "line 5",
		},
		{
			name:     "null from scalar",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: null\n    path: a\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "from",
			wantLine: "line 5",
		},
		{
			name:     "non-string path scalar",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev\n    path: true\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "path",
			wantLine: "line 6",
		},
		{
			name:     "non-scalar path value",
			yaml:     "spec: tract/0.1\nscope: s\nfacts:\n  sig:\n    from: ev\n    path: [a, b]\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantKey:  "path",
			wantLine: "line 6",
		},
		{
			name:     "alias to non-string value rejected",
			yaml:     "spec: tract/0.1\nscope: s\ninvariants:\n  - id: ok\n    requires: &req [x]\nfacts:\n  a: { from: *req, path: y }\n",
			wantKey:  "from",
			wantLine: "line 7",
		},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseContract([]byte(tc.yaml))
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.wantKey) || !strings.Contains(msg, tc.wantLine) {
				t.Fatalf("error %q must contain %q and %q", msg, tc.wantKey, tc.wantLine)
			}
		})
	}

	reserved := []string{
		"and", "or", "not", "in", "true", "false", "null", "it", "err",
		"exists", "count", "field", "any", "followed_by", "sum", "contains",
	}
	for _, name := range reserved {
		t.Run("reserved_"+name, func(t *testing.T) {
			y := "spec: tract/0.1\nscope: s\nfacts:\n  '" + name + "': { from: ev, path: a }\ninvariants:\n  - id: ok\n    requires: [x]\n"
			_, err := ParseContract([]byte(y))
			if err == nil {
				t.Fatalf("expected reserved name %q to be rejected", name)
			}
			if !strings.Contains(err.Error(), name) {
				t.Fatalf("error %q must mention reserved name %q", err.Error(), name)
			}
		})
	}

	validCases := []struct {
		name    string
		yaml    string
		wantLen int
	}{
		{
			name:    "omitted facts",
			yaml:    "spec: tract/0.1\nscope: s\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantLen: 0,
		},
		{
			name:    "null facts",
			yaml:    "spec: tract/0.1\nscope: s\nfacts: null\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantLen: 0,
		},
		{
			name:    "empty facts map",
			yaml:    "spec: tract/0.1\nscope: s\nfacts: {}\ninvariants:\n  - id: a\n    requires: [x]\n",
			wantLen: 0,
		},
		{
			name:    "yaml alias in facts",
			yaml:    "spec: tract/0.1\nscope: s\nfacts:\n  a: &decl\n    from: &ev input\n    path: payload.sig\n  b: *decl\n  c:\n    from: *ev\n    path: payload.mode\ninvariants:\n  - id: ok\n    requires: [x]\n",
			wantLen: 3,
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := ParseContract([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(c.Facts) != tc.wantLen {
				t.Fatalf("len(Facts) = %d, want %d", len(c.Facts), tc.wantLen)
			}
		})
	}
}

func TestCheckRejectsMutatedWhenAfterParse(t *testing.T) {
	c := mustParse(t, "spec: tract/0.1\nscope: s\nrules:\n  - id: r\n    when: 'true'\n    requires: [done]\n")
	c.Rules[0].When = "a == = b"
	ev := mustEvidence(t, meta+`
{"type":"event","id":"s_1","trace_id":"t_1","scope_id":"s_1","seq":1,"name":"s","kind":"scope"}
{"type":"close","trace_id":"t_1","scope_id":"s_1","complete":true,"pending_async":0}`)
	if _, err := Check(c, ev); err == nil {
		t.Fatal("expected Check to reject mutated invalid When")
	}
}

func TestPreparedContractConcurrentChecks(t *testing.T) {
	c := mustParse(t, specContract)
	ev := mustEvidence(t, meta+hitScope+missScope)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				rep, err := Check(c, ev)
				if err != nil {
					t.Errorf("Check failed: %v", err)
					return
				}
				if rep.Code != 0 {
					t.Errorf("code = %d, want 0", rep.Code)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestPredicateDeclarations(t *testing.T) {
	const tail = "invariants:\n  - id: x\n    requires: [a]\n"
	for _, tc := range []struct {
		name, decl, want string
	}{
		{"sequence", "predicates: []\n", "line 3: predicates must be a YAML mapping"},
		{"scalar", "predicates: nope\n", "line 3: predicates must be a YAML mapping"},
		{"duplicate name", "predicates:\n  p: \"true\"\n  p: \"false\"\n", `duplicate predicate "p"`},
		{"merge key", "predicates:\n  <<: {p: \"true\"}\n", "merge key"},
		{"non-string name", "predicates:\n  1: \"true\"\n", `predicate name "1" must be a string`},
		{"null value", "predicates:\n  p: null\n", `predicate "p" must not be null`},
		{"blank value", "predicates:\n  p: \"  \"\n", `predicate "p" must not be blank`},
		{"non-string value", "predicates:\n  p: true\n", `predicate "p" must be a string expression`},
		{"mapping value", "predicates:\n  p: {a: b}\n", `predicate "p" must be a string expression`},
		{"invalid name", "predicates:\n  Ready: \"true\"\n", `invalid predicate name "Ready"`},
		{"reserved failed", "predicates:\n  failed: \"true\"\n", `predicate name "failed" is reserved`},
		{"reserved any", "predicates:\n  any: \"true\"\n", `predicate name "any" is reserved`},
		{"clashes with fact", "facts:\n  p: {from: e, path: v}\npredicates:\n  p: \"true\"\n", `predicate "p" is also a declared fact`},
		{"uses it", "predicates:\n  p: \"it.err != null\"\n", `predicate "p": "it.err" is only valid inside any(...)`},
		{"uses err", "predicates:\n  p: \"err.code == 1\"\n", `predicate "p": "err.code" is only valid in on_error.when`},
		{"uses followed_by", "predicates:\n  p: \"followed_by(e, 1)\"\n", `predicate "p": followed_by(e, 1) is only valid inside any(...)`},
		{"syntax error in unused predicate", "predicates:\n  p: \"a == = b\"\n", `predicate "p"`},
		{"self cycle", "predicates:\n  p: \"p\"\n", "reference cycle p -> p"},
		{"mutual cycle", "predicates:\n  p: \"q or true\"\n  q: \"not p\"\n", "reference cycle p -> q -> p"},
		{"event name shadows predicate", "predicates:\n  p: \"exists(p)\"\n", `event name "p" is also a declared predicate`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseContract([]byte("spec: tract/0.1\nscope: s\n" + tc.decl + tail))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}

	t.Run("cycle error is not re-wrapped per hop", func(t *testing.T) {
		_, err := ParseContract([]byte("spec: tract/0.1\nscope: s\npredicates:\n  a: \"b\"\n  b: \"c\"\n  c: \"a\"\n" + tail))
		if err == nil || strings.Count(err.Error(), "predicate ") != 1 {
			t.Fatalf("error = %v, want a single predicate prefix", err)
		}
	})

	for _, tc := range []struct {
		name, decl string
		wantLen    int
	}{
		{"omitted", "", 0},
		{"null", "predicates: null\n", 0},
		{"empty map", "predicates: {}\n", 0},
		{"forward reference and facts", "facts:\n  v: {from: e, path: v}\npredicates:\n  a: \"b and v == 1\"\n  b: \"failed(e) or exists(f)\"\n", 2},
		{"it inside any is allowed", "predicates:\n  p: \"any(e, it.err != null)\"\n", 1},
	} {
		t.Run("valid "+tc.name, func(t *testing.T) {
			c, err := ParseContract([]byte("spec: tract/0.1\nscope: s\n" + tc.decl + tail))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(c.Predicates) != tc.wantLen {
				t.Fatalf("len(Predicates) = %d, want %d", len(c.Predicates), tc.wantLen)
			}
		})
	}
}
